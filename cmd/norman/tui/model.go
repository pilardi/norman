package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/cursor"
	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/gorilla/websocket"
	"github.com/norman/norman/pkg/client"
)

// ClientState represents the current operational state of the TUI client.
type ClientState int

const (
	StateIdle ClientState = iota
	StateSendingMessage
	StateCreatingSession
	StateCompressingSession
	StateLoadingSessions
	StateWaitingForPermission
	StateShowingSessionSwitcher
)

// wsMsgCheckMsg triggers checking the wsMsg channel for pending WebSocket events.
type wsMsgCheckMsg struct{}

// ChatMessage represents a single message in the chat stream.
type ChatMessage struct {
	Role      string
	Content   string
	Timestamp time.Time
}

// Model is the main application state for the TUI client.
type Model struct {
	chatPanel        ChatPanel
	eventPanel       EventPanel
	statusBar        StatusBar
	spinner          spinner.Model
	connectionState  string
	workspaceName    string
	sessionID        string
	initialWorkspace string
	done             bool
	fatalError       error

	// Client state machine
	state ClientState

	// Context and cancel function for the current send request (to support interruption)
	sendCtx    context.Context
	sendCancel context.CancelFunc

	// Phase 3 overlays
	helpOverlay     helpOverlay
	sessionSwitcher sessionSwitcher
	permissionModal *permissionModal
	previewModal    *PreviewModal
	messagePicker   *MessagePickerModel

	// Index of the last previewed assistant message in chatPanel.messages (or -1 if not set)
	lastPreviewedAssistantMsgIdx int

	// WebSocket message channel for persistent event streaming.
	wsMsg chan WSMessageEvent
	// Buffered to prevent blocking on channel send (max 100 pending events).

	// Current WebSocket connection reference, used to close and reconnect on session switch.
	wsConn *websocket.Conn

	// Provider name for LLM calls (from -p flag).
	provider string
}

// NewModel creates a new application model with default settings.
func NewModel(workspaceName string, provider string) *Model {
	spinnerModel := spinner.New()
	spinnerModel.Spinner = spinner.Dot

	return &Model{
		chatPanel:        NewChatPanel(),
		eventPanel:       NewEventPanel(),
		statusBar:        NewStatusBar(),
		spinner:          spinnerModel,
		connectionState:  "● Connecting...",
		initialWorkspace: workspaceName,
		wsMsg:            make(chan WSMessageEvent, 100),
		state:            StateIdle,
		provider:         provider,
	}
}

// Init is the bubbletea initialization hook.
func (m *Model) Init() tea.Cmd {
	cmds := []tea.Cmd{m.spinner.Tick}

	// Only auto-create a session if no sessionID was provided.
	if m.sessionID == "" {
		cmds = append(cmds, createSessionCmd(m))
	} else {
		cmds = append(cmds, func() tea.Msg {
			return WSMessageEvent{Event: "session_created", SessionID: m.sessionID}
		})
	}

	cmds = append(cmds, initializeClient(context.Background(), m), startWebSocket(m))

	// Focus the chat panel and start cursor blink animation on startup
	cmds = append(cmds, m.chatPanel.FocusTextInput())

	return tea.Batch(cmds...)
}

// createSessionCmd creates a new session and sets the sessionID on the model.
func createSessionCmd(model *Model) tea.Cmd {
	return func() tea.Msg {
		sessID, err := client.CreateNewSession(model.initialWorkspace)
		if err != nil {
			return WSMessageEvent{Event: "error", Message: err.Error()}
		}
		model.sessionID = sessID
		return WSMessageEvent{Event: "session_created", Message: model.initialWorkspace}
	}
}

