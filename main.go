package main

import (
	"context"
	"fmt"
	"os"

	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// Styles shared across the queue list and monitor views.
var (
	docStyle          = lipgloss.NewStyle().Margin(1, 2)
	statusStyle       = lipgloss.NewStyle().Foreground(lipgloss.Color("205")).Bold(true)
	shortcutHelpStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("241"))
	successStyle      = lipgloss.NewStyle().Foreground(lipgloss.Color("82"))
	focusedStyle      = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("205")).Padding(1, 2)
	blurredStyle      = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(lipgloss.Color("241")).Padding(1, 2)
)

type appState string

const (
	stateList    appState = "list"
	stateMonitor appState = "monitor"
)

type mainModel struct {
	state         appState
	profile       string
	sqsClient     *sqs.Client
	listViewModel listModel
	monitorModel  monitorModel
}

func (m mainModel) Init() tea.Cmd {
	return nil
}

func (m mainModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	var cmds []tea.Cmd

	// Global close handling
	if keyMsg, ok := msg.(tea.KeyMsg); ok {
		if keyMsg.String() == "ctrl+c" {
			return m, tea.Quit
		}
	}

	switch m.state {
	case stateList:
		m.listViewModel, cmd = m.listViewModel.Update(msg)
		cmds = append(cmds, cmd)

		if m.listViewModel.chosenQueue != "" {
			m.state = stateMonitor
			m.monitorModel = initialMonitorModel(m.listViewModel.chosenQueue, m.sqsClient, m.profile)
			m.listViewModel.chosenQueue = "" // reset
			return m, tea.Batch(m.monitorModel.fetchStatsCmd(), doTick())
		}

	case stateMonitor:
		m.monitorModel, cmd = m.monitorModel.Update(msg)
		cmds = append(cmds, cmd)

		if m.monitorModel.backToStack {
			m.state = stateList
			return m, nil
		}
	}

	return m, tea.Batch(cmds...)
}

func (m mainModel) View() string {
	switch m.state {
	case stateMonitor:
		return m.monitorModel.View()
	default:
		return m.listViewModel.View()
	}
}

const usage = `usage: sqs-tui [aws-profile]

Browse SQS queues, watch their depth, send messages, and purge — in the terminal.

  aws-profile   named AWS profile to use (default: "default")

examples:
  sqs-tui            # uses the "default" profile
  sqs-tui staging    # uses the "staging" profile
`

func main() {
	profile := "default"
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "-h", "--help", "help":
			fmt.Print(usage)
			return
		default:
			profile = os.Args[1]
		}
	}

	fmt.Printf("Loading AWS profile: %s...\n", profile)
	cfg, err := config.LoadDefaultConfig(context.Background(), config.WithSharedConfigProfile(profile))
	if err != nil {
		fmt.Printf("AWS config error: %v\n", err)
		os.Exit(1)
	}

	client := sqs.NewFromConfig(cfg)
	res, err := client.ListQueues(context.Background(), &sqs.ListQueuesInput{})
	if err != nil {
		fmt.Printf("AWS SQS connection error: %v\n", err)
		os.Exit(1)
	}

	initialMain := mainModel{
		state:         stateList,
		profile:       profile,
		sqsClient:     client,
		listViewModel: initialListModel(profile, res.QueueUrls),
	}

	p := tea.NewProgram(initialMain, tea.WithAltScreen())
	if _, err := p.Run(); err != nil {
		fmt.Printf("Error: %v\n", err)
		os.Exit(1)
	}
}
