package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/norman/norman/pkg/agent"
	"github.com/norman/norman/pkg/budget"
	"github.com/norman/norman/pkg/logging"
	"github.com/norman/norman/pkg/protocol"
	"github.com/norman/norman/pkg/version"
)

// resolveSessionID resolves a session name or short UUID prefix to its full ID.
// Matches by full name match or first-8-char UUID prefix; also checks archived sessions.
func (s *server) resolveSessionID(ctx context.Context, input string) (string, error) {
	// Check active sessions
	sessions := s.store.ListSessions(ctx)
	for _, sess := range sessions {
		name, _ := sess["name"].(string)
		idStr, _ := sess["id"].(string)
		if name == input || strings.HasPrefix(idStr[:8], input[:8]) {
			return idStr, nil
		}
	}

	// Also check archived sessions (single objects or arrays)
	dir := filepath.Join(s.store.Base(), "sessions")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", fmt.Errorf("session %s not found", input)
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".archive.json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			continue
		}
		var items []map[string]interface{}
		if err := json.Unmarshal(data, &items); err != nil {
			continue
		}
		for _, sess := range items {
			name, _ := sess["name"].(string)
			idStr, _ := sess["id"].(string)
			if name == input || strings.HasPrefix(idStr[:8], input[:8]) {
				return idStr, nil
			}
		}
	}

	return "", fmt.Errorf("session %s not found", input)
}

// ListSessions returns all sessions.
func (s *server) ListSessions(c echo.Context) error {
	ctx := c.Request().Context()
	sessions := s.store.ListSessions(ctx)
	if len(sessions) == 0 {
		return c.JSON(http.StatusOK, []map[string]interface{}{})
	}
	return c.JSON(http.StatusOK, sessions)
}

// CreateSession creates a new session bound to a workspace.
func (s *server) CreateSession(c echo.Context) error {
	var req protocol.SessionCreateRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request body"})
	}

	// A session must have a non-empty workspace_id — no derivation from index.
	if req.WorkspaceId == "" {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "workspace_id is required"})
	}

	clientType := "custom"
	if req.ClientType != nil {
		clientType = string(*req.ClientType)
	}

	// Enforce max_active_sessions limit per workspace.
	maxActive := s.cfg.System.MaxActiveSessions
	if maxActive > 0 {
		ctx := c.Request().Context()
		activeCount := 0
		for _, sessMap := range s.store.ListSessions(ctx) {
			if status, ok := sessMap["status"].(string); ok && status == string(protocol.SessionStatusActive) {
				activeCount++
			}
		}
		if activeCount >= maxActive {
			return c.JSON(http.StatusConflict, map[string]string{
				"error": fmt.Sprintf("max_active_sessions (%d) reached for workspace %s", maxActive, req.WorkspaceId),
			})
		}
	}

	session, err := s.createSessionInternal(req.WorkspaceId, clientType)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}

	// Ensure the session is registered in the workspace manager's session map.
	sid := session.Id.String()
	_, err = s.workspaceManager.LoadSession(c.Request().Context(), req.WorkspaceId, sid)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": fmt.Sprintf("failed to get or create session: %v", err)})
	}

	// Mark the session as active.
	s.workspaceManager.UpdateActivity(c.Request().Context(), sid)
	s.loop.MarkActive(c.Request().Context(), req.WorkspaceId)

	s.wsHub.BroadcastSession(session.Id.String(), protocol.WebSocketEvent{
		Event:   protocol.SessionEvent,
		Message: strPtr("Session created for workspace " + req.WorkspaceId),
	})

	return c.JSON(http.StatusCreated, session)
}

// ArchiveTask archives a task's data for long-term storage.
func (s *server) ArchiveTask(c echo.Context) error {
	var req protocol.ArchiveTaskRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request body"})
	}

	taskData, err := s.store.LoadTask(req.TaskId)
	if err != nil {
		return c.JSON(http.StatusNotFound, map[string]string{"error": "task not found: " + req.TaskId})
	}

	sessions := []interface{}{taskData}
	ctx := c.Request().Context()
	if err := s.store.ArchiveSession(ctx, req.TaskId, sessions); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}

	s.wsHub.BroadcastEvent(protocol.WebSocketEvent{
		Event:   protocol.SessionCompressed,
		TaskId:  &req.TaskId,
		Message: strPtr("Session archived for task " + req.TaskId),
	})

	return c.NoContent(http.StatusNoContent)
}

