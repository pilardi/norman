package main

import (
	"fmt"
	"net/http"
	"path/filepath"

	"github.com/labstack/echo/v4"
	"github.com/norman/norman/pkg/logging"
	"github.com/norman/norman/pkg/protocol"
)

// ListWorkspaceFiles returns all files stored for a workspace (path-based,
// workspace-scoped) from the workspace.
func (s *server) ListWorkspaceFiles(c echo.Context, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	ws, ok := s.workspaces[name]
	if !ok {
		return c.JSON(http.StatusNotFound, map[string]string{"error": "workspace not found"})
	}

	// Resolve the workspace identifier for sandbox-name resolution. Persisted
	// workspaces loaded from disk may have a nil ID; fall back to the workspace
	// name so the computed sandbox-name convention still resolves.
	workspaceID := name
	if ws.Id != nil {
		workspaceID = ws.Id.String()
	}

	// List files from the workspace via the Workspace interface.
	// Workspace files are stored in the /sandbox directory inside the sandbox.
	workspaceRoot := "/sandbox"
	files, err := s.workspaceManager.ListFiles(c.Request().Context(), workspaceID, workspaceRoot)
	if err != nil {
		logging.Error(fmt.Sprintf("[server] list files from workspace failed: %v", err))
		return c.JSON(http.StatusInternalServerError, map[string]string{
			"error": fmt.Sprintf("list files from workspace failed: %v", err),
		})
	}

	// Build the list of WorkspaceFile objects.
	var workspaceFiles []*protocol.WorkspaceFile
	for _, filePath := range files {
		// Extract the file name from the path
		fileName := filepath.Base(filePath)

		// Get file metadata
		size, _, err := s.workspaceManager.GetFileStats(c.Request().Context(), workspaceID, filePath)
		if err != nil {
			logging.Error(fmt.Sprintf("[server] get file stats from workspace failed for %s: %v", filePath, err))
			// Continue with size 0 if metadata retrieval fails
			size = 0
		}

		file := &protocol.WorkspaceFile{
			Path:      &filePath,
			Name:      &fileName,
			SizeBytes: intPtr(int(size)),
			Workspace: &name,
		}
		workspaceFiles = append(workspaceFiles, file)
	}

	return c.JSON(http.StatusOK, workspaceFiles)
}

// UploadWorkspaceFile writes bytes from a guest path into the workspace.
// The guest path and workspace path come from the request.
// Transfer goes through the WorkspaceManager's WriteFile method
// (SDK Files().Download with CLI fallback).
func (s *server) UploadWorkspaceFile(c echo.Context, name string) error {
	var req protocol.WorkspaceFileUploadRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request body"})
	}

	if req.SandboxPath == "" {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "sandbox_path must not be empty"})
	}

	if req.WorkspaceStorePath == "" {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "workspace_store_path must not be empty"})
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	ws, ok := s.workspaces[name]
	if !ok {
		return c.JSON(http.StatusNotFound, map[string]string{"error": "workspace not found"})
	}

	// Resolve the workspace identifier for sandbox-name resolution. Persisted
	// workspaces loaded from disk may have a nil ID; fall back to the workspace
	// name so the computed sandbox-name convention still resolves. The sandbox
	// name itself is resolved internally by WriteFile.
	workspaceID := name
	if ws.Id != nil {
		workspaceID = ws.Id.String()
	}

	// Filename: request override if provided, else workspace store path basename.
	filename := filepath.Base(req.WorkspaceStorePath)
	if req.Name != nil && *req.Name != "" {
		filename = *req.Name
	}

	if err := s.workspaceManager.WriteFile(c.Request().Context(), workspaceID, req.SandboxPath, req.WorkspaceStorePath); err != nil {
		logging.Error(fmt.Sprintf("[server] file transfer failed for workspace %s: %v", name, err))
		return c.JSON(http.StatusBadRequest, map[string]string{
			"error": fmt.Sprintf("transfer failure: %v", err),
		})
	}

	// Get file stats from the workspace.
	workspacePath := req.WorkspaceStorePath
	if !filepath.IsAbs(workspacePath) {
		workspacePath = filepath.Join("/", name, workspacePath)
	}

	// Get file stats from the workspace.
	size, updatedAt, err := s.workspaceManager.GetFileStats(c.Request().Context(), workspaceID, workspacePath)
	if err != nil {
		logging.Error(fmt.Sprintf("[server] get file stats from workspace failed: %v", err))
		return c.JSON(http.StatusInternalServerError, map[string]string{
			"error": fmt.Sprintf("get file stats from workspace failed: %v", err),
		})
	}

	// Build the metadata response.
	nameStr := filename

	metadata := &protocol.WorkspaceFileMetadata{
		Path:      &workspacePath,
		Name:      &nameStr,
		SizeBytes: intPtr(int(size)),
		UpdatedAt: updatedAt,
		CreatedAt: updatedAt, // Fall back to updated_at for created_at if not available
	}

	return c.JSON(http.StatusCreated, metadata)
}

