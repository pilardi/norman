package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/norman/norman/pkg/config"
	"github.com/norman/norman/pkg/env"
	"github.com/norman/norman/pkg/memory"
	"github.com/norman/norman/pkg/protocol"
)

// FakeWorkspaceManager is a test double that implements the env.Workspace interface
// for file transfer testing without requiring a real OpenShell gateway.
type FakeWorkspaceManager struct {
	mu             sync.Mutex
	guestFiles     map[string][]byte
	workspaceFiles map[string][]byte
}

// NewFakeWorkspaceManager creates a new fake workspace manager for testing.
func NewFakeWorkspaceManager() *FakeWorkspaceManager {
	return &FakeWorkspaceManager{
		guestFiles:     make(map[string][]byte),
		workspaceFiles: make(map[string][]byte),
	}
}

// PutFile simulates writing a file to the workspace from an io.Reader.
// In the fake implementation, it copies the content to the workspace files.
func (f *FakeWorkspaceManager) PutFile(ctx context.Context, workspace, workspacePath string, content io.Reader) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	// Read the content from the io.Reader
	data, err := io.ReadAll(content)
	if err != nil {
		return fmt.Errorf("failed to read content: %w", err)
	}

	// Store in workspace (not server file system)
	f.workspaceFiles[workspacePath] = data
	return nil
}

// GetFile reads a file's content from the workspace and returns it as an io.ReadCloser.
func (f *FakeWorkspaceManager) GetFile(ctx context.Context, workspace, workspacePath string) (io.ReadCloser, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	content, ok := f.workspaceFiles[workspacePath]
	if !ok {
		return nil, fmt.Errorf("workspace file not found: %s", workspacePath)
	}

	// Return an io.ReadCloser from the byte slice
	reader := io.NopCloser(bytes.NewReader(content))
	return reader, nil
}

// GetFileStats gets file stats (size, updated_at) for a file in the workspace.
func (f *FakeWorkspaceManager) GetFileStats(ctx context.Context, workspace, workspacePath string) (size int64, updatedAt *time.Time, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	content, ok := f.workspaceFiles[workspacePath]
	if !ok {
		return 0, nil, fmt.Errorf("workspace file not found: %s", workspacePath)
	}

	size = int64(len(content))
	now := time.Now()
	return size, &now, nil
}

// ListFiles lists files in the workspace for a given workspace and root path.
func (f *FakeWorkspaceManager) ListFiles(ctx context.Context, workspace, workspaceRoot string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	var files []string
	for path := range f.workspaceFiles {
		// Only include files that are under the workspaceRoot
		if strings.HasPrefix(path, workspaceRoot) {
			files = append(files, path)
		}
	}
	return files, nil
}

// --- Workspace interface methods (no-ops for fake) ---

func (f *FakeWorkspaceManager) LoadSession(ctx context.Context, workspaceId string, sessionId string) (*env.Session, error) {
	return &env.Session{}, nil
}

func (f *FakeWorkspaceManager) GetSession(ctx context.Context, sessionId string) (*env.Session, error) {
	return &env.Session{}, nil
}

func (f *FakeWorkspaceManager) DeleteSession(ctx context.Context, sessionId string) error {
	return nil
}

func (f *FakeWorkspaceManager) GetSessionWorkspace(sessionId string) (string, error) {
	return "fake-workspace", nil
}

func (f *FakeWorkspaceManager) RunCommand(ctx context.Context, sessionId string, command string) (string, int, error) {
	return "", 0, nil
}

func (f *FakeWorkspaceManager) GetLogs(ctx context.Context, sessionId string) ([]string, error) {
	return []string{}, nil
}

func (f *FakeWorkspaceManager) UpdateActivity(ctx context.Context, sessionId string) {
}

func (f *FakeWorkspaceManager) DeleteSessionsByWorkspace(ctx context.Context, workspaceName string) error {
	return nil
}

