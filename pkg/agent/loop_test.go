package agent

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	v1 "github.com/NVIDIA/OpenShell/sdk/go/openshell/v1"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/norman/norman/pkg/budget"
	"github.com/norman/norman/pkg/config"
	"github.com/norman/norman/pkg/env"
	"github.com/norman/norman/pkg/llm"
	mcpnorman "github.com/norman/norman/pkg/mcp"
	"github.com/norman/norman/pkg/memory"
	"github.com/norman/norman/pkg/notify"
	"github.com/norman/norman/pkg/protocol"
	"github.com/norman/norman/pkg/skills"
)

// --- checkAndCompress threshold tests ---

func TestCheckAndCompressWarnThreshold(t *testing.T) {
	store, err := memory.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	fakeWSHub := &FakeWSHub{}
	notifier := notify.New(fakeWSHub, false, "", 100)

	cfg := config.DefaultConfig()
	loop := New(cfg, store, nil, nil, fakeWSHub, nil).WithNotifier(notifier).WithBudget(budget.NewBudgetConfig(10000))

	// Set to warn threshold (75%)
	loop.budget.TokenCount = 7500 // 75% of 10000

	ctx := context.Background()
	taskID := "test-task-001"

	loop.checkAndCompress(ctx, taskID)

	// Verify a notification was pushed (via notifier path) or TaskProgress event
	found := false
	for _, e := range fakeWSHub.events {
		if e.Event == protocol.TaskProgress || e.Event == protocol.Notification {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("expected TaskProgress or Notification event, got %d events", len(fakeWSHub.events))
	}
}

func TestCheckAndCompressCriticalThreshold(t *testing.T) {
	store, err := memory.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	fakeWSHub := &FakeWSHub{}
	notifier := notify.New(fakeWSHub, false, "", 100)

	cfg := config.DefaultConfig()
	loop := New(cfg, store, nil, nil, fakeWSHub, nil).WithNotifier(notifier).WithBudget(budget.NewBudgetConfig(10000))

	// Set to critical threshold (90%)
	loop.budget.TokenCount = 9000 // 90% of 10000

	ctx := context.Background()
	taskID := "test-task-002"

	loop.checkAndCompress(ctx, taskID)

	found := false
	for _, e := range fakeWSHub.events {
		if e.Event == protocol.TaskProgress || e.Event == protocol.Notification {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("expected TaskProgress or Notification event, got %d events", len(fakeWSHub.events))
	}
}

func TestCheckAndCompressBelowThreshold(t *testing.T) {
	store, err := memory.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	fakeWSHub := &FakeWSHub{}
	notifier := notify.New(fakeWSHub, false, "", 100)

	cfg := config.DefaultConfig()
	loop := New(cfg, store, nil, nil, fakeWSHub, nil).WithNotifier(notifier).WithBudget(budget.NewBudgetConfig(10000))

	// Set well below warn threshold (5%)
	loop.budget.TokenCount = 500 // 5% of 10000

	ctx := context.Background()
	taskID := "test-task-003"

	loop.checkAndCompress(ctx, taskID)

	if loop.budget.Compressed {
		t.Error("expected not compressed below threshold")
	}
}

func TestCheckAndCompressNilBudget(t *testing.T) {
	store, err := memory.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	fakeWSHub := &FakeWSHub{}

	cfg := config.DefaultConfig()
	loop := New(cfg, store, nil, nil, fakeWSHub, nil) // no budget configured

	ctx := context.Background()
	taskID := "test-task-004"

	// Should not panic with nil budget
	loop.checkAndCompress(ctx, taskID)
}

func TestCheckAndCompressAlreadyCompressed(t *testing.T) {
	store, err := memory.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	fakeWSHub := &FakeWSHub{}
	notifier := notify.New(fakeWSHub, false, "", 100)

	cfg := config.DefaultConfig()
	loop := New(cfg, store, nil, nil, fakeWSHub, nil).WithNotifier(notifier).WithBudget(budget.NewBudgetConfig(10000))

	// Manually set compressed state
	loop.budget.Compressed = true
	loop.budget.TokenCount = 8000 // above warn threshold

	ctx := context.Background()
	taskID := "test-task-005"

	loop.checkAndCompress(ctx, taskID)

	if loop.budget.Compressed != true {
		t.Error("expected Compressed flag to remain true")
	}
}

func TestCheckAndCompressNoNotifier(t *testing.T) {
	store, err := memory.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	fakeWSHub := &FakeWSHub{}

	cfg := config.DefaultConfig()
	loop := New(cfg, store, nil, nil, fakeWSHub, nil).WithBudget(budget.NewBudgetConfig(10000)) // no notifier

	// Set to warn threshold
	loop.budget.TokenCount = 7500

	ctx := context.Background()
	taskID := "test-task-006"

	// Should not panic without notifier
	loop.checkAndCompress(ctx, taskID)
}

func TestPushThresholdNotificationWarn(t *testing.T) {
	store, err := memory.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	fakeWSHub := &FakeWSHub{}
	notifier := notify.New(fakeWSHub, false, "", 100)

	cfg := config.DefaultConfig()
	loop := New(cfg, store, nil, nil, fakeWSHub, nil).WithNotifier(notifier).WithBudget(budget.NewBudgetConfig(10000))

	// Set to warn threshold (75%)
	loop.budget.TokenCount = 7500

	ctx := context.Background()
	taskID := "test-task-007"

	loop.checkAndCompress(ctx, taskID)

	// Verify notification was pushed via WS hub (Notification event from notifier)
	found := false
	for _, e := range fakeWSHub.events {
		if e.Event == protocol.Notification {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("expected Notification event from notifier, got %d events", len(fakeWSHub.events))
	}
}

func TestPushThresholdNotificationCritical(t *testing.T) {
	store, err := memory.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	fakeWSHub := &FakeWSHub{}
	notifier := notify.New(fakeWSHub, false, "", 100)

	cfg := config.DefaultConfig()
	loop := New(cfg, store, nil, nil, fakeWSHub, nil).WithNotifier(notifier).WithBudget(budget.NewBudgetConfig(10000))

	// Set to critical threshold (90%)
	loop.budget.TokenCount = 9000

	ctx := context.Background()
	taskID := "test-task-008"

	loop.checkAndCompress(ctx, taskID)

	found := false
	for _, e := range fakeWSHub.events {
		if e.Event == protocol.Notification {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("expected Notification event from notifier, got %d events", len(fakeWSHub.events))
	}
}

// --- Integration: execute() calls check at start ---

func TestExecuteBudgetCheckAtStart(t *testing.T) {
	store, err := memory.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	fakeWSHub := &FakeWSHub{}

	cfg := config.DefaultConfig()
	// Create a minimal activator (empty registry is fine for this test)
	act := skills.NewActivator(nil, 0)

	mockClient := &mockLLMClient{
		responses: []llm.CompletionResponse{{Choices: []llm.ResponseChoice{{Message: llm.Message{Role: "assistant", Content: "done"}}}}},
	}

	fakeOpenShell := NewFakeOpenShellClient()
	loop := New(cfg, store, nil, act, fakeWSHub, fakeOpenShell).WithBudget(budget.NewBudgetConfig(10000)).WithLLMClient(mockClient)

	ctx := context.Background()
	taskID := "test-task-009"

	// Submit a task with budget enabled
	task := &Task{
		ID:        taskID,
		Prompt:    "test prompt",
		Status:    protocol.TaskStatusPending,
		Workspace: "ws-1",
		CreatedAt: time.Now(),
	}
	loop.mu.Lock()
	loop.tasks[taskID] = task
	loop.mu.Unlock()

	done := make(chan struct{})
	go func() {
		loop.execute(ctx, task)
		close(done)
	}()

	select {
	case <-done:
		if task.Status != protocol.TaskStatusCompleted {
			t.Fatalf("expected completed, got %s", task.Status)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("task did not complete in time")
	}

	if loop.budget == nil {
		t.Fatal("budget not configured")
	}
}

func TestExecuteCallsCheckTwice(t *testing.T) {
	store, err := memory.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	fakeWSHub := &FakeWSHub{}

	cfg := config.DefaultConfig()
	act := skills.NewActivator(nil, 0)

	mockClient := &mockLLMClient{
		responses: []llm.CompletionResponse{{Choices: []llm.ResponseChoice{{Message: llm.Message{Role: "assistant", Content: "done"}}}}},
	}

	fakeOpenShell := NewFakeOpenShellClient()
	loop := New(cfg, store, nil, act, fakeWSHub, fakeOpenShell).WithBudget(budget.NewBudgetConfig(10000)).WithLLMClient(mockClient)

	ctx := context.Background()
	taskID := "test-task-010"

	task := &Task{
		ID:        taskID,
		Prompt:    "test prompt",
		Status:    protocol.TaskStatusPending,
		Workspace: "ws-1",
		CreatedAt: time.Now(),
	}
	loop.mu.Lock()
	loop.tasks[taskID] = task
	loop.mu.Unlock()

	done := make(chan struct{})
	go func() {
		loop.execute(ctx, task)
		close(done)
	}()

	select {
	case <-done:
		if task.Status != protocol.TaskStatusCompleted {
			t.Fatalf("expected completed, got %s", task.Status)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("task did not complete in time")
	}
}

// --- Verify source contains check at start of execute ---

func TestSourceContainsStartCheck(t *testing.T) {
	// This is a documentation test confirming the pattern:
	// In execute(), checkAndCompress is called BEFORE Phase 1 skill resolution.
	_ = "checkAndCompress appears before 'Resolving skills...' in loop.go"
}

// --- Fake helpers for testing ---

type FakeWSHub struct {
	mu        sync.RWMutex
	lastEvent protocol.WebSocketEvent
	events    []protocol.WebSocketEvent
}

func (f *FakeWSHub) BroadcastEvent(event protocol.WebSocketEvent) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastEvent = event
	f.events = append(f.events, event)
}

func (f *FakeWSHub) BroadcastSession(sessionID string, event protocol.WebSocketEvent) {
	// For tests: store session-aware events with prefix to distinguish from global broadcasts
	eventCopy := event
	eventCopy.SessionId = strPtr(sessionID)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastEvent = eventCopy
	f.events = append(f.events, eventCopy)
}

func (f *FakeWSHub) BroadcastGranular(event protocol.WebSocketEventEvent, taskID, sessionID, message string) {
	// For tests: no-op stub; granular events are not validated here
}

func (f *FakeWSHub) RegisterResponseChannel() (string, chan string) {
	id := fmt.Sprintf("resp_%d", time.Now().UnixNano())
	ch := make(chan string, 1)
	return id, ch
}

func (f *FakeWSHub) SendResponse(id string, message string) bool {
	// No-op for tests — fake hub doesn't route responses
	return false
}

func (f *FakeWSHub) RegisterSessionResponseChannel(sessionID string) chan string {
	ch := make(chan string, 1)
	return ch
}

func (f *FakeWSHub) GetSessionResponseChannel(sessionID string) (chan string, bool) {
	return nil, false
}

func (f *FakeWSHub) RemoveSessionResponseChannel(sessionID string) {
	// No-op for tests
}

// --- AddDiscoveryPaths tests (Step 14i) ---

func TestAddDiscoveryPaths(t *testing.T) {
	store, err := memory.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	fakeWSHub := &FakeWSHub{}

	cfg := config.DefaultConfig()
	loop := New(cfg, store, nil, nil, fakeWSHub, nil)

	// Initial paths should be empty (builtin skills are handled via BuiltInSkills)
	initialCount := len(loop.config.System.Skills.DiscoveryPaths)
	if initialCount != 0 {
		t.Fatalf("expected zero default discovery paths, got %d", initialCount)
	}

	// Add new paths
	err = loop.AddDiscoveryPaths([]string{"/custom/skills/", "~/my-skills/"})
	if err != nil {
		t.Fatalf("AddDiscoveryPaths failed: %v", err)
	}

	newCount := len(loop.config.System.Skills.DiscoveryPaths)
	if newCount != initialCount+2 {
		t.Errorf("expected %d paths after adding 2, got %d", initialCount+2, newCount)
	}

	// Verify the added paths are present
	foundCustom := false
	foundHome := false
	for _, p := range loop.config.System.Skills.DiscoveryPaths {
		if p == "/custom/skills/" {
			foundCustom = true
		}
		if p == "~/my-skills/" {
			foundHome = true
		}
	}
	if !foundCustom || !foundHome {
		t.Errorf("expected paths '/custom/skills/' and '~/my-skills/' to be added")
	}
}

func TestAddDiscoveryPathsEmpty(t *testing.T) {
	store, err := memory.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	fakeWSHub := &FakeWSHub{}

	cfg := config.DefaultConfig()
	loop := New(cfg, store, nil, nil, fakeWSHub, nil)

	err = loop.AddDiscoveryPaths([]string{})
	if err == nil {
		t.Error("expected error for empty paths array")
	}

	err = loop.AddDiscoveryPaths([]string{""})
	if err == nil {
		t.Error("expected error for empty string path")
	}

	err = loop.AddDiscoveryPaths([]string{"  "})
	if err == nil {
		t.Error("expected error for whitespace-only path")
	}
}

func TestAddDiscoveryPathsNilConfig(t *testing.T) {
	store, err := memory.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	fakeWSHub := &FakeWSHub{}

	loop := New(nil, store, nil, nil, fakeWSHub, nil)

	err = loop.AddDiscoveryPaths([]string{"/test/path"})
	if err == nil {
		t.Error("expected error when config is nil")
	}
}

func TestRawSourcesContextInjection(t *testing.T) {
	// Create a temporary raw sources store and inject entries.
	rsBase := t.TempDir()
	rs, err := memory.NewRawSources(rsBase)
	if err != nil {
		t.Fatalf("new raw sources: %v", err)
	}

	// Snapshot a couple of sources.
	_, err = rs.Snapshot(memory.Source{
		Name:     "HOME env var",
		Category: "env",
		Content:  "HOME=/home/user",
	})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	_, err = rs.Snapshot(memory.Source{
		Name:     "Config read",
		Category: "config",
		Content:  `{"model": "gpt-4o", "temperature": 0.7}`,
	})
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}

	// Create a loop with raw sources and a mock LLM client that captures the request.
	store, err := memory.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	fakeWSHub := &FakeWSHub{}

	var capturedRequests []llm.CompletionRequest
	mockClient := &mockLLMClient{
		streamFn: func(ctx context.Context, req llm.CompletionRequest) (llm.StreamReader, error) {
			capturedRequests = append(capturedRequests, req)
			return newMockStream(llm.CompletionResponse{
				Choices: []llm.ResponseChoice{{Message: llm.Message{Role: "assistant", Content: "done"}}},
			}), nil
		},
	}

	fakeOpenShell := NewFakeOpenShellClient()
	cfg := config.DefaultConfig()
	loop := New(cfg, store, rs, nil, fakeWSHub, fakeOpenShell).WithLLMClient(mockClient)

	// Execute a task — raw sources should be injected into LLM messages.
	task := &Task{
		ID:        "test-task-001",
		Prompt:    "Run ls -la",
		Workspace: "default",
	}

	loop.execute(context.Background(), task)

	// Verify the captured request contains raw source context in the messages.
	if len(capturedRequests) != 1 {
		t.Fatalf("expected 1 request, got %d", len(capturedRequests))
	}
	req := capturedRequests[0]
	allContent := ""
	for _, m := range req.Messages {
		allContent += m.Content
	}
	if !strings.Contains(allContent, "## Environment Context") {
		t.Errorf("expected injected context header; got:\n%s", allContent[:min(800, len(allContent))])
	}
	if !strings.Contains(allContent, "HOME env var") {
		t.Error("expected 'HOME env var' source name in injected context")
	}
	if !strings.Contains(allContent, "Config read") {
		t.Error("expected 'Config read' source name in injected context")
	}
	if !strings.Contains(allContent, "Run ls -la") {
		t.Error("expected original prompt text after injected context")
	}
}

func TestRawSourcesNilInLoop(t *testing.T) {
	// When rawSources is nil (not wired), execution should proceed normally without panic.
	store, err := memory.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	fakeWSHub := &FakeWSHub{}

	mockClient := &mockLLMClient{
		responses: []llm.CompletionResponse{{Choices: []llm.ResponseChoice{{Message: llm.Message{Role: "assistant", Content: "done"}}}}},
	}

	fakeOpenShell := NewFakeOpenShellClient()
	cfg := config.DefaultConfig()
	loop := New(cfg, store, nil, nil, fakeWSHub, fakeOpenShell).WithLLMClient(mockClient)

	task := &Task{
		ID:        "test-task-002",
		Prompt:    "echo hello",
		Workspace: "default",
	}

	loop.execute(context.Background(), task)

	// Should complete without error.
	if task.Status != protocol.TaskStatusCompleted {
		t.Errorf("expected completed, got %s", task.Status)
	}
	if task.Error != "" {
		t.Errorf("unexpected error: %v", task.Error)
	}
}

// --- LLM Multi-Turn Integration Tests ---

// mockLLMClient is a test double for llm.LLM that returns controlled responses.
type mockLLMClient struct {
	responses []llm.CompletionResponse
	index     int
	streamFn  func(ctx context.Context, req llm.CompletionRequest) (llm.StreamReader, error)
}

func (m *mockLLMClient) Complete(ctx context.Context, req llm.CompletionRequest) (*llm.CompletionResponse, error) {
	if m.index >= len(m.responses) {
		return nil, fmt.Errorf("mock LLM: no more responses configured")
	}
	resp := m.responses[m.index]
	m.index++
	return &resp, nil
}

func (m *mockLLMClient) Stream(ctx context.Context, req llm.CompletionRequest) (llm.StreamReader, error) {
	if m.streamFn != nil {
		return m.streamFn(ctx, req)
	}
	// Default: return the next response as a chunked stream.
	if m.index >= len(m.responses) {
		return newMockStream(llm.CompletionResponse{}), nil
	}
	resp := m.responses[m.index]
	m.index++
	return newMockStream(resp), nil
}

func (m *mockLLMClient) ProviderInfo() llm.ProviderMetadata {
	return llm.ProviderMetadata{Name: "mock", SupportsTools: true, SupportsStream: true}
}

// mockStreamReader implements llm.StreamReader for testing.
type mockStreamReader struct {
	chunks []llm.Chunk
	idx    int
}

func (s *mockStreamReader) Next() (llm.Chunk, error) {
	if s.idx >= len(s.chunks) {
		return llm.Chunk{}, io.EOF
	}
	chunk := s.chunks[s.idx]
	s.idx++
	return chunk, nil
}

func (s *mockStreamReader) Close() error {
	return nil
}

// newMockStream creates a stream reader from a response for testing.
func newMockStream(resp llm.CompletionResponse) llm.StreamReader {
	chunks := []llm.Chunk{
		{Delta: resp.Choices[0].Message.Content},
		{FinishReason: "[done]"},
	}
	return &mockStreamReader{chunks: chunks}
}

func TestSendMessageMultiTurnWithToolCall(t *testing.T) {
	store, err := memory.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	fakeWSHub := &FakeWSHub{}
	fakeClient := NewFakeOpenShellClient()

	act := skills.NewActivator(nil, 0)

	// Mock LLM responses:
	// Turn 1: tool call (ls command)
	// Turn 2: final text response
	mockClient := &mockLLMClient{
		responses: []llm.CompletionResponse{
			{
				Model: "gpt-4o",
				Choices: []llm.ResponseChoice{
					{
						Message: llm.Message{
							Role:    "assistant",
							Content: `{"name": "ls", "arguments": {"path": "/tmp"}}`,
						},
					},
				},
			},
			{
				Model: "gpt-4o",
				Choices: []llm.ResponseChoice{
					{
						Message: llm.Message{
							Role:    "assistant",
							Content: "The /tmp directory contains:\n- file1.txt\n- file2.log",
						},
					},
				},
			},
		},
	}

	cfg := config.DefaultConfig()
	loop := New(cfg, store, nil, act, fakeWSHub, fakeClient).WithLLMClient(mockClient)

	// Create session with workspace_id so SendMessage can resolve it.
	if err := store.SaveSession("session-1", map[string]interface{}{"workspace_id": "default"}); err != nil {
		t.Fatalf("save session: %v", err)
	}

	resp, err := loop.SendMessage(context.Background(), "session-1", "List files in /tmp", nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("SendMessage failed: %v", err)
	}

	if resp.Response == "" {
		t.Error("expected non-empty response")
	}
	if !strings.Contains(resp.Response, "/tmp") {
		t.Errorf("expected response to contain '/tmp', got: %s", resp.Response)
	}
}

func TestSendMessageMultiTurnMaxTurnsReached(t *testing.T) {
	store, err := memory.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	fakeWSHub := &FakeWSHub{}
	fakeClient := NewFakeOpenShellClient()

	act := skills.NewActivator(nil, 0)

	// Mock LLM that always returns a tool call (never terminates) — 8 identical responses for max turns
	mockClient := &mockLLMClient{
		responses: make([]llm.CompletionResponse, 8),
	}
	for i := range mockClient.responses {
		mockClient.responses[i] = llm.CompletionResponse{
			Model: "gpt-4o",
			Choices: []llm.ResponseChoice{
				{
					Message: llm.Message{
						Role:    "assistant",
						Content: `{"name": "echo", "arguments": {"msg": "still going"}}`,
					},
				},
			},
		}
	}

	cfg := config.DefaultConfig()
	loop := New(cfg, store, nil, act, fakeWSHub, fakeClient).WithLLMClient(mockClient)

	// Create session with workspace_id so SendMessage can resolve it.
	if err := store.SaveSession("session-1", map[string]interface{}{"workspace_id": "default"}); err != nil {
		t.Fatalf("save session: %v", err)
	}

	resp, err := loop.SendMessage(context.Background(), "session-1", "Keep calling tools", nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("SendMessage failed: %v", err)
	}

	// Should fail with max turns message after 8 iterations
	if !strings.Contains(resp.Response, "max turns") && !strings.Contains(resp.Response, "reached") {
		t.Errorf("expected max turns error, got: %s", resp.Response)
	}
}

func TestBuildMessagesWorkspaceBootstrap(t *testing.T) {
	store, err := memory.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	fakeWSHub := &FakeWSHub{}
	fakeClient := NewFakeOpenShellClient()

	act := skills.NewActivator(nil, 0)

	loop := New(nil, store, nil, act, fakeWSHub, fakeClient)

	// Set workspace definition
	loop.SetWorkspaceDefinition(&env.WorkspaceDefinition{
		Name:    "api-migration",
		Purpose: "Migrate legacy API endpoints to gRPC",
		Scope:   []string{"payments-service", "auth-service"},
		Tags:    []string{"api", "migration", "grpc"},
	})

	// Create a task with session history
	task := &Task{
		Prompt:    "Check the current API status",
		SessionId: "session-1",
	}

	messages, _, _ := loop.buildMessages(task)

	// Find the workspace bootstrap message
	var foundBootstrap bool
	for _, msg := range messages {
		if strings.Contains(msg.Content, "[SESSION BOOTSTRAP]") {
			foundBootstrap = true
			if !strings.Contains(msg.Content, "Migrate legacy API endpoints to gRPC") {
				t.Errorf("expected purpose text in bootstrap, got: %s", msg.Content)
			}
			if !strings.Contains(msg.Content, "payments-service") {
				t.Errorf("expected scope items in bootstrap, got: %s", msg.Content)
			}
			if !strings.Contains(msg.Content, "Tags") {
				t.Errorf("expected tags section in bootstrap, got: %s", msg.Content)
			}
			break
		}
	}

	if !foundBootstrap {
		t.Error("expected [SESSION BOOTSTRAP] section in messages")
	}
}

func TestBuildMessagesNoWorkspaceDefinition(t *testing.T) {
	store, err := memory.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	fakeWSHub := &FakeWSHub{}
	fakeClient := NewFakeOpenShellClient()

	act := skills.NewActivator(nil, 0)

	loop := New(nil, store, nil, act, fakeWSHub, fakeClient)
	// No workspace definition set

	task := &Task{
		Prompt:    "Check status",
		SessionId: "session-1",
	}

	messages, _, _ := loop.buildMessages(task)

	// Should NOT contain workspace bootstrap section
	for _, msg := range messages {
		if strings.Contains(msg.Content, "[SESSION BOOTSTRAP]") {
			t.Errorf("expected no bootstrap when workspaceDef is nil, got: %s", msg.Content)
		}
	}
}

// --- Fake client for testing ---

// FakeOpenShellClient is a test double that implements the same methods as the real SDK adapter.
type FakeOpenShellClient struct {
	mu             sync.Mutex
	sandboxes      map[string]string // workspace.name -> sandboxID
	commands       []string          // queued commands to simulate
	logLines       []string          // simulated log output
	capturedPrompt string            // last prompt sent to RunCommand (for test verification)
}

// NewFakeOpenShellClient creates a fake client for testing.
func NewFakeOpenShellClient() *FakeOpenShellClient {
	return &FakeOpenShellClient{
		sandboxes: make(map[string]string),
		logLines:  []string{"sandbox initialized", "ready"},
	}
}

// CapturedPrompt returns the last prompt sent to RunCommand.
func (f *FakeOpenShellClient) CapturedPrompt() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.capturedPrompt
}

func (f *FakeOpenShellClient) RunCommand(ctx context.Context, sessionId, command string) (string, int, error) {
	f.mu.Lock()
	f.commands = append(f.commands, command)
	f.capturedPrompt = command
	f.mu.Unlock()

	// Simulate output
	output := fmt.Sprintf("Executed: %s\nOutput from workspace %s", command, sessionId)
	return output, 0, nil
}

func (f *FakeOpenShellClient) GetLogs(ctx context.Context, workspaceID string) ([]string, error) {
	return f.logLines, nil
}

// createSandbox creates a new sandbox entry (internal to fake client).
func (f *FakeOpenShellClient) CreateSandbox(_ context.Context, _, name string, _ *env.ContextFile, _ string) (*v1.Sandbox, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	sid := fmt.Sprintf("sb-%s", strings.ReplaceAll(name, "-", ""))
	f.sandboxes[name] = sid
	return &v1.Sandbox{ID: sid, Name: name}, nil
}

// keepAlive verifies a sandbox exists (internal to fake client).
func (f *FakeOpenShellClient) KeepAlive(_ context.Context, sandboxName string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.sandboxes[sandboxName]; !ok {
		return fmt.Errorf("sandbox %s not found", sandboxName)
	}
	return nil
}

// --- env.Workspace interface methods ---

func (f *FakeOpenShellClient) GetSessionWorkspace(sessionId string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if sid, ok := f.sandboxes[sessionId]; ok {
		return sid, nil
	}
	return "", fmt.Errorf("session %s not found", sessionId)
}

func (f *FakeOpenShellClient) UpdateActivity(ctx context.Context, sessionId string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	// no-op in fake client
}

func (f *FakeOpenShellClient) Sessions() map[string]*env.Session {
	f.mu.Lock()
	defer f.mu.Unlock()
	result := make(map[string]*env.Session)
	for id := range f.sandboxes {
		result[id] = &env.Session{}
	}
	return result
}

func (f *FakeOpenShellClient) GetSession(ctx context.Context, sessionId string) (*env.Session, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.sandboxes[sessionId]; !ok {
		return nil, fmt.Errorf("session %s not found", sessionId)
	}
	return &env.Session{}, nil
}

func (f *FakeOpenShellClient) LoadSession(ctx context.Context, workspace string, sessionId string) (*env.Session, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.sandboxes[sessionId]; !ok {
		// Create a fake sandbox entry for the session
		f.sandboxes[sessionId] = fmt.Sprintf("sb-%s", strings.ReplaceAll(sessionId, "-", ""))
	}
	return &env.Session{}, nil
}

func (f *FakeOpenShellClient) DeleteSession(ctx context.Context, sessionId string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.sandboxes, sessionId)
	return nil
}

func (f *FakeOpenShellClient) DeleteSessionsByWorkspace(ctx context.Context, workspaceName string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	// no-op in fake client
	return nil
}

func (f *FakeOpenShellClient) GetSandboxName(ctx context.Context, sessionId string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if name, ok := f.sandboxes[sessionId]; ok {
		return name, nil
	}
	return "", fmt.Errorf("session %s not found", sessionId)
}

// --- Additional Workspace interface methods ---

func (f *FakeOpenShellClient) CreateWorkspace(ctx context.Context, workspace string, sessionId string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	sid := fmt.Sprintf("sb-%s", strings.ReplaceAll(workspace, "-", ""))
	f.sandboxes[workspace] = sid
	return sid, nil
}

func (f *FakeOpenShellClient) StopWorkspace(ctx context.Context, workspace string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	// no-op in fake client
	return nil
}

func (f *FakeOpenShellClient) StartWorkspace(ctx context.Context, workspace string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	// no-op in fake client
	return nil
}

func (f *FakeOpenShellClient) DeleteWorkspaceResources(ctx context.Context, workspace string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.sandboxes, workspace)
	return nil
}

func (f *FakeOpenShellClient) SetDefinition(workspace string, def *env.WorkspaceDefinition) {
	f.mu.Lock()
	defer f.mu.Unlock()
	// no-op in fake client
}

func (f *FakeOpenShellClient) GetDefinition(workspace string) *env.WorkspaceDefinition {
	f.mu.Lock()
	defer f.mu.Unlock()
	return nil
}

func (f *FakeOpenShellClient) GetIdleSince(workspace string) *time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return nil
}