// DownloadWorkspaceFile serves the bytes stored at the workspace-scoped workspace
// path back to the client. The path parameter is the workspace path.
// Bytes are streamed as application/octet-stream;
// no file ID indirection is involved.
func (s *server) DownloadWorkspaceFile(c echo.Context, name string, path string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.workspaces[name]; !ok {
		return c.JSON(http.StatusNotFound, map[string]string{"error": "workspace not found"})
	}

	// The workspace path is the target path in the workspace.
	workspacePath := path
	if !filepath.IsAbs(workspacePath) {
		workspacePath = filepath.Join("/", name, path)
	}

	// Read the file from the workspace and stream it to the client.
	content, err := s.workspaceManager.GetFile(c.Request().Context(), workspacePath)
	if err != nil {
		logging.Error(fmt.Sprintf("[server] read file from workspace failed: %v", err))
		return c.JSON(http.StatusInternalServerError, map[string]string{
			"error": fmt.Sprintf("read from workspace failed: %v", err),
		})
	}

	c.Response().Header().Set(echo.HeaderContentType, "application/octet-stream")
	return c.Blob(http.StatusOK, "application/octet-stream", content)
}

// GetWorkspaceFileMetadata returns metadata for a file stored in a workspace.
// It retrieves metadata from the workspace.
func (s *server) GetWorkspaceFileMetadata(c echo.Context, name string, path string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.workspaces[name]; !ok {
		return c.JSON(http.StatusNotFound, map[string]string{"error": "workspace not found"})
	}

	// The workspace path is the target path in the workspace.
	workspacePath := path
	if !filepath.IsAbs(workspacePath) {
		workspacePath = filepath.Join("/", name, path)
	}

	// Resolve the workspace identifier for sandbox-name resolution.
	ws := s.workspaces[name]
	workspaceID := name
	if ws != nil && ws.Id != nil {
		workspaceID = ws.Id.String()
	}

	// Get file stats from the workspace.
	size, updatedAt, err := s.workspaceManager.GetFileStats(c.Request().Context(), workspaceID, workspacePath)
	if err != nil {
		logging.Error(fmt.Sprintf("[server] get file stats from workspace failed: %v", err))
		return c.JSON(http.StatusInternalServerError, map[string]string{
			"error": fmt.Sprintf("get file stats from workspace failed: %v", err),
		})
	}

	// Build the metadata response.
	nameStr := filepath.Base(workspacePath)

	metadata := &protocol.WorkspaceFileMetadata{
		Path:      &workspacePath,
		Name:      &nameStr,
		SizeBytes: intPtr(int(size)),
		UpdatedAt: updatedAt,
		CreatedAt: updatedAt, // Fall back to updated_at for created_at if not available
	}

	return c.JSON(http.StatusOK, metadata)
}
