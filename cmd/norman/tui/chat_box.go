package tui

import (
	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// ChatBox is the chat box component with text input and current chat stream.
type ChatBox struct {
	textInputFocused bool
	width            int
	height           int
	textInput        textarea.Model
	streamingMessage *ChatMessage // Accumulates streaming chunks from the LLM
}

// NewChatBox creates a new chat box with default settings.
func NewChatBox(width, height int) ChatBox {
	cs := DefaultDarkColorScheme()
	_ = cs // styles are used in setStyles

	ti := textarea.New()
	ti.Placeholder = "Type a message... [Tab: toggle focus, Enter: send, Ctrl+L: clear, Ctrl+H or /: help, Ctrl+S: sessions, Ctrl+N: new session, Ctrl+T: focus events]"
	ti.CharLimit = 10000
	ti.SetWidth(width - 2) // Leave padding for border
	ti.ShowLineNumbers = false
	ti.DynamicHeight = true

	return ChatBox{
		width:            width,
		height:           height,
		textInput:        ti,
		textInputFocused: true,
		streamingMessage: nil,
	}
}

// setStyles applies focused/blurred border styles to the textarea.
func (cb *ChatBox) setStyles() {
	cs := DefaultDarkColorScheme()
	styles := cs.ToLipglossStyles()

	// Text input styles
	ts := cb.textInput.Styles()
	if cb.textInputFocused {
		ts.Focused.Base = styles["border-focused"].Border(lipgloss.RoundedBorder())
	} else {
		ts.Blurred.Base = styles["border-default"].Border(lipgloss.RoundedBorder())
	}
	cb.textInput.SetStyles(ts)
}

// FinishStreamingMessage finishes the streaming message as a regular message.
func (cb *ChatBox) FinishStreamingMessage() ChatMessage {
	if cb.streamingMessage != nil {
		msg := *cb.streamingMessage
		cb.streamingMessage = nil
		return msg
	}
	return ChatMessage{}
}

// AppendStreamingMessage adds a streaming message or finishes the current one.
func (cb *ChatBox) AppendStreamingMessage(msg ChatMessage) {
	if cb.streamingMessage == nil {
		cb.streamingMessage = &msg
	} else {
		// Append content to the streaming message
		cb.streamingMessage.Content += msg.Content
		cb.streamingMessage.Timestamp = msg.Timestamp
	}
}

// Clear clears the chat box (text input and streaming message).
func (cb *ChatBox) Clear() {
	cb.streamingMessage = nil
	cb.textInput.SetValue("")
}

// FocusTextInput sets the text input to focused state and updates styles.
func (cb *ChatBox) FocusTextInput() tea.Cmd {
	cb.textInputFocused = true
	cb.setStyles()
	return cb.textInput.Focus()
}

// BlurTextInput removes focus from the text input.
func (cb *ChatBox) BlurTextInput() {
	cb.textInputFocused = false
	cb.textInput.Blur()
	cb.setStyles()
}

// GetTextInputValue returns the current value of the text input.
func (cb *ChatBox) GetTextInputValue() string {
	return cb.textInput.Value()
}

// SetTextInputValue sets the value of the text input.
func (cb *ChatBox) SetTextInputValue(value string) {
	cb.textInput.SetValue(value)
}

// UpdateSize updates the width of the text input.
func (cb *ChatBox) UpdateSize(width int) {
	cb.width = width
	contentWidth := width - 2 // Leave padding for border
	if contentWidth < 0 {
		contentWidth = 0
	}
	cb.textInput.SetWidth(contentWidth)
}

// Init implements tea.Model interface.
func (cb *ChatBox) Init() tea.Cmd {
	return nil
}

// Update handles messages for this component.
func (cb *ChatBox) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd

	// Handle text input updates if it has focus
	if cb.textInputFocused {
		var textInputCmd tea.Cmd
		cb.textInput, textInputCmd = cb.textInput.Update(msg)
		if textInputCmd != nil {
			cmds = append(cmds, textInputCmd)
		}
	}

	var finalCmd tea.Cmd
	if len(cmds) > 0 {
		finalCmd = tea.Batch(cmds...)
	}

	return cb, finalCmd
}

// View implements tea.Model interface.
func (cb *ChatBox) View() tea.View {
	return tea.NewView(cb.textInput.View())
}