// Update handles incoming messages and updates the model state.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.chatPanel.width = msg.Width
		m.chatPanel.height = msg.Height - 14 // leave room for status bar + input line + padding

		// Calculate chat panel width (70% of total)
		chatWidth := int(float64(m.chatPanel.width) * 0.7)

		// Subtract 2 for the border (left and right border characters)
		contentWidth := chatWidth - 2
		if contentWidth < 0 {
			contentWidth = 0
		}

		// Update viewport width
		m.chatPanel.viewport.Width = contentWidth

		// Update textarea width
		m.chatPanel.textInput.SetWidth(contentWidth)

		m.chatPanel.updateViewportHeight()

		// Update event panel viewport width and height
		eventWidth := m.chatPanel.width - chatWidth
		// Subtract 2 for the border (left and right border characters)
		eventContentWidth := eventWidth - 2
		if eventContentWidth < 0 {
			eventContentWidth = 0
		}
		m.eventPanel.viewport.Width = eventContentWidth

		// Event panel viewport height: panel height - 1 for header
		eventViewportHeight := m.chatPanel.height - 1
		if eventViewportHeight < 0 {
			eventViewportHeight = 0
		}
		m.eventPanel.viewport.Height = eventViewportHeight
		m.eventPanel.width = eventWidth
		m.eventPanel.height = m.chatPanel.height

		// Update preview modal if it's showing
		if m.previewModal != nil && m.previewModal.IsShowing() {
			pm, cmd := m.previewModal.Update(msg)
			if pmModal, ok := pm.(*PreviewModal); ok {
				m.previewModal = pmModal
			}
			return m, cmd
		}

	case cursor.BlinkMsg:
		// Textarea should also process cursor blinks.
		var cmd tea.Cmd
		chatPanelModel, cmd := m.chatPanel.Update(msg)
		if chatPanelPtr, ok := chatPanelModel.(*ChatPanel); ok {
			m.chatPanel = *chatPanelPtr
		}
		return m, cmd

	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		return m, cmd

	case WSMessageEvent:
		if msg.Event == "session_switched" {
			// Close old WS connection and open a new one with the updated session ID.
			if m.wsConn != nil {
				_ = m.wsConn.Close()
			}
			// Update session ID and status bar
			m.sessionID = msg.SessionID
			m.statusBar.SetConnection(fmt.Sprintf("● Switched to session %s", client.ShortID(msg.SessionID)))
			// Load session history before starting the WebSocket connection.
			loadSessionHistory(m, msg.SessionID)
			return m, startWebSocket(m)
		}
		m.handleWSMessage(msg)
		if m.done {
			return m, tea.Quit
		}
		return m, readWSMsg(m.wsMsg)

	case SendMessageResponseMsg:
		// Update session history from the server's response to the send message request
		m.chatPanel.AppendMessage(ChatMessage{
			Role:      "assistant",
			Content:   msg.Response,
			Timestamp: time.Now(),
		})
		m.statusBar.SetConnection("Connected")
		m.state = StateIdle

	case SendMessageErrorMsg:
		m.statusBar.SetConnection("✗ " + msg.Message)
		m.chatPanel.AppendMessage(ChatMessage{
			Role:      "system",
			Content:   msg.Message,
			Timestamp: time.Now(),
		})

	case MessagePickerSelectedMsg:
		// Open preview modal for the selected message
		fullWidth := m.chatPanel.width
		fullHeight := m.chatPanel.height + 14
		renderedContent := renderFullMarkdownPreview(msg.Message.Content, fullWidth, fullHeight)
		m.previewModal = NewPreviewModal(renderedContent, fullWidth, fullHeight)

		// Store the index of the previewed message in chatPanel.messages
		idx := -1
		for i, mMsg := range m.chatPanel.messages {
			if mMsg.Role == "assistant" && mMsg.Content == msg.Message.Content {
				idx = i
				break
			}
		}
		if idx >= 0 {
			m.lastPreviewedAssistantMsgIdx = idx
		}

		m.messagePicker = nil // Close the message picker explicitly
		m.statusBar.SetConnection("Preview mode opened (press Esc to go back to message list)")
		return m, nil

	case wsMsgCheckMsg:
		return m, readWSMsg(m.wsMsg)

	case tea.KeyMsg:
		// Phase 3: help overlay dismissal (always handled first)
		if m.helpOverlay.IsShowing() {
			switch msg.String() {
			case "esc", "q":
				m.helpOverlay.showing = false
				return m, nil
			case "enter":
				m.helpOverlay.showing = false
				return m, nil
			case "?":
				// Toggle between short and full help view
				m.helpOverlay.help.ShowAll = !m.helpOverlay.help.ShowAll
				return m, nil
			}
			// Let the help component handle other keys (arrows, etc.)
			_, cmd := m.helpOverlay.help.Update(msg)
			return m, cmd
		}

		// Phase 3: session switcher dismissal / selection
		if m.state == StateShowingSessionSwitcher {
			switch msg.String() {
			case "esc", "q":
				m.sessionSwitcher = sessionSwitcher{}
				m.state = StateIdle
				return m, nil
			case "enter":
				if len(m.sessionSwitcher.list.Items()) > 0 {
					item := m.sessionSwitcher.list.SelectedItem().(SessionItem)
					m.sessionSwitcher = sessionSwitcher{}
					m.state = StateIdle
					return m, switchToSession(item.ID)
				}
			}
			lst, _ := m.sessionSwitcher.list.Update(msg)
			m.sessionSwitcher.list = lst
			return m, nil
		}

		// Phase 3: permission modal response
		if m.state == StateWaitingForPermission && m.permissionModal != nil {
			switch msg.String() {
			case "esc", "q":
				m.permissionModal = nil
				m.state = StateIdle
				return m, nil
			case "enter":
				// Submit the response via WebSocket user_response event
				response := m.permissionModal.GetResponse()
				m.permissionModal = nil
				m.state = StateIdle

				// Send the response to the server via the response channel
				// The server's WSHub.BroadcastMessage handles routing to the response channel
				return m, func() tea.Msg {
					return WSMessageEvent{
						Event:   "user_response",
						Message: response,
					}
				}
			}
			pm, cmd := m.permissionModal.Update(msg)
			if pmModal, ok := pm.(*permissionModal); ok {
				m.permissionModal = pmModal
			}
			return m, cmd
		}

		// Phase 3: message picker dismissal / interaction
		if m.messagePicker != nil && m.messagePicker.IsShowing() {
			switch msg.String() {
			case "esc", "q":
				m.messagePicker.showing = false
				m.messagePicker = nil
				return m, nil
			}
			// Let the message picker component handle other keys (list navigation, etc.)
			mp, cmd := m.messagePicker.Update(msg)
			if mpPicker, ok := mp.(*MessagePickerModel); ok {
				m.messagePicker = mpPicker
			}
			return m, cmd
		}

		// Phase 3: preview modal dismissal / interaction
		if m.previewModal != nil && m.previewModal.IsShowing() {
			switch msg.String() {
			case "esc", "q", "ctrl+p":
				// Close preview modal
				m.previewModal = nil

				// Reopen message picker with focus on the last previewed message if available
				fullWidth := m.chatPanel.width
				fullHeight := m.chatPanel.height + 14

				// Create message picker
				m.messagePicker = NewMessagePickerModel(m.chatPanel.messages, fullWidth, fullHeight)

				// Set cursor to last previewed message index if available
				if m.lastPreviewedAssistantMsgIdx >= 0 {
					// Find the index in the message picker's list items
					// The list items are assistant messages only, in order
					listIndex := 0
					for i := 0; i < len(m.chatPanel.messages); i++ {
						if m.chatPanel.messages[i].Role == "assistant" {
							if i == m.lastPreviewedAssistantMsgIdx {
								// Set selected item to listIndex
								m.messagePicker.SetSelectedIndex(listIndex)
								break
							}
							listIndex++
						}
					}
				}

				m.statusBar.SetConnection("Message picker reopened (press Enter to preview, Esc to cancel)")

				return m, nil
			}
			// Let the preview modal component handle other keys (viewport scrolling, etc.)
			pm, cmd := m.previewModal.Update(msg)
			if pmModal, ok := pm.(*PreviewModal); ok {
				m.previewModal = pmModal
			}
			return m, cmd
		}

		switch msg.String() {
		case "ctrl+c":
			if m.state == StateSendingMessage {
				// Cancel the current request
				if m.sendCancel != nil {
					m.sendCancel()
					m.sendCancel = nil
					m.sendCtx = nil
				}
				m.state = StateIdle
				m.statusBar.SetConnection("Request cancelled")
				// Append a message to the chat panel indicating the request was cancelled
				m.chatPanel.AppendMessage(ChatMessage{
					Role:      "system",
					Content:   "[Request cancelled by user]",
					Timestamp: time.Now(),
				})
				return m, nil
			}
			// Allow quitting even when state is not Idle (e.g., StateCompressingSession, StateLoadingSessions)
			m.done = true
			return m, tea.Quit
		case "tab":
			// Cycle focus between: 1) chat box (text input), 2) session history (viewport), 3) event history (event panel)
			var cmd tea.Cmd
			if m.chatPanel.textInputFocused {
				// Current: chat box focused -> switch to session history focused
				m.chatPanel.BlurTextInput()
				m.chatPanel.FocusViewport()
			} else if m.chatPanel.viewportFocused {
				// Current: session history focused -> switch to event history focused
				m.chatPanel.BlurViewport()
				m.eventPanel.Focus()
			} else {
				// Current: event history focused -> switch to chat box focused
				m.eventPanel.Blur()
				cmd = m.chatPanel.FocusTextInput()
			}
			return m, cmd

		case "enter":
			if m.state != StateIdle {
				m.statusBar.SetConnection("Working, please wait...")
				return m, nil
			}
			if m.chatPanel.viewportFocused {
				// If viewport is focused, open preview for the last assistant message or streaming message
				var msgToPreview ChatMessage
				var previewedIdx = -1
				hasStreaming := m.chatPanel.streamingMessage != nil
				if hasStreaming {
					msgToPreview = *m.chatPanel.streamingMessage
					// streamingMessage is not in chatPanel.messages, so previewedIdx remains -1
				} else {
					// Find the last assistant message
					found := false
					for i := len(m.chatPanel.messages) - 1; i >= 0; i-- {
						if m.chatPanel.messages[i].Role == "assistant" {
							msgToPreview = m.chatPanel.messages[i]
							previewedIdx = i
							found = true
							break
						}
					}
					if !found {
						// No assistant message found, fall back to opening message picker
						fullWidth := m.chatPanel.width
						fullHeight := m.chatPanel.height + 14
						m.messagePicker = NewMessagePickerModel(m.chatPanel.messages, fullWidth, fullHeight)
						m.statusBar.SetConnection("Message picker opened (press Enter to preview, Esc to cancel)")
						return m, nil
					}
				}

				// Store the index of the previewed message
				if previewedIdx >= 0 {
					m.lastPreviewedAssistantMsgIdx = previewedIdx
				}

				// Open preview modal for this message
				fullWidth := m.chatPanel.width
				fullHeight := m.chatPanel.height + 14
				renderedContent := renderFullMarkdownPreview(msgToPreview.Content, fullWidth, fullHeight)
				m.previewModal = NewPreviewModal(renderedContent, fullWidth, fullHeight)
				m.statusBar.SetConnection("Preview mode opened (press Esc to close)")
				return m, nil
			}
			input := m.chatPanel.textInput.Value()
			if input == "" {
				return m, nil
			}
			m.chatPanel.AppendMessage(ChatMessage{
				Role:      "user",
				Content:   input,
				Timestamp: time.Now(),
			})
			m.chatPanel.textInput.SetValue("")
			m.statusBar.SetConnection("Sending")

			// Create a cancellable context for this request
			sendCtx, sendCancel := context.WithCancel(context.Background())
			m.sendCtx = sendCtx
			m.sendCancel = sendCancel
			m.state = StateSendingMessage

			return m, sendChatMessageCmd(m, sendCtx, m.sessionID, input)

		case "ctrl+l":
			m.chatPanel.Clear()
			return m, nil

		// Phase 3: new keyboard shortcuts
		case "ctrl+h":
			if !m.helpOverlay.IsShowing() {
				m.helpOverlay = newHelpOverlay(helpText())
			} else {
				m.helpOverlay.showing = false
			}
			return m, nil

		case "ctrl+s":
			if m.state != StateShowingSessionSwitcher {
				if m.state != StateIdle {
					m.statusBar.SetConnection("Working, please wait...")
					return m, nil
				}
				return m, loadSessionsList(m)
			}
			m.sessionSwitcher = sessionSwitcher{}
			m.state = StateIdle
			return m, nil

		case "ctrl+n":
			// Create new session
			if m.state != StateShowingSessionSwitcher && !m.helpOverlay.IsShowing() {
				if m.state != StateIdle {
					m.statusBar.SetConnection("Working, please wait...")
					return m, nil
				}
				return m, createNewSession(m)
			}
			return m, nil

		case "ctrl+t":
			// Focus event panel
			if m.state != StateShowingSessionSwitcher && !m.helpOverlay.IsShowing() {
				m.chatPanel.BlurTextInput()
				m.eventPanel.Focus()
			}
			return m, nil

		case "ctrl+z":
			// Compress session
			if m.state != StateShowingSessionSwitcher && !m.helpOverlay.IsShowing() {
				if m.state != StateIdle {
					m.statusBar.SetConnection("Working, please wait...")
					return m, nil
				}
				return m, compressSession(m)
			}
			return m, nil

		case "/":
			// Open help overlay with command list
			if !m.helpOverlay.IsShowing() {
				m.helpOverlay = newHelpOverlay(helpText())
			} else {
				m.helpOverlay.showing = false
			}
			return m, nil

		case "ctrl+p":
			// Open message picker for all assistant messages
			fullWidth := m.chatPanel.width
			fullHeight := m.chatPanel.height + 14
			m.messagePicker = NewMessagePickerModel(m.chatPanel.messages, fullWidth, fullHeight)
			m.statusBar.SetConnection("Message picker opened (press Enter to preview, Esc to cancel)")
			return m, nil
		}

		// Forward all other keys to textinput when focused (arrows, backspace, etc.)
		if m.chatPanel.textInputFocused {
			_, cmd := m.chatPanel.Update(msg)
			return m, cmd
		}

		// Forward keys to chat panel viewport when it's focused
		if m.chatPanel.viewportFocused {
			_, cmd := m.chatPanel.Update(msg)
			return m, cmd
		}

		// Forward keys to event panel when it's focused
		if m.eventPanel.focused {
			_, cmd := m.eventPanel.Update(msg)
			return m, cmd
		}

	default:
		switch msg := msg.(type) {
		case sessionListMsg:
			m.sessionSwitcher = newSessionSwitcher(msg.items)
			m.state = StateShowingSessionSwitcher
			return m, nil
		}
	}

	return m, nil
}

