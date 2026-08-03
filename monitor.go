package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/aws/aws-sdk-go-v2/service/sqs/types"
	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

type focusArea int

const (
	focusMonitor focusArea = iota
	focusMsgBody
	focusGroupID
	focusDedupID
)

type (
	tickMsg        time.Time
	clearStatusMsg struct{}
)

type queueMetrics struct {
	visible, inFlight, delayed string
	// err is non-empty when the attribute fetch failed, so the dashboard can
	// say so instead of rendering a plausible-looking placeholder (an expired
	// credential should not look like an empty queue).
	err       string
	updatedAt time.Time
}

type monitorModel struct {
	queueURL    string
	sqsClient   *sqs.Client
	profile     string
	metrics     queueMetrics
	backToStack bool

	// Help View Toggle
	showHelpOverlay bool

	// confirmPurge gates the destructive PurgeQueue call behind an explicit
	// yes — a purge deletes every message and cannot be undone.
	confirmPurge bool

	// Notifications & Animation
	notifications []string
	loading       bool
	spinner       spinner.Model

	// pendingManualRefresh marks an [r]-triggered fetch so its completion can
	// be reported. Tracked as a flag rather than by matching the log's last
	// line: that comparison rebuilt a timestamp string, so it silently stopped
	// matching once a second elapsed, and it indexed the log unguarded.
	pendingManualRefresh bool

	// Inputs & Panes
	focusedPane  focusArea
	msgInput     textarea.Model
	groupIdInput textinput.Model
	dedupIdInput textinput.Model
}

func initialMonitorModel(url string, client *sqs.Client, profile string) monitorModel {
	ta := textarea.New()
	ta.Placeholder = "Type message payload here... (Press Enter for a new line)\nWhen done, press ESC to exit typing mode."
	ta.CharLimit = 4096
	ta.SetWidth(65)
	ta.SetHeight(5)
	ta.FocusedStyle.CursorLine = lipgloss.NewStyle()

	gID := textinput.New()
	gID.Placeholder = "Auto-generated UUID if blank"
	gID.Prompt = ""
	gID.Width = 30

	dID := textinput.New()
	dID.Placeholder = "Auto-generated UUID if blank"
	dID.Prompt = ""
	dID.Width = 30

	s := spinner.New()
	s.Spinner = spinner.Dot
	s.Style = lipgloss.NewStyle().Foreground(lipgloss.Color("205"))

	return monitorModel{
		queueURL:        url,
		sqsClient:       client,
		profile:         profile,
		focusedPane:     focusMonitor,
		msgInput:        ta,
		groupIdInput:    gID,
		dedupIdInput:    dID,
		spinner:         s,
		notifications:   []string{"Monitoring started."},
		showHelpOverlay: false,
	}
}

