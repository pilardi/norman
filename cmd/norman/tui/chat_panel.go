package tui

import (
	"encoding/json"
	"strings"
	"time"

	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/norman/norman/pkg/protocol"
)

// ChatPanel is a scrollable chat message display with input textarea.
type ChatPanel struct {
	textInputFocused bool
	viewportFocused  bool
	width            int
	height           int
	messages         []ChatMessage
	viewport         viewport.Model
	textInput        textarea.Model
	streamingMessage *ChatMessage // Accumulates streaming chunks from the LLM
}

// NewChatPanel creates a new chat panel with default settings.
func NewChatPanel() ChatPanel {
	cs := DefaultDarkColorScheme()
	styles := cs.ToLipglossStyles()
	ti := textarea.New()
	ti.Placeholder = "Type a message... [Tab: toggle focus, Enter: send, Ctrl+L: clear, Ctrl+H or /: help, Ctrl+S: sessions, Ctrl+N: new session, Ctrl+T: focus events]"
	ti.CharLimit = 10000
	ti.SetWidth(78)
	ti.ShowLineNumbers = false

	viewportModel := viewport.New(viewport.WithWidth(78), viewport.WithHeight(30))
	viewportModel.Style = styles["border-default"].Border(lipgloss.RoundedBorder())

	return ChatPanel{
		width:            80,
		height:           30,
		textInput:        ti,
		viewport:         viewportModel,
		textInputFocused: true,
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
	if p.viewportFocused {
		p.viewport.Style = styles["border-focused"].Border(lipgloss.RoundedBorder())
	} else {
		p.viewport.Style = styles["border-default"].Border(lipgloss.RoundedBorder())
	}
}

// updateViewportHeight adjusts the viewport to leave room for the header and input.
func (p *ChatPanel) updateViewportHeight() {
	// Reserve 1 line for header + 2 lines for text input (prompt + cursor line)
	vh := p.height - 3
	if vh < 1 {
		vh = 1
	}
	cs := DefaultDarkColorScheme()
	styles := cs.ToLipglossStyles()
	p.viewport.Style = styles["border-default"].Border(lipgloss.RoundedBorder()).MaxHeight(vh)
	// Also set a fixed height so the viewport always takes exactly this much space,
	// guaranteeing the text input is visible below it.
	p.viewport.SetHeight(vh)
}

// AppendMessage adds a message to the chat stream and updates the viewport.
func (p *ChatPanel) AppendMessage(msg ChatMessage) {
	// If there's a streaming message, finish it as a regular message
	if p.streamingMessage != nil {
		p.messages = append(p.messages, *p.streamingMessage)
		p.streamingMessage = nil
	}
	p.messages = append(p.messages, msg)
	p.updateViewport()
}

// AppendStreamingChunk appends a chunk to the streaming message, or creates a new one if none exists.
func (p *ChatPanel) AppendStreamingChunk(chunk string) {
	if p.streamingMessage == nil {
		p.streamingMessage = &ChatMessage{
			Role:      "assistant",
			Content:   chunk,
			Timestamp: time.Now(),
		}
	} else {
		p.streamingMessage.Content += chunk
	}
	p.updateStreamingViewport()
}

// Clear removes all messages from the panel.
func (p *ChatPanel) Clear() {
	p.messages = nil
	p.viewport.SetContent("")
}

// Init implements tea.Model interface.
func (p *ChatPanel) Init() tea.Cmd {
	// Set initial empty-state content and adjust height to avoid visibleLines panic.
	p.updateViewport()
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

	// Always pass relevant messages to viewport to maintain its internal state
	var viewportCmd tea.Cmd
	switch msg := msg.(type) {
	case tea.MouseMsg:
		p.viewport, viewportCmd = p.viewport.Update(msg)
	case tea.KeyMsg:
		// Only let viewport handle scroll keys if it has focus
		if p.viewportFocused {
			p.viewport, viewportCmd = p.viewport.Update(msg)
		}
	default:
		// For non-key/mouse messages (like viewport internal messages), always update viewport
		p.viewport, viewportCmd = p.viewport.Update(msg)
	}

	if viewportCmd != nil {
		cmds = append(cmds, viewportCmd)
	}

	var finalCmd tea.Cmd
	if len(cmds) > 0 {
		finalCmd = tea.Batch(cmds...)
	}

	return p, finalCmd
}

func (p *ChatPanel) updateStreamingViewport() {
	if p.streamingMessage == nil {
		return
	}

	// Detect content type of the accumulated streaming content
	_, renderHint := detectContentType(p.streamingMessage.Content)

	var lines []string
	speaker := "Assistant"
	ts := p.streamingMessage.Timestamp.Format("15:04:05")
	lines = append(lines, "["+ts+"] "+speaker+":")

	// Render based on detected content type
	switch renderHint {
	case protocol.Json:
		// For JSON, render as JSON tree
		var jsonMap map[string]interface{}
		if err := json.Unmarshal([]byte(p.streamingMessage.Content), &jsonMap); err == nil {
			lines = append(lines, renderJSONTree(&jsonMap))
		} else {
			// Fallback to text if JSON is incomplete
			content := p.streamingMessage.Content
			allocatedWidth := int(float64(p.width) * 0.7)
			maxWidth := allocatedWidth - 23
			if maxWidth < 0 {
				maxWidth = 0
			}
			content = wrapString(content, maxWidth)
			lines = append(lines, "  "+content)
		}
	case protocol.Html:
		// For HTML, render as HTML text
		content := p.streamingMessage.Content
		allocatedWidth := int(float64(p.width) * 0.7)
		maxWidth := allocatedWidth - 23
		if maxWidth < 0 {
			maxWidth = 0
		}
		content = wrapString(content, maxWidth)
		lines = append(lines, "  "+content)
	case protocol.Markdown:
		// For markdown, render with glamour renderer
		allocatedWidth := int(float64(p.width) * 0.7)
		maxWidth := allocatedWidth - 23
		if maxWidth < 0 {
			maxWidth = 0
		}
		lines = append(lines, renderMarkdownWithGlamour(p.streamingMessage.Content, maxWidth))
	case protocol.Text:
		// For text, wrap and display as plain text
		content := p.streamingMessage.Content
		allocatedWidth := int(float64(p.width) * 0.7)
		maxWidth := allocatedWidth - 23
		if maxWidth < 0 {
			maxWidth = 0
		}
		content = wrapString(content, maxWidth)
		lines = append(lines, "  "+content)
	default:
		// Fallback to text
		content := p.streamingMessage.Content
		allocatedWidth := int(float64(p.width) * 0.7)
		maxWidth := allocatedWidth - 23
		if maxWidth < 0 {
			maxWidth = 0
		}
		content = wrapString(content, maxWidth)
		lines = append(lines, "  "+content)
	}

	content := joinLines(lines)
	p.viewport.SetContent(content)
	// Scroll to bottom of visible area.
	p.viewport.GotoBottom()
}

func (p *ChatPanel) updateViewport() {
	var lines []string
	if len(p.messages) == 0 && p.streamingMessage == nil {
		// No initial message, rely on textarea placeholder for commands
	} else {
		// First, render streaming message if it exists
		if p.streamingMessage != nil {
			_, renderHint := detectContentType(p.streamingMessage.Content)

			speaker := "Assistant"
			ts := p.streamingMessage.Timestamp.Format("15:04:05")
			lines = append(lines, "["+ts+"] "+speaker+":")

			switch renderHint {
			case protocol.Json:
				var jsonMap map[string]interface{}
				if err := json.Unmarshal([]byte(p.streamingMessage.Content), &jsonMap); err == nil {
					lines = append(lines, renderJSONTree(&jsonMap))
				} else {
					content := p.streamingMessage.Content
					allocatedWidth := int(float64(p.width) * 0.7)
					maxWidth := allocatedWidth - 23
					if maxWidth < 0 {
						maxWidth = 0
					}
					content = wrapString(content, maxWidth)
					lines = append(lines, "  "+content)
				}
			case protocol.Html:
				content := p.streamingMessage.Content
				allocatedWidth := int(float64(p.width) * 0.7)
				maxWidth := allocatedWidth - 23
				if maxWidth < 0 {
					maxWidth = 0
				}
				content = wrapString(content, maxWidth)
				lines = append(lines, "  "+content)
			case protocol.Markdown:
				allocatedWidth := int(float64(p.width) * 0.7)
				maxWidth := allocatedWidth - 23
				if maxWidth < 0 {
					maxWidth = 0
				}
				lines = append(lines, renderMarkdownWithGlamour(p.streamingMessage.Content, maxWidth))
			case protocol.Text:
				fallthrough
			default:
				content := p.streamingMessage.Content
				allocatedWidth := int(float64(p.width) * 0.7)
				maxWidth := allocatedWidth - 23
				if maxWidth < 0 {
					maxWidth = 0
				}
				content = wrapString(content, maxWidth)
				lines = append(lines, "  "+content)
			}
			lines = append(lines, "")
		}

		// Then, render regular messages
		for _, msg := range p.messages {
			speaker := "Assistant"
			if msg.Role == "user" {
				speaker = "You"
			}
			ts := msg.Timestamp.Format("15:04:05")
			lines = append(lines, "["+ts+"] "+speaker+":")

			// Check if message is large
			if isLargeMessage(msg.Content) {
				// Render snippet for large messages
				snippet := getMessageSnippet(msg.Content, 5)
				viewportWidth := p.viewport.Width()
				if viewportWidth <= 0 {
					viewportWidth = 78 // fallback to default width
				}
				renderedSnippet := renderMarkdownWithGlamour(snippet, viewportWidth)
				lines = append(lines, renderedSnippet)
			} else {
				// Render full content for small messages
				viewportWidth := p.viewport.Width()
				if viewportWidth <= 0 {
					viewportWidth = 78 // fallback to default width
				}
				renderedContent := renderMarkdownWithGlamour(msg.Content, viewportWidth)
				lines = append(lines, renderedContent)
			}
			lines = append(lines, "")
		}
	}
	content := joinLines(lines)
	p.viewport.SetContent(content)
	// Scroll to bottom of visible area.
	p.viewport.GotoBottom()
}

// isLargeMessage determines if a message is considered "large" based on lines or characters.
func isLargeMessage(content string) bool {
	// Check by characters first
	if len(content) > 500 {
		return true
	}
	// Check by lines
	lines := strings.Split(content, "\n")
	return len(lines) > 10
}

// getMessageSnippet generates a snippet of the message content for display in the session history.
func getMessageSnippet(content string, maxLines int) string {
	lines := strings.Split(content, "\n")

	// Return first maxLines+1 lines, with the last line having " ..." appended
	includeLines := maxLines + 1
	if len(lines) > includeLines {
		snippetLines := lines[:includeLines]
		// Append " ..." to the last line
		lastLine := snippetLines[len(snippetLines)-1]
		snippetLines[len(snippetLines)-1] = lastLine + " ..."
		return strings.Join(snippetLines, "\n")
	}

	// If lines <= includeLines, but content is still large by characters (>500), truncate by characters
	if len(content) > 500 {
		return content[:500] + " ..."
	}

	return content
}

// wrapString wraps a long string to fit within maxWidth characters,
// breaking on word boundaries (spaces), while preserving newlines.
func wrapString(s string, maxWidth int) string {
	if maxWidth <= 0 || len(s) == 0 {
		return s
	}

	// Process line by line to preserve newlines
	lines := strings.Split(s, "\n")
	var result strings.Builder

	for i, line := range lines {
		if i > 0 {
			result.WriteByte('\n')
		}

		// Wrap this line
		words := strings.Fields(line)
		var lineBuilder strings.Builder
		for _, w := range words {
			if lineBuilder.Len()+len(w)+1 > maxWidth && lineBuilder.Len() > 0 {
				result.WriteString(lineBuilder.String())
				result.WriteByte('\n')
				lineBuilder.Reset()
			}
			if lineBuilder.Len() > 0 {
				lineBuilder.WriteByte(' ')
			}
			lineBuilder.WriteString(w)
		}
		if lineBuilder.Len() > 0 {
			result.WriteString(lineBuilder.String())
		}
	}

	return result.String()
}

func joinLines(lines []string) string {
	var sb strings.Builder
	for _, l := range lines {
		sb.WriteString(l)
		sb.WriteByte('\n')
	}
	return sb.String()
}

// Render returns the chat panel view.
func (p *ChatPanel) Render() string {
	cs := DefaultDarkColorScheme()
	styles := cs.ToLipglossStyles()
	header := styles["primary"].Bold(true).PaddingTop(1).PaddingLeft(2).Render("Chat")
	return lipgloss.JoinVertical(lipgloss.Left, header, p.viewport.View(), p.textInput.View())
}

// FocusTextInput sets the text input to focused state and updates styles.
func (p *ChatPanel) FocusTextInput() tea.Cmd {
	p.textInputFocused = true
	p.viewportFocused = false
	p.setStyles()
	return p.textInput.Focus()
}

// FocusViewport sets the viewport to focused state and updates styles.
func (p *ChatPanel) FocusViewport() {
	p.viewportFocused = true
	p.textInputFocused = false
	p.setStyles()
}

// BlurTextInput removes focus from the text input.
func (p *ChatPanel) BlurTextInput() {
	p.textInputFocused = false
	p.textInput.Blur()
	p.setStyles()
}

// BlurViewport removes focus from the viewport.
func (p *ChatPanel) BlurViewport() {
	p.viewportFocused = false
	p.setStyles()
}

// GetVisibleMessageIndex returns the index of the message that is currently visible in the viewport.
// Returns -1 if no message is visible or if there's a streaming message.
func (p *ChatPanel) GetVisibleMessageIndex() int {
	if p.streamingMessage != nil {
		return -1 // Streaming message is not in messages slice
	}

	yOffset := p.viewport.YOffset()
	totalLines := p.viewport.TotalLineCount()
	visibleLines := p.viewport.VisibleLineCount()

	// The last visible line index is yOffset + visibleLines - 1
	// But we should cap it at totalLines - 1
	lastVisibleLineIdx := yOffset + visibleLines - 1
	if lastVisibleLineIdx >= totalLines {
		lastVisibleLineIdx = totalLines - 1
	}
	if lastVisibleLineIdx < 0 {
		lastVisibleLineIdx = 0
	}

	content := p.viewport.GetContent()
	lines := strings.Split(content, "\n")

	// Find the last header line index that is <= lastVisibleLineIdx
	// Header lines are like "[15:04:05] Assistant:" or "[15:04:05] You:"
	lastHeaderLineIdx := -1
	for i, line := range lines {
		if i > lastVisibleLineIdx {
			break
		}
		// Check if line is a message header: "[HH:MM:SS] Assistant:" or "[HH:MM:SS] You:"
		if strings.HasPrefix(line, "[") {
			// Check if it contains "] Assistant:" or "] You:"
			if strings.Contains(line, "] Assistant:") || strings.Contains(line, "] You:") {
				lastHeaderLineIdx = i
			}
		}
	}

	if lastHeaderLineIdx == -1 {
		return -1
	}

	// Count how many header lines are there before and including lastHeaderLineIdx
	messageIdx := 0
	for i := 0; i <= lastHeaderLineIdx && i < len(lines); i++ {
		line := lines[i]
		if strings.HasPrefix(line, "[") {
			if strings.Contains(line, "] Assistant:") || strings.Contains(line, "] You:") {
				if i == lastHeaderLineIdx {
					return messageIdx
				}
				messageIdx++
			}
		}
	}

	return -1
}

// View implements tea.Model interface.
func (p *ChatPanel) View() tea.View {
	return tea.NewView(p.Render())
}
