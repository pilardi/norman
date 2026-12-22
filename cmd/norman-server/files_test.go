package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/norman/norman/pkg/config"
	"github.com/norman/norman/pkg/memory"
	"github.com/norman/norman/pkg/protocol"
)

// newTestServer builds a minimal server for handler-level tests without any
// OpenShell SDK involvement. The workspace manager is a FakeWorkspaceManager —
// the file handlers under test use the fake implementation for file operations.
// Full purge/sandbox integration is covered by the E2E verification in real
// OpenShell, not by these unit tests.
func newTestServer(t *testing.T) *server {
	base := t.TempDir()
	store, err := memory.NewStore(base)
	if err != nil {
		t.Fatalf("create store: %v", err)
	}
	cfg := &config.Config{
		System: &config.SystemConfig{BaseDir: base},
	}
	return &server{
		cfg:              cfg,
		store:            store,
		workspaceManager: NewFakeWorkspaceManager(),
		workspaces:       make(map[string]*protocol.Workspace),
	}
}

// responseFrom converts an httptest.ResponseRecorder into a *http.Response
// suitable for the generated protocol parsers.
func responseFrom(rec *httptest.ResponseRecorder) *http.Response {
	return &http.Response{
		StatusCode: rec.Code,
		Body:       io.NopCloser(bytes.NewReader(rec.Body.Bytes())),
		Header:     rec.Header(),
	}
}

// registerWorkspace adds a workspace entry to the server map for handler tests.
func registerWorkspace(s *server, name string) {
	s.workspaces[name] = &protocol.Workspace{Name: strPtr(name)}
}

// TestListWorkspaceFilesHandler covers the case where a workspace exists but
// file listing from the workspace store is not yet implemented. Returns an
// empty list as the Workspace interface doesn't have a ListFiles method yet.
func TestListWorkspaceFilesHandler(t *testing.T) {
	s := newTestServer(t)
	registerWorkspace(s, "alpha")

	e := echo.New()
	req := httptest.NewRequest(http.MethodGet, "/api/workspaces/alpha/files", nil)
	res := httptest.NewRecorder()
	c := e.NewContext(req, res)

	if err := s.ListWorkspaceFiles(c, "alpha"); err != nil {
		t.Fatalf("ListWorkspaceFiles error: %v", err)
	}

	parsed, err := protocol.ParseListWorkspaceFilesResponse(responseFrom(res))
	if err != nil {
		t.Fatalf("parse list response: %v", err)
	}
	files := parsed.GetJSON200()
	if files == nil {
		t.Fatalf("no JSON200 body returned")
	}
	// File listing from workspace store is not yet implemented, returns empty list.
	if len(*files) != 0 {
		t.Fatalf("expected empty list, got %d files", len(*files))
	}

	// Workspace not registered → 404.
	req3 := httptest.NewRequest(http.MethodGet, "/api/workspaces/ghost/files", nil)
	res3 := httptest.NewRecorder()
	c3 := e.NewContext(req3, res3)
	if err := s.ListWorkspaceFiles(c3, "ghost"); err != nil {
		t.Fatalf("ListWorkspaceFiles(ghost) error: %v", err)
	}
	if res3.Code != http.StatusNotFound {
		t.Errorf("status = %d, want %d", res3.Code, http.StatusNotFound)
	}
}

// TestDownloadWorkspaceFileHandler verifies that download from workspace store
// returns a not-implemented error since byte streaming from the workspace store
// is not yet supported by the SDK/CLI.
func TestDownloadWorkspaceFileHandler(t *testing.T) {
	s := newTestServer(t)
	registerWorkspace(s, "alpha")

	e := echo.New()
	req := httptest.NewRequest(http.MethodGet, "/api/workspaces/alpha/files/report.bin", nil)
	res := httptest.NewRecorder()
	c := e.NewContext(req, res)

	if err := s.DownloadWorkspaceFile(c, "alpha", "report.bin"); err != nil {
		t.Fatalf("DownloadWorkspaceFile error: %v", err)
	}
	// Download from workspace store not yet implemented - returns 500.
	if res.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want %d", res.Code, http.StatusInternalServerError)
	}

	// Missing workspace → 404.
	req3 := httptest.NewRequest(http.MethodGet, "/api/workspaces/ghost/files/report.bin", nil)
	res3 := httptest.NewRecorder()
	c3 := e.NewContext(req3, res3)
	if err := s.DownloadWorkspaceFile(c3, "ghost", "report.bin"); err != nil {
		t.Fatalf("DownloadWorkspaceFile(ghost) error: %v", err)
	}
	if res3.Code != http.StatusNotFound {
		t.Errorf("status = %d, want %d", res3.Code, http.StatusNotFound)
	}
}

