package tui

import (
	"strings"

	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// SessionHistory is the session history viewport component.
type SessionHistory struct {
	messages           []ChatMessage
	historyViewport    viewport.Model
	historySelectedIdx int
	focused            bool
	width              int
	height             int
}

// NewSessionHistory creates a new session history component.
func NewSessionHistory(width, height int) SessionHistory {
	cs := DefaultDarkColorScheme()
	styles := cs.ToLipglossStyles()

	// Viewport width: width - 2 for border
	viewportWidth := width - 2
	if viewportWidth < 40 {
		viewportWidth = 40
	}
	// Viewport height: full height - 2 for border
	viewportHeight := height - 2
	if viewportHeight < 1 {
		viewportHeight = 1
	}

	vp := viewport.New(viewport.WithWidth(viewportWidth), viewport.WithHeight(viewportHeight))
	// Set default border style (same as text input)
	vp.Style = styles["border-default"].Border(lipgloss.RoundedBorder())
	vp.SetContent("")

	return SessionHistory{
		width:              width,
		height:             height,
		historyViewport:    vp,
		focused:            false,
		messages:           []ChatMessage{},
		historySelectedIdx: -1,
	}
}

// setStyles applies focused/blurred border styles to the viewport.
func (sh *SessionHistory) setStyles() {
	cs := DefaultDarkColorScheme()
	styles := cs.ToLipglossStyles()

	if sh.focused {
		sh.historyViewport.Style = styles["border-focused"].Border(lipgloss.RoundedBorder())
	} else {
		sh.historyViewport.Style = styles["border-default"].Border(lipgloss.RoundedBorder())
	}
}

// UpdateSize adjusts the history viewport to the given width and height.
func (sh *SessionHistory) UpdateSize(width, height int) {
	sh.width = width
	sh.height = height

	cs := DefaultDarkColorScheme()
	styles := cs.ToLipglossStyles()

	// Viewport width: width - 2 for border
	viewportWidth := width - 2
	if viewportWidth < 40 {
		viewportWidth = 40
	}
	// Viewport height: full height passed (no header/input reservation)
	viewportHeight := height - 2
	if viewportHeight < 1 {
		viewportHeight = 1
	}

	newVp := viewport.New(viewport.WithWidth(viewportWidth), viewport.WithHeight(viewportHeight))
	// Set default border style (same as text input)
	if sh.focused {
		newVp.Style = styles["border-focused"].Border(lipgloss.RoundedBorder())
	} else {
		newVp.Style = styles["border-default"].Border(lipgloss.RoundedBorder())
	}
	newVp.SetContent(sh.generateHistoryContent())
	sh.historyViewport = newVp
}

// AppendMessage adds a message to the session history and updates the viewport.
func (sh *SessionHistory) AppendMessage(msg ChatMessage) {
	sh.messages = append(sh.messages, msg)
	// Set historySelectedIdx to the last message
	if len(sh.messages) > 0 {
		sh.historySelectedIdx = len(sh.messages) - 1
	}
	sh.updateHistoryViewport()
}

// Clear removes all messages from the session history.
func (sh *SessionHistory) Clear() {
	sh.messages = nil
	sh.historySelectedIdx = -1
	sh.updateHistoryViewport()
}

// Focus sets the session history to focused state.
func (sh *SessionHistory) Focus() {
	sh.focused = true
	sh.setStyles()
}

// Blur removes focus from the session history.
func (sh *SessionHistory) Blur() {
	sh.focused = false
	sh.setStyles()
}

// getSelectedEntryLineOffset calculates the line offset in the viewport content for a given selected index.
func (sh *SessionHistory) getSelectedEntryLineOffset(selectedIdx int, maxWidth int) int {
	if selectedIdx < 0 || selectedIdx >= len(sh.messages) {
		return 0
	}

	offset := 0
	for i := 0; i < selectedIdx; i++ {
		// Title line: 1
		offset += 1

		// Snippet lines
		snippet := getMessageSnippet(sh.messages[i].Content, 3, maxWidth)
		snippetLines := strings.Split(snippet, "\n")
		offset += len(snippetLines)

		// Blank line after entry: 1
		offset += 1
	}
	return offset
}

// updateHistoryViewport updates the session history viewport with current messages.
func (sh *SessionHistory) updateHistoryViewport() {
	// If no messages, set selected index to -1
	if len(sh.messages) == 0 {
		sh.historySelectedIdx = -1
		vpContent := sh.generateHistoryContent()
		sh.historyViewport.SetContent(vpContent)
		return
	}

	// Ensure historySelectedIdx is within bounds
	if sh.historySelectedIdx < 0 {
		sh.historySelectedIdx = 0
	} else if sh.historySelectedIdx >= len(sh.messages) {
		sh.historySelectedIdx = len(sh.messages) - 1
	}

	vpContent := sh.generateHistoryContent()
	sh.historyViewport.SetContent(vpContent)

	// Calculate available width for snippet: viewport content width - 2 (for indent "  ")
	// sh.width is the total width including border, viewport content width is sh.width - 2
	viewportContentWidth := sh.width - 2
	if viewportContentWidth < 40 {
		viewportContentWidth = 40
	}
	snippetMaxWidth := viewportContentWidth - 2 // -2 for indent "  "
	if snippetMaxWidth < 20 {
		snippetMaxWidth = 20
	}

	// Scroll to the selected item
	lineOffset := sh.getSelectedEntryLineOffset(sh.historySelectedIdx, snippetMaxWidth)
	// Ensure the offset is within bounds
	totalLines := sh.historyViewport.TotalLineCount()
	visibleLines := sh.historyViewport.VisibleLineCount()
	maxOffset := totalLines - visibleLines
	if maxOffset < 0 {
		maxOffset = 0
	}
	if lineOffset > maxOffset {
		lineOffset = maxOffset
	}
	sh.historyViewport.SetYOffset(lineOffset)
}

// generateHistoryContent generates the content for the session history viewport.
func (sh *SessionHistory) generateHistoryContent() string {
	cs := DefaultDarkColorScheme()
	styles := cs.ToLipglossStyles()

	// Calculate available width for snippet: viewport content width - 2 (for indent "  ")
	// sh.width is the total width including border, viewport content width is sh.width - 2
	viewportContentWidth := sh.width - 2
	if viewportContentWidth < 40 {
		viewportContentWidth = 40
	}
	snippetMaxWidth := viewportContentWidth - 2 // -2 for indent "  "
	if snippetMaxWidth < 20 {
		snippetMaxWidth = 20
	}

	// Simpler highlighting: use background color for selected entry
	selectedStyle := styles["primary"].Background(lipgloss.Color("#3b4261")).Bold(true)

	// Title style for non-selected: primary color with bold
	titleNormalStyle := styles["primary"].Bold(true)
	// Snippet style for non-selected: secondary color
	snippetNormalStyle := styles["secondary"]

	var content strings.Builder

	for i, msg := range sh.messages {
		ts := msg.Timestamp.Format("15:04:05")
		speaker := "Assistant"
		if msg.Role == "user" {
			speaker = "You"
		}
		title := speaker + " • " + ts

		snippet := getMessageSnippet(msg.Content, 3, snippetMaxWidth)
		// snippet is already wrapped to max 3 lines with ... if truncated

		isSelected := i == sh.historySelectedIdx

		var titleStyle lipgloss.Style
		if isSelected {
			titleStyle = selectedStyle
		} else {
			titleStyle = titleNormalStyle
		}

		// Render title
		titleStr := titleStyle.Render(title)
		content.WriteString(titleStr + "\n")

		// Render snippet lines
		snippetLines := strings.Split(snippet, "\n")
		for _, sLine := range snippetLines {
			var snippetStyle lipgloss.Style
			if isSelected {
				snippetStyle = selectedStyle
			} else {
				snippetStyle = snippetNormalStyle
			}
			// Indent snippet lines
			indentedLine := "  " + sLine
			content.WriteString(snippetStyle.Render(indentedLine) + "\n")
		}

		// Blank line after entry
		content.WriteString("\n")
	}

	return content.String()
}

// Update handles messages for this component.
func (sh *SessionHistory) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd

	if sh.focused {
		switch msg := msg.(type) {
		case tea.KeyMsg:
			switch msg.String() {
			case "up", "k":
				if sh.historySelectedIdx > 0 {
					sh.historySelectedIdx--
					sh.updateHistoryViewport()
				}
				return sh, nil
			case "down", "j":
				if sh.historySelectedIdx < len(sh.messages)-1 {
					sh.historySelectedIdx++
					sh.updateHistoryViewport()
				}
				return sh, nil
			case "enter":
				// Trigger preview modal - signal to main model
				return sh, nil
			}
		}

		// Handle viewport updates for non-key messages or scroll
		var vpCmd tea.Cmd
		sh.historyViewport, vpCmd = sh.historyViewport.Update(msg)
		if vpCmd != nil {
			cmds = append(cmds, vpCmd)
		}
	} else {
		// For non-key/mouse messages, always update the viewport
		switch msg.(type) {
		case tea.KeyMsg, tea.MouseMsg:
			// Ignore key/mouse messages for viewport if not focused
		default:
			var vpCmd tea.Cmd
			sh.historyViewport, vpCmd = sh.historyViewport.Update(msg)
			if vpCmd != nil {
				cmds = append(cmds, vpCmd)
			}
		}
	}

	var finalCmd tea.Cmd
	if len(cmds) > 0 {
		finalCmd = tea.Batch(cmds...)
	}

	return sh, finalCmd
}

