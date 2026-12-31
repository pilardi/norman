package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/gorilla/websocket"
	"github.com/norman/norman/pkg/client"
	"github.com/norman/norman/pkg/protocol"
)

// WSMessageEvent represents a parsed WebSocket event message.
type WSMessageEvent struct {
	Event     string                 `json:"event"`
	Message   string                 `json:"message,omitempty"`
	SessionID string                 `json:"session_id,omitempty"`
	TaskID    string                 `json:"task_id,omitempty"`
	Step      int                    `json:"step,omitempty"`
	Data      map[string]interface{} `json:"data,omitempty"`
}

// startWebSocket connects to the server's WebSocket endpoint and streams events
// back via the model's wsMsg channel. It runs as a long-lived goroutine.
func startWebSocket(model *Model) tea.Cmd {
	return func() tea.Msg {
		// Build the WebSocket URL directly
		baseURL := client.ServerURL()

		// Convert http/https to ws/wss
		wsURL := baseURL
		if strings.HasPrefix(wsURL, "http://") {
			wsURL = "ws://" + wsURL[len("http://"):]
		} else if strings.HasPrefix(wsURL, "https://") {
			wsURL = "wss://" + wsURL[len("https://"):]
		}

		// Ensure the path is /ws and include the session_id query parameter
		if !strings.HasSuffix(wsURL, "/ws") {
			wsURL = wsURL + "/ws"
		}
		wsURL = wsURL + "?session_id=" + model.sessionID

		// Connect to the WebSocket directly
		conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
		if err != nil {
			return WSMessageEvent{Event: "error", Message: fmt.Sprintf("WebSocket dial failed: %v", err)}
		}

		// Store connection reference on model so we can close and reconnect.
		model.wsConn = conn

		// Start a goroutine that continuously reads messages and sends them
		// back via the model's wsMsg channel. The connection stays open
		// until an error occurs.
		go func() {
			defer func() { _ = conn.Close(); model.wsConn = nil }()
			for {
				_, msg, err := conn.ReadMessage()
				if err != nil {
					model.wsMsg <- WSMessageEvent{Event: "connection_error", Message: fmt.Sprintf("Connection closed: %v", err)}
					return
				}

				var event map[string]interface{}
				if err := json.Unmarshal(msg, &event); err != nil {
					// Emit a parse error event so it's visible in the events panel
					select {
					case model.wsMsg <- WSMessageEvent{Event: "websocket_parse_error", Message: fmt.Sprintf("Failed to parse websocket message: %s, error: %v", string(msg), err)}:
					default:
					}
					continue
				}

				wsEvt := WSMessageEvent{}
				if ev, ok := event["event"].(string); ok {
					wsEvt.Event = ev
				}
				if msg, ok := event["message"].(string); ok {
					wsEvt.Message = msg
				}
				if sid, ok := event["session_id"].(string); ok {
					wsEvt.SessionID = sid
				}
				if tid, ok := event["task_id"].(string); ok {
					wsEvt.TaskID = tid
				}
				if step, ok := event["step"].(float64); ok {
					wsEvt.Step = int(step)
				}

				// Parse rich_output.structured_data if present
				if richOutput, ok := event["rich_output"].(map[string]interface{}); ok {
					if structuredData, ok := richOutput["structured_data"].(map[string]interface{}); ok {
						wsEvt.Data = structuredData
					}
				}

				// Non-blocking send to avoid goroutine blocking if channel is full.
				select {
				case model.wsMsg <- wsEvt:
				default:
					// Channel full — drop message to avoid blocking.
				}
			}
		}()

		return nil // No immediate message; connection is now streaming.
	}
}

// loadSessionHistory fetches the conversation history for a session and appends
// the messages to the chat panel.
func loadSessionHistory(model *Model, sessionID string) {
	c, err := client.GetProtocolClient()
	if err != nil {
		return
	}

	params := &protocol.SessionHistoryParams{
		Limit: client.IntPtr(50), // Load up to 50 recent messages
	}

	rsp, err := c.SessionHistory(context.Background(), sessionID, params)
	if err != nil {
		return
	}

	parsed, err := protocol.ParseSessionHistoryResponse(rsp)
	if err != nil {
		return
	}

	turns := parsed.GetJSON200()
	if turns == nil {
		return
	}

	// Clear existing messages before loading history
	model.sessionHistory.Clear()
	model.eventPanel.ClearEvents()

	for _, t := range *turns {
		role := ""
		if t.Role != nil {
			role = string(*t.Role)
		}
		content := client.StrVal(t.Content)
		ts := time.Time{}
		if t.Timestamp != nil {
			ts = *t.Timestamp
		}

		if role != "" && content != "" {
			model.sessionHistory.AppendMessage(ChatMessage{
				Role:      role,
				Content:   content,
				Timestamp: ts,
			})
		}
	}

	// Signal Update to re-render by sending a chat_updated event (non-blocking).
	select {
	case model.wsMsg <- WSMessageEvent{Event: "chat_updated"}:
	default:
	}
}

