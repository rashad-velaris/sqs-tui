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

type tickMsg time.Time

type queueMetrics struct {
	visible, inFlight, delayed string
	updatedAt                  time.Time
}

type monitorModel struct {
	queueURL      string
	sqsClient     *sqs.Client
	profile       string
	metrics       queueMetrics
	statusMessage string
	backToStack   bool

	// Inputs & Panes
	focusedPane  focusArea
	msgInput     textinput.Model
	groupIdInput textinput.Model
	dedupIdInput textinput.Model
}

func initialMonitorModel(url string, client *sqs.Client, profile string) monitorModel {
	ti := textinput.New()
	ti.Placeholder = "Type message payload here... (Press Enter to send)"
	ti.CharLimit = 1024
	ti.Width = 60

	gID := textinput.New()
	gID.Placeholder = "Auto-generated UUID if blank"
	gID.Width = 30

	dID := textinput.New()
	dID.Placeholder = "Auto-generated UUID if blank"
	dID.Width = 30

	return monitorModel{
		queueURL:     url,
		sqsClient:    client,
		profile:      profile,
		focusedPane:  focusMonitor,
		msgInput:     ti,
		groupIdInput: gID,
		dedupIdInput: dID,
	}
}

func doTick() tea.Cmd {
	return tea.Tick(2*time.Second, func(t time.Time) tea.Msg { return tickMsg(t) })
}

func pseudoUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (m monitorModel) Update(msg tea.Msg) (monitorModel, tea.Cmd) {
	var cmd tea.Cmd
	var cmds []tea.Cmd

	switch msg := msg.(type) {
	case tea.KeyMsg:
		// Handle navigation key inputs explicitly first
		switch msg.String() {
		case "esc":
			m.backToStack = true
			return m, nil

		case "shift+tab":
			if m.focusedPane == focusMonitor {
				m.focusedPane = focusMsgBody
				m.msgInput.Focus()
			} else {
				m.focusedPane = focusMonitor
				m.msgInput.Blur()
				m.groupIdInput.Blur()
				m.dedupIdInput.Blur()
			}
			return m, nil

		case "ctrl+shift+m":
			if m.focusedPane == focusMsgBody {
				m.focusedPane = focusGroupID
				m.msgInput.Blur()
				m.groupIdInput.Focus()
			} else if m.focusedPane == focusGroupID || m.focusedPane == focusDedupID {
				m.focusedPane = focusMsgBody
				m.groupIdInput.Blur()
				m.dedupIdInput.Blur()
				m.msgInput.Focus()
			}
			return m, nil

		case "tab":
			if m.focusedPane == focusGroupID {
				m.focusedPane = focusDedupID
				m.groupIdInput.Blur()
				m.dedupIdInput.Focus()
				return m, nil
			} else if m.focusedPane == focusDedupID {
				m.focusedPane = focusGroupID
				m.dedupIdInput.Blur()
				m.groupIdInput.Focus()
				return m, nil
			}
		}

		// Mode Actions: Only when Dashboard is selected
		if m.focusedPane == focusMonitor {
			switch msg.String() {
			case "b":
				m.backToStack = true
				return m, nil
			case "r":
				m.statusMessage = "Manual update requested..."
				return m, m.fetchStatsCmd()
			case "p":
				_, err := m.sqsClient.PurgeQueue(context.Background(), &sqs.PurgeQueueInput{QueueUrl: aws.String(m.queueURL)})
				if err != nil {
					m.statusMessage = fmt.Sprintf("❌ Purge Failed: %v", err)
				} else {
					m.statusMessage = "✅ Purge requested successfully!"
				}
				return m, nil
			}
		}

		// STRIKT ENTER EVALUATION: Send action only executed on literal Enter key
		if m.focusedPane == focusMsgBody && msg.String() == "enter" {
			textPayload := m.msgInput.Value()
			if strings.TrimSpace(textPayload) == "" {
				m.statusMessage = "⚠️ Cannot send an empty text message."
				return m, nil
			}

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

			_, err := m.sqsClient.SendMessage(context.Background(), inputPayload)
			if err != nil {
				m.statusMessage = fmt.Sprintf("❌ Send Failed: %v", err)
			} else {
				m.statusMessage = "✅ Dispatched message successfully!"
				m.msgInput.SetValue("")
			}
			return m, m.fetchStatsCmd()
		}

	case tickMsg:
		return m, tea.Batch(m.fetchStatsCmd(), doTick())

	case queueMetrics:
		m.metrics = msg
		return m, nil
	}

	// Update text inputs only when they own the operational focus context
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

	// 1. ORIGINAL DASHBOARD VIEW (Unchanged Layout)
	var dashContent string
	if m.focusedPane == focusMonitor {
		dashContent += fmt.Sprintf("📊 Monitoring Queue: %s [ACTIVE]\n", statusStyle.Render(name))
	} else {
		dashContent += fmt.Sprintf("📊 Monitoring Queue: %s\n", statusStyle.Render(name))
	}
	dashContent += fmt.Sprintf("%s\n\n", shortcutHelpStyle.Render(m.queueURL))
	dashContent += fmt.Sprintf("  📥 Messages Available (Visible):  %s\n", successStyle.Render(m.metrics.visible))
	dashContent += fmt.Sprintf("  ⏳ Messages In-Flight (Processing): %s\n", statusStyle.Render(m.metrics.inFlight))
	dashContent += fmt.Sprintf("  ⏱️ Messages Delayed:              %s\n\n", m.metrics.delayed)
	dashContent += fmt.Sprintf("Last Updated: %s\n\n", m.metrics.updatedAt.Format("15:04:05"))
	dashContent += shortcutHelpStyle.Render("[r] Force Refresh  •  [p] Purge Queue  •  [b/esc] Back to List")

	dashBox := focusedStyle.Render(dashContent)
	if m.focusedPane != focusMonitor {
		dashBox = blurredStyle.Render(dashContent)
	}

	// 2. THE COMPRESSED LOWER SPLIT WINDOW FOR SENDING MESSAGES
	msgContent := "✉️ SEND NEW MESSAGE\n" + m.msgInput.View() + "\n"

	isFifo := strings.HasSuffix(m.queueURL, ".fifo")
	var metaContent string
	if isFifo {
		metaContent = fmt.Sprintf("\n⚙️ FIFO Fields: Group ID: %s  |  Deduplication ID: %s",
			m.groupIdInput.View(), m.dedupIdInput.View())
	} else {
		metaContent = "\n⚙️ (FIFO parameters disabled: Queue type is Standard)"
	}
	msgContent += shortcutHelpStyle.Render(metaContent)

	msgBox := blurredStyle.Render(msgContent)
	if m.focusedPane != focusMonitor {
		msgBox = focusedStyle.Render(msgContent)
	}

	// Logs & Navigation Row View
	var footerLog string
	if m.statusMessage != "" {
		footerLog = fmt.Sprintf("\n🔔 Status: %s", m.statusMessage)
	}
	navigationHelp := "\n" + shortcutHelpStyle.Render("🔄 [Shift+Tab] Switch Window  •  [Ctrl+Shift+M] Navigate Input Boxes  •  [Tab] Shift Fields")

	return docStyle.Render(lipgloss.JoinVertical(lipgloss.Top, dashBox, "---", msgBox, footerLog, navigationHelp))
}