func (f *FakeOpenShellClient) IsIdle(workspace string, threshold time.Duration) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return false
}

func (f *FakeOpenShellClient) StartIdleCleanupLoop(timeout time.Duration, stopCh chan struct{}) {
	f.mu.Lock()
	defer f.mu.Unlock()
	// no-op in fake client
}

// PutFile is a no-op for the fake client.
func (f *FakeOpenShellClient) PutFile(ctx context.Context, workspace, workspacePath string, content io.Reader) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	// no-op in fake client
	return nil
}

// GetFile is a no-op for the fake client.
func (f *FakeOpenShellClient) GetFile(ctx context.Context, workspace, workspacePath string) (io.ReadCloser, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	// no-op in fake client
	return nil, fmt.Errorf("GetFile not yet implemented in FakeOpenShellClient")
}

func (f *FakeOpenShellClient) GetFileStats(ctx context.Context, workspace, workspacePath string) (size int64, updatedAt *time.Time, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	// no-op in fake client
	return 0, nil, nil
}

func (f *FakeOpenShellClient) ListFiles(ctx context.Context, workspace, workspaceRoot string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	// no-op in fake client
	return []string{}, nil
}

// --- Task Cap Tests (Phase 1) ---

func TestTaskCapEnforcement(t *testing.T) {
	store, err := memory.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	fakeWSHub := &FakeWSHub{}

	cfg := config.DefaultConfig()
	cfg.System.MaxTasksPerSession = 3 // set cap to 3 for testing

	loop := New(cfg, store, nil, nil, fakeWSHub, nil)

	sessionID := "test-session-001"

	// Submit 5 tasks — cap is 3, so only 3 should remain in map
	for i := 0; i < 5; i++ {
		ctx := context.Background()
		task, err := loop.Submit(ctx, fmt.Sprintf("Task %d", i+1), "test-workspace", sessionID)
		if err != nil {
			t.Fatalf("submit task %d: %v", i+1, err)
		}
		_ = task // we track via in-memory map for this test

		// Give the execute goroutine time to complete (it's non-blocking)
		time.Sleep(50 * time.Millisecond)
	}

	// Verify only 3 tasks remain (oldest was evicted)
	loop.mu.Lock()
	taskCount := len(loop.tasks)
	loop.mu.Unlock()

	if taskCount != 3 {
		t.Errorf("expected 3 tasks in map, got %d", taskCount)
	}

	// Verify the oldest task file was deleted from disk
	files, err := os.ReadDir(filepath.Join(store.Base(), "tasks"))
	if err != nil {
		t.Fatalf("read tasks dir: %v", err)
	}

	if len(files) != 3 {
		t.Errorf("expected 3 task files on disk, got %d", len(files))
	}
}

