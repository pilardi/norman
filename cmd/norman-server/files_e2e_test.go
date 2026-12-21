package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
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
	mu                  sync.Mutex
	sandboxFiles        map[string][]byte
	workspaceStoreFiles map[string][]byte
}

// NewFakeWorkspaceManager creates a new fake workspace manager for testing.
func NewFakeWorkspaceManager() *FakeWorkspaceManager {
	return &FakeWorkspaceManager{
		sandboxFiles:        make(map[string][]byte),
		workspaceStoreFiles: make(map[string][]byte),
	}
}

// PullFileFromSandbox simulates pulling a file from the sandbox to the workspace store.
// In the fake implementation, it copies the file from the simulated sandbox files to the workspace store.
func (f *FakeWorkspaceManager) PullFileFromSandbox(ctx context.Context, workspace, sandboxPath, workspaceStorePath string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	content, ok := f.sandboxFiles[sandboxPath]
	if !ok {
		return fmt.Errorf("sandbox file not found: %s", sandboxPath)
	}

	// Store in workspace store (not server file system)
	f.workspaceStoreFiles[workspaceStorePath] = content
	return nil
}

// PushFileToSandbox simulates pushing a file from the workspace store to the sandbox.
// In the fake implementation, it copies the file from the workspace store to the simulated sandbox files.
func (f *FakeWorkspaceManager) PushFileToSandbox(ctx context.Context, workspace, workspaceStorePath, sandboxPath string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	content, ok := f.workspaceStoreFiles[workspaceStorePath]
	if !ok {
		return fmt.Errorf("workspace store file not found: %s", workspaceStorePath)
	}

	f.sandboxFiles[sandboxPath] = content
	return nil
}

// GetFileFromWorkspaceStore retrieves a file from the workspace store.
func (f *FakeWorkspaceManager) GetFileFromWorkspaceStore(workspaceStorePath string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	content, ok := f.workspaceStoreFiles[workspaceStorePath]
	if !ok {
		return nil, fmt.Errorf("workspace store file not found: %s", workspaceStorePath)
	}

	return content, nil
}

// ReadFileFromWorkspaceStore reads a file from the workspace store.
// This implements the env.Workspace interface method.
func (f *FakeWorkspaceManager) ReadFileFromWorkspaceStore(ctx context.Context, workspaceStorePath string) ([]byte, error) {
	return f.GetFileFromWorkspaceStore(workspaceStorePath)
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

// GetFileStatsFromSandbox gets file stats (size, updated_at) for a file from the workspace store.
func (f *FakeWorkspaceManager) GetFileStatsFromSandbox(ctx context.Context, workspace, sandboxPath string) (size int64, updatedAt *time.Time, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	content, ok := f.workspaceStoreFiles[sandboxPath]
	if !ok {
		return 0, nil, fmt.Errorf("workspace store file not found: %s", sandboxPath)
	}

	size = int64(len(content))
	now := time.Now()
	return size, &now, nil
}

// ListFilesFromWorkspaceStore lists files in the workspace store (sandbox) for a given workspace and root path.
func (f *FakeWorkspaceManager) ListFilesFromWorkspaceStore(ctx context.Context, workspace, workspaceStoreRoot string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	var files []string
	for path := range f.workspaceStoreFiles {
		// Only include files that are under the workspaceStoreRoot
		if strings.HasPrefix(path, workspaceStoreRoot) {
			files = append(files, path)
		}
	}
	return files, nil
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

	// Use the upload API to pull the file from the sandbox to the workspace store.
	e := echo.New()
	workspaceStorePathForUpload := filepath.Join("/", workspaceName, "e2e-test-artifact.bin")
	req := httptest.NewRequest(http.MethodPost, "/api/workspaces/"+workspaceName+"/files/upload", bytes.NewReader([]byte(fmt.Sprintf(`{"sandbox_path":"/tmp/e2e-test-artifact.bin","workspace_store_path":"%s"}`, workspaceStorePathForUpload))))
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
// 1. Puts test data into the workspace store.
// 2. Uses the mock workspace manager's PushFileToSandbox to push the file from the workspace store to the sandbox.
// 3. Uses the mock workspace manager's PullFileFromSandbox to pull the file from the sandbox back to the workspace store.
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

	// Define workspace store paths and sandbox path.
	workspaceStorePath := "/workspace-store/upload-test.bin"
	sandboxPath := "/tmp/e2e-push-pull-test.bin"
	pulledWorkspaceStorePath := "/workspace-store/pulled-test.bin"

	// Step 1: Put the test data into the workspace store.
	fakeWorkspaceManager.mu.Lock()
	fakeWorkspaceManager.workspaceStoreFiles[workspaceStorePath] = testData
	fakeWorkspaceManager.mu.Unlock()

	// Step 2: Push the file from the workspace store to the sandbox using the fake workspace manager's PushFileToSandbox.
	pushErr := fakeWorkspaceManager.PushFileToSandbox(context.Background(), workspaceName, workspaceStorePath, sandboxPath)
	if pushErr != nil {
		t.Fatalf("PushFileToSandbox failed: %v", pushErr)
	}

	// Step 3: Pull the file back using PullFileFromSandbox.
	pullErr := fakeWorkspaceManager.PullFileFromSandbox(context.Background(), workspaceName, sandboxPath, pulledWorkspaceStorePath)
	if pullErr != nil {
		t.Fatalf("PullFileFromSandbox failed: %v", pullErr)
	}

	// Step 4: Read the pulled file from the workspace store and compare bytes.
	pulledData, readErr := fakeWorkspaceManager.ReadFileFromWorkspaceStore(context.Background(), pulledWorkspaceStorePath)
	if readErr != nil {
		t.Fatalf("read pulled file from workspace store: %v", readErr)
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
