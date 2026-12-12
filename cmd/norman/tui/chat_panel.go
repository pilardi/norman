package tui

import (
	"strings"

	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// ChatPanel is a scrollable chat message display with input textarea and session history viewport.
type ChatPanel struct {
	textInputFocused      bool
	sessionHistoryFocused bool
	width                 int
	height                int
	messages              []ChatMessage
	textInput             textarea.Model
	streamingMessage      *ChatMessage // Accumulates streaming chunks from the LLM
	historyViewport       viewport.Model
	historySelectedIdx    int
}

// NewChatPanel creates a new chat panel with default settings.
func NewChatPanel() ChatPanel {
	cs := DefaultDarkColorScheme()
	_ = cs // styles are used in generateHistoryContent
	ti := textarea.New()
	ti.Placeholder = "Type a message... [Tab: toggle focus, Enter: send, Ctrl+L: clear, Ctrl+H or /: help, Ctrl+S: sessions, Ctrl+N: new session, Ctrl+T: focus events]"
	ti.CharLimit = 10000
	ti.SetWidth(78)
	ti.ShowLineNumbers = false

	// Create viewport for session history
	viewportWidth := 78 - 4 // Leave padding for border
	if viewportWidth < 40 {
		viewportWidth = 40
	}
	viewportHeight := 30 - 4 // Leave room for header and textarea

	vp := viewport.New(viewport.WithWidth(viewportWidth), viewport.WithHeight(viewportHeight))
	// Generate initial empty content
	vp.SetContent("")

	return ChatPanel{
		width:                 80,
		height:                30,
		textInput:             ti,
		historyViewport:       vp,
		textInputFocused:      true,
		sessionHistoryFocused: false,
		messages:              []ChatMessage{},
		historySelectedIdx:    -1,
	}
}

// setStyles applies focused/blurred border styles to the textarea and viewport.
func (p *ChatPanel) setStyles() {
	cs := DefaultDarkColorScheme()
	styles := cs.ToLipglossStyles()

	// Text input styles
	ts := p.textInput.Styles()
	if p.textInputFocused {
		ts.Focused.Base = styles["border-focused"].Border(lipgloss.RoundedBorder())
	} else {
		ts.Blurred.Base = styles["border-default"].Border(lipgloss.RoundedBorder())
	}
	p.textInput.SetStyles(ts)

	// Viewport styles
	if p.sessionHistoryFocused {
		p.historyViewport.Style = styles["border-focused"].Border(lipgloss.RoundedBorder())
	} else {
		p.historyViewport.Style = styles["border-default"].Border(lipgloss.RoundedBorder())
	}
}

// updateHistoryViewportSize adjusts the history viewport to leave room for the header and input.
func (p *ChatPanel) updateHistoryViewportSize() {
	cs := DefaultDarkColorScheme()
	styles := cs.ToLipglossStyles()

	// Reserve 1 line for header + 3 lines for text input (placeholder + 2 lines)
	viewportHeight := p.height - 4
	if viewportHeight < 1 {
		viewportHeight = 1
	}

	// Calculate viewport width based on panel width (70% of total, minus 2 for border)
	chatWidth := int(float64(p.width) * 0.7)
	viewportWidth := chatWidth - 2
	if viewportWidth < 40 {
		viewportWidth = 40
	}

	newVp := viewport.New(viewport.WithWidth(viewportWidth), viewport.WithHeight(viewportHeight))
	// Set default border style (same as text input)
	if p.sessionHistoryFocused {
		newVp.Style = styles["border-focused"].Border(lipgloss.RoundedBorder())
	} else {
		newVp.Style = styles["border-default"].Border(lipgloss.RoundedBorder())
	}
	newVp.SetContent(p.generateHistoryContent())
	p.historyViewport = newVp
}

// AppendMessage adds a message to the chat stream and updates the session history viewport.
func (p *ChatPanel) AppendMessage(msg ChatMessage) {
	// If there's a streaming message, finish it as a regular message
	if p.streamingMessage != nil {
		p.messages = append(p.messages, *p.streamingMessage)
		p.streamingMessage = nil
	}
	p.messages = append(p.messages, msg)
	// Set historySelectedIdx to the last message
	if len(p.messages) > 0 {
		p.historySelectedIdx = len(p.messages) - 1
	}
	p.updateHistoryViewport()
}

// getSelectedEntryLineOffset calculates the line offset in the viewport content for a given selected index.
func getSelectedEntryLineOffset(messages []ChatMessage, selectedIdx int) int {
	if selectedIdx < 0 || selectedIdx >= len(messages) {
		return 0
	}

	offset := 0
	for i := 0; i < selectedIdx; i++ {
		// Title line: 1
		offset += 1

		// Snippet lines
		snippet := getMessageSnippet(messages[i].Content, 3)
		snippetLines := strings.Split(snippet, "\n")
		offset += len(snippetLines)

		// Blank line after entry: 1
		offset += 1
	}
	return offset
}

// updateHistoryViewport updates the session history viewport with current messages.
func (p *ChatPanel) updateHistoryViewport() {
	// If no messages, set selected index to -1
	if len(p.messages) == 0 {
		p.historySelectedIdx = -1
		vpContent := p.generateHistoryContent()
		p.historyViewport.SetContent(vpContent)
		return
	}

	// Ensure historySelectedIdx is within bounds
	if p.historySelectedIdx < 0 {
		p.historySelectedIdx = 0
	} else if p.historySelectedIdx >= len(p.messages) {
		p.historySelectedIdx = len(p.messages) - 1
	}

	vpContent := p.generateHistoryContent()
	p.historyViewport.SetContent(vpContent)

	// Scroll to the selected item
	lineOffset := getSelectedEntryLineOffset(p.messages, p.historySelectedIdx)
	// Ensure the offset is within bounds
	totalLines := p.historyViewport.TotalLineCount()
	visibleLines := p.historyViewport.VisibleLineCount()
	maxOffset := totalLines - visibleLines
	if maxOffset < 0 {
		maxOffset = 0
	}
	if lineOffset > maxOffset {
		lineOffset = maxOffset
	}
	p.historyViewport.SetYOffset(lineOffset)
}

// Clear removes all messages from the panel.
func (p *ChatPanel) Clear() {
	p.messages = nil
	p.historySelectedIdx = -1
	p.updateHistoryViewport()
}

// getMessageSnippet generates a snippet of the message content for display in the session history.
func getMessageSnippet(content string, maxLines int) string {
	// Wrap content to a max width of 60 characters per line
	maxWidth := 60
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

func (p *ChatPanel) generateHistoryContent() string {
	cs := DefaultDarkColorScheme()
	styles := cs.ToLipglossStyles()

	// Simpler highlighting: use background color for selected entry
	selectedStyle := styles["primary"].Background(lipgloss.Color("#3b4261")).Bold(true)

	// Title style for non-selected: primary color with bold
	titleNormalStyle := styles["primary"].Bold(true)
	// Snippet style for non-selected: secondary color
	snippetNormalStyle := styles["secondary"]

	var content strings.Builder

	for i, msg := range p.messages {
		ts := msg.Timestamp.Format("15:04:05")
		speaker := "Assistant"
		if msg.Role == "user" {
			speaker = "You"
		}
		title := speaker + " • " + ts

		snippet := getMessageSnippet(msg.Content, 3)
		// snippet is already wrapped to max 3 lines with ... if truncated

		isSelected := i == p.historySelectedIdx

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

// Render returns the chat panel view.
func (p *ChatPanel) Render() string {
	cs := DefaultDarkColorScheme()
	styles := cs.ToLipglossStyles()
	header := styles["primary"].Bold(true).PaddingTop(1).PaddingLeft(2).Render("Session History")
	return lipgloss.JoinVertical(lipgloss.Left, header, p.historyViewport.View(), p.textInput.View())
}

// FocusTextInput sets the text input to focused state and updates styles.
func (p *ChatPanel) FocusTextInput() tea.Cmd {
	p.textInputFocused = true
	p.sessionHistoryFocused = false
	p.setStyles()
	return p.textInput.Focus()
}

// FocusSessionHistory sets the session history viewport to focused state and updates styles.
func (p *ChatPanel) FocusSessionHistory() {
	p.sessionHistoryFocused = true
	p.textInputFocused = false
	p.setStyles()
}

// BlurTextInput removes focus from the text input.
func (p *ChatPanel) BlurTextInput() {
	p.textInputFocused = false
	p.textInput.Blur()
	p.setStyles()
}

// BlurSessionHistory removes focus from the session history viewport.
func (p *ChatPanel) BlurSessionHistory() {
	p.sessionHistoryFocused = false
	p.setStyles()
}

// Init implements tea.Model interface.
func (p *ChatPanel) Init() tea.Cmd {
	p.updateHistoryViewport()
	return nil
}

// Update handles messages for this panel.
func (p *ChatPanel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd

	// Handle text input updates if it has focus
	if p.textInputFocused {
		var textInputCmd tea.Cmd
		p.textInput, textInputCmd = p.textInput.Update(msg)
		if textInputCmd != nil {
			cmds = append(cmds, textInputCmd)
		}
	}

	// Handle session history viewport updates
	if p.sessionHistoryFocused {
		switch msg := msg.(type) {
		case tea.KeyMsg:
			switch msg.String() {
			case "up", "k":
				if p.historySelectedIdx > 0 {
					p.historySelectedIdx--
					p.updateHistoryViewport()
				}
				return p, nil
			case "down", "j":
				if p.historySelectedIdx < len(p.messages)-1 {
					p.historySelectedIdx++
					p.updateHistoryViewport()
				}
				return p, nil
			case "enter":
				// Trigger preview modal - signal to main model
				return p, nil
			}
		}

		// Handle viewport updates for non-key messages or scroll
		var vpCmd tea.Cmd
		p.historyViewport, vpCmd = p.historyViewport.Update(msg)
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
			p.historyViewport, vpCmd = p.historyViewport.Update(msg)
			if vpCmd != nil {
				cmds = append(cmds, vpCmd)
			}
		}
	}

	var finalCmd tea.Cmd
	if len(cmds) > 0 {
		finalCmd = tea.Batch(cmds...)
	}

	return p, finalCmd
}

// View implements tea.Model interface.
func (p *ChatPanel) View() tea.View {
	return tea.NewView(p.Render())
}
