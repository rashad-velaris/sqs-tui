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
	updatedAt                  time.Time
}

type monitorModel struct {
	queueURL    string
	sqsClient   *sqs.Client
	profile     string
	metrics     queueMetrics
	backToStack bool

	// Notifications & Animation
	notifications []string
	loading       bool
	spinner       spinner.Model

	// Inputs & Panes
	focusedPane  focusArea
	msgInput     textarea.Model
	groupIdInput textinput.Model
	dedupIdInput textinput.Model
}

func initialMonitorModel(url string, client *sqs.Client, profile string) monitorModel {
	ta := textarea.New()
	ta.Placeholder = "Type message payload here... (Press Enter for a new line)"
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
		queueURL:      url,
		sqsClient:     client,
		profile:       profile,
		focusedPane:   focusMonitor,
		msgInput:      ta,
		groupIdInput:  gID,
		dedupIdInput:  dID,
		spinner:       s,
		notifications: []string{"System initialized. Monitoring active."},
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
		// 1. GLOBAL OVERRIDES FOR ESCAPING ACTIVE TYPING FIELDS
		if msg.String() == "esc" {
			if m.focusedPane != focusMonitor {
				// Blur all active fields and return safely to dashboard level
				m.focusedPane = focusMonitor
				m.msgInput.Blur()
				m.groupIdInput.Blur()
				m.dedupIdInput.Blur()
				return m, delayClearStatus()
			}
			m.backToStack = true
			return m, nil
		}

		// 2. DASHBOARD VIEW CONTROLS (Only fires when metrics are active)
		if m.focusedPane == focusMonitor {
			switch msg.String() {
			case "b":
				m.backToStack = true
				return m, nil
			case "c":
				m.notifications = []string{}
				return m, nil
			case "r":
				m.loading = true
				m.addNotification("Manual update requested...")
				return m, tea.Batch(m.spinner.Tick, m.fetchStatsCmd())
			case "i": // Focus messaging block
				m.focusedPane = focusMsgBody
				m.msgInput.Focus()
				return m, nil
			case "g": // Jump directly into structural metadata options block
				m.focusedPane = focusGroupID
				m.groupIdInput.Focus()
				return m, nil
			case "p":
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
		}

		// 3. INTERNAL FORM INPUT NAVIGATION CHANNELS
		if m.focusedPane != focusMonitor {
			switch msg.String() {
			case "tab": // Jump down context pathways sequentially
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
			case "shift+enter": // Universal broadcast key: completely safe from terminal modifiers
				textPayload := m.msgInput.Value()
				if strings.TrimSpace(textPayload) == "" {
					m.addNotification("警告: Cannot send an empty text message.")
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

			case "shift+tab": // Dispatch current multi-line string payload bundle
				textPayload := m.msgInput.Value()
				if strings.TrimSpace(textPayload) == "" {
					m.addNotification("警告: Cannot send an empty text message.")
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

	case string:
		m.loading = false
		m.addNotification(msg)
		if msg == "✅ Dispatched message successfully!" {
			m.msgInput.SetValue("")
		}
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
		if m.loading && m.notifications[len(m.notifications)-1] == fmt.Sprintf("[%s] Manual update requested...", time.Now().Format("15:04:05")) {
			m.loading = false
			m.addNotification("📊 Queue metrics updated.")
			return m, delayClearStatus()
		}
		return m, nil
	}

	// Dynamic bubble typing tracking loop pipelines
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
			return queueMetrics{visible: "N/A", inFlight: "N/A", delayed: "N/A", updatedAt: time.Now()}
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
	parts := strings.Split(m.queueURL, "/")
	name := parts[len(parts)-1]

	// 1. DASHBOARD BOX VIEW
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
	dashContent += fmt.Sprintf("Last Updated: %s\n\n", m.metrics.updatedAt.Format("15:04:05"))
	dashContent += shortcutHelpStyle.Render("[r] Force Refresh  •  [p] Purge Queue  •  [i] Type Message  •  [g] Focus FIFO Fields  •  [b] Back")

	dashBox := focusedStyle.Render(dashContent)
	if m.focusedPane != focusMonitor {
		dashBox = blurredStyle.Render(dashContent)
	}

	// 2. STYLED TEXTAREA VIEW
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

	// 3. SYSTEM LOG ACTIVITY FOOTER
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

	navigationHelp := "\n" + shortcutHelpStyle.Render("⌨️ Navigation: [i] Type Payload  •  [Tab] Shift Fields  •  [F5] Send Message  •  [Esc] Normal Dashboard View")

	return docStyle.Render(lipgloss.JoinVertical(lipgloss.Top, dashBox, "---", msgBox, statusLine, navigationHelp))
}
