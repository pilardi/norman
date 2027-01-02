package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/labstack/echo/v4"
	"github.com/norman/norman/pkg/logging"
	"github.com/norman/norman/pkg/protocol"
)

// WSHub manages WebSocket connections and broadcasts events to clients.
type WSHub struct {
	mu             sync.RWMutex
	clients        map[*websocket.Conn]struct{}            // global clients (no session filter)
	sessionClients map[string]map[*websocket.Conn]struct{} // per-session client maps
	broadcast      chan []byte
	// responseChannels stores registered channels keyed by request ID.
	// Used for blocking AskUser/request_permission calls waiting on user input.
	responseChannels map[string]chan string
	// sessionResponseChannels stores registered channels keyed by session ID.
	// Used for blocking AskUser/request_permission calls waiting on user input per session.
	sessionResponseChannels map[string]chan string

	// granularClients tracks clients subscribed to scope=events (granular task-level events).
	granularClients map[*websocket.Conn]struct{}

	// connWriteMu is a map of connection to a write lock to serialize writes per connection.
	connWriteMu sync.Map // map[*websocket.Conn]*sync.Mutex
}

// NewWSHub creates a new WebSocket hub.
func NewWSHub() *WSHub {
	return &WSHub{
		clients:                 make(map[*websocket.Conn]struct{}),
		sessionClients:          make(map[string]map[*websocket.Conn]struct{}),
		broadcast:               make(chan []byte, 256),
		responseChannels:        make(map[string]chan string),
		sessionResponseChannels: make(map[string]chan string),
	}
}

// Run starts the hub's write loop.
func (h *WSHub) Run() {
	h.writeLoop()
}

// Broadcast sends a message to all connected clients.
func (h *WSHub) Broadcast(msg []byte) {
	select {
	case h.broadcast <- msg:
	default:
		logging.Error(context.Background(), "ws broadcast buffer full, dropping message")
	}
}

// BroadcastEvent sends a structured WebSocketEvent to all connected clients.
func (h *WSHub) BroadcastEvent(event protocol.WebSocketEvent) {
	data, err := json.Marshal(event)
	if err != nil {
		logging.Error(context.Background(), "ws marshal error: %v", err)
		return
	}
	h.Broadcast(data)
}

// BroadcastSession sends a WebSocketEvent only to clients subscribed to the given session_id.
func (h *WSHub) BroadcastSession(sessionID string, event protocol.WebSocketEvent) {
	data, err := json.Marshal(event)
	if err != nil {
		logging.Error(context.Background(), "ws marshal error: %v", err)
		return
	}
	h.mu.RLock()
	subs := h.sessionClients[sessionID]
	for c := range subs {
		wmu, _ := h.connWriteMu.Load(c)
		mu := wmu.(*sync.Mutex)
		mu.Lock()
		if err := c.WriteMessage(websocket.TextMessage, data); err != nil {
			logging.Error(context.Background(), "ws session write error for %s: %v", sessionID[:8], err)
		}
		mu.Unlock()
	}
	h.mu.RUnlock()
}

// Add registers a WebSocket connection with an optional session_id and scope.
// If scope is "events", the client subscribes to granular task-level events.
func (h *WSHub) Add(c *websocket.Conn, sessionID string, scope string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.clients[c] = struct{}{}
	if sessionID != "" {
		if h.sessionClients[sessionID] == nil {
			h.sessionClients[sessionID] = make(map[*websocket.Conn]struct{})
		}
		h.sessionClients[sessionID][c] = struct{}{}
	}
	if scope == "events" {
		h.granularClients[c] = struct{}{}
	}
	// Ensure write lock exists for this connection
	_, _ = h.connWriteMu.LoadOrStore(c, &sync.Mutex{})
}

// Remove unregisters a WebSocket connection from all pools.
func (h *WSHub) Remove(c *websocket.Conn) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.clients, c)
	for _, subs := range h.sessionClients {
		delete(subs, c)
	}
	delete(h.granularClients, c)
}

// BroadcastGranular sends a granular event only to clients subscribed with scope=events.
func (h *WSHub) BroadcastGranular(event protocol.WebSocketEventEvent, taskID, sessionID, message string) {
	data, err := json.Marshal(protocol.WebSocketEvent{
		Event:     event,
		TaskId:    &taskID,
		SessionId: &sessionID,
		Message:   strPtr(message),
	})
	if err != nil {
		logging.Error(context.Background(), "ws granular marshal error: %v", err)
		return
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	for c := range h.granularClients {
		wmu, _ := h.connWriteMu.Load(c)
		mu := wmu.(*sync.Mutex)
		mu.Lock()
		if err := c.WriteMessage(websocket.TextMessage, data); err != nil {
			logging.Error(context.Background(), "ws granular write error: %v", err)
		}
		mu.Unlock()
	}
}

// BroadcastMessage routes a plain text message to all registered response channels.
// This is used by the WS client-side handler to deliver user_response messages
// to blocking callers like AskUserBlocking.
func (h *WSHub) BroadcastMessage(msg string) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, ch := range h.responseChannels {
		select {
		case ch <- msg:
		default:
			// channel full or closed — skip
		}
	}
}

