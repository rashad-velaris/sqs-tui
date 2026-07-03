package main

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/bubbles/list"
	tea "github.com/charmbracelet/bubbletea"
)

type queueItem struct {
	title, url string
}

func (q queueItem) Title() string       { return q.title }
func (q queueItem) Description() string { return q.url }
func (q queueItem) FilterValue() string { return q.title }

type listModel struct {
	list        list.Model
	chosenQueue string
}

func initialListModel(profile string, urls []string) listModel {
	var items []list.Item
	for _, url := range urls {
		parts := strings.Split(url, "/")
		name := parts[len(parts)-1]
		items = append(items, queueItem{title: name, url: url})
	}

	l := list.New(items, list.NewDefaultDelegate(), 0, 0)
	l.Title = fmt.Sprintf("Select an SQS Queue (%s)", profile)

	return listModel{list: l}
}

func (m listModel) Update(msg tea.Msg) (listModel, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyMsg:
		if m.list.FilterState() == list.Filtering {
			break
		}
		switch msg.String() {
		case "q", "esc":
			return m, tea.Quit
		case "enter":
			if selected, ok := m.list.SelectedItem().(queueItem); ok {
				m.chosenQueue = selected.url
			}
		}
	case tea.WindowSizeMsg:
		h, v := docStyle.GetFrameSize()
		m.list.SetSize(msg.Width-h, msg.Height-v)
	}

	var cmd tea.Cmd
	m.list, cmd = m.list.Update(msg)
	return m, cmd
}

func (m listModel) View() string {
	return docStyle.Render(m.list.View())
}
