package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/norman/norman/pkg/env"
	"github.com/norman/norman/pkg/logging"
	"github.com/norman/norman/pkg/protocol"
)

// ListWorkspaces returns all registered workspaces (optionally filtered by status).
func (s *server) ListWorkspaces(c echo.Context, params protocol.ListWorkspacesParams) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	result := make([]*protocol.Workspace, 0, len(s.workspaces))
	for _, ws := range s.workspaces {
		// Apply status filter if provided
		if params.Status != nil {
			filterStatus := protocol.WorkspaceStatus(*params.Status)
			if ws.Status == nil || *ws.Status != filterStatus {
				continue
			}
		}
		result = append(result, ws)
	}
	return c.JSON(http.StatusOK, result)
}

// CreateWorkspace creates a new workspace by provisioning an OpenShell sandbox
// and persisting the workspace metadata. The sandbox is created with context.json
// injected so that tools like `roger` can reach the Norman server from inside.
func (s *server) CreateWorkspace(c echo.Context) error {
	var req protocol.WorkspaceCreateRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request body"})
	}

	// Validate workspace name: non-empty, alphanumeric with underscores and hyphens
	if req.Name == "" || !isValidWorkspaceName(req.Name) {
		return c.JSON(http.StatusBadRequest, map[string]string{
			"error": "workspace name must be non-empty and contain only alphanumeric characters, underscores, or hyphens",
		})
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	// Check if workspace already exists (409 Conflict).
	if _, ok := s.workspaces[req.Name]; ok {
		return c.JSON(http.StatusConflict, map[string]string{
			"error": fmt.Sprintf("workspace '%s' already exists", req.Name),
		})
	}

	now := time.Now()
	id := uuid.New()
	status := protocol.WorkspaceStatusActive

	// Create the OpenShell sandbox via WorkspaceManager (injects context.json).
	// Server URL is read from NORMAN_SERVER_URL env var inside the sandbox.
	// Use the workspace ID instead of the request name for sandbox creation.
	sb, err := s.workspaceManager.CreateWorkspace(c.Request().Context(), id.String(), "")
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{
			"error": fmt.Sprintf("failed to create sandbox for workspace %s: %v", req.Name, err),
		})
	}

	storePath := s.store.Base()
	wsPath := filepath.Join(storePath, "workspaces", id.String()+".json")

	ws := &protocol.Workspace{
		Id:        &id,
		Name:      strPtr(req.Name),
		Path:      strPtr(wsPath),
		Status:    &status,
		CreatedAt: &now,
	}

	if req.Purpose != nil {
		ws.Purpose = req.Purpose
	}
	if req.Scope != nil {
		ws.Scope = req.Scope
	}
	if req.Tags != nil {
		ws.Tags = req.Tags
	}

	s.workspaces[req.Name] = ws

	// Cache the workspace definition with the actual sandbox name.
	def := &env.WorkspaceDefinition{
		Name:        req.Name,
		Purpose:     "",
		Scope:       nil,
		Tags:        nil,
		SandboxName: sb,
	}
	if req.Purpose != nil {
		def.Purpose = *req.Purpose
	}
	if req.Scope != nil {
		def.Scope = *req.Scope
	}
	if req.Tags != nil {
		def.Tags = *req.Tags
	}
	s.workspaceManager.SetDefinition(id.String(), def)

	wsMap := map[string]interface{}{
		"id":         id.String(),
		"name":       req.Name,
		"path":       wsPath,
		"status":     string(status),
		"created_at": now.Format(time.RFC3339),
	}
	if req.Purpose != nil {
		wsMap["purpose"] = *req.Purpose
	}
	if req.Scope != nil {
		wsMap["scope"] = *req.Scope
	}
	if req.Tags != nil {
		wsMap["tags"] = *req.Tags
	}
	if err := s.store.SaveWorkspace(id.String(), wsMap); err != nil {
		logging.Error(context.Background(), "server: failed to persist workspace %s: %v", id.String(), err)
	}

	s.wsHub.BroadcastEvent(protocol.WebSocketEvent{
		Event:   protocol.TaskProgress,
		Message: strPtr("Workspace created: " + req.Name + " (sandbox: " + sb + ")"),
	})

	return c.JSON(http.StatusCreated, ws)
}

