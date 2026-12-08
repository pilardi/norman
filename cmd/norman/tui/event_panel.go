package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// EventPanel is the event/task panel with focus-aware border styling.
type EventPanel struct {
	focused  bool
	width    int
	height   int
	viewport viewport.Model
	events   []string // accumulated event lines
}

// NewEventPanel creates a new event panel.
func NewEventPanel() EventPanel {
	cs := DefaultDarkColorScheme()
	styles := cs.ToLipglossStyles()
	viewportModel := viewport.New(30, 20)
	viewportModel.Style = styles["border-default"].Border(lipgloss.RoundedBorder())
	return EventPanel{
		width:    30,
		height:   20,
		viewport: viewportModel,
		events:   []string{},
	}
}

// AppendEvent adds an event line to the event panel.
func (p *EventPanel) AppendEvent(eventType, message string) {
	ts := time.Now().Format("15:04:05")
	line := fmt.Sprintf("[%s] %s: %s", ts, eventType, message)
	p.events = append(p.events, line)
	p.updateViewport()
}

// updateViewport renders the accumulated events into the viewport.
func (p *EventPanel) updateViewport() {
	content := strings.Join(p.events, "\n")
	p.viewport.SetContent(content)
	p.viewport.GotoBottom()
}

// Focus sets the event panel to focused state.
func (p *EventPanel) Focus() {
	p.focused = true
}

// Blur removes focus from the event panel.
func (p *EventPanel) Blur() {
	p.focused = false
}

// Init implements tea.Model interface.
func (p *EventPanel) Init() tea.Cmd {
	return nil
}

// Update handles messages for this panel.
func (p *EventPanel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		// Handle resize if needed
		p.width = msg.Width
		p.height = msg.Height
		// Note: viewport width/height should be set by the model based on layout
	default:
		// Pass mouse/key events to viewport
		p.viewport, cmd = p.viewport.Update(msg)
	}
	return p, cmd
}

// View implements tea.Model interface.
func (p *EventPanel) View() string {
	return p.Render()
}

// Render renders the event panel view with focus-aware border.
func (p *EventPanel) Render() string {
	cs := DefaultDarkColorScheme()
	styles := cs.ToLipglossStyles()

	borderStyle := styles["border-default"]
	if p.focused {
		borderStyle = styles["border-focused"]
	}

	// Create header style with border, primary foreground, and bold
	headerStyle := borderStyle.Border(lipgloss.RoundedBorder()).Foreground(lipgloss.Color(cs.Primary)).Bold(true)
	header := headerStyle.Render("Events / Tasks")

	return lipgloss.JoinVertical(lipgloss.Left, header, p.viewport.View())
}

// truncate shortens a string to max length, appending "..." if truncated.
func truncate(s string, max int) string {
	if len(s) > max {
		return s[:max-3] + "..."
	}
	return s
}