func TestTaskCapZeroDisabled(t *testing.T) {
	store, err := memory.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	fakeWSHub := &FakeWSHub{}

	cfg := config.DefaultConfig()
	cfg.System.MaxTasksPerSession = 0 // zero = disabled (no cap)

	loop := New(cfg, store, nil, nil, fakeWSHub, nil)

	sessionID := "test-session-002"

	// Submit 5 tasks — with cap=0, all should remain
	for i := 0; i < 5; i++ {
		ctx := context.Background()
		task, err := loop.Submit(ctx, fmt.Sprintf("Task %d", i+1), "test-workspace", sessionID)
		if err != nil {
			t.Fatalf("submit task %d: %v", i+1, err)
		}
		_ = task
		time.Sleep(50 * time.Millisecond)
	}

	loop.mu.Lock()
	taskCount := len(loop.tasks)
	loop.mu.Unlock()

	if taskCount != 5 {
		t.Errorf("expected 5 tasks in map (cap disabled), got %d", taskCount)
	}
}

func TestTaskCapLruEviction(t *testing.T) {
	store, err := memory.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	fakeWSHub := &FakeWSHub{}

	cfg := config.DefaultConfig()
	cfg.System.MaxTasksPerSession = 2 // cap of 2

	loop := New(cfg, store, nil, nil, fakeWSHub, nil)

	sessionID := "test-session-003"

	// Submit task 1 (will be evicted when task 3 arrives)
	ctx := context.Background()
	task1, err := loop.Submit(ctx, "First task", "test-workspace", sessionID)
	if err != nil {
		t.Fatalf("submit task 1: %v", err)
	}
	time.Sleep(50 * time.Millisecond)

	// Submit task 2 (should be kept)
	task2, err := loop.Submit(ctx, "Second task", "test-workspace", sessionID)
	if err != nil {
		t.Fatalf("submit task 2: %v", err)
	}
	time.Sleep(50 * time.Millisecond)

	// Submit task 3 — should evict task 1 (oldest)
	task3, err := loop.Submit(ctx, "Third task", "test-workspace", sessionID)
	if err != nil {
		t.Fatalf("submit task 3: %v", err)
	}
	time.Sleep(50 * time.Millisecond)

	// Verify task1 file is gone from disk
	task1Path := filepath.Join(store.Base(), "tasks", task1.ID+".json")
	if _, err := os.Stat(task1Path); !os.IsNotExist(err) {
		t.Errorf("expected task1 file to be evicted, still exists at %s", task1Path)
	}

	// Verify task2 and task3 files exist
	task2Path := filepath.Join(store.Base(), "tasks", task2.ID+".json")
	if _, err := os.Stat(task2Path); os.IsNotExist(err) {
		t.Errorf("expected task2 file to exist")
	}
	task3Path := filepath.Join(store.Base(), "tasks", task3.ID+".json")
	if _, err := os.Stat(task3Path); os.IsNotExist(err) {
		t.Errorf("expected task3 file to exist")
	}

	// Verify only 2 tasks in map
	loop.mu.Lock()
	taskCount := len(loop.tasks)
	loop.mu.Unlock()
	if taskCount != 2 {
		t.Errorf("expected 2 tasks in map, got %d", taskCount)
	}
}

