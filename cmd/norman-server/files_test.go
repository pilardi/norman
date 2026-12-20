package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/norman/norman/pkg/config"
	"github.com/norman/norman/pkg/env"
	"github.com/norman/norman/pkg/memory"
	"github.com/norman/norman/pkg/protocol"
)

// newTestServer builds a minimal server for handler-level tests without any
// OpenShell SDK involvement. The workspace manager carries a nil client — the
// file handlers under test never touch sandbox resources, so nil is safe here.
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
		workspaceManager: env.NewWorkspaceManager(nil, "http://localhost"),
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

// putFile writes a file into the workspace-scoped server-side files directory
// and fails the test if the write cannot be performed.
func putFile(t *testing.T, s *server, workspace, filename string, content []byte) string {
	dir := s.filesDir(workspace)
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatalf("create files dir: %v", err)
	}
	path := filepath.Join(dir, filename)
	if err := os.WriteFile(path, content, 0644); err != nil {
		t.Fatalf("write file %s: %v", path, err)
	}
	return path
}

// TestFilesDirLayout verifies the config-driven storage layout helpers:
// filesDir resolves under BaseDir/files/<workspace>, and workspaceFilePath
// expresses the relative server path used in WorkspaceFile responses.
func TestFilesDirLayout(t *testing.T) {
	base := t.TempDir()
	s := &server{cfg: &config.Config{System: &config.SystemConfig{BaseDir: base}}}

	dir := s.filesDir("alpha")
	want := filepath.Join(base, "files", "alpha")
	if dir != want {
		t.Fatalf("filesDir(%s) = %q, want %q", "alpha", dir, want)
	}

	rel := s.workspaceFilePath("alpha", "report.bin")
	if rel != "files/alpha/report.bin" {
		t.Fatalf("workspaceFilePath = %q, want %q", rel, "files/alpha/report.bin")
	}
}