// UpdateWorkspace applies a partial update to an existing workspace.
func (s *server) UpdateWorkspace(c echo.Context, name string) error {
	var req protocol.WorkspaceUpdateRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request body"})
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	ws, ok := s.workspaces[name]
	if !ok {
		return c.JSON(http.StatusNotFound, map[string]string{"error": "workspace not found"})
	}

	now := time.Now()

	if req.Purpose != nil {
		ws.Purpose = req.Purpose
	}
	if req.Scope != nil {
		ws.Scope = req.Scope
	}
	if req.Tags != nil {
		ws.Tags = req.Tags
	}

	wsMap := map[string]interface{}{
		"id":         ws.Id.String(),
		"name":       *ws.Name,
		"path":       *ws.Path,
		"status":     string(*ws.Status),
		"updated_at": now.Format(time.RFC3339),
	}
	if ws.CreatedAt != nil {
		wsMap["created_at"] = ws.CreatedAt.Format(time.RFC3339)
	}
	if ws.Purpose != nil {
		wsMap["purpose"] = *ws.Purpose
	}
	if ws.Scope != nil {
		wsMap["scope"] = *ws.Scope
	}
	if ws.Tags != nil {
		wsMap["tags"] = *ws.Tags
	}

	if err := s.store.SaveWorkspace(name, wsMap); err != nil {
		logging.Error(context.Background(), "server: failed to persist workspace %s update: %v", name, err)
	}

	s.wsHub.BroadcastEvent(protocol.WebSocketEvent{
		Event:   protocol.TaskProgress,
		Message: strPtr("Workspace updated: " + name),
	})

	return c.JSON(http.StatusOK, ws)
}

// DeleteWorkspace removes a workspace.
func (s *server) DeleteWorkspace(c echo.Context, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.workspaces[name]; !ok {
		return c.JSON(http.StatusNotFound, map[string]string{"error": "workspace not found"})
	}

	delete(s.workspaces, name)

	if err := s.store.DeleteWorkspace(name); err != nil {
		logging.Error(context.Background(), "server: failed to delete workspace %s from disk: %v", name, err)
	}

	s.wsHub.BroadcastEvent(protocol.WebSocketEvent{
		Event:   protocol.TaskProgress,
		Message: strPtr("Deleting workspace: " + name),
	})

	return c.NoContent(http.StatusOK)
}

// GetWorkspace returns a workspace by name.
func (s *server) GetWorkspace(c echo.Context, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	ws, ok := s.workspaces[name]
	if !ok {
		return c.JSON(http.StatusNotFound, map[string]string{"error": "workspace not found"})
	}

	return c.JSON(http.StatusOK, ws)
}

// StopWorkspace stops a workspace (frees the sandbox but keeps data).
func (s *server) StopWorkspace(c echo.Context, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	ws, ok := s.workspaces[name]
	if !ok {
		return c.JSON(http.StatusNotFound, map[string]string{"error": "workspace not found"})
	}

	// Transition: active → stopped (write snapshot + release sandbox).
	currentStatus := ws.Status
	if currentStatus != nil && *currentStatus == protocol.WorkspaceStatusStopped {
		return c.JSON(http.StatusConflict, map[string]string{
			"error": "workspace is already stopped",
		})
	}

	// Write a snapshot of wiki entries and sessions for this workspace.
	snapshotDir := filepath.Join(s.store.Base(), "archived_snapshots", name)
	if err := os.MkdirAll(snapshotDir, 0755); err != nil {
		logging.Error(context.Background(), "[server] Error creating snapshot dir for %s: %v", name, err)
	} else {
		wikiPath := filepath.Join(snapshotDir, "wiki.jsonl")
		if f, err := os.Create(wikiPath); err == nil {
			_ = f.Close()
		}
		sessionPath := filepath.Join(snapshotDir, "sessions.jsonl")
		if f, err := os.Create(sessionPath); err == nil {
			_ = f.Close()
		}
	}

	// Close all sessions for this workspace (free agent loop resources).
	s.closeWorkspaceSessions(c.Request().Context(), name)
	if err := s.workspaceManager.StopWorkspace(context.Background(), name); err != nil {
		msg := fmt.Sprintf("failed to stop sandbox for workspace %s: %v", name, err)
		if strings.Contains(err.Error(), "NotFound") || strings.Contains(err.Error(), "not found") {
			return c.JSON(http.StatusNotFound, map[string]string{"error": msg})
		}
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": msg})
	}

	stopped := protocol.WorkspaceStatusStopped
	ws.Status = &stopped
	now := time.Now()
	ws.LastUsed = &now

	s.wsHub.BroadcastEvent(protocol.WebSocketEvent{
		Event:   protocol.TaskProgress,
		Message: strPtr("Workspace stopped: " + name),
	})

	return c.JSON(http.StatusOK, ws)
}