func (m *Model) handleWSMessage(msg WSMessageEvent) {
	// Reset state for command completion or error events
	switch msg.Event {
	case "compress_completed":
		m.state = StateIdle
	case "chat_updated", "error":
		m.state = StateIdle
	case "session_created", "session_switched", "session_create_error":
		m.state = StateIdle
	}

	switch msg.Event {
	case "item_started":
		if m.isSessionScoped(msg) {
			m.eventPanel.AppendEvent("tool_call", msg.Message)
		}
	case "chat_updated":
		if m.isSessionScoped(msg) {
			m.eventPanel.AppendEvent("chat_updated", msg.Message)
		}
	case "turn_completed":
		m.statusBar.SetConnection("Connected")
	case "task_complete":
	case "task_failed":
		// Show error in the event panel
		m.eventPanel.AppendEvent("error", "[Task failed]")
	case "session_switched":
		m.sessionID = msg.SessionID
		m.statusBar.SetConnection(fmt.Sprintf("● Switched to session %s", client.ShortID(msg.SessionID)))
	case "session_created":
		// Load session history for the newly created or existing session
		if m.sessionID != "" {
			// Load history before appending system message
			loadSessionHistory(m, m.sessionID)
		}

		if msg.SessionID != "" {
			m.statusBar.SetConnection(fmt.Sprintf("✓ Using session %s", truncate(msg.SessionID, 12)))
		} else {
			m.statusBar.SetConnection("✓ New session created")
		}
	case "session_closed":
		m.statusBar.SetConnection(fmt.Sprintf("✗ Session closed: %s", truncate(msg.Message, 20)))
	case "session_compressed":
		m.statusBar.SetConnection("⚠ Session compressed — context trimmed")
	case "compress_completed":
		m.statusBar.SetConnection("✓ Session compressed")
	case "session_create_error":
		m.statusBar.SetConnection("✗ " + msg.Message)
	case "error":
		m.statusBar.SetConnection("✗ " + msg.Message)
		m.done = true // TUI will quit after current view render.
		m.fatalError = fmt.Errorf("%s", msg.Message)
	case "connection_error":
		// Ignore connection errors that are due to intentional closure (e.g., session switch)
		if strings.Contains(msg.Message, "use of closed network connection") ||
			strings.Contains(msg.Message, "websocket: close sent") ||
			strings.Contains(msg.Message, "closed network connection") {
			return
		}
		m.statusBar.SetConnection("✗ " + msg.Message)
	case "websocket_parse_error":
		m.statusBar.SetConnection("✗ " + msg.Message)
		m.eventPanel.AppendEvent("error", msg.Message)
	case "task_progress":
		if m.isSessionScoped(msg) {
			// All task_progress events go to the event panel, not the chat panel
			// The session history is updated ONLY from the server response to the send message request
			m.eventPanel.AppendEvent("progress", msg.Message)
		}
	case "thinking_progress":
		if m.isSessionScoped(msg) {
			m.eventPanel.AppendEvent("thinking", msg.Message)
		}
	case "agent_step":
		if m.isSessionScoped(msg) {
			m.eventPanel.AppendEvent("progress", msg.Message)
		}
	case "notification":
		if m.isSessionScoped(msg) {
			m.eventPanel.AppendEvent("notification", msg.Message)
		}
	case "ask_user", "request_permission":
		// Show permission/question modal
		if m.isSessionScoped(msg) {
			m.state = StateWaitingForPermission
			m.permissionModal = newPermissionModal(msg.Message, "approve", "deny", "continue", "abort")
		}
	default:
		if m.isSessionScoped(msg) {
			m.eventPanel.AppendEvent(msg.Event, msg.Message)
		}
	}
}

