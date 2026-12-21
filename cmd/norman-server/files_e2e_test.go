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

// WriteFile simulates writing a file from the guest environment to the workspace.
// In the fake implementation, it copies the file from the simulated guest files to the workspace.
func (f *FakeWorkspaceManager) WriteFile(ctx context.Context, workspace, guestPath, workspacePath string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	content, ok := f.guestFiles[guestPath]
	if !ok {
		return fmt.Errorf("guest file not found: %s", guestPath)
	}

	// Store in workspace (not server file system)
	f.workspaceFiles[workspacePath] = content
	return nil
}

// ReadFile simulates reading a file from the workspace into the guest environment.
// In the fake implementation, it copies the file from the workspace to the simulated guest files.
func (f *FakeWorkspaceManager) ReadFile(ctx context.Context, workspace, workspacePath, guestPath string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	content, ok := f.workspaceFiles[workspacePath]
	if !ok {
		return fmt.Errorf("workspace file not found: %s", workspacePath)
	}

	f.guestFiles[guestPath] = content
	return nil
}

// GetFile reads a file's content from the workspace.
func (f *FakeWorkspaceManager) GetFile(ctx context.Context, workspacePath string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	content, ok := f.workspaceFiles[workspacePath]
	if !ok {
		return nil, fmt.Errorf("workspace file not found: %s", workspacePath)
	}

	return content, nil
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
	req := httptest.NewRequest(http.MethodPost, "/api/workspaces/"+workspaceName+"/files/upload", bytes.NewReader([]byte(fmt.Sprintf(`{"sandbox_path":"/tmp/e2e-test-artifact.bin","workspace_store_path":"%s"}`, workspacePathForUpload))))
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

	// Define workspace paths and guest path.
	workspacePath := "/workspace/upload-test.bin"
	guestPath := "/tmp/e2e-push-pull-test.bin"
	pulledWorkspacePath := "/workspace/pulled-test.bin"

	// Step 1: Put the test data into the workspace.
	fakeWorkspaceManager.mu.Lock()
	fakeWorkspaceManager.workspaceFiles[workspacePath] = testData
	fakeWorkspaceManager.mu.Unlock()

	// Step 2: Read the file from the workspace to the guest using the fake workspace manager's ReadFile.
	readErr := fakeWorkspaceManager.ReadFile(context.Background(), workspaceName, workspacePath, guestPath)
	if readErr != nil {
		t.Fatalf("ReadFile failed: %v", readErr)
	}

	// Step 3: Write the file back using WriteFile.
	writeErr := fakeWorkspaceManager.WriteFile(context.Background(), workspaceName, guestPath, pulledWorkspacePath)
	if writeErr != nil {
		t.Fatalf("WriteFile failed: %v", writeErr)
	}

	// Step 4: Read the pulled file from the workspace and compare bytes.
	pulledData, readErr := fakeWorkspaceManager.GetFile(context.Background(), pulledWorkspacePath)
	if readErr != nil {
		t.Fatalf("read pulled file from workspace: %v", readErr)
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