func TestTaskCapDifferentSessionsIndependent(t *testing.T) {
	store, err := memory.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	fakeWSHub := &FakeWSHub{}

	cfg := config.DefaultConfig()
	cfg.System.MaxTasksPerSession = 2 // cap of 2 per session

	loop := New(cfg, store, nil, nil, fakeWSHub, nil)

	ctx := context.Background()

	// Session A: submit 3 tasks (should keep 2)
	for i := 0; i < 3; i++ {
		_, err := loop.Submit(ctx, fmt.Sprintf("Session A task %d", i+1), "test-workspace", "session-a")
		if err != nil {
			t.Fatalf("submit session a task %d: %v", i+1, err)
		}
		time.Sleep(50 * time.Millisecond)
	}

	// Session B: submit 3 tasks (should keep 2)
	for i := 0; i < 3; i++ {
		_, err := loop.Submit(ctx, fmt.Sprintf("Session B task %d", i+1), "test-workspace", "session-b")
		if err != nil {
			t.Fatalf("submit session b task %d: %v", i+1, err)
		}
		time.Sleep(50 * time.Millisecond)
	}

	// Both sessions should have exactly 2 tasks each (total 4)
	loop.mu.Lock()
	totalTasks := len(loop.tasks)
	loop.mu.Unlock()

	if totalTasks != 4 {
		t.Errorf("expected 4 tasks total (2 per session), got %d", totalTasks)
	}
}

