package tui

import (
	"strings"

	"charm.land/bubbles/v2/list"
	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// chatMessageItem represents a chat message in the session history list.
type chatMessageItem struct {
	message   ChatMessage
	snippet   string
	timestamp string
}

// FilterValue implements list.Item.
func (item chatMessageItem) FilterValue() string {
	return item.message.Content
}

// Title implements list.Item.
func (item chatMessageItem) Title() string {
	speaker := "Assistant"
	if item.message.Role == "user" {
		speaker = "You"
	}
	return speaker + " • " + item.timestamp
}

// Description implements list.Item.
func (item chatMessageItem) Description() string {
	return item.snippet
}

// SetFilterMatches implements list.Item.
func (item *chatMessageItem) SetFilterMatches(matches []bool) {}

// FilterMatches implements list.Item.
func (item chatMessageItem) FilterMatches() []bool {
	return nil
}

// ChatPanel is a scrollable chat message display with input textarea and session history list.
type ChatPanel struct {
	textInputFocused   bool
	sessionListFocused bool
	width              int
	height             int
	messages           []ChatMessage
	sessionList        list.Model
	textInput          textarea.Model
	streamingMessage   *ChatMessage // Accumulates streaming chunks from the LLM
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

	// Create list delegate
	delegate := list.NewDefaultDelegate()
	delegate.ShowDescription = true

	// Create list model (initially no items)
	listWidth := 78 - 4 // Leave padding for border
	if listWidth < 40 {
		listWidth = 40
	}
	listHeight := 30 - 4 // Leave room for header and textarea

	l := list.New(nil, delegate, listWidth, listHeight)
	l.Title = "Chat History"
	l.SetShowHelp(true)
	l.SetShowFilter(false)
	l.SetShowPagination(true)
	l.SetShowStatusBar(true)

	l.Styles.Title = styles["primary"].Bold(true).PaddingLeft(1)

	return ChatPanel{
		width:              80,
		height:             30,
		textInput:          ti,
		sessionList:        l,
		textInputFocused:   true,
		sessionListFocused: false,
		messages:           []ChatMessage{},
	}
}

// setStyles applies focused/blurred border styles to the textarea and session list.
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

	// Session list styles - list uses its own styling through l.Styles
	// We don't need to apply border styles to the list directly
}

// updateSessionListHeight adjusts the session list to leave room for the header and input.
func (p *ChatPanel) updateSessionListHeight() {
	// Reserve 1 line for header + 3 lines for text input (placeholder + 2 lines)
	listHeight := p.height - 4
	if listHeight < 1 {
		listHeight = 1
	}
	p.sessionList.SetHeight(listHeight)
}

// AppendMessage adds a message to the chat stream and updates the session list.
func (p *ChatPanel) AppendMessage(msg ChatMessage) {
	// If there's a streaming message, finish it as a regular message
	if p.streamingMessage != nil {
		p.messages = append(p.messages, *p.streamingMessage)
		p.streamingMessage = nil
	}
	p.messages = append(p.messages, msg)
	p.updateSessionList()
}

// updateSessionList updates the session history list with current messages.
func (p *ChatPanel) updateSessionList() {
	// Create list items from messages
	var items []list.Item
	for _, msg := range p.messages {
		ts := msg.Timestamp.Format("15:04:05")
		snippet := getMessageSnippet(msg.Content, 3)
		items = append(items, chatMessageItem{
			message:   msg,
			snippet:   snippet,
			timestamp: ts,
		})
	}

	// Update the list items
	p.sessionList.SetItems(items)
}

// Clear removes all messages from the panel.
func (p *ChatPanel) Clear() {
	p.messages = nil
	p.updateSessionList()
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

// Render returns the chat panel view.
func (p *ChatPanel) Render() string {
	cs := DefaultDarkColorScheme()
	styles := cs.ToLipglossStyles()
	header := styles["primary"].Bold(true).PaddingTop(1).PaddingLeft(2).Render("Chat")
	return lipgloss.JoinVertical(lipgloss.Left, header, p.sessionList.View(), p.textInput.View())
}

// FocusTextInput sets the text input to focused state and updates styles.
func (p *ChatPanel) FocusTextInput() tea.Cmd {
	p.textInputFocused = true
	p.sessionListFocused = false
	p.setStyles()
	return p.textInput.Focus()
}

// FocusSessionList sets the session list to focused state and updates styles.
func (p *ChatPanel) FocusSessionList() {
	p.sessionListFocused = true
	p.textInputFocused = false
	p.setStyles()
}

// BlurTextInput removes focus from the text input.
func (p *ChatPanel) BlurTextInput() {
	p.textInputFocused = false
	p.textInput.Blur()
	p.setStyles()
}

// BlurSessionList removes focus from the session list.
func (p *ChatPanel) BlurSessionList() {
	p.sessionListFocused = false
	p.setStyles()
}

// Init implements tea.Model interface.
func (p *ChatPanel) Init() tea.Cmd {
	p.updateSessionList()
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

	// Handle session list updates if it has focus
	var listCmd tea.Cmd
	if p.sessionListFocused {
		p.sessionList, listCmd = p.sessionList.Update(msg)
		if listCmd != nil {
			cmds = append(cmds, listCmd)
		}
	} else {
		// For non-key/mouse messages, always update the list
		switch msg.(type) {
		case tea.KeyMsg, tea.MouseMsg:
			// Ignore key/mouse messages for list if not focused
		default:
			p.sessionList, listCmd = p.sessionList.Update(msg)
			if listCmd != nil {
				cmds = append(cmds, listCmd)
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