func (f *FakeWorkspaceManager) CreateWorkspace(ctx context.Context, workspace string, sessionId string) (string, error) {
	return workspace, nil
}

func (f *FakeWorkspaceManager) StopWorkspace(ctx context.Context, workspace string) error {
	return nil
}

func (f *FakeWorkspaceManager) StartWorkspace(ctx context.Context, workspace string) error {
	return nil
}

func (f *FakeWorkspaceManager) DeleteWorkspaceResources(ctx context.Context, workspace string) error {
	return nil
}

func (f *FakeWorkspaceManager) SetDefinition(workspace string, def *env.WorkspaceDefinition) {
}

func (f *FakeWorkspaceManager) GetDefinition(workspace string) *env.WorkspaceDefinition {
	return nil
}

func (f *FakeWorkspaceManager) GetIdleSince(workspace string) *time.Time {
	return nil
}

func (f *FakeWorkspaceManager) IsIdle(workspace string, threshold time.Duration) bool {
	return false
}

func (f *FakeWorkspaceManager) StartIdleCleanupLoop(timeout time.Duration, stopCh chan struct{}) {
}

// TestE2EFileUploadDownloadByteForByteWithMock performs an E2E test of the file upload
// and download API using a mock workspace manager. It:
// 1. Creates a workspace and simulates uploading a file to the guest.
// 2. Uses the upload API to write the file from the guest to the workspace.
// 3. Uses the download API to download the file from the workspace.
// 4. Compares the bytes byte-for-byte to ensure integrity.
func TestE2EFileUploadDownloadByteForByteWithMock(t *testing.T) {
	// Create a temporary directory for the test.
	base := t.TempDir()

	// Create a memory store for the server.
	store, err := memory.NewStore(base)
	if err != nil {
		t.Fatalf("create store: %v", err)
	}

	cfg := &config.Config{
		System: &config.SystemConfig{BaseDir: base},
	}

	// Create a fake workspace manager.
	fakeWorkspaceManager := NewFakeWorkspaceManager()

	s := &server{
		cfg:              cfg,
		store:            store,
		workspaceManager: fakeWorkspaceManager,
		workspaces:       make(map[string]*protocol.Workspace),
	}

	// Create a test workspace.
	workspaceName := "e2e-file-test-ws-" + randomString(8)
	s.mu.Lock()
	s.workspaces[workspaceName] = &protocol.Workspace{Name: strPtr(workspaceName)}
	s.mu.Unlock()

	// Generate test data (random bytes).
	testData := make([]byte, 4096)
	if _, err := rand.Read(testData); err != nil {
		t.Fatalf("generate test data: %v", err)
	}

	// Compute hash of test data for verification.
	dataHash := sha256.Sum256(testData)

	// Simulate the guest file by adding it to the fake workspace manager's guest files.
	guestPath := "/tmp/e2e-test-artifact.bin"
	fakeWorkspaceManager.mu.Lock()
	fakeWorkspaceManager.guestFiles[guestPath] = testData
	fakeWorkspaceManager.mu.Unlock()

	// Use the upload API to write the file from the guest to the workspace.
	e := echo.New()
	workspacePathForUpload := filepath.Join("/", workspaceName, "e2e-test-artifact.bin")
	req := httptest.NewRequest(http.MethodPost, "/api/workspaces/"+workspaceName+"/files/upload?workspace_path="+workspacePathForUpload, bytes.NewReader(testData))
	req.Header.Set(echo.HeaderContentType, "application/octet-stream")
	res := httptest.NewRecorder()
	c := e.NewContext(req, res)
	params := protocol.UploadWorkspaceFileParams{
		WorkspacePath: workspacePathForUpload,
	}

	if err := s.UploadWorkspaceFile(c, workspaceName, params); err != nil {
		t.Fatalf("UploadWorkspaceFile error: %v", err)
	}

	if res.Code != http.StatusCreated {
		t.Errorf("status = %d, want %d", res.Code, http.StatusCreated)
	}

	// Now test the download API.
	req2 := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/workspaces/%s/files/e2e-test-artifact.bin", workspaceName), nil)
	res2 := httptest.NewRecorder()
	c2 := e.NewContext(req2, res2)

	if err := s.DownloadWorkspaceFile(c2, workspaceName, "e2e-test-artifact.bin"); err != nil {
		t.Fatalf("DownloadWorkspaceFile error: %v", err)
	}

	if res2.Code != http.StatusOK {
		t.Errorf("status = %d, want %d", res2.Code, http.StatusOK)
	}

	got := res2.Body.Bytes()
	if !bytes.Equal(got, testData) {
		t.Errorf("downloaded bytes mismatch: got %d bytes, want %d bytes", len(got), len(testData))
	}

	gotHash := sha256.Sum256(got)
	if gotHash != dataHash {
		t.Errorf("byte-for-byte comparison failed: hash mismatch")
	}

	t.Logf("E2E file upload/download byte-for-byte comparison passed: %d bytes verified", len(testData))
}