func doTick() tea.Cmd {
	return tea.Tick(2*time.Second, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func delayClearStatus() tea.Cmd {
	return tea.Tick(3*time.Second, func(time.Time) tea.Msg { return clearStatusMsg{} })
}

func pseudoUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (m *monitorModel) addNotification(msg string) {
	m.notifications = append(m.notifications, fmt.Sprintf("[%s] %s", time.Now().Format("15:04:05"), msg))
	if len(m.notifications) > 3 {
		m.notifications = m.notifications[len(m.notifications)-3:]
	}
}

func (m monitorModel) Update(msg tea.Msg) (monitorModel, tea.Cmd) {
	var cmd tea.Cmd
	var cmds []tea.Cmd

	switch msg := msg.(type) {
	case spinner.TickMsg:
		if m.loading {
			m.spinner, cmd = m.spinner.Update(msg)
			return m, cmd
		}

	case tea.KeyMsg:
		// Purge confirmation owns the keyboard while it is up: only an explicit
		// [y] destroys anything, every other key cancels.
		if m.confirmPurge {
			m.confirmPurge = false
			if msg.String() != "y" {
				m.addNotification("Purge cancelled.")
				return m, delayClearStatus()
			}
			m.loading = true
			m.addNotification("Purge execution requested...")
			return m, tea.Batch(m.spinner.Tick, func() tea.Msg {
				_, err := m.sqsClient.PurgeQueue(context.Background(), &sqs.PurgeQueueInput{QueueUrl: aws.String(m.queueURL)})
				if err != nil {
					return fmt.Sprintf("❌ Purge Failed: %v", err)
				}
				return "✅ Queue purge successful!"
			})
		}

		// Escape always strips focus from the text fields and drops back to
		// the dashboard; from the dashboard it leaves the queue.
		if msg.String() == "esc" {
			if m.showHelpOverlay {
				m.showHelpOverlay = false
				return m, nil
			}
			if m.focusedPane != focusMonitor {
				m.focusedPane = focusMonitor
				m.msgInput.Blur()
				m.groupIdInput.Blur()
				m.dedupIdInput.Blur()
				return m, delayClearStatus()
			}
			m.backToStack = true
			return m, nil
		}

		// Close the help overlay.
		if m.showHelpOverlay {
			if msg.String() == "?" || msg.String() == "q" {
				m.showHelpOverlay = false
				return m, nil
			}
		}

		// Dashboard actions — only while the stats pane has focus.
		if m.focusedPane == focusMonitor {
			switch msg.String() {
			case "?":
				m.showHelpOverlay = true
				return m, nil
			case "b":
				m.backToStack = true
				return m, nil
			case "c":
				m.notifications = []string{}
				return m, nil
			case "r":
				m.loading = true
				m.pendingManualRefresh = true
				m.addNotification("Manual update requested...")
				return m, tea.Batch(m.spinner.Tick, m.fetchStatsCmd())
			case "i": // enter input mode on the message body
				m.focusedPane = focusMsgBody
				m.msgInput.Focus()
				return m, nil
			case "g": // jump to the FIFO metadata fields
				m.focusedPane = focusGroupID
				m.groupIdInput.Focus()
				return m, nil
			case "C":
				m.msgInput.SetValue("")
				return m, nil
			case "p":
				// Ask first — the purge itself runs from the confirmation
				// handler at the top of this switch.
				m.confirmPurge = true
				return m, nil
			case "s": // send; reachable only from the dashboard, never mid-typing
				textPayload := m.msgInput.Value()
				if strings.TrimSpace(textPayload) == "" {
					m.addNotification("Warning: cannot send an empty message.")
					return m, nil
				}

				m.loading = true
				m.addNotification("Sending payload...")

				inputPayload := &sqs.SendMessageInput{
					QueueUrl:    aws.String(m.queueURL),
					MessageBody: aws.String(textPayload),
				}

				if strings.HasSuffix(m.queueURL, ".fifo") {
					gID := m.groupIdInput.Value()
					dID := m.dedupIdInput.Value()

					if gID == "" {
						gID = "group-" + pseudoUUID()
					}
					if dID == "" {
						dID = "dedup-" + pseudoUUID()
					}

					inputPayload.MessageGroupId = aws.String(gID)
					inputPayload.MessageDeduplicationId = aws.String(dID)
				}

				return m, tea.Batch(m.spinner.Tick, func() tea.Msg {
					_, err := m.sqsClient.SendMessage(context.Background(), inputPayload)
					if err != nil {
						return fmt.Sprintf("❌ Send Failed: %v", err)
					}
					return "✅ Dispatched message successfully!"
				})
			}
		}

		// Field navigation — only while an input is focused.
		if m.focusedPane != focusMonitor {
			switch msg.String() {
			case "tab": // cycle forward through the inputs
				if m.focusedPane == focusMsgBody {
					m.focusedPane = focusGroupID
					m.msgInput.Blur()
					m.groupIdInput.Focus()
				} else if m.focusedPane == focusGroupID {
					m.focusedPane = focusDedupID
					m.groupIdInput.Blur()
					m.dedupIdInput.Focus()
				} else if m.focusedPane == focusDedupID {
					m.focusedPane = focusMsgBody
					m.dedupIdInput.Blur()
					m.msgInput.Focus()
				}
				return m, nil
			}
		}

	case string:
		m.loading = false
		m.addNotification(msg)
		return m, tea.Batch(m.fetchStatsCmd(), delayClearStatus())

	case clearStatusMsg:
		if len(m.notifications) > 0 {
			m.notifications = m.notifications[1:]
		}
		if len(m.notifications) > 0 {
			return m, delayClearStatus()
		}
		return m, nil

	case tickMsg:
		if !m.loading {
			return m, tea.Batch(m.fetchStatsCmd(), doTick())
		}
		return m, doTick()

	case queueMetrics:
		m.metrics = msg
		// Only an [r]-triggered fetch reports back; the 2s auto-refresh stays
		// silent so a persistent failure cannot spam the log.
		if m.pendingManualRefresh {
			m.pendingManualRefresh = false
			m.loading = false
			if msg.err != "" {
				m.addNotification("❌ Metrics fetch failed: " + msg.err)
			} else {
				m.addNotification("📊 Queue metrics updated.")
			}
			return m, delayClearStatus()
		}
		return m, nil
	}

	// Route keystrokes to whichever input is focused.
	if m.focusedPane == focusMsgBody {
		m.msgInput, cmd = m.msgInput.Update(msg)
		cmds = append(cmds, cmd)
	} else if m.focusedPane == focusGroupID {
		m.groupIdInput, cmd = m.groupIdInput.Update(msg)
		cmds = append(cmds, cmd)
	} else if m.focusedPane == focusDedupID {
		m.dedupIdInput, cmd = m.dedupIdInput.Update(msg)
		cmds = append(cmds, cmd)
	}

	return m, tea.Batch(cmds...)
}

func (m monitorModel) fetchStatsCmd() tea.Cmd {
	return func() tea.Msg {
		res, err := m.sqsClient.GetQueueAttributes(context.Background(), &sqs.GetQueueAttributesInput{
			QueueUrl: aws.String(m.queueURL),
			AttributeNames: []types.QueueAttributeName{
				types.QueueAttributeNameApproximateNumberOfMessages,
				types.QueueAttributeNameApproximateNumberOfMessagesNotVisible,
				types.QueueAttributeNameApproximateNumberOfMessagesDelayed,
			},
		})
		if err != nil {
			return queueMetrics{visible: "—", inFlight: "—", delayed: "—", err: err.Error(), updatedAt: time.Now()}
		}
		return queueMetrics{
			visible:   res.Attributes[string(types.QueueAttributeNameApproximateNumberOfMessages)],
			inFlight:  res.Attributes[string(types.QueueAttributeNameApproximateNumberOfMessagesNotVisible)],
			delayed:   res.Attributes[string(types.QueueAttributeNameApproximateNumberOfMessagesDelayed)],
			updatedAt: time.Now(),
		}
	}
}

func (m monitorModel) View() string {
	// Purge confirmation takes the screen — a destructive, irreversible action
	// should never be one unnoticed keystroke away.
	if m.confirmPurge {
		parts := strings.Split(m.queueURL, "/")
		name := parts[len(parts)-1]
		warn := lipgloss.NewStyle().Foreground(lipgloss.Color("196")).Bold(true)
		var c strings.Builder
		c.WriteString(warn.Render("⚠  Purge ALL messages from "+statusStyle.Render(name)+"?") + "\n\n")
		c.WriteString("This deletes every message in the queue and cannot be undone.\n")
		c.WriteString(shortcutHelpStyle.Render("SQS may take up to 60 seconds to complete a purge.") + "\n\n")
		c.WriteString(warn.Render("[y]") + " Purge   " + shortcutHelpStyle.Render("[n/esc/any] Cancel"))
		return docStyle.Render(focusedStyle.Render(c.String()))
	}

	// Help overlay.
	if m.showHelpOverlay {
		var h strings.Builder
		h.WriteString(lipgloss.NewStyle().Foreground(lipgloss.Color("205")).Bold(true).Render("📖 sqs-tui — shortcuts") + "\n\n")
		h.WriteString(lipgloss.NewStyle().Bold(true).Render("🛠️ Actions mode (dashboard focused)") + "\n")
		h.WriteString("  [i] Write a message\n")
		h.WriteString("  [s] Send the message\n")
		h.WriteString("  [r] Refresh metrics now\n")
		h.WriteString("  [p] Purge every message in the queue (asks to confirm)\n")
		h.WriteString("  [g] Edit the FIFO group / deduplication IDs\n")
		h.WriteString("  [C] Clear the message body   [c] Clear the activity log\n")
		h.WriteString("  [b] Back to the queue list\n\n")
		h.WriteString(lipgloss.NewStyle().Bold(true).Render("⌨️ Input mode (a field is focused)") + "\n")
		h.WriteString("  [Tab] Next field\n")
		h.WriteString("  [Esc] Back to actions mode\n\n")
		h.WriteString(shortcutHelpStyle.Render("[?] / [Esc] / [q] to close"))
		return docStyle.Render(focusedStyle.Render(h.String()))
	}

	parts := strings.Split(m.queueURL, "/")
	name := parts[len(parts)-1]

	// Dashboard: queue identity and depth.
	var dashContent string
	if m.focusedPane == focusMonitor {
		dashContent += fmt.Sprintf("📊 Monitoring Queue: %s [DASHBOARD VIEW MODE]\n", statusStyle.Render(name))
	} else {
		dashContent += fmt.Sprintf("📊 Monitoring Queue: %s [TYPING INPUT MODE]\n", statusStyle.Render(name))
	}
	dashContent += fmt.Sprintf("%s\n\n", shortcutHelpStyle.Render(m.queueURL))
	dashContent += fmt.Sprintf("  📥 Messages Available (Visible):  %s\n", successStyle.Render(m.metrics.visible))
	dashContent += fmt.Sprintf("  ⏳ Messages In-Flight (Processing): %s\n", statusStyle.Render(m.metrics.inFlight))
	dashContent += fmt.Sprintf("  ⏱️ Messages Delayed:              %s\n\n", m.metrics.delayed)
	if m.metrics.err != "" {
		// Say the fetch failed rather than letting placeholder counts read as
		// a healthy, empty queue.
		dashContent += lipgloss.NewStyle().Foreground(lipgloss.Color("196")).
			Render("⚠ metrics unavailable: "+m.metrics.err) + "\n\n"
	}
	dashContent += fmt.Sprintf("Last Updated: %s", m.metrics.updatedAt.Format("15:04:05"))

	dashBox := focusedStyle.Render(dashContent)
	if m.focusedPane != focusMonitor {
		dashBox = blurredStyle.Render(dashContent)
	}

	// Message composer, with FIFO fields when the queue is FIFO.
	headerStyle := lipgloss.NewStyle().Bold(true).MarginBottom(1)
	textAreaWrapper := lipgloss.NewStyle().MarginTop(1).MarginBottom(1)

	msgContent := headerStyle.Render("✉️ SEND NEW MESSAGE") + "\n" +
		textAreaWrapper.Render(m.msgInput.View()) + "\n"

	isFifo := strings.HasSuffix(m.queueURL, ".fifo")
	var metaContent string
	if isFifo {
		activeLabelStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("255")).Bold(true)
		mutedLabelStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("241"))

		groupLabel := mutedLabelStyle.Render("Group ID: > ")
		dedupLabel := mutedLabelStyle.Render("Deduplication ID: > ")

		if m.focusedPane == focusGroupID {
			groupLabel = activeLabelStyle.Render("Group ID: > ")
		} else if m.focusedPane == focusDedupID {
			dedupLabel = activeLabelStyle.Render("Deduplication ID: > ")
		}

		metaContent = fmt.Sprintf("\n⚙️ FIFO Fields: %s%s  |  %s%s",
			groupLabel, m.groupIdInput.View(),
			dedupLabel, m.dedupIdInput.View())
	} else {
		metaContent = "\n⚙️ (FIFO parameters disabled: Queue type is Standard)"
	}
	msgContent += shortcutHelpStyle.Render(metaContent)

	msgBox := blurredStyle.Render(msgContent)
	if m.focusedPane != focusMonitor {
		msgBox = focusedStyle.Render(msgContent)
	}

	// Activity log.
	var statusLine string
	if m.loading {
		statusLine = fmt.Sprintf("\n⚙️ Processing %s\n", m.spinner.View())
	} else {
		statusLine = "\n🟢 System Idle\n"
	}

	if len(m.notifications) > 0 {
		statusLine += "\n📋 System Notifications:\n"
		for _, note := range m.notifications {
			statusLine += fmt.Sprintf("  %s\n", note)
		}
	}

	// Mode-aware footer.
	modeActionStyle := lipgloss.NewStyle().Background(lipgloss.Color("205")).Foreground(lipgloss.Color("0")).Bold(true).Padding(0, 1)
	modeInputStyle := lipgloss.NewStyle().Background(lipgloss.Color("82")).Foreground(lipgloss.Color("0")).Bold(true).Padding(0, 1)
	hintHighlight := lipgloss.NewStyle().Foreground(lipgloss.Color("255")).Bold(true)

	var runningFooter string
	if m.focusedPane == focusMonitor {
		// Actions / Dashboard view footer context
		runningFooter = fmt.Sprintf("%s  %s [i] Input Mode  %s [s] Send Msg  %s [r] Refresh  %s [p] Purge  %s [?] Full Manual  %s [b] Back",
			modeActionStyle.Render(" ACTIONS "),
			hintHighlight.Render("•"),
			hintHighlight.Render("•"),
			hintHighlight.Render("•"),
			hintHighlight.Render("•"),
			hintHighlight.Render("•"),
			hintHighlight.Render("•"),
		)
	} else {
		// Typing / Insert fields focus footer context
		runningFooter = fmt.Sprintf("%s  %s [Esc] Return to Actions  %s [Tab] Next Field  %s [?] Full Manual",
			modeInputStyle.Render("  INPUT  "),
			hintHighlight.Render("•"),
			hintHighlight.Render("•"),
			hintHighlight.Render("•"),
		)
	}

	return docStyle.Render(lipgloss.JoinVertical(lipgloss.Top, dashBox, "---", msgBox, statusLine, "\n"+runningFooter))
}