// BroadcastSessionMessage routes a plain text message to the registered session response channel for a specific session.
func (h *WSHub) BroadcastSessionMessage(sessionID string, msg string) {
	h.mu.RLock()
	ch, ok := h.sessionResponseChannels[sessionID]
	h.mu.RUnlock()
	if !ok {
		return
	}
	select {
	case ch <- msg:
	default:
		// channel full or closed — skip
	}
}

// RegisterResponseChannel creates a response channel for blocking calls (e.g. AskUser).
// Returns the channel and a unique request ID. The caller should close the channel
// when done to avoid goroutine leaks.
func (h *WSHub) RegisterResponseChannel() (string, chan string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	id := fmt.Sprintf("resp_%d", time.Now().UnixNano())
	ch := make(chan string, 1)
	h.responseChannels[id] = ch
	return id, ch
}

// SendResponse routes a typed message to the registered response channel.
// Returns true if the channel was found and message sent.
func (h *WSHub) SendResponse(id string, message string) bool {
	h.mu.Lock()
	ch, ok := h.responseChannels[id]
	h.mu.Unlock()
	if !ok {
		return false
	}
	select {
	case ch <- message:
		return true
	default:
		return false // channel full or closed
	}
}

// RegisterSessionResponseChannel creates a response channel for blocking calls (e.g. AskUser) scoped to a specific session.
// Returns the response channel for the given session ID.
func (h *WSHub) RegisterSessionResponseChannel(sessionID string) chan string {
	h.mu.Lock()
	defer h.mu.Unlock()
	ch := make(chan string, 1)
	h.sessionResponseChannels[sessionID] = ch
	return ch
}

// GetSessionResponseChannel returns the response channel for a given session ID.
func (h *WSHub) GetSessionResponseChannel(sessionID string) (chan string, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	ch, ok := h.sessionResponseChannels[sessionID]
	return ch, ok
}

// RemoveSessionResponseChannel removes the response channel for a given session ID.
func (h *WSHub) RemoveSessionResponseChannel(sessionID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.sessionResponseChannels, sessionID)
}

func (h *WSHub) writeLoop() {
	for msg := range h.broadcast {
		h.mu.RLock()
		for c := range h.clients {
			wmu, _ := h.connWriteMu.Load(c)
			mu := wmu.(*sync.Mutex)
			mu.Lock()
			if err := c.WriteMessage(websocket.TextMessage, msg); err != nil {
				logging.Error(context.Background(), "ws write error: %v", err)
			}
			mu.Unlock()
		}
		h.mu.RUnlock()
	}
}

// ConnectWebSocket handles WebSocket connections for real-time push events.
func (s *server) ConnectWebSocket(c echo.Context, params protocol.ConnectWebSocketParams) error {
	conn, err := (&websocket.Upgrader{}).Upgrade(c.Response().Writer, c.Request(), nil)
	if err != nil {
		return err
	}

	// Determine scope: "events" for granular task-level events, "session" (default) for coarse notifications.
	scope := c.QueryParam("scope")
	if scope == "" {
		scope = "session"
	}

	s.wsHub.Add(conn, params.SessionId, scope)
	defer s.wsHub.Remove(conn)

	sessionID := params.SessionId

	// Emit session_connected event to the client
	s.wsHub.BroadcastSession(sessionID, protocol.WebSocketEvent{
		Event:     protocol.SessionConnected,
		SessionId: &sessionID,
		Message:   strPtr(fmt.Sprintf("session %s connected", sessionID)),
	})

	for {
		_, msg, err := conn.ReadMessage()
		if err != nil {
			return nil // client disconnected
		}

		// Parse incoming message to check for event types
		var eventMap map[string]interface{}
		if err := json.Unmarshal(msg, &eventMap); err == nil {
			if evStr, ok := eventMap["event"].(string); ok {
				ev := protocol.WebSocketEventEvent(evStr)
				switch ev {
				case protocol.UserResponse:
					if msgStr, ok := eventMap["message"].(string); ok {
						// Route user_response to the session response channel
						s.wsHub.BroadcastSessionMessage(sessionID, msgStr)
					}
				case protocol.CredentialResponse:
					// Handle credential response
					credRefID, _ := eventMap["cred_ref_id"].(string)
					if credRefID == "" {
						continue
					}

					// Resolve workspace from session ID
					workspaceID := s.loop.ResolveWorkspace(sessionID)

					// Check if cancelled
					if cancelled, ok := eventMap["cancelled"].(bool); ok && cancelled {
						// Handle cancellation: remove the credential entry
						_ = s.loop.CredentialStore().CancelCredential(context.Background(), workspaceID, credRefID)
						continue
					}

					// Handle secret
					secret, _ := eventMap["secret"].(string)
					if secret != "" {
						// Set the secret in the credential store
						_ = s.loop.CredentialStore().SetSecret(context.Background(), workspaceID, credRefID, secret)
					}
				default:
					if !ev.Valid() {
						logging.Warn(context.Background(), "ws: unrecognized event type", slog.String("event", evStr))
					}
				}
			}
		}
	}
}