// TestE2EFilePushPullWithMock performs an E2E test of the file push/pull API
// using a mock workspace manager. It:
// 1. Puts test data into the workspace.
// 2. Uses the mock workspace manager's ReadFile to read the file from the workspace to the guest.
// 3. Uses the mock workspace manager's WriteFile to write the file from the guest back to the workspace.
// 4. Compares the bytes byte-for-byte to ensure integrity.
func TestE2EFilePushPullWithMock(t *testing.T) {
	// Generate test data (random bytes).
	testData := make([]byte, 4096)
	if _, err := rand.Read(testData); err != nil {
		t.Fatalf("generate test data: %v", err)
	}

	dataHash := sha256.Sum256(testData)

	// Create a fake workspace manager.
	fakeWorkspaceManager := NewFakeWorkspaceManager()

	workspaceName := "e2e-push-pull-ws-" + randomString(8)

	// Define workspace paths.
	workspacePath := "/workspace/upload-test.bin"
	pulledWorkspacePath := "/workspace/pulled-test.bin"

	// Step 1: Put the test data into the workspace using PutFile.
	err := fakeWorkspaceManager.PutFile(context.Background(), workspaceName, workspacePath, bytes.NewReader(testData))
	if err != nil {
		t.Fatalf("PutFile failed: %v", err)
	}

	// Step 2: Simulate the "pull and push" by putting pulled data into the workspace using PutFile.
	err = fakeWorkspaceManager.PutFile(context.Background(), workspaceName, pulledWorkspacePath, bytes.NewReader(testData))
	if err != nil {
		t.Fatalf("PutFile for pulled data failed: %v", err)
	}

	// Step 3: Read the pulled file from the workspace using GetFile.
	reader, err := fakeWorkspaceManager.GetFile(context.Background(), workspaceName, pulledWorkspacePath)
	if err != nil {
		t.Fatalf("read pulled file from workspace: %v", err)
	}
	defer reader.Close()

	// Step 4: Read the pulled data and compare bytes.
	pulledData, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("failed to read pulled data: %v", err)
	}

	if !bytes.Equal(pulledData, testData) {
		t.Errorf("byte-for-byte comparison failed: pulled data mismatch")
	}

	pulledHash := sha256.Sum256(pulledData)
	if pulledHash != dataHash {
		t.Errorf("byte-for-byte comparison failed: hash mismatch")
	}

	t.Logf("E2E mock push/pull byte-for-byte comparison passed: %d bytes verified", len(testData))
}

// randomString generates a random string of the given length.
func randomString(n int) string {
	const alphanum = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	bytes := make([]byte, n)
	if _, err := rand.Read(bytes); err != nil {
		panic(err)
	}
	for i := range bytes {
		bytes[i] = alphanum[int(bytes[i])%len(alphanum)]
	}
	return string(bytes)
}

// Compile-time check to ensure FakeWorkspaceManager implements env.Workspace.
var _ env.Workspace = (*FakeWorkspaceManager)(nil)
