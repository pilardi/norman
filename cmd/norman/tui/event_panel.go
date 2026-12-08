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
	focused       bool
	width         int
	height        int
	viewport      viewport.Model
	events        []string // accumulated event lines
	lastEventType string
}

// NewEventPanel creates a new event panel.
func NewEventPanel() EventPanel {
	cs := DefaultDarkColorScheme()
	styles := cs.ToLipglossStyles()
	viewportModel := viewport.New(30, 20)
	viewportModel.Style = styles["border-default"]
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

	// Determine if this is a new event type
	isNewEventType := (eventType != p.lastEventType)
	p.lastEventType = eventType

	// Max line length for the full line (timestamp + eventType + message)
	// viewport.Width is the content width of the viewport
	maxLineLen := p.viewport.Width - 2
	if maxLineLen < 30 {
		maxLineLen = 30
	}

	// Split message by newlines to handle multi-line content properly
	lines := strings.Split(message, "\n")

	for i, linePart := range lines {
		isFirstLine := (i == 0)

		var line string
		var prefix string
		if isNewEventType && isFirstLine {
			// First line of a new event type
			prefix = fmt.Sprintf("[%s] %s: ", ts, eventType)
		} else {
			// Continuation line or same event type continuation
			prefix = fmt.Sprintf("[%s] ", ts)
		}

		line = prefix + linePart

		// Handle line wrapping if needed
		if len(line) > maxLineLen {
			// Split line into part1 and part2
			text := line[len(prefix):]
			maxTextLen := maxLineLen - len(prefix)
			if maxTextLen <= 0 {
				maxTextLen = 20
			}

			if len(text) > maxTextLen {
				part1 := text[:maxTextLen]
				part2 := text[maxTextLen:]

				p.events = append(p.events, prefix+part1)
				contLine := fmt.Sprintf("[%s] %s", ts, part2)
				p.events = append(p.events, contLine)
			} else {
				p.events = append(p.events, line)
			}
		} else {
			p.events = append(p.events, line)
		}

		p.updateViewport()
	}
}

// ClearEvents clears all accumulated events in the event panel.
func (p *EventPanel) ClearEvents() {
	p.events = []string{}
	p.viewport.SetContent("")
	p.viewport.GotoTop()
	p.lastEventType = ""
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
