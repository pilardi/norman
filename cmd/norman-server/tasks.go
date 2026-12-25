package main

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/norman/norman/pkg/logging"
	"github.com/norman/norman/pkg/protocol"
	"github.com/norman/norman/pkg/scheduler"
)

// ListTasks returns tasks filtered by optional status.
func (s *server) ListTasks(c echo.Context, params protocol.ListTasksParams) error {
	tasks, err := s.store.ListTasks()
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}

	if params.Status != nil && *params.Status != "" {
		filtered := make([]map[string]interface{}, 0)
		statusStr := string(*params.Status)
		for _, t := range tasks {
			if s, ok := t["status"].(string); ok && s == statusStr {
				filtered = append(filtered, t)
			}
		}
		tasks = filtered
	}

	return c.JSON(http.StatusOK, tasks)
}

// CreateTask submits a new task to the agent loop.
func (s *server) CreateTask(c echo.Context) error {
	var req protocol.TaskCreateRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request body"})
	}

	if req.SessionId == "" {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "session_id is required"})
	}
	sessionID := req.SessionId

	if _, err := s.store.GetSession(sessionID); err != nil {
		return c.JSON(http.StatusNotFound, map[string]string{"error": fmt.Sprintf("session %s not found", sessionID)})
	}

	prompt := ""
	if req.Prompt != nil {
		prompt = *req.Prompt
	}
	workspaceID := req.WorkspaceId

	task, err := s.loop.Submit(c.Request().Context(), prompt, workspaceID, sessionID)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}

	return c.JSON(http.StatusCreated, map[string]interface{}{
		"id":           task.ID,
		"status":       string(task.Status),
		"prompt":       task.Prompt,
		"workspace_id": task.Workspace,
		"session_id":   sessionID,
	})
}

// ListScheduledTasks returns all scheduled tasks.
func (s *server) ListScheduledTasks(c echo.Context) error {
	entries := s.scheduler.List()
	result := make([]protocol.ScheduledTask, 0, len(entries))
	for _, entry := range entries {
		status := protocol.ScheduledTaskStatusActive
		switch entry.State {
		case scheduler.TaskRunning:
			status = protocol.ScheduledTaskStatusActive
		case scheduler.TaskFailed:
			status = protocol.ScheduledTaskStatusFailed
		case scheduler.TaskCompleted:
			status = protocol.ScheduledTaskStatusCompleted
		default:
			status = protocol.ScheduledTaskStatusActive
		}
		id, err := uuid.Parse(entry.ID)
		if err != nil {
			logging.Error(c.Request().Context(), "list scheduled tasks: bad UUID %q", slog.String("uuid", entry.ID), slog.Any("error", err))
			continue
		}
		result = append(result, protocol.ScheduledTask{
			Id:                &id,
			Name:              &entry.Name,
			Schedule:          &entry.Schedule,
			Status:            &status,
			WorkspaceId:       nil,
			Skill:             strPtr(entry.Skill),
			ActivationCommand: strPtr(entry.ActivationCommand),
		})
	}
	return c.JSON(http.StatusOK, result)
}

// GetTask returns a task by ID.
func (s *server) GetTask(c echo.Context, id string) error {
	task, err := s.loop.GetTask(id)
	if err != nil {
		return c.JSON(http.StatusNotFound, map[string]string{"error": err.Error()})
	}

	uuidVal, parseErr := uuid.Parse(id)
	if parseErr != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("invalid task ID: %v", parseErr)})
	}

	status := task.Status
	resp := protocol.Task{
		Id:          &uuidVal,
		Status:      &status,
		Prompt:      strPtr(task.Prompt),
		WorkspaceId: strPtr(task.Workspace),
		CreatedAt:   &task.CreatedAt,
		Error:       strPtr(task.Error),
	}

	if len(task.Output) > 0 {
		resp.OutputPath = strPtr(fmt.Sprintf("/tmp/task-%s.output", task.ID[:8]))
	}

	return c.JSON(http.StatusOK, resp)
}

// CancelTask cancels a running task by signaling cancellation.
func (s *server) CancelTask(c echo.Context, id string) error {
	uuidVal, parseErr := uuid.Parse(id)
	if parseErr != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("invalid task ID: %v", parseErr)})
	}

	taskID := uuidVal.String()
	s.taskCancellations.Store(taskID, struct{}{})

	return c.JSON(http.StatusOK, map[string]interface{}{
		"cancelled": true,
		"task_id":   taskID,
	})
}

// ReportTaskComplete marks a task as completed.
func (s *server) ReportTaskComplete(c echo.Context, id string) error {
	var req protocol.TaskCompletion
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request body"})
	}

	s.wsHub.BroadcastEvent(protocol.WebSocketEvent{
		Event:   protocol.TaskComplete,
		TaskId:  &id,
		Message: strPtr("Task completed"),
	})

	return c.NoContent(http.StatusOK)
}

// TailTaskLog returns the last N log lines for a task's session.
func (s *server) TailTaskLog(c echo.Context, id string, params protocol.TailTaskLogParams) error {
	lines := 10
	if params.Lines != nil && *params.Lines > 0 {
		lines = *params.Lines
	}

	task, err := s.loop.GetTask(id)
	if err != nil {
		return c.JSON(http.StatusNotFound, map[string]string{"error": err.Error()})
	}

	// ?type=events: return structured JSONL event stream.
	if c.QueryParam("type") == "events" {
		events := s.loop.GetTaskEvents(id)
		var jsonl strings.Builder
		for _, evt := range events {
			data, _ := json.Marshal(evt)
			jsonl.Write(data)
			jsonl.WriteString("\n")
		}
		return c.String(http.StatusOK, jsonl.String())
	}

	logs, err := s.loop.Ws.GetLogs(c.Request().Context(), task.SessionId)
	if err != nil {
		logging.Error(c.Request().Context(), "tail task log: failed to get logs for session", slog.String("session_id", task.SessionId), slog.Any("error", err))
		return c.JSON(http.StatusOK, map[string]interface{}{
			"lines": lines,
			"data":  []string{"no logs available"},
		})
	}

	s.wsHub.BroadcastEvent(protocol.WebSocketEvent{
		Event:   protocol.TaskProgress,
		TaskId:  &id,
		Message: strPtr("Tail " + id[:8] + " log (last " + string(rune(lines)) + " lines)"),
	})

	start := 0
	if len(logs) > lines {
		start = len(logs) - lines
	}
	return c.JSON(http.StatusOK, map[string]interface{}{
		"lines": lines,
		"data":  logs[start:],
	})
}

// DeferTask registers a one-shot task to run at an absolute time.
func (s *server) DeferTask(c echo.Context) error {
	var req protocol.DeferTaskRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request body"})
	}

	id := uuid.New().String()[:8] + "-deferred"

	// Parse defer_until from RFC3339 string (pointer type from generated code)
	deferTime := *req.DeferUntil

	entry := scheduler.TaskEntry{
		ID:         id,
		Name:       *req.Name,
		Command:    *req.Command,
		DeferUntil: deferTime,
		OutputHandler: func(result string, err error) {
			s.wsHub.BroadcastEvent(protocol.WebSocketEvent{
				Event:   protocol.TaskComplete,
				TaskId:  &id,
				Message: strPtr(fmt.Sprintf("Deferred task '%s' completed: %s", *req.Name, result)),
			})
		},
	}

	if err := s.scheduler.Defer(entry, deferTime); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}

	return c.JSON(http.StatusCreated, map[string]interface{}{
		"id":          id,
		"name":        *req.Name,
		"defer_until": req.DeferUntil.Format(time.RFC3339),
	})
}
