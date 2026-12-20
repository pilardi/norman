package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
	mu           sync.Mutex
	sandboxFiles map[string][]byte
}

// NewFakeWorkspaceManager creates a new fake workspace manager for testing.
func NewFakeWorkspaceManager() *FakeWorkspaceManager {
	return &FakeWorkspaceManager{
		sandboxFiles: make(map[string][]byte),
	}
}

// PullFileFromSandbox simulates pulling a file from the sandbox to server-side storage.
// In the fake implementation, it copies the file from the simulated sandbox files to the server path.
func (f *FakeWorkspaceManager) PullFileFromSandbox(ctx context.Context, workspace, sandboxPath, serverPath string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	content, ok := f.sandboxFiles[sandboxPath]
	if !ok {
		return fmt.Errorf("sandbox file not found: %s", sandboxPath)
	}

	return os.WriteFile(serverPath, content, 0644)
}

// PushFileToSandbox simulates pushing a file from server-side storage to the sandbox.
// In the fake implementation, it copies the file from the server path to the simulated sandbox files.
func (f *FakeWorkspaceManager) PushFileToSandbox(ctx context.Context, workspace, serverPath, sandboxPath string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	content, err := os.ReadFile(serverPath)
	if err != nil {
		return fmt.Errorf("read server file: %w", err)
	}

	f.sandboxFiles[sandboxPath] = content
	return nil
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

func (f *FakeWorkspaceManager) DeleteSessionsByWorkspace(workspaceName string) error {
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
// 1. Creates a workspace and simulates uploading a file to the sandbox.
// 2. Uses the upload API to pull the file from the sandbox to server-side storage.
// 3. Uses the download API to download the file from server-side storage.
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

	// Simulate the sandbox file by adding it to the fake workspace manager's sandbox files.
	sandboxPath := "/tmp/e2e-test-artifact.bin"
	fakeWorkspaceManager.mu.Lock()
	fakeWorkspaceManager.sandboxFiles[sandboxPath] = testData
	fakeWorkspaceManager.mu.Unlock()

	// Use the upload API to pull the file from the sandbox to server-side storage.
	e := echo.New()
	req := httptest.NewRequest(http.MethodPost, "/api/workspaces/"+workspaceName+"/files/upload", bytes.NewReader([]byte(`{"sandbox_path":"/tmp/e2e-test-artifact.bin"}`)))
	req.Header.Set(echo.HeaderContentType, echo.MIMEApplicationJSON)
	res := httptest.NewRecorder()
	c := e.NewContext(req, res)

	if err := s.UploadWorkspaceFile(c, workspaceName); err != nil {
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
// 1. Creates a server-side file.
// 2. Uses the mock workspace manager's PushFileToSandbox to push the file to the sandbox.
// 3. Uses the mock workspace manager's PullFileFromSandbox to pull the file back.
// 4. Compares the bytes byte-for-byte to ensure integrity.
func TestE2EFilePushPullWithMock(t *testing.T) {
	// Create a temporary directory for the test.
	base := t.TempDir()

	// Generate test data (random bytes).
	testData := make([]byte, 4096)
	if _, err := rand.Read(testData); err != nil {
		t.Fatalf("generate test data: %v", err)
	}

	dataHash := sha256.Sum256(testData)

	// Create a temporary server-side file.
	serverTempDir := filepath.Join(base, "server-temp")
	if err := os.MkdirAll(serverTempDir, 0755); err != nil {
		t.Fatalf("create server temp dir: %v", err)
	}

	serverFilePath := filepath.Join(serverTempDir, "upload-test.bin")
	if err := os.WriteFile(serverFilePath, testData, 0644); err != nil {
		t.Fatalf("write server file: %v", err)
	}

	// Create a fake workspace manager.
	fakeWorkspaceManager := NewFakeWorkspaceManager()

	workspaceName := "e2e-push-pull-ws-" + randomString(8)

	// Push the file to the sandbox using the fake workspace manager's PushFileToSandbox.
	sandboxPath := "/tmp/e2e-push-pull-test.bin"
	pushErr := fakeWorkspaceManager.PushFileToSandbox(context.Background(), workspaceName, serverFilePath, sandboxPath)
	if pushErr != nil {
		t.Fatalf("PushFileToSandbox failed: %v", pushErr)
	}

	// Now pull the file back using PullFileFromSandbox.
	pulledServerTempDir := filepath.Join(base, "pulled-server-temp")
	if err := os.MkdirAll(pulledServerTempDir, 0755); err != nil {
		t.Fatalf("create pulled server temp dir: %v", err)
	}

	pulledServerFilePath := filepath.Join(pulledServerTempDir, "pulled-test.bin")
	pullErr := fakeWorkspaceManager.PullFileFromSandbox(context.Background(), workspaceName, sandboxPath, pulledServerFilePath)
	if pullErr != nil {
		t.Fatalf("PullFileFromSandbox failed: %v", pullErr)
	}

	// Read the pulled file and compare bytes.
	pulledData, readErr := os.ReadFile(pulledServerFilePath)
	if readErr != nil {
		t.Fatalf("read pulled file: %v", readErr)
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
