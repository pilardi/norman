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
// workspace-scoped) from the workspace store (sandbox).
func (s *server) ListWorkspaceFiles(c echo.Context, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.workspaces[name]; !ok {
		return c.JSON(http.StatusNotFound, map[string]string{"error": "workspace not found"})
	}

	// List files from the workspace store (sandbox) via the Workspace interface.
	workspaceStoreRoot := "/" + name
	files, err := s.workspaceManager.ListFilesFromWorkspaceStore(c.Request().Context(), name, workspaceStoreRoot)
	if err != nil {
		logging.Error("[server] list files from workspace store failed: %v", err)
		return c.JSON(http.StatusInternalServerError, map[string]string{
			"error": fmt.Sprintf("list files from workspace store failed: %v", err),
		})
	}

	// Build the list of WorkspaceFile objects.
	var workspaceFiles []*protocol.WorkspaceFile
	for _, filePath := range files {
		// Extract the file name from the path
		fileName := filepath.Base(filePath)

		// Get file metadata
		size, updatedAt, err := s.workspaceManager.GetFileStatsFromSandbox(c.Request().Context(), name, filePath)
		if err != nil {
			logging.Error("[server] get file stats from workspace store failed for %s: %v", filePath, err)
			// Continue with size 0 if metadata retrieval fails
			size = 0
			updatedAt = nil
		}

		file := &protocol.WorkspaceFile{
			Path:      &filePath,
			Name:      &fileName,
			SizeBytes: intPtr(int(size)),
			Workspace: &name,
		}
		if updatedAt != nil {
			// Note: WorkspaceFile doesn't have updatedAt field in the schema,
			// but we include it in the metadata if needed. For now, just the basic fields.
		}
		workspaceFiles = append(workspaceFiles, file)
	}

	return c.JSON(http.StatusOK, workspaceFiles)
}

// UploadWorkspaceFile pulls bytes from a sandbox path into the workspace store.
// The sandbox path and workspace store path come from the request.
// Transfer goes through the WorkspaceManager's PullFileFromSandbox method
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
	// name itself is resolved internally by PullFileFromSandbox.
	workspaceID := name
	if ws.Id != nil {
		workspaceID = ws.Id.String()
	}

	// Filename: request override if provided, else workspace store path basename.
	filename := filepath.Base(req.WorkspaceStorePath)
	if req.Name != nil && *req.Name != "" {
		filename = *req.Name
	}

	if err := s.workspaceManager.PullFileFromSandbox(c.Request().Context(), workspaceID, req.SandboxPath, req.WorkspaceStorePath); err != nil {
		logging.Error("[server] file transfer failed for workspace %s: %v", name, err)
		return c.JSON(http.StatusBadRequest, map[string]string{
			"error": fmt.Sprintf("transfer failure: %v", err),
		})
	}

	// We cannot stat the file on the server file system since files are stored
	// in the workspace store (sandbox). The size metadata will need to be
	// retrieved from the workspace store or sandbox via SDK/CLI methods.
	// For now, return the file with size 0 or omit size_bytes.
	file := &protocol.WorkspaceFile{
		Path:      strPtr(req.WorkspaceStorePath),
		Name:      strPtr(filename),
		SizeBytes: nil, // Size not available without workspace store metadata method
		Workspace: strPtr(name),
	}

	return c.JSON(http.StatusCreated, file)
}

// DownloadWorkspaceFile serves the bytes stored at the workspace-scoped workspace
// store path back to the client. The path parameter is the workspace store path
// in the sandbox/workspace store. Bytes are streamed as application/octet-stream;
// no file ID indirection is involved.
func (s *server) DownloadWorkspaceFile(c echo.Context, name string, path string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.workspaces[name]; !ok {
		return c.JSON(http.StatusNotFound, map[string]string{"error": "workspace not found"})
	}

	// The workspace store path is the target path in the workspace store (sandbox).
	workspaceStorePath := path
	if !filepath.IsAbs(workspaceStorePath) {
		workspaceStorePath = filepath.Join("/", name, path)
	}

	// Read the file from the workspace store and stream it to the client.
	content, err := s.workspaceManager.ReadFileFromWorkspaceStore(c.Request().Context(), workspaceStorePath)
	if err != nil {
		logging.Error("[server] read file from workspace store failed: %v", err)
		return c.JSON(http.StatusInternalServerError, map[string]string{
			"error": fmt.Sprintf("read from workspace store failed: %v", err),
		})
	}

	c.Response().Header().Set(echo.HeaderContentType, "application/octet-stream")
	return c.Blob(http.StatusOK, "application/octet-stream", content)
}

// GetWorkspaceFileMetadata returns metadata for a file stored in a workspace store.
// It retrieves metadata from the workspace store (sandbox).
func (s *server) GetWorkspaceFileMetadata(c echo.Context, name string, path string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.workspaces[name]; !ok {
		return c.JSON(http.StatusNotFound, map[string]string{"error": "workspace not found"})
	}

	// The workspace store path is the target path in the workspace store (sandbox).
	workspaceStorePath := path
	if !filepath.IsAbs(workspaceStorePath) {
		workspaceStorePath = filepath.Join("/", name, path)
	}

	// Resolve the workspace identifier for sandbox-name resolution.
	ws := s.workspaces[name]
	workspaceID := name
	if ws != nil && ws.Id != nil {
		workspaceID = ws.Id.String()
	}

	// Get file stats from the sandbox.
	size, updatedAt, err := s.workspaceManager.GetFileStatsFromSandbox(c.Request().Context(), workspaceID, workspaceStorePath)
	if err != nil {
		logging.Error("[server] get file stats from workspace store failed: %v", err)
		return c.JSON(http.StatusInternalServerError, map[string]string{
			"error": fmt.Sprintf("get file stats from workspace store failed: %v", err),
		})
	}

	// Build the metadata response.
	nameStr := filepath.Base(workspaceStorePath)

	metadata := &protocol.WorkspaceFileMetadata{
		Path:      &workspaceStorePath,
		Name:      &nameStr,
		SizeBytes: intPtr(int(size)),
		UpdatedAt: updatedAt,
		CreatedAt: updatedAt, // Fall back to updated_at for created_at if not available
	}

	return c.JSON(http.StatusOK, metadata)
}
