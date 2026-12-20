package main

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"

	"github.com/labstack/echo/v4"
	"github.com/norman/norman/pkg/logging"
	"github.com/norman/norman/pkg/protocol"
)

// filesDir returns the workspace-scoped server-side file storage directory
// under the configured base directory (config-driven, never hardcoded).
// Layout: <BaseDir>/files/<workspace-name>.
func (s *server) filesDir(name string) string {
	return filepath.Join(s.cfg.System.BaseDirPath(), "files", name)
}

// workspaceFilePath returns the workspace-scoped server-side path for a file,
// expressed as a relative path (files/<workspace>/<filename>). This is the
// path reported in WorkspaceFile responses and used for artifact export links.
func (s *server) workspaceFilePath(name, filename string) string {
	return filepath.Join("files", name, filename)
}

// ListWorkspaceFiles returns all files stored for a workspace (path-based,
// workspace-scoped). The files directory lives under BaseDir/files/<workspace>.
// If the directory has not been created yet (no files uploaded), an empty list
// is returned — the workspace itself still exists.
func (s *server) ListWorkspaceFiles(c echo.Context, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.workspaces[name]; !ok {
		return c.JSON(http.StatusNotFound, map[string]string{"error": "workspace not found"})
	}

	dir := s.filesDir(name)
	entries, err := os.ReadDir(dir)
	if err != nil {
		// Workspace exists but the files directory has not been created (no
		// uploads yet). Return an empty list rather than failing.
		logging.Debug("[server] files dir not yet created for workspace %s", "workspace", name)
		return c.JSON(http.StatusOK, []*protocol.WorkspaceFile{})
	}

	result := make([]*protocol.WorkspaceFile, 0, len(entries))
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			logging.Error("[server] failed to stat file in workspace %s: %v", name, err)
			continue
		}
		filename := entry.Name()
		result = append(result, &protocol.WorkspaceFile{
			Path:      strPtr(s.workspaceFilePath(name, filename)),
			Name:      strPtr(filename),
			SizeBytes: intPtr(int(info.Size())),
			Workspace: strPtr(name),
		})
	}

	return c.JSON(http.StatusOK, result)
}

// UploadWorkspaceFile pulls bytes from a sandbox path into server-side storage
// under BaseDir/files/<workspace>/<filename>. The sandbox path comes from the
// request; the filename defaults to the sandbox path basename unless overridden
// via the request's name field. Transfer goes through the WorkspaceManager's
// PullFileFromSandbox method (SDK Files().Download with CLI fallback).
func (s *server) UploadWorkspaceFile(c echo.Context, name string) error {
	var req protocol.WorkspaceFileUploadRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request body"})
	}

	if req.SandboxPath == "" {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "sandbox_path must not be empty"})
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

	// Filename: request override if provided, else sandbox path basename.
	filename := filepath.Base(req.SandboxPath)
	if req.Name != nil && *req.Name != "" {
		filename = *req.Name
	}

	// Ensure the workspace files directory exists before transfer.
	dir := s.filesDir(name)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{
			"error": fmt.Sprintf("create files dir for workspace %s: %v", name, err),
		})
	}

	serverPath := filepath.Join(dir, filename)
	if err := s.workspaceManager.PullFileFromSandbox(c.Request().Context(), workspaceID, req.SandboxPath, serverPath); err != nil {
		logging.Error("[server] file transfer failed for workspace %s: %v", name, err)
		return c.JSON(http.StatusBadRequest, map[string]string{
			"error": fmt.Sprintf("transfer failure: %v", err),
		})
	}

	// Stat the stored file for size metadata.
	info, err := os.Stat(serverPath)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{
			"error": fmt.Sprintf("stat stored file %s: %v", serverPath, err),
		})
	}

	file := &protocol.WorkspaceFile{
		Path:      strPtr(s.workspaceFilePath(name, filename)),
		Name:      strPtr(filename),
		SizeBytes: intPtr(int(info.Size())),
		Workspace: strPtr(name),
	}

	return c.JSON(http.StatusCreated, file)
}

// DownloadWorkspaceFile serves the bytes stored at the workspace-scoped server
// path back to the client. The path parameter is the filename within the
// workspace's files directory (BaseDir/files/<workspace>/<path>). Bytes are
// streamed as application/octet-stream; no file ID indirection is involved.
func (s *server) DownloadWorkspaceFile(c echo.Context, name string, path string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.workspaces[name]; !ok {
		return c.JSON(http.StatusNotFound, map[string]string{"error": "workspace not found"})
	}

	filePath := filepath.Join(s.filesDir(name), path)
	if _, err := os.Stat(filePath); err != nil {
		return c.JSON(http.StatusNotFound, map[string]string{
			"error": fmt.Sprintf("file %s not found in workspace %s", path, name),
		})
	}

	f, err := os.Open(filePath)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{
			"error": fmt.Sprintf("open file %s: %v", filePath, err),
		})
	}
	defer func() { _ = f.Close() }()

	c.Response().Header().Set(echo.HeaderContentType, "application/octet-stream")
	if _, err := io.Copy(c.Response(), f); err != nil {
		logging.Error("[server] streaming file %s failed: %v", filePath, err)
		return c.JSON(http.StatusInternalServerError, map[string]string{
			"error": fmt.Sprintf("stream file %s: %v", filePath, err),
		})
	}

	return nil
}

// GetWorkspaceFileMetadata returns metadata for a file stored in a workspace.
// It reads the file's stat info and returns size, modification time, and
// creation time (with fallback to modification time if creation time is
// not available on the platform).
func (s *server) GetWorkspaceFileMetadata(c echo.Context, name string, path string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.workspaces[name]; !ok {
		return c.JSON(http.StatusNotFound, map[string]string{"error": "workspace not found"})
	}

	filePath := filepath.Join(s.filesDir(name), path)
	info, err := os.Stat(filePath)
	if err != nil {
		return c.JSON(http.StatusNotFound, map[string]string{
			"error": fmt.Sprintf("file %s not found in workspace %s", path, name),
		})
	}

	// On platforms where creation time is not available (e.g., Linux),
	// we fall back to the modification time for created_at.
	updatedAt := info.ModTime()
	createdAt := info.ModTime()

	return c.JSON(http.StatusOK, &protocol.WorkspaceFileMetadata{
		Path:      strPtr(s.workspaceFilePath(name, path)),
		Name:      strPtr(filepath.Base(path)),
		SizeBytes: intPtr(int(info.Size())),
		Workspace: strPtr(name),
		UpdatedAt: &updatedAt,
		CreatedAt: &createdAt,
	})
}