// SendMessageResponseMsg is returned by sendChatMessageCmd when the server responds successfully to the send message request.
// This is NOT a websocket event; it's the HTTP/RPC response to the send message request.
type SendMessageResponseMsg struct {
	Response string
}

// SendMessageErrorMsg is returned by sendChatMessageCmd when there's an error sending the message.
type SendMessageErrorMsg struct {
	Message string
}

// sendChatMessageCmd returns a tea.Cmd that sends a chat message to the current session via HTTP POST.
// The command returns SendMessageResponseMsg or SendMessageErrorMsg messages that are sent to the Bubble Tea message queue
// for proper UI updates. The session history is updated ONLY from these responses, never from websocket events.
func sendChatMessageCmd(model *Model, ctx context.Context, sessionID, message string) tea.Cmd {
	return func() tea.Msg {
		c, err := client.GetProtocolClient()
		if err != nil {
			return SendMessageErrorMsg{Message: fmt.Sprintf("failed to create client: %v", err)}
		}

		body := protocol.SendMessageRequest{
			Message:  message,
			Provider: client.StrPtr(model.provider),
		}

		msgRsp, err := c.SendMessage(ctx, sessionID, body)
		if err != nil {
			// Check for context cancellation
			if strings.Contains(err.Error(), "context canceled") || strings.Contains(err.Error(), "context deadline exceeded") {
				// Context was canceled by the user (Ctrl+C). The ctrl+c handler in model.go already appended
				// the "[Request cancelled by user]" message to the chat panel and reset the state.
				// Just reset the state and return without sending an error event that would set m.done = true.
				return nil
			}
			return SendMessageErrorMsg{Message: fmt.Sprintf("send message to session %s: %v", client.ShortID(sessionID), err)}
		}

		parsedMsg, err := protocol.ParseSendMessageResponse(msgRsp)
		if err != nil {
			return SendMessageErrorMsg{Message: fmt.Sprintf("Error parsing message response: %v", err)}
		}

		result := parsedMsg.GetJSON200()
		if result != nil && result.Response != nil {
			// Return the response to update the session history
			return SendMessageResponseMsg{
				Response: *result.Response,
			}
		}

		// Non-200 response: send error body via channel so user sees what went wrong.
		bodyBytes := string(parsedMsg.GetBody())
		if bodyBytes == "" {
			bodyBytes = parsedMsg.Status()
		}
		var errResp map[string]any
		if json.Unmarshal([]byte(bodyBytes), &errResp) == nil {
			if e, ok := errResp["error"].(string); ok {
				bodyBytes = e
			}
		}
		return SendMessageErrorMsg{Message: fmt.Sprintf("message failed (status %d): %s", parsedMsg.StatusCode(), bodyBytes)}
	}
}

// sendUserResponseCmd returns a tea.Cmd that sends a user response via the WebSocket connection.
func sendUserResponseCmd(model *Model, response string) tea.Cmd {
	return func() tea.Msg {
		if model.wsConn != nil {
			responseEvent := map[string]interface{}{
				"event":   "user_response",
				"message": response,
			}
			data, err := json.Marshal(responseEvent)
			if err == nil {
				_ = model.wsConn.WriteMessage(websocket.TextMessage, data)
			}
		}
		return nil
	}
}

// sendCredentialResponseCmd returns a tea.Cmd that sends a credential response via the WebSocket connection.
// If isCancelled is true, it sends a cancellation event without the secret.
func sendCredentialResponseCmd(model *Model, secret string, isCancelled bool, credRefID string) tea.Cmd {
	return func() tea.Msg {
		if model.wsConn != nil {
			var responseEvent map[string]interface{}
			if isCancelled {
				responseEvent = map[string]interface{}{
					"event":       "credential_response",
					"cred_ref_id": credRefID,
					"cancelled":   true,
				}
			} else {
				responseEvent = map[string]interface{}{
					"event":       "credential_response",
					"cred_ref_id": credRefID,
					"secret":      secret,
				}
			}
			data, err := json.Marshal(responseEvent)
			if err == nil {
				_ = model.wsConn.WriteMessage(websocket.TextMessage, data)
			}
		}
		return nil
	}
}
