package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/aws/aws-sdk-go-v2/service/sqs/types"
	"github.com/charmbracelet/bubbles/list"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// Styles for the UI
var (
	docStyle          = lipgloss.NewStyle().Margin(1, 2)
	statusStyle       = lipgloss.NewStyle().Foreground(lipgloss.Color("205")).Bold(true)
	shortcutHelpStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("241"))
	successStyle      = lipgloss.NewStyle().Foreground(lipgloss.Color("82"))
)

// Custom list item representing an SQS Queue
type item struct {
	title, desc string
}

func (i item) Title() string       { return i.title }
func (i item) Description() string { return i.desc }
func (i item) FilterValue() string { return i.title }

// Bubble Tea Custom Messages
type (
	tickMsg         time.Time
	statusUpdateMsg string
)

type queueStats struct {
	visible   string
	inFlight  string
	delayed   string
	updatedAt time.Time
}

type model struct {
	list          list.Model
	sqsClient     *sqs.Client
	profile       string
	selectedQueue string
	stats         queueStats
	statusMessage string
	viewMode      string // "list" or "monitor"
}

func initialModel(profile string, queues []string, client *sqs.Client) model {
	var items []list.Item
	for _, q := range queues {
		// Extract name from full URL for clean viewing
		parts := strings.Split(q, "/")
		name := parts[len(parts)-1]
		items = append(items, item{title: name, desc: q})
	}

	mList := list.New(items, list.NewDefaultDelegate(), 0, 0)
	mList.Title = fmt.Sprintf("SQS Queues (%s)", profile)

	return model{
		list:      mList,
		sqsClient: client,
		profile:   profile,
		viewMode:  "list",
	}
}

func (m model) Init() tea.Cmd {
	return nil
}

// Tick command to refresh metrics every 2 seconds when monitoring
func doTick() tea.Cmd {
	return tea.Tick(2*time.Second, func(t time.Time) tea.Msg {
		return tickMsg(t)
	})
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyMsg:
		// Global Escape hatches
		if msg.String() == "ctrl+c" || (m.viewMode == "list" && msg.String() == "q") {
			return m, tea.Quit
		}

		// ------------------ MONITOR MODE SHORTCUTS ------------------
		if m.viewMode == "monitor" {
			switch msg.String() {
			case "esc", "b": // Back to list
				m.viewMode = "list"
				m.statusMessage = ""
				return m, nil

			case "p": // PURGE Queue
				_, err := m.sqsClient.PurgeQueue(context.Background(), &sqs.PurgeQueueInput{
					QueueUrl: aws.String(m.selectedQueue),
				})
				if err != nil {
					m.statusMessage = fmt.Sprintf("❌ Purge Failed: %v", err)
				} else {
					m.statusMessage = "✅ Purge requested successfully (takes up to 60s)!"
				}
				return m, nil

			case "s": // SEND Test Message
				_, err := m.sqsClient.SendMessage(context.Background(), &sqs.SendMessageInput{
					QueueUrl:    aws.String(m.selectedQueue),
					MessageBody: aws.String(fmt.Sprintf("Test message sent from Bubble Tea TUI at %s", time.Now().Format(time.Kitchen))),
				})
				if err != nil {
					m.statusMessage = fmt.Sprintf("❌ Send Failed: %v", err)
				} else {
					m.statusMessage = "✅ Test message injected into queue!"
				}
				// Trigger a quick status update pull manually right away
				return m, m.fetchStatsCmd()
			}
		}

		// ------------------ LIST MODE SHORTCUTS ------------------
		if m.viewMode == "list" && msg.String() == "enter" {
			if selected, ok := m.list.SelectedItem().(item); ok {
				m.selectedQueue = selected.desc
				m.viewMode = "monitor"
				m.statusMessage = "Starting monitor..."
				return m, tea.Batch(m.fetchStatsCmd(), doTick())
			}
		}

	case tickMsg:
		if m.viewMode == "monitor" {
			return m, tea.Batch(m.fetchStatsCmd(), doTick())
		}

	case queueStats:
		m.stats = msg
		return m, nil

	case statusUpdateMsg:
		m.statusMessage = string(msg)
		return m, nil

	case tea.WindowSizeMsg:
		h, v := docStyle.GetFrameSize()
		m.list.SetSize(msg.Width-h, msg.Height-v)
	}

	// Fallback to updating the standard list bubble if we're in list mode
	if m.viewMode == "list" {
		var cmd tea.Cmd
		m.list, cmd = m.list.Update(msg)
		return m, cmd
	}

	return m, nil
}