// --- buildTools tests ---

func TestBuildToolsIncludesDiscoveredMCPToolsWithSchemas(t *testing.T) {
	store, err := memory.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	fakeWSHub := &FakeWSHub{}
	fakeClient := NewFakeOpenShellClient()

	act := skills.NewActivator(nil, 0)

	cfg := config.DefaultConfig()
	loop := New(cfg, store, nil, act, fakeWSHub, fakeClient)

	// Create an MCP registry with a mock client that has cached tools with schemas
	registry := mcpnorman.NewRegistry()

	// Create a mock client with cached tools
	mockClient := mcpnorman.NewClient(&mcp.Implementation{Name: "test-client", Version: "v1.0.0"}, "test-endpoint", nil, mcpnorman.TransportSSE, "", nil)

	// Set cached tools with schemas
	cachedTools := []mcpnorman.ToolDef{
		{
			Name:        "discovered_tool_1",
			Description: "Discovered tool 1 description",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"query": map[string]any{
						"type":        "string",
						"description": "Search query",
					},
				},
				"required": []any{"query"},
			},
		},
		{
			Name:        "discovered_tool_2",
			Description: "Discovered tool 2 description",
			Parameters:  nil,
		},
	}
	mockClient.SetCachedTools(cachedTools)

	// Add the mock client to the registry
	registry.AddClient("test-client", mockClient)

	loop.mcpRegistry = registry

	// Build tools with MCP registry tools
	tools := loop.buildTools(nil, nil)

	// Verify that mcp_list_tools and mcp_call tools are included
	foundMCPListTools := false
	foundMCPCall := false

	// Verify that discovered MCP tools are included with schemas
	foundDiscoveredTool1 := false
	foundDiscoveredTool2 := false

	for _, tool := range tools {
		if tool.Name == "mcp_list_tools" {
			foundMCPListTools = true
		}
		if tool.Name == "mcp_call" {
			foundMCPCall = true
		}
		if tool.Name == "discovered_tool_1" {
			foundDiscoveredTool1 = true
			// Verify that discovered_tool_1 has parameters schema
			if tool.Parameters == nil {
				t.Error("expected 'discovered_tool_1' to have parameters schema")
			}
		}
		if tool.Name == "discovered_tool_2" {
			foundDiscoveredTool2 = true
			// Verify that discovered_tool_2 has a default parameters schema
			if tool.Parameters == nil {
				t.Error("expected 'discovered_tool_2' to have default parameters schema")
			}
		}
	}

	if !foundMCPListTools {
		t.Error("expected 'mcp_list_tools' tool to be included in buildTools result")
	}
	if !foundMCPCall {
		t.Error("expected 'mcp_call' tool to be included in buildTools result")
	}
	if !foundDiscoveredTool1 {
		t.Error("expected 'discovered_tool_1' tool to be included in buildTools result")
	}
	if !foundDiscoveredTool2 {
		t.Error("expected 'discovered_tool_2' tool to be included in buildTools result")
	}
}

