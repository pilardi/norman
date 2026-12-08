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

		// For the first line, check if we can append to the last event line
		if isFirstLine && len(p.events) > 0 {
			lastLine := p.events[len(p.events)-1]

			// Check if last line is for the same event type
			if strings.Contains(lastLine, "] "+eventType+": ") {
				// Extract the message part from the last line
				prefixIdx := strings.Index(lastLine, "] "+eventType+": ")
				if prefixIdx != -1 {
					prefixLen := prefixIdx + 2 + len(eventType) + 2 // "] " + eventType + ": "
					currentMsg := lastLine[prefixLen:]

					// Append the new message part
					newMsg := currentMsg + linePart

					// Check if the new line exceeds maxLineLen
					fullLineLen := prefixLen + len(newMsg)
					if fullLineLen > maxLineLen && len(currentMsg) > 0 {
						// Split newMsg into part1 and part2
						maxMsgLen := maxLineLen - prefixLen
						if maxMsgLen <= 0 {
							maxMsgLen = 20
						}

						if len(newMsg) > maxMsgLen {
							part1 := newMsg[:maxMsgLen]
							part2 := newMsg[maxMsgLen:]

							// Update the last line with part1
							p.events[len(p.events)-1] = lastLine[:prefixLen] + part1

							// Add a new line with continuation (without event type)
							continuationLine := fmt.Sprintf("[%s] %s", ts, part2)
							p.events = append(p.events, continuationLine)
							p.updateViewport()
							return
						}
					}

					// Update the last line with the appended message
					p.events[len(p.events)-1] = lastLine[:prefixLen] + newMsg
					p.updateViewport()
					continue
				}
			}
		}

		// No matching last line or not a streaming chunk, add a new line
		if isFirstLine {
			line := fmt.Sprintf("[%s] %s: %s", ts, eventType, linePart)
			p.events = append(p.events, line)
		} else {
			// Continuation line without event type (just timestamp and text)
			line := fmt.Sprintf("[%s] %s", ts, linePart)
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