// Side-effect helper to fetch SQS metrics asynchronously
func (m model) fetchStatsCmd() tea.Cmd {
	return func() tea.Msg {
		res, err := m.sqsClient.GetQueueAttributes(context.Background(), &sqs.GetQueueAttributesInput{
			QueueUrl: aws.String(m.selectedQueue),
			AttributeNames: []types.QueueAttributeName{
				types.QueueAttributeNameApproximateNumberOfMessages,
				types.QueueAttributeNameApproximateNumberOfMessagesNotVisible,
				types.QueueAttributeNameApproximateNumberOfMessagesDelayed,
			},
		})
		if err != nil {
			return queueStats{visible: "Err", inFlight: "Err", delayed: "Err", updatedAt: time.Now()}
		}

		return queueStats{
			visible:   res.Attributes[string(types.QueueAttributeNameApproximateNumberOfMessages)],
			inFlight:  res.Attributes[string(types.QueueAttributeNameApproximateNumberOfMessagesNotVisible)],
			delayed:   res.Attributes[string(types.QueueAttributeNameApproximateNumberOfMessagesDelayed)],
			updatedAt: time.Now(),
		}
	}
}

func (m model) View() string {
	if m.viewMode == "monitor" {
		parts := strings.Split(m.selectedQueue, "/")
		name := parts[len(parts)-1]

		// Build a beautiful real-time dashboard layout
		s := fmt.Sprintf("📊 Monitoring Queue: %s\n", statusStyle.Render(name))
		s += fmt.Sprintf("%s\n\n", shortcutHelpStyle.Render(m.selectedQueue))

		s += fmt.Sprintf("  📥 Messages Available (Visible):  %s\n", successStyle.Render(m.stats.visible))
		s += fmt.Sprintf("  ⏳ Messages In-Flight (Processing): %s\n", statusStyle.Render(m.stats.inFlight))
		s += fmt.Sprintf("  ⏱️ Messages Delayed:              %s\n\n", m.stats.delayed)

		s += fmt.Sprintf("Last Updated: %s\n\n", m.stats.updatedAt.Format("15:04:05"))

		if m.statusMessage != "" {
			s += fmt.Sprintf("🔔 Status: %s\n\n", m.statusMessage)
		}

		s += shortcutHelpStyle.Render("[p] Purge Queue  •  [s] Send Test Msg  •  [b/esc] Back to List  •  [ctrl+c] Quit")
		return docStyle.Render(s)
	}

	// Default View (List mode)
	return docStyle.Render(m.list.View())
}

func main() {
	// 1. Get environment profile from argument (defaults to "dev")
	profile := "dev"
	if len(os.Args) > 1 {
		profile = os.Args[1]
	}

	fmt.Printf("Initializing AWS SDK using profile: %s...\n", profile)

	// 2. Load AWS Config with your targeted profile
	cfg, err := config.LoadDefaultConfig(context.Background(),
		config.WithSharedConfigProfile(profile),
	)
	if err != nil {
		fmt.Printf("Unable to load SDK config: %v\n", err)
		os.Exit(1)
	}

	client := sqs.NewFromConfig(cfg)

	// 3. Fetch initial list of Queues
	res, err := client.ListQueues(context.Background(), &sqs.ListQueuesInput{})
	if err != nil {
		fmt.Printf("Error fetching SQS queues: %v\nCheck if your 'base' profile is logged in.\n", err)
		os.Exit(1)
	}

	// 4. Fire up the Bubble Tea program loop
	p := tea.NewProgram(initialModel(profile, res.QueueUrls, client), tea.WithAltScreen())
	if _, err := p.Run(); err != nil {
		fmt.Printf("Alas, there's been an error: %v", err)
		os.Exit(1)
	}
}
