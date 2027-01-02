package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"charm.land/bubbles/v2/cursor"
	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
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
	StateWaitingForCredential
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
	chatBox          ChatBox
	sessionHistory   SessionHistory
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
	credentialModal *credentialModal
	previewModal    *PreviewModal

	// Index of the last previewed assistant message in sessionHistory.messages (or -1 if not set)
	lastPreviewedAssistantMsgIdx int

	// WebSocket message channel for persistent event streaming.
	wsMsg chan WSMessageEvent
	// Buffered to prevent blocking on channel send (max 100 pending events).

	// Current WebSocket connection reference, used to close and reconnect on session switch.
	wsConn *websocket.Conn

	// Provider name for LLM calls (from -p flag).
	provider string

	// Current window dimensions
	windowWidth  int
	windowHeight int
}

// NewModel creates a new application model with default settings.
func NewModel(workspaceName string, provider string) *Model {
	spinnerModel := spinner.New()
	spinnerModel.Spinner = spinner.Dot

	// Calculate default dimensions for chat components
	// Default terminal width is typically 80, height is 24
	defaultWidth := 80
	defaultHeight := 24

	return &Model{
		chatBox:          NewChatBox(defaultWidth, defaultHeight),
		sessionHistory:   NewSessionHistory(defaultWidth, defaultHeight),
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
	cmds := []tea.Cmd{m.spinner.Tick, func() tea.Msg { return tea.ClearScreen() }}

	// Only auto-create a session if no sessionID was provided.
	if m.sessionID == "" {
		cmds = append(cmds, createSessionCmd(m))
	} else {
		cmds = append(cmds, func() tea.Msg {
			return WSMessageEvent{Event: "session_created", SessionID: m.sessionID}
		})
	}

	cmds = append(cmds, initializeClient(context.Background(), m))

	// Focus the chat box and start cursor blink animation on startup
	cmds = append(cmds, m.chatBox.FocusTextInput())

	// WebSocket connection will be started after the session_created event is
	// processed in Update(), which also loads session history first.

	return tea.Batch(cmds...)
}

// createSessionCmd creates a new session and sets the sessionID on the model.
func createSessionCmd(model *Model) tea.Cmd {
	return func() tea.Msg {
		sessID, err := client.CreateNewSession(context.Background(), model.initialWorkspace)
		if err != nil {
			return WSMessageEvent{Event: "error", Message: err.Error()}
		}
		model.sessionID = sessID
		return WSMessageEvent{Event: "session_created", SessionID: sessID, Message: model.initialWorkspace}
	}
}

// Update handles incoming messages and updates the model state.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		// Store current window dimensions
		m.windowWidth = msg.Width
		m.windowHeight = msg.Height

		// Update status bar width to full screen width
		m.statusBar.SetWidth(msg.Width)

		// Calculate main content area dimensions
		// Header is 1 line (status bar), Footer is 1 line (empty)
		mainContentHeight := msg.Height - 2
		if mainContentHeight < 0 {
			mainContentHeight = 0
		}

		// Left panel: 70% width
		leftPanelWidth := int(float64(msg.Width) * 0.7)
		if leftPanelWidth < 10 {
			leftPanelWidth = 10
		}

		// Right panel: 30% width
		rightPanelWidth := msg.Width - leftPanelWidth
		if rightPanelWidth < 10 {
			rightPanelWidth = 10
			leftPanelWidth = msg.Width - 10
		}

		// Left panel: session history (70% height) + chat box (30% height)
		leftPanelSessionHistoryHeight := int(float64(mainContentHeight) * 0.7)
		if leftPanelSessionHistoryHeight < 1 {
			leftPanelSessionHistoryHeight = 1
		}
		leftPanelChatBoxHeight := mainContentHeight - leftPanelSessionHistoryHeight
		if leftPanelChatBoxHeight < 1 {
			leftPanelChatBoxHeight = 1
		}

		// Right panel: event history (70% height) + empty space (30% height)
		rightPanelEventHistoryHeight := int(float64(mainContentHeight) * 0.7)
		if rightPanelEventHistoryHeight < 1 {
			rightPanelEventHistoryHeight = 1
		}

		// Update session history component
		m.sessionHistory.UpdateSize(leftPanelWidth, leftPanelSessionHistoryHeight)

		// Update chat box component
		m.chatBox.UpdateSize(leftPanelWidth)
		m.chatBox.height = leftPanelChatBoxHeight

		// Update event panel component
		m.eventPanel.UpdateSize(rightPanelWidth, rightPanelEventHistoryHeight)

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
		chatBoxModel, chatBoxCmd := m.chatBox.Update(msg)
		if chatBoxPtr, ok := chatBoxModel.(*ChatBox); ok {
			m.chatBox = *chatBoxPtr
		}
		sessionHistoryModel, sessionHistoryCmd := m.sessionHistory.Update(msg)
		if sessionHistoryPtr, ok := sessionHistoryModel.(*SessionHistory); ok {
			m.sessionHistory = *sessionHistoryPtr
		}
		return m, tea.Batch(chatBoxCmd, sessionHistoryCmd)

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
			return m, tea.Batch(startWebSocket(m), readWSMsg(m.wsMsg))
		}

		if msg.Event == "session_created" {
			// Update session ID and status bar
			if msg.SessionID != "" {
				m.sessionID = msg.SessionID
			}
			// Load session history before starting the WebSocket connection.
			if m.sessionID != "" {
				loadSessionHistory(m, m.sessionID)
			}
			if msg.SessionID != "" {
				m.statusBar.SetConnection(fmt.Sprintf("✓ Using session %s", truncate(msg.SessionID, 12)))
			} else {
				m.statusBar.SetConnection("✓ New session created")
			}
			// Start WebSocket connection for the newly created session and start reading from wsMsg channel.
			return m, tea.Batch(startWebSocket(m), readWSMsg(m.wsMsg))
		}

		// Handle ask_user_timed_out event by closing the permission modal
		if msg.Event == "ask_user_timed_out" && m.isSessionScoped(msg) {
			m.permissionModal = nil
			m.state = StateIdle
			return m, nil
		}

		// Handle credential request events by showing the credential modal
		if msg.Event == "credential_request" && m.isSessionScoped(msg) {
			m.state = StateWaitingForCredential

			// Extract credential request details from the event data
			credRefID := ""
			purpose := "Credential request"
			authType := "unknown"
			timeoutSeconds := 300 // Default 5 minutes

			if msg.Data != nil {
				if refID, ok := msg.Data["cred_ref_id"].(string); ok {
					credRefID = refID
				}
				if p, ok := msg.Data["purpose"].(string); ok {
					purpose = p
				}
				if at, ok := msg.Data["auth_type"].(string); ok {
					authType = at
				}
				if ts, ok := msg.Data["timeout_seconds"].(float64); ok {
					timeoutSeconds = int(ts)
				}
			}

			if credRefID == "" {
				// Fallback to message if cred_ref_id is not in data
				credRefID = msg.Message
			}

			m.credentialModal = newCredentialModal(credRefID, purpose, authType, timeoutSeconds, m.windowWidth, m.windowHeight)
		}

		// Handle permission request events by showing the modal
		if (msg.Event == "ask_user" || msg.Event == "request_permission") && m.isSessionScoped(msg) {
			m.state = StateWaitingForPermission

			// Determine question type and answers from the event data
			questionType := "open_ended"
			var answers []string

			if msg.Data != nil {
				if qt, ok := msg.Data["question_type"].(string); ok {
					questionType = qt
				}
				if ans, ok := msg.Data["answers"].([]interface{}); ok {
					for _, a := range ans {
						if aStr, ok := a.(string); ok {
							answers = append(answers, aStr)
						}
					}
				}
			}

			// If no answers are provided from the server, use default permission answers
			if len(answers) == 0 && (msg.Event == "request_permission" || questionType == "permission") {
				answers = []string{"approve", "deny", "continue", "abort"}
			}

			m.permissionModal = newPermissionModal(msg.Message, m.windowWidth, m.windowHeight, questionType, answers...)
		} else {
			m.handleWSMessage(msg)
		}

		if m.done {
			return m, tea.Quit
		}
		return m, readWSMsg(m.wsMsg)

	case SendMessageResponseMsg:
		// Update session history from the server's response to the send message request
		m.sessionHistory.AppendMessage(ChatMessage{
			Role:      "assistant",
			Content:   msg.Response,
			Timestamp: time.Now(),
		})
		m.statusBar.SetConnection("Connected")
		m.state = StateIdle

	case SendMessageErrorMsg:
		m.statusBar.SetConnection("✗ " + msg.Message)
		m.sessionHistory.AppendMessage(ChatMessage{
			Role:      "system",
			Content:   msg.Message,
			Timestamp: time.Now(),
		})

	case wsMsgCheckMsg:
		return m, readWSMsg(m.wsMsg)

	case tea.KeyMsg:
		// Phase 3: help overlay dismissal (always handled first)
		if m.helpOverlay.IsShowing() {
			switch msg.String() {
			case "esc":
				m.helpOverlay.showing = false
				return m, nil
			case "enter":
				m.helpOverlay.showing = false
				return m, nil
			case "?":
				// Toggle between short and full help view
				m.helpOverlay.help.ShowAll = !m.helpOverlay.help.ShowAll
				return m, nil
			case "ctrl+h", "/":
				// Toggle help overlay
				m.helpOverlay.showing = false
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
				// Cancel the response - send 'cancelled' to the server
				m.permissionModal = nil
				m.state = StateIdle
				return m, sendUserResponseCmd(m, "cancelled")
			case "enter":
				// Submit the response via WebSocket user_response event
				response := m.permissionModal.GetResponse()
				m.permissionModal = nil
				m.state = StateIdle

				// Send the response to the server via the WebSocket connection
				return m, sendUserResponseCmd(m, response)
			}
			pm, cmd := m.permissionModal.Update(msg)
			if pmModal, ok := pm.(*permissionModal); ok {
				m.permissionModal = pmModal
			}
			return m, cmd
		}

		// Phase 3: credential modal response
		if m.state == StateWaitingForCredential && m.credentialModal != nil {
			switch msg.String() {
			case "esc", "q":
				// Cancel the credential request - send 'cancelled' to the server
				credRefID := m.credentialModal.credRefID
				m.credentialModal = nil
				m.state = StateIdle
				return m, sendCredentialResponseCmd(m, "", true, credRefID)
			case "enter":
				// Submit the credential response via WebSocket
				secret := m.credentialModal.GetResponse()
				credRefID := m.credentialModal.credRefID
				m.credentialModal = nil
				m.state = StateIdle

				// Send the credential response to the server via the WebSocket connection
				return m, sendCredentialResponseCmd(m, secret, false, credRefID)
			}
			cm, cmd := m.credentialModal.Update(msg)
			if cmModal, ok := cm.(*credentialModal); ok {
				m.credentialModal = cmModal
			}
			return m, cmd
		}

		// Phase 3: preview modal dismissal / interaction
		if m.previewModal != nil && m.previewModal.IsShowing() {
			switch msg.String() {
			case "esc", "q":
				// Close preview modal
				m.previewModal = nil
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
				// Append a message to the session history indicating the request was cancelled
				m.sessionHistory.AppendMessage(ChatMessage{
					Role:      "system",
					Content:   "[Request cancelled by user]",
					Timestamp: time.Now(),
				})
				return m, nil
			}
			// Allow quitting even when state is not Idle (e.g., StateCompressingSession, StateLoadingSessions)
			m.done = true
			return m, tea.Quit
		case "esc":
			// esc should never exit the application from the main view
			return m, nil
		case "tab":
			// Cycle focus between: 1) chat box (text input), 2) session history (viewport), 3) event history (event panel)
			var cmd tea.Cmd
			if m.chatBox.textInputFocused {
				// Current: chat box focused -> switch to session history focused
				m.chatBox.BlurTextInput()
				m.sessionHistory.Focus()
			} else if m.sessionHistory.focused {
				// Current: session history focused -> switch to event history focused
				m.sessionHistory.Blur()
				m.eventPanel.Focus()
			} else {
				// Current: event history focused -> switch to chat box focused
				m.eventPanel.Blur()
				cmd = m.chatBox.FocusTextInput()
			}
			return m, cmd

		case "enter":
			if m.state != StateIdle {
				m.statusBar.SetConnection("Working, please wait...")
				return m, nil
			}
			if m.sessionHistory.focused {
				// If session history viewport is focused, open preview for the selected message
				if m.sessionHistory.historySelectedIdx >= 0 && m.sessionHistory.historySelectedIdx < len(m.sessionHistory.messages) {
					msgToPreview := m.sessionHistory.messages[m.sessionHistory.historySelectedIdx]

					// Store the index of the previewed message
					m.lastPreviewedAssistantMsgIdx = m.sessionHistory.historySelectedIdx

					// Open preview modal for this message - use full window dimensions
					renderedContent := renderFullMarkdownPreview(msgToPreview.Content, m.windowWidth, m.windowHeight)
					m.previewModal = NewPreviewModal(renderedContent, m.windowWidth, m.windowHeight)
					return m, nil
				}
				return m, nil
			}
			input := m.chatBox.GetTextInputValue()
			if input == "" {
				return m, nil
			}
			m.sessionHistory.AppendMessage(ChatMessage{
				Role:      "user",
				Content:   input,
				Timestamp: time.Now(),
			})
			m.chatBox.SetTextInputValue("")
			m.statusBar.SetConnection("Sending")

			// Create a cancellable context for this request
			sendCtx, sendCancel := context.WithCancel(context.Background())
			m.sendCtx = sendCtx
			m.sendCancel = sendCancel
			m.state = StateSendingMessage

			return m, sendChatMessageCmd(m, sendCtx, m.sessionID, input)

		case "ctrl+l":
			m.sessionHistory.Clear()
			m.chatBox.Clear()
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
				m.chatBox.BlurTextInput()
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
		}

		// Forward all other keys to textinput when focused (arrows, backspace, etc.)
		if m.chatBox.textInputFocused {
			_, cmd := m.chatBox.Update(msg)
			return m, cmd
		}

		// Forward keys to session history viewport when it's focused
		if m.sessionHistory.focused {
			_, cmd := m.sessionHistory.Update(msg)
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
			m.sessionSwitcher = newSessionSwitcher(msg.items, msg.currentSessionID)
			m.state = StateShowingSessionSwitcher
			return m, nil
		}

		// Phase 3: forward unhandled messages to the active modal
		if m.state == StateWaitingForPermission && m.permissionModal != nil {
			pm, cmd := m.permissionModal.Update(msg)
			if pmModal, ok := pm.(*permissionModal); ok {
				m.permissionModal = pmModal
			}
			return m, cmd
		}
		if m.state == StateWaitingForCredential && m.credentialModal != nil {
			cm, cmd := m.credentialModal.Update(msg)
			if cmModal, ok := cm.(*credentialModal); ok {
				m.credentialModal = cmModal
			}
			return m, cmd
		}
		if m.previewModal != nil && m.previewModal.IsShowing() {
			pm, cmd := m.previewModal.Update(msg)
			if pmModal, ok := pm.(*PreviewModal); ok {
				m.previewModal = pmModal
			}
			return m, cmd
		}

		// Forward unhandled messages to the focused component
		if m.chatBox.textInputFocused {
			_, cmd := m.chatBox.Update(msg)
			return m, cmd
		}
		if m.sessionHistory.focused {
			_, cmd := m.sessionHistory.Update(msg)
			return m, cmd
		}
		if m.eventPanel.focused {
			_, cmd := m.eventPanel.Update(msg)
			return m, cmd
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
	case "session_connected":
		m.statusBar.SetConnection(fmt.Sprintf("✓ Session %s connected", client.ShortID(msg.SessionID)))
		m.eventPanel.AppendEvent("connection", fmt.Sprintf("session %s connected", msg.SessionID))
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
		// Update session ID from the message if available
		if msg.SessionID != "" {
			m.sessionID = msg.SessionID
		}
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

// renderLeftPanel renders the left panel: session history (70% height) + chat box (30% height)
func (m *Model) renderLeftPanel() string {
	// Session history viewport view
	viewportView := m.sessionHistory.historyViewport.View()

	// Chat box text input view
	chatBoxView := m.chatBox.textInput.View()

	// Join session history and chat box vertically
	return lipgloss.JoinVertical(lipgloss.Left, viewportView, chatBoxView)
}

// renderRightPanel renders the right panel: event history (70% height) + empty space (30% height)
func (m *Model) renderRightPanel() string {
	// Event history viewport view (without header)
	eventViewportView := m.eventPanel.ViewportView()

	// Empty space for help or help overlay
	// The empty space height is the same as the chat box height (30% of main content height)
	emptySpaceHeight := m.chatBox.height
	if emptySpaceHeight < 0 {
		emptySpaceHeight = 0
	}

	var emptySpaceOrHelp string
	if m.helpOverlay.IsShowing() {
		// Render help overlay in the 30% empty space
		helpView := m.helpOverlay.View()
		// Split help view into lines and limit to emptySpaceHeight lines
		helpLines := strings.Split(helpView, "\n")
		if len(helpLines) > emptySpaceHeight {
			helpLines = helpLines[:emptySpaceHeight]
		}
		emptySpaceOrHelp = strings.Join(helpLines, "\n")
	} else {
		// Empty space for help
		emptySpaceOrHelp = ""
		for i := 0; i < emptySpaceHeight; i++ {
			emptySpaceOrHelp += "\n"
		}
	}

	// Join event history and empty space/help vertically
	return lipgloss.JoinVertical(lipgloss.Left, eventViewportView, emptySpaceOrHelp)
}

// View renders the TUI layout.
func (m *Model) View() tea.View {
	var out string

	// Header (100% width): status bar
	out += m.statusBar.Render(m.workspaceName, m.sessionID, m.spinner.View()) + "\n"

	// Main content area: left (70% width) + right (30% width)
	leftPanelContent := m.renderLeftPanel()
	rightPanelContent := m.renderRightPanel()

	leftPanelWidth := int(float64(m.statusBar.width) * 0.7)
	if leftPanelWidth < 10 {
		leftPanelWidth = 10
	}
	rightPanelWidth := m.statusBar.width - leftPanelWidth
	if rightPanelWidth < 10 {
		rightPanelWidth = 10
		leftPanelWidth = m.statusBar.width - 10
	}

	out += lipgloss.JoinHorizontal(lipgloss.Left,
		lipgloss.NewStyle().Width(leftPanelWidth).Render(leftPanelContent),
		lipgloss.NewStyle().Width(rightPanelWidth).Render(rightPanelContent),
	)

	// Footer (100% width): empty for now
	// out += "\n"

	// Phase 3: session switcher modal on top (takes full width)
	if m.state == StateShowingSessionSwitcher {
		out = m.sessionSwitcher.showModal()
	}

	// Phase 3: permission modal on top (takes full width)
	if m.state == StateWaitingForPermission && m.permissionModal != nil {
		out = m.permissionModal.RenderString() + "\n"
	}

	// Phase 3: credential modal on top (takes full width)
	if m.state == StateWaitingForCredential && m.credentialModal != nil {
		out = m.credentialModal.RenderString() + "\n"
	}

	// Phase 3: preview modal on top (takes full width)
	if m.previewModal != nil && m.previewModal.IsShowing() {
		out = m.previewModal.RenderString() + "\n"
	}

	return tea.NewView(out)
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