// ArchiveSessionByID archives a session by its ID.
func (s *server) ArchiveSessionByID(c echo.Context, id string) error {
	sessionData, err := s.store.LoadSession(id)
	if err != nil {
		return c.JSON(http.StatusNotFound, map[string]string{"error": "session not found: " + id})
	}

	sessions := []interface{}{sessionData}
	ctx := c.Request().Context()
	if err := s.store.ArchiveSession(ctx, id, sessions); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}

	s.wsHub.BroadcastEvent(protocol.WebSocketEvent{
		Event:     protocol.SessionCompressed,
		SessionId: &id,
		Message:   strPtr("Session archived: " + id),
	})

	return c.NoContent(http.StatusNoContent)
}

// CompressSession compresses a session's conversation history.
func (s *server) CompressSession(c echo.Context, id string, params protocol.CompressSessionParams) error {
	// Resolve session ID (short UUID prefix or full name) to actual session ID
	resolvedID, err := s.resolveSessionID(c.Request().Context(), id)
	if err != nil {
		return c.JSON(http.StatusNotFound, map[string]string{"error": "session not found: " + id})
	}

	// Load turns from JSONL file on disk
	turns, err := s.store.LoadSessionTurns(resolvedID)
	if err != nil {
		return c.JSON(http.StatusNotFound, map[string]string{"error": "failed to load session turns: " + err.Error()})
	}

	// Convert turns to budget.Turn format
	var budgetTurns []budget.Turn
	for _, turn := range turns {
		role, _ := turn["role"].(string)
		content, _ := turn["content"].(string)
		tokens := 0
		if t, ok := turn["tokens"].(int); ok {
			tokens = t
		} else if t, ok := turn["tokens"].(float64); ok {
			tokens = int(t)
		}

		pinned := false
		if p, ok := turn["pinned"].(bool); ok {
			pinned = p
		}

		createdAt := time.Now()
		if t, ok := turn["created_at"].(string); ok {
			if ct, err := time.Parse(time.RFC3339, t); err == nil {
				createdAt = ct
			}
		}

		budgetTurns = append(budgetTurns, budget.Turn{
			Role:      role,
			Content:   content,
			Tokens:    tokens,
			Pinned:    pinned,
			CreatedAt: createdAt,
		})
	}

	// Create session state
	budgetConfig := budget.NewBudgetConfig(128000) // default max tokens
	sessionState := budget.NewSessionState(budgetConfig)
	sessionState.Turns = budgetTurns
	sessionState.TokenCount = budget.CountTokensFromTurns(budgetTurns)

	// Create compressor with LLM client adapter
	if s.loop == nil || s.loop.GetLLMClient() == nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "LLM client not available for compression"})
	}

	adapter := agent.NewLLMClientAdapter(s.loop.GetLLMClient())
	compressor := budget.NewCompressor(adapter, budgetConfig)

	// Perform compression
	aggressive := params.Aggressive != nil && *params.Aggressive
	ctx := c.Request().Context()
	result, err := compressor.Summarize(ctx, sessionState, aggressive)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "compression failed: " + err.Error()})
	}

	// Save compressed turns back to the store
	for _, t := range sessionState.Turns {
		turn := map[string]interface{}{
			"role":    t.Role,
			"content": t.Content,
			"tokens":  t.Tokens,
			"pinned":  t.Pinned,
		}
		if !t.CreatedAt.IsZero() {
			turn["created_at"] = t.CreatedAt.Format(time.RFC3339)
		}
		if err := s.store.PersistSessionTurn(c.Request().Context(), resolvedID, turn); err != nil {
			logging.Warn(c.Request().Context(), "warn: failed to persist compressed turn for session", slog.String("session_id", resolvedID), slog.Any("error", err))
		}
	}

	// Broadcast compression event
	s.wsHub.BroadcastEvent(protocol.WebSocketEvent{
		Event:     protocol.SessionCompressed,
		SessionId: &resolvedID,
		Message:   strPtr(fmt.Sprintf("Session compressed: %d turns → %d kept, saved ~%d tokens", result.CompressedCount, result.KeptCount, result.TokensSaved)),
	})

	// Return compression result
	compressedCount := result.CompressedCount
	keptCount := result.KeptCount
	tokensSaved := result.TokensSaved
	summary := result.Summary

	return c.JSON(http.StatusOK, protocol.CompressionResult{
		CompressedCount: &compressedCount,
		KeptCount:       &keptCount,
		Summary:         &summary,
		TokensSaved:     &tokensSaved,
	})
}