// isSessionScoped returns true if the event should be displayed for the current session.
// Events with an empty SessionID are global (e.g., emergent tasks) and always shown.
func (m *Model) isSessionScoped(msg WSMessageEvent) bool {
	return msg.SessionID == "" || msg.SessionID == m.sessionID
}

// View renders the TUI layout.
func (m *Model) View() string {
	var out string

	// Status bar at top
	out += m.statusBar.Render(m.workspaceName, m.sessionID, m.spinner.View()) + "\n"

	// Two-column layout: chat on left (~70%), events on right (~30%)
	eventView := m.eventPanel.Render()
	chatWidth := int(float64(m.chatPanel.width) * 0.7)
	eventWidth := m.chatPanel.width - chatWidth
	out += lipgloss.JoinHorizontal(lipgloss.Left,
		lipgloss.NewStyle().Width(chatWidth).Render(m.chatPanel.Render()),
		lipgloss.NewStyle().Width(eventWidth).Render(eventView),
	)

	// Phase 3: help overlay on top
	if m.helpOverlay.IsShowing() {
		out += m.helpOverlay.View()
	}

	// Phase 3: session switcher modal on top (takes full width)
	if m.state == StateShowingSessionSwitcher {
		out = m.sessionSwitcher.showModal() + "\n"
	}

	// Phase 3: permission modal on top (takes full width)
	if m.state == StateWaitingForPermission && m.permissionModal != nil {
		out = m.permissionModal.View() + "\n"
	}

	// Phase 3: preview modal on top (takes full width)
	if m.previewModal != nil && m.previewModal.IsShowing() {
		out = m.previewModal.View() + "\n"
	}

	// Phase 3: message picker on top (takes full width)
	if m.messagePicker != nil && m.messagePicker.IsShowing() {
		out = m.messagePicker.View() + "\n"
	}

	if m.done {
		out += "\nSession closed.\n"
	}

	return out
}

// readWSMsg returns a tea.Cmd that reads from the wsMsg channel and returns
// WSMessageEvent messages. If the channel is empty, it uses tea.Tick to
// schedule a check later, preventing the UI from freezing while avoiding high CPU usage.
func readWSMsg(wsMsgChan chan WSMessageEvent) tea.Cmd {
	return tea.Tick(50*time.Millisecond, func(time.Time) tea.Msg {
		select {
		case ev := <-wsMsgChan:
			return ev
		default:
			return wsMsgCheckMsg{}
		}
	})
}