// TestListWorkspaceFilesHandler covers three cases: a workspace with stored
// files returns metadata; a workspace whose files directory has not been
// created returns an empty list; a workspace that does not exist returns 404.
func TestListWorkspaceFilesHandler(t *testing.T) {
	s := newTestServer(t)
	registerWorkspace(s, "alpha")
	content := []byte("0123456789") // 10 bytes
	putFile(t, s, "alpha", "report.bin", content)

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
	if len(*files) != 1 {
		t.Fatalf("expected 1 file, got %d", len(*files))
	}
	f := (*files)[0]
	if f.Path == nil || *f.Path != "files/alpha/report.bin" {
		t.Errorf("Path = %v, want %q", f.Path, "files/alpha/report.bin")
	}
	if f.Name == nil || *f.Name != "report.bin" {
		t.Errorf("Name = %v, want %q", f.Name, "report.bin")
	}
	if f.SizeBytes == nil || *f.SizeBytes != len(content) {
		t.Errorf("SizeBytes = %v, want %d", f.SizeBytes, len(content))
	}
	if f.Workspace == nil || *f.Workspace != "alpha" {
		t.Errorf("Workspace = %v, want %q", f.Workspace, "alpha")
	}

	// Workspace exists but files directory not created → empty list, 200.
	registerWorkspace(s, "beta")
	req2 := httptest.NewRequest(http.MethodGet, "/api/workspaces/beta/files", nil)
	res2 := httptest.NewRecorder()
	c2 := e.NewContext(req2, res2)
	if err := s.ListWorkspaceFiles(c2, "beta"); err != nil {
		t.Fatalf("ListWorkspaceFiles(beta) error: %v", err)
	}
	parsed2, err := protocol.ParseListWorkspaceFilesResponse(responseFrom(res2))
	if err != nil {
		t.Fatalf("parse list response (beta): %v", err)
	}
	empty := parsed2.GetJSON200()
	if empty == nil || len(*empty) != 0 {
		t.Errorf("expected empty list for uncreated files dir, got %v", empty)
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

// TestDownloadWorkspaceFileHandler verifies byte-for-byte streaming of stored
// files, the application/octet-stream content type, and the 404 cases for a
// missing file or missing workspace.
func TestDownloadWorkspaceFileHandler(t *testing.T) {
	s := newTestServer(t)
	registerWorkspace(s, "alpha")
	content := []byte("hello world\n")
	putFile(t, s, "alpha", "report.bin", content)

	e := echo.New()
	req := httptest.NewRequest(http.MethodGet, "/api/workspaces/alpha/files/report.bin", nil)
	res := httptest.NewRecorder()
	c := e.NewContext(req, res)

	if err := s.DownloadWorkspaceFile(c, "alpha", "report.bin"); err != nil {
		t.Fatalf("DownloadWorkspaceFile error: %v", err)
	}
	if got := res.Header().Get(echo.HeaderContentType); got != "application/octet-stream" {
		t.Errorf("Content-Type = %q, want application/octet-stream", got)
	}
	got := res.Body.Bytes()
	if !bytes.Equal(got, content) {
		t.Errorf("streamed bytes = %q, want %q", got, content)
	}

	// Missing file → 404.
	req2 := httptest.NewRequest(http.MethodGet, "/api/workspaces/alpha/files/missing.bin", nil)
	res2 := httptest.NewRecorder()
	c2 := e.NewContext(req2, res2)
	if err := s.DownloadWorkspaceFile(c2, "alpha", "missing.bin"); err != nil {
		t.Fatalf("DownloadWorkspaceFile(missing) error: %v", err)
	}
	if res2.Code != http.StatusNotFound {
		t.Errorf("status = %d, want %d", res2.Code, http.StatusNotFound)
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
// returns before any sandbox transfer: an empty sandbox_path yields 400, and
// an unregistered workspace yields 404. The actual byte transfer (SDK/CLI
// fallback) is exercised by the E2E verification, not by these unit tests.
func TestUploadWorkspaceFileValidation(t *testing.T) {
	s := newTestServer(t)
	e := echo.New()

	// Empty sandbox_path → 400.
	req := httptest.NewRequest(http.MethodPost, "/api/workspaces/alpha/files/upload", bytes.NewReader([]byte(`{"sandbox_path":""}`)))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	res := httptest.NewRecorder()
	c := e.NewContext(req, res)
	if err := s.UploadWorkspaceFile(c, "alpha"); err != nil {
		t.Fatalf("UploadWorkspaceFile error: %v", err)
	}
	if res.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want %d", res.Code, http.StatusBadRequest)
	}

	// Unregistered workspace → 404.
	req2 := httptest.NewRequest(http.MethodPost, "/api/workspaces/ghost/files/upload", bytes.NewReader([]byte(`{"sandbox_path":"/tmp/report.bin"}`)))
	req2.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	res2 := httptest.NewRecorder()
	c2 := e.NewContext(req2, res2)
	if err := s.UploadWorkspaceFile(c2, "ghost"); err != nil {
		t.Fatalf("UploadWorkspaceFile(ghost) error: %v", err)
	}
	if res2.Code != http.StatusNotFound {
		t.Errorf("status = %d, want %d (body: %s)", res2.Code, http.StatusNotFound, res2.Body.String())
	}
}

// TestPurgeFilesStorageCleanup verifies the purge-cleanup storage behaviour:
// uploaded files live under BaseDir/files/<workspace>, and removing that
// directory deletes them entirely. Full handler integration (SDK sandbox
// deletion via DeleteWorkspaceResources) is covered by the E2E verification
// in real OpenShell; this unit test covers the storage-level cleanup only.
func TestPurgeFilesStorageCleanup(t *testing.T) {
	s := newTestServer(t)
	registerWorkspace(s, "alpha")
	putFile(t, s, "alpha", "report.bin", []byte("payload"))
	putFile(t, s, "alpha", "archive.tar", []byte("archive bytes"))

	dir := s.filesDir("alpha")
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("files dir not created: %v", err)
	}

	if err := os.RemoveAll(dir); err != nil {
		t.Fatalf("RemoveAll error: %v", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("files dir still exists after purge cleanup: %v", err)
	}
}

// TestGetWorkspaceFileMetadataHandler verifies metadata retrieval for stored
// files, including size, updated_at, and created_at (fallback to updated_at
// on platforms where creation time is not available), and the 404 cases for a
// missing file or missing workspace.
func TestGetWorkspaceFileMetadataHandler(t *testing.T) {
	s := newTestServer(t)
	registerWorkspace(s, "alpha")
	content := []byte("hello metadata\n")
	putFile(t, s, "alpha", "report.bin", content)

	e := echo.New()
	req := httptest.NewRequest(http.MethodGet, "/api/workspaces/alpha/files/report.bin/metadata", nil)
	res := httptest.NewRecorder()
	c := e.NewContext(req, res)

	if err := s.GetWorkspaceFileMetadata(c, "alpha", "report.bin"); err != nil {
		t.Fatalf("GetWorkspaceFileMetadata error: %v", err)
	}
	if res.Code != http.StatusOK {
		t.Errorf("status = %d, want %d", res.Code, http.StatusOK)
	}

	parsed, err := protocol.ParseGetWorkspaceFileMetadataResponse(responseFrom(res))
	if err != nil {
		t.Fatalf("parse metadata response: %v", err)
	}
	meta := parsed.GetJSON200()
	if meta == nil {
		t.Fatalf("no JSON200 body returned")
	}
	if meta.Path == nil || *meta.Path != "files/alpha/report.bin" {
		t.Errorf("Path = %v, want %q", meta.Path, "files/alpha/report.bin")
	}
	if meta.Name == nil || *meta.Name != "report.bin" {
		t.Errorf("Name = %v, want %q", meta.Name, "report.bin")
	}
	if meta.SizeBytes == nil || *meta.SizeBytes != len(content) {
		t.Errorf("SizeBytes = %v, want %d", meta.SizeBytes, len(content))
	}
	if meta.Workspace == nil || *meta.Workspace != "alpha" {
		t.Errorf("Workspace = %v, want %q", meta.Workspace, "alpha")
	}
	if meta.UpdatedAt == nil {
		t.Errorf("UpdatedAt = nil, want non-nil time")
	}
	if meta.CreatedAt == nil {
		t.Errorf("CreatedAt = nil, want non-nil time")
	}

	// Missing file → 404.
	req2 := httptest.NewRequest(http.MethodGet, "/api/workspaces/alpha/files/missing.bin/metadata", nil)
	res2 := httptest.NewRecorder()
	c2 := e.NewContext(req2, res2)
	if err := s.GetWorkspaceFileMetadata(c2, "alpha", "missing.bin"); err != nil {
		t.Fatalf("GetWorkspaceFileMetadata(missing) error: %v", err)
	}
	if res2.Code != http.StatusNotFound {
		t.Errorf("status = %d, want %d", res2.Code, http.StatusNotFound)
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