// TestUploadWorkspaceFileValidation covers the request-validation path that
// returns before any transfer: an empty workspace_path yields 400, and
// an unregistered workspace yields 404.
func TestUploadWorkspaceFileValidation(t *testing.T) {
	s := newTestServer(t)
	e := echo.New()

	// Empty workspace_path → 400.
	req := httptest.NewRequest(http.MethodPost, "/api/workspaces/alpha/files/upload?workspace_path=", bytes.NewReader([]byte("test content")))
	req.Header.Set(echo.HeaderContentType, "application/octet-stream")
	res := httptest.NewRecorder()
	c := e.NewContext(req, res)
	params := protocol.UploadWorkspaceFileParams{
		WorkspacePath: "",
	}
	if err := s.UploadWorkspaceFile(c, "alpha", params); err != nil {
		t.Fatalf("UploadWorkspaceFile error: %v", err)
	}
	if res.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want %d", res.Code, http.StatusBadRequest)
	}

	// Unregistered workspace → 404.
	req3 := httptest.NewRequest(http.MethodPost, "/api/workspaces/ghost/files/upload?workspace_path=/workspace/test.bin", bytes.NewReader([]byte("test content")))
	req3.Header.Set(echo.HeaderContentType, "application/octet-stream")
	res3 := httptest.NewRecorder()
	c3 := e.NewContext(req3, res3)
	params3 := protocol.UploadWorkspaceFileParams{
		WorkspacePath: "/workspace/test.bin",
	}
	if err := s.UploadWorkspaceFile(c3, "ghost", params3); err != nil {
		t.Fatalf("UploadWorkspaceFile(ghost) error: %v", err)
	}
	if res3.Code != http.StatusNotFound {
		t.Errorf("status = %d, want %d (body: %s)", res3.Code, http.StatusNotFound, res3.Body.String())
	}
}

// TestGetWorkspaceFileMetadataHandler verifies that metadata retrieval from
// the workspace store returns a not-implemented error since metadata methods
// are not yet supported by the SDK/CLI.
func TestGetWorkspaceFileMetadataHandler(t *testing.T) {
	s := newTestServer(t)
	registerWorkspace(s, "alpha")

	e := echo.New()
	req := httptest.NewRequest(http.MethodGet, "/api/workspaces/alpha/files/report.bin/metadata", nil)
	res := httptest.NewRecorder()
	c := e.NewContext(req, res)

	if err := s.GetWorkspaceFileMetadata(c, "alpha", "report.bin"); err != nil {
		t.Fatalf("GetWorkspaceFileMetadata error: %v", err)
	}
	// Get metadata from workspace store not yet implemented - returns 500.
	if res.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want %d", res.Code, http.StatusInternalServerError)
	}

	// Missing workspace → 404.
	req3 := httptest.NewRequest(http.MethodGet, "/api/workspaces/ghost/files/report.bin/metadata", nil)
	res3 := httptest.NewRecorder()
	c3 := e.NewContext(req3, res3)
	if err := s.GetWorkspaceFileMetadata(c3, "ghost", "report.bin"); err != nil {
		t.Fatalf("GetWorkspaceFileMetadata(ghost) error: %v", err)
	}
	if res3.Code != http.StatusNotFound {
		t.Errorf("status = %d, want %d", res3.Code, http.StatusNotFound)
	}
}