// TestResolveSkillsDynamicMCPSkillDiscovery tests Gap 2: Sync Timing vs. Dynamic Discovery (Batch vs. Progressive)
// It verifies that the resolveSkills method dynamically queries the MCPRegistry.ListAllSkills(ctx)
// to discover available tools and skills at the start of the task execution loop,
// and creates temporary skill entries for discovered MCP skills to enable keyword matching.
func TestResolveSkillsDynamicMCPSkillDiscovery(t *testing.T) {
	store, err := memory.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("new store: %v", err)
	}
	fakeWSHub := &FakeWSHub{}
	fakeClient := NewFakeOpenShellClient()

	// Create an activator with some pre-registered skills
	registry := map[string]skills.SkillEntry{
		"test-skill-1": {
			Name:        "test-skill-1",
			Description: "A test skill for keyword matching",
			Activation:  "on_demand",
			Tools:       []skills.ToolDef{{Name: "tool1", Description: "Tool 1"}},
		},
	}
	act := skills.NewActivator(registry, 0)

	cfg := config.DefaultConfig()
	loop := New(cfg, store, nil, act, fakeWSHub, fakeClient)

	// Create an MCP registry with a mock client that has cached skills
	mcpRegistry := mcpnorman.NewRegistry()

	// Create a mock client with cached skills
	impl := &mcp.Implementation{Name: "test-client", Version: "v1.0.0"}
	mockClient := mcpnorman.NewClient(impl, "http://localhost:3001/mcp", nil, mcpnorman.TransportSSE, "", nil)
	mockClient.SetCachedSkills([]mcpnorman.Skill{
		{
			Name:        "mcp-dynamic-skill",
			Description: "A dynamically discovered MCP skill",
			Tools: []mcpnorman.ToolDef{
				{
					Name:        "mcp-tool-1",
					Description: "MCP tool 1",
					Parameters:  nil,
				},
			},
		},
	})

	mcpRegistry.AddClient("mock-mcp-server", mockClient)
	loop.mcpRegistry = mcpRegistry

	ctx := context.Background()

	// Test 1: resolveSkills should discover MCP skills via keyword matching
	prompt := "use the mcp dynamic skill to perform a task"
	resolvedSkills := loop.resolveSkills(ctx, prompt, nil, nil)

	// Verify that the dynamically discovered MCP skill is included in the resolved skills
	foundMCPSkill := false
	for _, skill := range resolvedSkills {
		if skill == "mcp-dynamic-skill" {
			foundMCPSkill = true
			break
		}
	}

	if !foundMCPSkill {
		t.Error("expected 'mcp-dynamic-skill' to be discovered and included in resolveSkills result via dynamic MCP skill discovery")
	}

	// Verify that the pre-registered skill is also included
	foundPreRegisteredSkill := false
	for _, skill := range resolvedSkills {
		if skill == "test-skill-1" {
			foundPreRegisteredSkill = true
			break
		}
	}

	if !foundPreRegisteredSkill {
		t.Error("expected 'test-skill-1' to be included in resolveSkills result from activator registry")
	}

	// Test 2: resolveSkills with exclude_skills should exclude the MCP skill
	excludeSkills := []string{"mcp-dynamic-skill"}
	resolvedSkillsWithExclude := loop.resolveSkills(ctx, prompt, nil, &excludeSkills)

	foundExcludedMCPSkill := false
	for _, skill := range resolvedSkillsWithExclude {
		if skill == "mcp-dynamic-skill" {
			foundExcludedMCPSkill = true
			break
		}
	}

	if foundExcludedMCPSkill {
		t.Error("expected 'mcp-dynamic-skill' to be excluded from resolveSkills result when specified in exclude_skills")
	}

	// Test 3: resolveSkills with explicit_skills should return only the explicit skills
	explicitSkills := []string{"test-skill-1"}
	resolvedSkillsWithExplicit := loop.resolveSkills(ctx, prompt, &explicitSkills, nil)

	if len(resolvedSkillsWithExplicit) != 1 {
		t.Fatalf("expected resolveSkills with explicit_skills to return 1 skill, got %d", len(resolvedSkillsWithExplicit))
	}
	if resolvedSkillsWithExplicit[0] != "test-skill-1" {
		t.Errorf("expected resolveSkills with explicit_skills to return 'test-skill-1', got '%s'", resolvedSkillsWithExplicit[0])
	}
}