// View returns the session history viewport view.
func (sh *SessionHistory) View() tea.View {
	return tea.NewView(sh.historyViewport.View())
}

// Init implements tea.Model interface.
func (sh *SessionHistory) Init() tea.Cmd {
	sh.updateHistoryViewport()
	return nil
}

// getMessageSnippet generates a snippet of the message content for display in the session history.
func getMessageSnippet(content string, maxLines int, maxWidth int) string {
	lines := wrapLines(content, maxWidth)

	// Return first maxLines lines, with the last line having " ..." appended if truncated
	if len(lines) > maxLines {
		snippetLines := lines[:maxLines]
		// Append " ..." to the last line
		lastLine := snippetLines[len(snippetLines)-1]
		// Ensure we don't double-append if it already ends with ...
		if !strings.HasSuffix(lastLine, "...") {
			snippetLines[len(snippetLines)-1] = lastLine + " ..."
		}
		return strings.Join(snippetLines, "\n")
	}

	return strings.Join(lines, "\n")
}

func wrapLines(content string, maxWidth int) []string {
	lines := strings.Split(content, "\n")
	var wrapped []string
	for _, line := range lines {
		if line == "" {
			wrapped = append(wrapped, "")
			continue
		}
		// Wrap line to maxWidth
		wrappedLine := wrapText(line, maxWidth)
		wrapped = append(wrapped, wrappedLine)
	}
	return wrapped
}

func wrapText(text string, maxWidth int) string {
	if len(text) <= maxWidth {
		return text
	}
	words := strings.Fields(text)
	if len(words) == 0 {
		return text
	}
	lines := []string{words[0]}
	for _, word := range words[1:] {
		if len(lines[len(lines)-1])+1+len(word) <= maxWidth {
			lines[len(lines)-1] += " " + word
		} else {
			lines = append(lines, word)
		}
	}
	return strings.Join(lines, "\n")
}
