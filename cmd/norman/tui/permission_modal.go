package tui

import (
	"fmt"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
)

// permissionModal renders a modal dialog for asking user permission or answering questions.
type permissionModal struct {
	question  string
	answers   []string // e.g., ["approve", "deny", "continue", "abort"]
	textInput textinput.Model
	showing   bool
}

// newPermissionModal creates a new permission modal with the given question and optional answers.
func newPermissionModal(question string, answers ...string) *permissionModal {
	ti := textinput.New()
	ti.Placeholder = "Type your response (e.g., yes/no, approve/deny, continue/abort)"
	ti.Focus()

	m := &permissionModal{
		question:  question,
		answers:   answers,
		textInput: ti,
		showing:   true,
	}
	return m
}

// Init implements tea.Model interface.
func (m *permissionModal) Init() tea.Cmd {
	return textinput.Blink
}

// Update implements tea.Model interface.
func (m *permissionModal) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd

	switch msg := msg.(type) {
	case tea.KeyMsg:
		switch msg.Type {
		case tea.KeyEnter:
			// Submit the response
			m.showing = false
			return m, tea.Quit
		case tea.KeyEsc:
			// Cancel
			m.showing = false
			return m, tea.Quit
		}
	}

	m.textInput, cmd = m.textInput.Update(msg)
	return m, cmd
}

// View implements tea.Model interface.
func (m *permissionModal) View() string {
	if !m.showing {
		return ""
	}

	var ansStr string
	if len(m.answers) > 0 {
		ansStr = fmt.Sprintf("Valid responses: %s\n", fmtJoin(m.answers, ", "))
	}

	return fmt.Sprintf(
		"╔══════════════════════════════════════╗\n"+
			"║ %s ║\n"+
			"║                                      ║\n"+
			"║ %s ║\n"+
			"║                                      ║\n"+
			"║ Response: %s ║\n"+
			"╚══════════════════════════════════════╝",
		centerText("Question / Permission Request", 38),
		centerText(ansStr, 38),
		centerText(m.textInput.View(), 38),
	)
}

// IsShowing returns whether the modal is currently visible.
func (m *permissionModal) IsShowing() bool {
	return m.showing
}

// GetResponse returns the user's response from the text input.
func (m *permissionModal) GetResponse() string {
	return m.textInput.Value()
}

// centerText centers a string within a given width.
func centerText(text string, width int) string {
	if len(text) >= width {
		return text
	}
	padding := (width - len(text)) / 2
	return fmt.Sprintf("%*s%s%*s", padding, "", text, padding, "")
}

// fmtJoin joins a slice of strings with a separator.
func fmtJoin(items []string, sep string) string {
	if len(items) == 0 {
		return ""
	}
	result := items[0]
	for i := 1; i < len(items); i++ {
		result += sep + items[i]
	}
	return result
}
