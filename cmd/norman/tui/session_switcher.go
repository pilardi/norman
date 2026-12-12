package tui

import (
	"fmt"

	"charm.land/bubbles/v2/list"
	tea "charm.land/bubbletea/v2"
	"github.com/norman/norman/pkg/client"
)

type sessionSwitcher struct {
	list list.Model
}

func newSessionSwitcher(items []list.Item, currentSessionID string) sessionSwitcher {
	l := list.New(items, list.NewDefaultDelegate(), 20, 15)

	// Find the index of the current session ID and select it
	for i, item := range items {
		if sessionItem, ok := item.(SessionItem); ok {
			if sessionItem.ID == currentSessionID {
				l.Select(i)
				break
			}
		}
	}

	return sessionSwitcher{list: l}
}

func (s *sessionSwitcher) Init() tea.Cmd { return nil }

func (s *sessionSwitcher) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	s.list, cmd = s.list.Update(msg)
	return s, cmd
}

// View implements tea.Model interface.
func (s *sessionSwitcher) View() tea.View {
	return tea.NewView(s.list.View())
}

// RenderString returns the session switcher view as a string.
func (s *sessionSwitcher) RenderString() string {
	return s.list.View()
}

// showModal renders the session switcher modal (alias for RenderString).
func (s *sessionSwitcher) showModal() string {
	return s.RenderString() + "\n"
}

func switchToSession(sessionID string) tea.Cmd {
	return func() tea.Msg {
		return WSMessageEvent{
			Event:     "session_switched",
			Message:   fmt.Sprintf("Switched to session %s", client.ShortID(sessionID)),
			SessionID: sessionID,
		}
	}
}