// GetSession returns session data by ID.
func (s *server) GetSession(c echo.Context, id string) error {
	data, err := s.store.LoadSession(id)
	if err != nil {
		return c.JSON(http.StatusNotFound, map[string]string{"error": err.Error()})
	}
	return c.JSON(http.StatusOK, data)
}

// SendMessage handles POST /api/sessions/{id}/messages — the chat-first interface.
func (s *server) SendMessage(c echo.Context, id string) error {
	var req protocol.SendMessageRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request body"})
	}

	if req.Message == "" {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "message is required"})
	}

	ctx := c.Request().Context()

	// Debug: verify trace context is present
	if tc := logging.TraceContextFrom(ctx); tc == nil {
		logging.Warn(ctx, "warn: trace context is missing from request context")
	} else {
		logging.Debug(ctx, "debug: trace context present")
	}

	// Use SendMessage to pass the provider override and new control parameters into the task.
	toolChoiceStr := ""
	if req.ToolChoice != nil {
		toolChoiceStr = string(*req.ToolChoice)
	}
	toolChoicePtr := &toolChoiceStr

	resp, err := s.loop.SendMessage(ctx, id, req.Message, req.Provider,
		toolChoicePtr, req.Tools, req.ExcludeTools, req.Skills, req.ExcludeSkills, req.Model, req.Temperature, req.MaxTokens,
		req.StopSequences, req.PresencePenalty, req.FrequencyPenalty, req.MaxTurns)
	if err != nil {
		errMsg := err.Error()
		// Check if the error is due to context cancellation (client closed request)
		if strings.Contains(errMsg, "context canceled") || strings.Contains(errMsg, "context is canceled") {
			return c.JSON(499, map[string]string{"error": "request cancelled by client"})
		}
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": errMsg})
	}

	// Persist the final assistant turn to disk (the loop already persists the user turn
	// chronologically at the start of processChatMessage, so no duplicate user persistence here).
	if resp.Response != "" {
		turn := map[string]interface{}{
			"role":    "assistant",
			"content": resp.Response,
		}
		if resp.TokenUsage != nil {
			turn["token_usage"] = map[string]interface{}{
				"prompt_tokens":     resp.TokenUsage.PromptTokens,
				"completion_tokens": resp.TokenUsage.CompletionTokens,
				"total_tokens":      resp.TokenUsage.TotalTokens,
				"cached_tokens":     resp.TokenUsage.CachedTokens,
			}
		}
		// Add provider from LLM client's ProviderMetadata
		if s.loop != nil {
			providerInfo := s.loop.ProviderInfo()
			if providerInfo.Name != "" {
				turn["provider"] = providerInfo.Name
			}
		}
		if err := s.store.PersistSessionTurn(ctx, id, turn); err != nil {
			logging.Warn(ctx, "warn: failed to persist assistant turn for session", slog.String("session_id", id), slog.Any("error", err))
		}
	}

	// Update last activity timestamp for the session
	s.workspaceManager.UpdateActivity(ctx, id)

	return c.JSON(http.StatusOK, resp)
}

// HealthCheck returns service health with scheduler status and server version.
func (s *server) HealthCheck(c echo.Context) error {
	count, lastTick := s.scheduler.Status()
	resp := map[string]interface{}{
		"status":         string(protocol.Healthy),
		"uptime_seconds": int(time.Since(s.startTime).Seconds()),
		"scheduler": map[string]interface{}{
			"registered_tasks": count,
			"last_tick":        lastTick.Format(time.RFC3339),
		},
		"version":    version.Version,
		"build_date": version.Date,
	}
	return c.JSON(http.StatusOK, resp)
}

// DeleteSession removes a session file from disk.
func (s *server) DeleteSession(c echo.Context, id string) error {
	// Resolve session ID (short UUID prefix or full name) to actual session ID
	resolvedID, err := s.resolveSessionID(c.Request().Context(), id)
	if err != nil {
		return c.JSON(http.StatusNotFound, map[string]string{"error": err.Error()})
	}

	// Delegate session deletion to the store
	ctx := c.Request().Context()
	if err := s.store.DeleteSession(ctx, resolvedID); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}

	s.wsHub.BroadcastEvent(protocol.WebSocketEvent{
		Event:   protocol.SessionEvent,
		Message: strPtr("Session " + resolvedID[:8] + " closed"),
	})

	// Check if this was the last session for its workspace and mark idle
	s.checkWorkspaceIdle(c.Request().Context(), resolvedID)

	return c.NoContent(http.StatusOK)
}

