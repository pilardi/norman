package tui

import (
	"fmt"
	"strings"
	"time"

	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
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
	// Initialize viewport with default dimensions
	viewportModel := viewport.New(viewport.WithWidth(40), viewport.WithHeight(1))
	// Set default border style
	viewportModel.Style = styles["border-default"].Border(lipgloss.RoundedBorder())
	return EventPanel{
		focused:       false,
		width:         0,
		height:        0,
		viewport:      viewportModel,
		events:        []string{},
		lastEventType: "",
	}
}

// AppendEvent adds an event line to the event panel.
func (p *EventPanel) AppendEvent(eventType, message string) {
	ts := time.Now().Format("15:04:05")

	// Determine if this is a new event type
	isNewEventType := (eventType != p.lastEventType)
	p.lastEventType = eventType

	// Max line length for the content line (timestamp + message)
	// Use a safe default width if viewport width is not available
	maxLineLen := 60
	viewportWidth := p.viewport.Width()
	if viewportWidth > 0 {
		maxLineLen = viewportWidth - 2
	}
	if maxLineLen < 30 {
		maxLineLen = 30
	}

	// Split message by newlines to handle multi-line content properly
	lines := strings.Split(message, "\n")

	for i, linePart := range lines {
		isFirstLine := (i == 0)

		if isNewEventType && isFirstLine {
			// First event for this event type: print the event type line first
			eventTypeLine := fmt.Sprintf("[%s] %s:", ts, eventType)
			p.events = append(p.events, eventTypeLine)

			// Then print the content line only if linePart is not empty
			if strings.TrimSpace(linePart) != "" {
				contentLine := fmt.Sprintf("[%s] %s", ts, linePart)
				p.events = append(p.events, contentLine)
				p.updateViewport()
			}
			continue
		}

		// Same event type continuation or subsequent lines
		if !isNewEventType && isFirstLine {
			// Check if we can append to the last event line
			if len(p.events) > 0 {
				lastLine := p.events[len(p.events)-1]

				// Check if last line is an event type line (ends with "] eventType:")
				isEventTypeLine := strings.HasSuffix(lastLine, "] "+eventType+":")

				if !isEventTypeLine && strings.HasPrefix(lastLine, "[") && strings.Contains(lastLine, "] ") {
					// It's a content line. Append to it with proper spacing.
					// Add a space if lastLine doesn't end with space or punctuation, and linePart doesn't start with a space
					combined := lastLine + linePart
					if len(lastLine) > 0 && len(linePart) > 0 {
						lastChar := lastLine[len(lastLine)-1:]
						startsWithSpace := len(linePart) > 0 && linePart[0] == ' '
						if lastChar != " " && !strings.HasSuffix(lastLine, ":") && !strings.HasSuffix(lastLine, ",") && !strings.HasSuffix(lastLine, ".") && !strings.HasSuffix(lastLine, "?") && !strings.HasSuffix(lastLine, "!") && !startsWithSpace {
							combined = lastLine + " " + linePart
						}
					}

					// Check length
					if len(combined) > maxLineLen {
						// Wrap using proper word-wrapping logic
						prefixIdx := strings.Index(lastLine, "] ")
						if prefixIdx != -1 {
							prefixLen := prefixIdx + 2 // "] "
							currentText := lastLine[prefixLen:]

							newText := currentText + linePart
							if len(newText) > maxLineLen {
								// Use word-wrapping logic to split at word boundaries
								maxTextLen := maxLineLen
								if maxTextLen <= 0 {
									maxTextLen = 20
								}

								wrappedText := wrapTextToWidth(newText, maxTextLen)
								wrappedLines := strings.Split(wrappedText, "\n")

								// Update the last event line with the first wrapped line
								p.events[len(p.events)-1] = lastLine[:prefixLen] + wrappedLines[0]

								// Add continuation lines
								for i := 1; i < len(wrappedLines); i++ {
									contLine := fmt.Sprintf("[%s] %s", ts, wrappedLines[i])
									p.events = append(p.events, contLine)
								}
								p.updateViewport()
								continue
							}
						}
					}

					// Update last line
					p.events[len(p.events)-1] = combined
					p.updateViewport()
					continue
				}
			}
		}

		// No matching last line or not a streaming chunk, add a new line
		line := fmt.Sprintf("[%s] %s", ts, linePart)
		p.events = append(p.events, line)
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

// UpdateSize adjusts the event panel viewport to the given width and height.
func (p *EventPanel) UpdateSize(width, height int) {
	p.width = width
	p.height = height

	cs := DefaultDarkColorScheme()
	styles := cs.ToLipglossStyles()

	// Viewport width: width - 2 for border
	viewportWidth := width - 2
	if viewportWidth < 40 {
		viewportWidth = 40
	}
	// Viewport height: full height passed - 2 for border
	viewportHeight := height - 2
	if viewportHeight < 1 {
		viewportHeight = 1
	}

	newVp := viewport.New(viewport.WithWidth(viewportWidth), viewport.WithHeight(viewportHeight))
	// Set default border style
	if p.focused {
		newVp.Style = styles["border-focused"].Border(lipgloss.RoundedBorder())
	} else {
		newVp.Style = styles["border-default"].Border(lipgloss.RoundedBorder())
	}
	newVp.SetContent(strings.Join(p.events, "\n"))
	p.viewport = newVp
	p.viewport.GotoBottom()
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
func (p *EventPanel) View() tea.View {
	return tea.NewView(p.Render())
}

// ViewportView returns just the viewport view without the header.
func (p *EventPanel) ViewportView() string {
	cs := DefaultDarkColorScheme()
	styles := cs.ToLipglossStyles()

	// Set viewport style based on focus state
	if p.focused {
		p.viewport.Style = styles["border-focused"].Border(lipgloss.RoundedBorder())
	} else {
		p.viewport.Style = styles["border-default"].Border(lipgloss.RoundedBorder())
	}

	return p.viewport.View()
}

// Render renders the event panel view with focus-aware border and header.
func (p *EventPanel) Render() string {
	cs := DefaultDarkColorScheme()
	styles := cs.ToLipglossStyles()

	// Header style: primary foreground, and bold, no border
	headerStyle := styles["primary"].Bold(true)
	header := headerStyle.Render("Events / Tasks")

	// Set viewport style based on focus state
	if p.focused {
		p.viewport.Style = styles["border-focused"].Border(lipgloss.RoundedBorder())
	} else {
		p.viewport.Style = styles["border-default"].Border(lipgloss.RoundedBorder())
	}

	return lipgloss.JoinVertical(lipgloss.Left, header, p.viewport.View())
}

// truncate shortens a string to max length, appending "..." if truncated.
func truncate(s string, max int) string {
	if len(s) > max {
		return s[:max-3] + "..."
	}
	return s
}