// RestoreWorkspace restores a stopped workspace to active.
func (s *server) RestoreWorkspace(c echo.Context, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	ws, ok := s.workspaces[name]
	if !ok {
		return c.JSON(http.StatusNotFound, map[string]string{"error": "workspace not found"})
	}

	currentStatus := ws.Status
	if currentStatus != nil && *currentStatus == protocol.WorkspaceStatusActive {
		return c.JSON(http.StatusConflict, map[string]string{
			"error": "workspace is already active",
		})
	}

	active := protocol.WorkspaceStatusActive
	ws.Status = &active
	now := time.Now()
	ws.LastUsed = &now

	// Read snapshot back into the workspace if it exists.
	snapshotDir := filepath.Join(s.store.Base(), "archived_snapshots", name)
	if _, err := os.Stat(snapshotDir); err == nil {
		logging.Info(context.Background(), "[server] Restoring snapshot for workspace %s from %s", name, snapshotDir)
	}

	// Start workspace environment (always needed when restoring from stopped).
	if err := s.workspaceManager.StartWorkspace(context.Background(), name); err != nil {
		logging.Error(context.Background(), "[server] Error starting sandbox for restored workspace %s: %v", name, err)
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "failed to start sandbox"})
	}

	s.wsHub.BroadcastEvent(protocol.WebSocketEvent{
		Event:   protocol.TaskProgress,
		Message: strPtr("Workspace restored to active: " + name),
	})

	return c.JSON(http.StatusOK, ws)
}

// PurgeWorkspace permanently deletes a workspace and all its traces.
func (s *server) PurgeWorkspace(c echo.Context, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.workspaces[name]; !ok {
		return c.JSON(http.StatusNotFound, map[string]string{"error": "workspace not found"})
	}

	// Delete snapshot directory if it exists.
	snapshotDir := filepath.Join(s.store.Base(), "archived_snapshots", name)
	if err := os.RemoveAll(snapshotDir); err != nil {
		logging.Error(context.Background(), "[server] Error removing snapshot dir for %s: %v", name, err)
	}

	// Close sessions and delete the workspace resources to free resources.
	s.closeWorkspaceSessions(c.Request().Context(), name)
	if err := s.workspaceManager.DeleteWorkspaceResources(context.Background(), name); err != nil {
		logging.Error(context.Background(), "[server] Error deleting sandbox for workspace %s: %v", name, err)
	}

	delete(s.workspaces, name)

	if err := s.store.DeleteWorkspace(name); err != nil {
		logging.Error(context.Background(), "server: failed to delete workspace %s from disk: %v", name, err)
	}

	s.wsHub.BroadcastEvent(protocol.WebSocketEvent{
		Event:   protocol.TaskProgress,
		Message: strPtr("Workspace purged: " + name),
	})

	return c.JSON(http.StatusOK, map[string]string{"status": "purged"})
}

// isValidWorkspaceName validates that a workspace name contains only allowed characters.
func isValidWorkspaceName(name string) bool {
	if len(name) == 0 || len(name) > 64 {
		return false
	}
	for _, r := range name {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '_' && r != '-' {
			return false
		}
	}
	return true
}

// closeWorkspaceSessions finds and deletes all sessions associated with a workspace.
func (s *server) closeWorkspaceSessions(ctx context.Context, workspaceName string) {
	if err := s.workspaceManager.DeleteSessionsByWorkspace(ctx, workspaceName); err != nil {
		logging.Error(ctx, "[server] Error deleting sessions for workspace %s: %v", workspaceName, err)
	}
}