// checkWorkspaceIdle determines if a deleted session was the last one for its workspace.
func (s *server) checkWorkspaceIdle(ctx context.Context, sessionID string) {
	// Look up the session's workspace
	var workspaceID string
	for _, ws := range s.workspaces {
		if ws.Id != nil && ws.Id.String() == sessionID {
			if ws.Name != nil && *ws.Name != "" {
				workspaceID = *ws.Name
			} else {
				workspaceID = ws.Id.String()
			}
			break
		}
	}

	if workspaceID == "" {
		data, err := s.store.LoadSession(sessionID)
		if err == nil {
			if wid, ok := data["workspace_id"].(string); ok && wid != "" {
				workspaceID = wid
			}
		}
	}

	if workspaceID == "" {
		return
	}

	// Check if any other sessions exist for this workspace
	s.mu.Lock()
	hasOther := false
	for _, ws := range s.workspaces {
		if ws.Id != nil && ws.Id.String() != sessionID {
			// Quick check: if workspace ID matches, there are other sessions
			if ws.Name != nil && *ws.Name == workspaceID {
				hasOther = true
				break
			}
		}
	}
	s.mu.Unlock()

	if !hasOther {
		s.loop.MarkIdle(ctx, workspaceID)
	}
}

func (s *server) SessionHistory(c echo.Context, id string, params protocol.SessionHistoryParams) error {
	limit := 10 // default
	if q := c.QueryParam("limit"); q != "" {
		_, _ = fmt.Sscanf(q, "%d", &limit)
	}

	// Resolve alias (short UUID prefix or full name) to actual session ID
	resolvedID, err := s.resolveSessionID(c.Request().Context(), id)
	if err != nil {
		return c.JSON(http.StatusNotFound, map[string]string{"error": err.Error()})
	}

	// Load turns from JSONL file on disk
	turns, err := s.store.LoadSessionTurns(resolvedID)
	if err != nil {
		return c.JSON(http.StatusNotFound, map[string]string{"error": err.Error()})
	}

	start := 0
	if len(turns) > limit {
		start = len(turns) - limit
	}

	result := turns[start:]
	return c.JSON(http.StatusOK, result)
}

// createSessionInternal creates a new session bound to a workspace.
func (s *server) createSessionInternal(workspaceID string, clientType string) (*protocol.Session, error) {
	id := uuid.New()
	now := time.Now()
	status := protocol.SessionStatusActive
	sessionName := id.String()[:8] + "-session"
	session := &protocol.Session{
		Id:            &id,
		Name:          strPtr(sessionName),
		WorkspaceId:   strPtr(workspaceID),
		SessionStatus: &status,
		CreatedAt:     &now,
	}

	_ = s.store.SaveSession(id.String(), map[string]interface{}{
		"id":           id.String(),
		"name":         sessionName,
		"workspace_id": workspaceID,
		"client_type":  clientType,
		"status":       string(protocol.SessionStatusActive),
		"created_at":   now.Format(time.RFC3339),
	})

	s.wsHub.BroadcastSession(id.String(), protocol.WebSocketEvent{
		Event:   protocol.SessionEvent,
		Message: strPtr("Session created for workspace " + workspaceID),
	})

	return session, nil
}

// idleCleanupLoop periodically scans sessions and deletes those that have been
// inactive for longer than the given timeout. Runs in a background goroutine.
func (s *server) idleCleanupLoop(timeout time.Duration) {
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()

	ctx := context.Background()
	for range ticker.C {
		sessions := s.store.ListSessions(ctx)

		now := time.Now()
		for _, sessMap := range sessions {
			updatedAtStr, ok := sessMap["updated_at"].(string)
			if !ok {
				continue
			}
			updatedAt, err := time.Parse(time.RFC3339, updatedAtStr)
			if err != nil {
				logging.Error(ctx, "idle cleanup: bad updated_at in session file", slog.Any("error", err))
				continue
			}

			if now.Sub(updatedAt) > timeout {
				sessionID, _ := sessMap["id"].(string)
				logging.Info(ctx, "idle cleanup: deleting session", slog.String("session_id", sessionID[:8]), slog.Duration("inactive_for", now.Sub(updatedAt).Round(time.Minute)))
				if err := s.store.DeleteSession(ctx, sessionID); err != nil {
					logging.Error(ctx, "idle cleanup: failed to delete session", slog.String("session_id", sessionID), slog.Any("error", err))
				} else {
					s.wsHub.BroadcastEvent(protocol.WebSocketEvent{
						Event:   protocol.SessionEvent,
						Message: strPtr("Session " + sessionID[:8] + " auto-closed (idle timeout)"),
					})
				}
			}
		}
	}
}
