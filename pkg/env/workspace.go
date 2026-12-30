// Package env provides OpenShell session management for Norman workspaces.
package env

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	v1 "github.com/NVIDIA/OpenShell/sdk/go/openshell/v1"
	"github.com/norman/norman/pkg/config"
	"github.com/norman/norman/pkg/logging"
)

// SandboxName generates the OpenShell sandbox name from a workspace ID.
// The convention is "ws-" + the workspace ID with dashes removed, truncated to 15 characters.
// Returns an error if workspaceID is empty — a nil workspace is not valid.
func SandboxName(workspaceID string) (string, error) {
	if workspaceID == "" {
		return "", fmt.Errorf("workspace ID must not be empty")
	}
	cleanName := strings.ReplaceAll(workspaceID, "-", "")
	if len(cleanName) > 15 {
		cleanName = cleanName[:15]
	}
	return "ws-" + cleanName, nil
}

// SandboxName returns the actual SDK-assigned sandbox name for a workspace.
// It checks the cached definition first (set at creation time), falling back to
// the computed convention if no definition is available.
func (m *WorkspaceManager) SandboxName(workspaceID string) (string, error) {
	def := m.GetDefinition(workspaceID)
	if def != nil && def.SandboxName != "" {
		return def.SandboxName, nil
	}
	return SandboxName(workspaceID)
}

// WorkspaceManager manages workspace-to-sandbox mappings with context file injection.
type WorkspaceManager struct {
	mu          sync.Mutex
	client      *Client
	serverURL   string
	sessions    map[string]*Session             // session ID -> session
	definitions map[string]*WorkspaceDefinition // workspace name -> definition (lazy-loaded)
}

const (
	maxRetries  = 3
	baseBackoff = 1 * time.Second
	maxBackoff  = 8 * time.Second
)

// WorkspaceDefinition describes the identity and purpose of a workspace.
// It is injected into the LLM's system prompt so the agent understands
// what domain it is operating in, rather than just seeing a file tree.
type WorkspaceDefinition struct {
	Name        string   `json:"name"`
	Purpose     string   `json:"purpose"`         // High-level description of what this workspace addresses
	Scope       []string `json:"scope,omitempty"` // Subsystems/repos/services covered
	Tags        []string `json:"tags,omitempty"`  // Keywords for skill activation matching
	SandboxName string   `json:"sandbox_name"`    // Actual OpenShell-assigned sandbox name
}

// ToMap converts a WorkspaceDefinition to a map[string]interface{} for JSON persistence.
func (w *WorkspaceDefinition) ToMap() map[string]interface{} {
	m := map[string]interface{}{
		"name":         w.Name,
		"purpose":      w.Purpose,
		"sandbox_name": w.SandboxName,
	}
	if len(w.Scope) > 0 {
		scope := make([]interface{}, len(w.Scope))
		for i, s := range w.Scope {
			scope[i] = s
		}
		m["scope"] = scope
	}
	if len(w.Tags) > 0 {
		tags := make([]interface{}, len(w.Tags))
		for i, t := range w.Tags {
			tags[i] = t
		}
		m["tags"] = tags
	}
	return m
}

// FromMap reconstructs a WorkspaceDefinition from a persisted map.
func WorkspaceDefinitionFromMap(m map[string]interface{}) *WorkspaceDefinition {
	w := &WorkspaceDefinition{}
	if name, ok := m["name"].(string); ok {
		w.Name = name
	}
	if purpose, ok := m["purpose"].(string); ok {
		w.Purpose = purpose
	}
	if scope, ok := m["scope"].([]interface{}); ok {
		for _, v := range scope {
			if s, ok := v.(string); ok {
				w.Scope = append(w.Scope, s)
			}
		}
	}
	if tags, ok := m["tags"].([]interface{}); ok {
		for _, v := range tags {
			if t, ok := v.(string); ok {
				w.Tags = append(w.Tags, t)
			}
		}
	}
	if sandboxName, ok := m["sandbox_name"].(string); ok {
		w.SandboxName = sandboxName
	}
	return w
}

// NewWorkspaceManager creates a new workspace manager bound to an OpenShell client.
// It resolves the OpenShell gateway address and mTLS config internally from the system config.
func NewWorkspaceManager(cfg *config.SystemConfig, serverURL string) (*WorkspaceManager, error) {
	// Resolve OpenShell gateway address: env var > metadata.json.
	openShellAddr := cfg.OpenShell.Address
	if openShellAddr == "" {
		openShellAddr = ResolveGatewayAddress()
	}

	// Load mTLS certificates from the same gateway directory as metadata.json.
	metadataPath := filepath.Join(os.ExpandEnv("$HOME"), ".config", "openshell", "gateways", "openshell")
	tlsConfig := ResolveMTLSConfig(metadataPath)

	// Create real OpenShell SDK client with TLS config if available.
	// If the client fails to connect, return an error.
	openShellClient, err := NewClientWithTLS(openShellAddr, tlsConfig)
	if err != nil {
		return nil, fmt.Errorf("OpenShell gateway connection failed at %s: %w", openShellAddr, err)
	}

	return &WorkspaceManager{
		client:      openShellClient,
		serverURL:   serverURL,
		sessions:    make(map[string]*Session),
		definitions: make(map[string]*WorkspaceDefinition),
	}, nil
}

// CreateWorkspace creates a persistent OpenShell sandbox for the given workspace name.
// No session is created — sessions are created when a user opens a new session.
// Returns the sandbox name on success.
func (m *WorkspaceManager) CreateWorkspace(ctx context.Context, workspace string, sessionId string) (string, error) {
	ctxFile := &ContextFile{
		WorkspaceID:   workspace,
		WorkspaceName: workspace,
	}
	sandboxName, err := SandboxName(workspace)
	if err != nil {
		return "", fmt.Errorf("resolve sandbox name for workspace %s: %w", workspace, err)
	}
	sb, err := m.client.CreateSandbox(ctx, defaultProvider, sandboxName, ctxFile, sessionId)
	if err != nil {
		return "", fmt.Errorf("create workspace %s: %w", workspace, err)
	}

	// Wait for readiness with timeout
	waitCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()

	_, err = m.client.WaitReadyWithTimeout(waitCtx, defaultProvider, sb.Name, 2*time.Minute)
	if err != nil {
		return "", fmt.Errorf("wait ready workspace %s: %w", workspace, err)
	}

	logging.Info(ctx, "[env] Created workspace", slog.String("workspace", workspace), slog.String("sandbox_name", sb.Name), slog.String("passed_sandbox_name", sandboxName))

	return sb.Name, nil
}

// LoadSession returns an existing session for the workspace.
func (m *WorkspaceManager) LoadSession(ctx context.Context, workspaceId string, sessionId string) (*Session, error) {
	// Check cache first — sessions are always created with a valid sessionId.
	if session, ok := m.sessions[sessionId]; ok {
		return session, nil
	}

	// Try to recover a crashed sandbox
	session, err := m.refreshWorkspace(ctx, workspaceId, sessionId)
	if err != nil {
		return nil, err
	}

	m.sessions[sessionId] = session
	return session, nil
}

// refreshWorkspace attempts to find an existing sandbox by name.
// If the sandbox doesn't exist or cannot be recovered, it fails.
func (m *WorkspaceManager) refreshWorkspace(ctx context.Context, workspace string, sessionId string) (*Session, error) {
	var session *Session

	// Use the actual SDK-assigned sandbox name (falls back to computed convention).
	sandboxName, err := m.SandboxName(workspace)
	if err != nil {
		return nil, fmt.Errorf("resolve sandbox name for workspace %s: %w", workspace, err)
	}

	// Try to get existing sandbox by name (may be crashed/stopped).
	sb, err := m.client.GetSandbox(ctx, defaultProvider, sandboxName)
	if err != nil || sb == nil {
		return nil, fmt.Errorf("workspace '%s' does not exist (sandbox '%s') - cannot recover", workspace, sandboxName)
	}

	logging.Debug(ctx, "[env] Found existing sandbox", slog.String("sandbox_name", sandboxName), slog.String("workspace", workspace), slog.String("session_id", sessionId[:8]))
	session = NewSession(m.client, defaultProvider, sb.Name, workspace, sessionId)

	// Attempt recovery with retries
	for attempt := 0; attempt < maxRetries; attempt++ {
		waitCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		_, err = m.client.WaitReadyWithTimeout(waitCtx, defaultProvider, sb.Name, 30*time.Second)
		cancel()

		if err == nil {
			logging.Info(ctx, "[env] Sandbox is ready", slog.String("sandbox_name", sandboxName), slog.Int("attempt", attempt+1))
			return session, nil
		}

		backoff := time.Duration(attempt) * baseBackoff
		if backoff > maxBackoff {
			backoff = maxBackoff
		}
		logging.Error(ctx, "[env] WaitReady failed", slog.String("sandbox_name", sandboxName), slog.Int("attempt", attempt+1), slog.Int("max_retries", maxRetries), slog.String("backoff", backoff.String()), slog.Any("error", err))

		time.Sleep(backoff)
	}

	// All retries exhausted — fail
	return nil, fmt.Errorf("all recovery attempts failed for sandbox '%s'", sandboxName)
}

// CloseAll shuts down all active sessions.
func (m *WorkspaceManager) CloseAll(ctx context.Context) {
	for name, session := range m.sessions {
		if err := session.delete(ctx); err != nil {
			logging.Error(ctx, "[env] Error deleting session", slog.String("session_name", name), slog.Any("error", err))
		}
	}
	m.sessions = make(map[string]*Session)
	m.definitions = make(map[string]*WorkspaceDefinition)
}

// StopWorkspace stops a running workspace environment (preserves it for later start).
func (m *WorkspaceManager) StopWorkspace(ctx context.Context, workspace string) error {
	sandboxName, err := m.SandboxName(workspace)
	if err != nil {
		return fmt.Errorf("resolve sandbox name for workspace %s: %w", workspace, err)
	}
	logging.Info(ctx, "[env] StopWorkspace", slog.String("workspace", workspace), slog.String("sandbox_name", sandboxName))
	return m.client.StopSandbox(ctx, defaultProvider, sandboxName)
}

// StartWorkspace starts a stopped workspace environment. Returns error if environment doesn't exist.
func (m *WorkspaceManager) StartWorkspace(ctx context.Context, workspace string) error {
	sandboxName, err := m.SandboxName(workspace)
	if err != nil {
		return fmt.Errorf("resolve sandbox name for workspace %s: %w", workspace, err)
	}
	logging.Info(ctx, "[env] StartWorkspace", slog.String("workspace", workspace), slog.String("sandbox_name", sandboxName))
	return m.client.StartSandbox(ctx, defaultProvider, sandboxName)
}

// DeleteWorkspaceResources deletes the workspace's underlying environment resources.
func (m *WorkspaceManager) DeleteWorkspaceResources(ctx context.Context, workspace string) error {
	sandboxName, err := m.SandboxName(workspace)
	if err != nil {
		return fmt.Errorf("resolve sandbox name for workspace %s: %w", workspace, err)
	}
	return m.client.DeleteSandbox(ctx, defaultProvider, sandboxName)
}

// SetDefinition assigns a workspace definition to the manager's cache.
func (m *WorkspaceManager) SetDefinition(workspace string, def *WorkspaceDefinition) {
	if def != nil {
		m.definitions[workspace] = def
	} else {
		delete(m.definitions, workspace)
	}
}

// GetDefinition returns the cached workspace definition, or nil if not set.
func (m *WorkspaceManager) GetDefinition(workspace string) *WorkspaceDefinition {
	return m.definitions[workspace]
}

// Sessions returns a copy of the session map for iteration by external callers.
func (m *WorkspaceManager) Sessions() map[string]*Session {
	result := make(map[string]*Session, len(m.sessions))
	for k, v := range m.sessions {
		result[k] = v
	}
	return result
}

// GetIdleSince returns the time when the workspace was last active, or nil if never used.
func (m *WorkspaceManager) GetIdleSince(workspace string) *time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()

	if session, ok := m.sessions[workspace]; ok {
		return session.LastActivity()
	}
	return nil
}

// IsIdle checks if a workspace has been idle for longer than the given threshold.
func (m *WorkspaceManager) IsIdle(workspace string, threshold time.Duration) bool {
	lastUsed := m.GetIdleSince(workspace)
	if lastUsed == nil {
		return false // never used is not "idle" in the auto-stop sense
	}
	return time.Since(*lastUsed) > threshold
}

// UpdateActivity updates the last activity timestamp for a session by its ID.
func (m *WorkspaceManager) UpdateActivity(ctx context.Context, sessionId string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if session, ok := m.sessions[sessionId]; ok {
		now := time.Now()
		session.lastActivity = &now
		session.MarkActive()
	}
}

// StartIdleCleanupLoop starts a background goroutine that periodically checks
// for idle workspaces and stops them after the given timeout. Returns a cancel func.
func (m *WorkspaceManager) StartIdleCleanupLoop(timeout time.Duration, stopCh chan struct{}) {
	go func() {
		ticker := time.NewTicker(1 * time.Minute)
		defer ticker.Stop()

		for {
			select {
			case <-ticker.C:
				m.mu.Lock()
				for name, session := range m.sessions {
					if session.LastActivity() != nil && time.Since(*session.lastActivity) > timeout {
						// Mark as idle first, then stopped when auto-stopping
						session.MarkIdle()
						session.MarkStopped()
						logging.Error(context.Background(), "[env] Auto-stopping idle workspace", slog.String("workspace_name", name), slog.Duration("threshold", timeout))
						delete(m.sessions, name)
					}
				}
				m.mu.Unlock()

			case <-stopCh:
				return
			}
		}
	}()
}

// DefinitionAsSystemPrompt converts a WorkspaceDefinition into a markdown block
// suitable for injection into the LLM's system prompt. Returns empty string if no definition exists.
func (w *WorkspaceDefinition) AsSystemPrompt() string {
	if w == nil || w.Name == "" {
		return ""
	}

	var parts []string
	parts = append(parts, "## Workspace Identity")
	parts = append(parts, "")
	parts = append(parts, fmt.Sprintf("**Name:** %s", w.Name))

	if w.Purpose != "" {
		parts = append(parts, fmt.Sprintf("**Purpose:** %s", w.Purpose))
	}

	if len(w.Scope) > 0 {
		scopes := strings.Join(w.Scope, ", ")
		parts = append(parts, fmt.Sprintf("**Scope:** %s", scopes))
	}

	if len(w.Tags) > 0 {
		tags := strings.Join(w.Tags, ", ")
		parts = append(parts, fmt.Sprintf("**Tags:** %s", tags))
	}

	parts = append(parts, "")
	parts = append(parts, "When creating wiki entries or making decisions:")
	parts = append(parts, "- Tag entries with `workspace: <name>` for scoping")
	parts = append(parts, "- Match skills against workspace tags for domain-relevant activation")
	parts = append(parts, "- Preserve workspace-specific decisions during compression; discard generic filler")

	return strings.Join(parts, "\n")
}

// Compile-time interface satisfaction check.
var _ Workspace = (*WorkspaceManager)(nil)

// GetSession retrieves an existing session by ID. Returns NotFound error if non-existent.
func (m *WorkspaceManager) GetSession(ctx context.Context, sessionId string) (*Session, error) {
	m.mu.Lock()
	session, ok := m.sessions[sessionId]
	m.mu.Unlock()

	if !ok {
		return nil, fmt.Errorf("session %s not registered with workspace", sessionId)
	}

	return session, nil
}

// DeleteSession removes a session.
func (m *WorkspaceManager) DeleteSession(ctx context.Context, sessionId string) error {
	m.mu.Lock()
	session, ok := m.sessions[sessionId]
	delete(m.sessions, sessionId)
	m.mu.Unlock()

	if !ok {
		return fmt.Errorf("session %s not found for deletion", sessionId)
	}

	return session.delete(ctx)
}

// DeleteSessionsByWorkspace deletes all sessions associated with a given workspace name.
func (m *WorkspaceManager) DeleteSessionsByWorkspace(ctx context.Context, workspaceName string) error {
	// Match sessions by sandbox name pattern: "ws-" + workspace_name_without_dashes[:15]
	cleanName := strings.ReplaceAll(workspaceName, "-", "")
	if len(cleanName) > 15 {
		cleanName = cleanName[:15]
	}
	pattern := "ws-" + cleanName

	m.mu.Lock()
	var sessionIDs []string
	for id, session := range m.sessions {
		if session.sandbox != "" && strings.HasPrefix(session.sandbox, pattern) {
			sessionIDs = append(sessionIDs, id)
		}
	}
	m.mu.Unlock()

	for _, id := range sessionIDs {
		if err := m.DeleteSession(ctx, id); err != nil {
			logging.Error(ctx, "[env] Error deleting session", slog.String("session_id", id), slog.Any("error", err))
		}
	}

	return nil
}

// RunCommand executes a command string in the active sandbox.
// Returns combined stdout+stderr output, exit code, and any error.
func (m *WorkspaceManager) RunCommand(ctx context.Context, sessionId string, command string) (string, int, error) {
	m.mu.Lock()
	session, ok := m.sessions[sessionId]
	m.mu.Unlock()

	if !ok {
		return "", 1, fmt.Errorf("session %s not found", sessionId)
	}

	cmd := strings.Fields(command)
	result, err := session.client.RunCommand(ctx, defaultProvider, session.sandbox, cmd)
	if err != nil {
		return "", 1, fmt.Errorf("run command in sandbox %s: %w", session.sandbox, err)
	}

	var output strings.Builder
	output.WriteString(string(result.Stdout))
	if len(result.Stderr) > 0 {
		output.WriteString("\n")
		output.WriteString(string(result.Stderr))
	}
	return output.String(), result.ExitCode, nil
}

// RunCommandExec executes a command inside a sandbox and returns the ExecResult.
// This is used by the scheduler to run commands in the sandbox.
func (m *WorkspaceManager) RunCommandExec(ctx context.Context, provider, sandbox string, cmd []string) (*v1.ExecResult, error) {
	result, err := m.client.RunCommand(ctx, provider, sandbox, cmd)
	if err != nil {
		return nil, fmt.Errorf("exec in sandbox %s/%s: %w", provider, sandbox, err)
	}
	return result, nil
}

// GetLogs returns log lines for the session's sandbox.
func (m *WorkspaceManager) GetLogs(ctx context.Context, sessionId string) ([]string, error) {
	m.mu.Lock()
	session, ok := m.sessions[sessionId]
	m.mu.Unlock()

	if !ok {
		return nil, fmt.Errorf("session %s not found", sessionId)
	}

	sb, err := session.client.GetSandbox(ctx, defaultProvider, session.sandbox)
	if err != nil {
		return nil, fmt.Errorf("get sandbox logs: %w", err)
	}
	if sb == nil {
		return []string{}, nil
	}

	var lines []string
	for _, cond := range sb.Status.Conditions {
		lines = append(lines, fmt.Sprintf("[%s] %s: %s", cond.Type, cond.Reason, cond.Message))
	}
	return lines, nil
}

// GetSessionWorkspace returns the workspace name for a given session ID.
func (m *WorkspaceManager) GetSessionWorkspace(sessionId string) (string, error) {
	m.mu.Lock()
	session, ok := m.sessions[sessionId]
	m.mu.Unlock()

	if !ok {
		return "", fmt.Errorf("session %s not found", sessionId)
	}

	return session.workspace, nil
}

// PutFile streams content to the workspace's storage.
// The server streams the io.Reader directly to the sandbox storage.
func (m *WorkspaceManager) PutFile(ctx context.Context, workspace, workspacePath string, content io.Reader) error {
	sandboxName, err := m.SandboxName(workspace)
	if err != nil {
		return fmt.Errorf("resolve sandbox name for workspace %s: %w", workspace, err)
	}

	logging.Info(ctx, "[env] Streaming upload to workspace store via CLI",
		slog.String("workspace", workspace), slog.String("sandbox", sandboxName), slog.String("workspace_path", workspacePath))

	return m.cliUploadFromReader(ctx, sandboxName, workspacePath, content)
}

// cliUploadFromReader shells out to the OpenShell CLI `sandbox exec` command,
// reading content from the provided io.Reader via stdin and writing to the workspace path.
func (m *WorkspaceManager) cliUploadFromReader(ctx context.Context, sandboxName, workspacePath string, content io.Reader) error {
	// Disable TTY allocation so binary/multiline stdin isn't mangled
	cmd := exec.CommandContext(
		ctx,
		"openshell", "sandbox", "exec",
		"-n", sandboxName,
		"--no-tty",
		"--", "sh", "-c", fmt.Sprintf("cat > %q", workspacePath),
	)
	cmd.Stdin = content
	cmd.Stderr = os.Stderr

	if err := cmd.Start(); err != nil {
		logging.Error(ctx, "[env] CLI file upload from reader failed to start", slog.Any("error", err))
		return fmt.Errorf("CLI upload from reader to %s: %w", workspacePath, err)
	}

	if err := cmd.Wait(); err != nil {
		logging.Error(ctx, "[env] CLI file upload from reader failed", slog.Any("error", err))
		return fmt.Errorf("CLI upload from reader to %s: %w", workspacePath, err)
	}

	logging.Info(ctx, "[env] CLI file upload from reader completed", slog.String("sandbox", sandboxName), slog.String("workspace_path", workspacePath))
	return nil
}

// GetFile downloads content from the workspace's storage.
// The workspace streams the sandbox file content into the returned io.ReadCloser.
func (m *WorkspaceManager) GetFile(ctx context.Context, workspace, workspacePath string) (io.ReadCloser, error) {
	sandboxName, err := m.SandboxName(workspace)
	if err != nil {
		return nil, fmt.Errorf("resolve sandbox name for workspace %s: %w", workspace, err)
	}

	// Use CLI exec to cat the file to stdout
	cmd := exec.CommandContext(
		ctx,
		"openshell", "sandbox", "exec",
		"-n", sandboxName,
		"--no-tty",
		"--", "sh", "-c", fmt.Sprintf("cat %q", workspacePath),
	)
	cmd.Stderr = os.Stderr

	// Get the command's stdout pipe
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		logging.Error(ctx, "[env] CLI file download stdout pipe failed", slog.Any("error", err))
		return nil, fmt.Errorf("CLI download stdout pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		logging.Error(ctx, "[env] CLI file download start failed", slog.Any("error", err))
		stdout.Close()
		return nil, fmt.Errorf("CLI download start: %w", err)
	}

	// Return a ReadCloser that waits for the command to complete when closed
	return &cliDownloadReadCloser{
		ReadCloser: stdout,
		cmd:        cmd,
	}, nil
}

// cliDownloadReadCloser is an io.ReadCloser that wraps a command's stdout pipe
// and waits for the command to complete when Closed.
type cliDownloadReadCloser struct {
	io.ReadCloser
	cmd *exec.Cmd
}

func (r *cliDownloadReadCloser) Close() error {
	err := r.ReadCloser.Close()
	if err != nil {
		return err
	}
	// Wait for the command to complete
	return r.cmd.Wait()
}

// GetFileStats gets file stats (size, updated_at) for a file in the workspace.
func (m *WorkspaceManager) GetFileStats(ctx context.Context, workspace, workspacePath string) (size int64, updatedAt *time.Time, err error) {
	sandboxName, err := m.SandboxName(workspace)
	if err != nil {
		return 0, nil, fmt.Errorf("resolve sandbox name for workspace %s: %w", workspace, err)
	}

	// Run stat command to get file size and modification time
	// stat -c "%s %Y" <file-path> returns: size mtime (unix timestamp)
	cmd := []string{"stat", "-c", "%s %Y", workspacePath}
	result, err := m.client.RunCommand(ctx, defaultProvider, sandboxName, cmd)
	if err != nil {
		return 0, nil, fmt.Errorf("stat file %s in sandbox %s: %w", workspacePath, sandboxName, err)
	}

	if result.ExitCode != 0 {
		return 0, nil, fmt.Errorf("stat command failed with exit code %d: %s", result.ExitCode, string(result.Stderr))
	}

	// Parse output: "size mtime"
	output := strings.TrimSpace(string(result.Stdout))
	parts := strings.Split(output, " ")
	if len(parts) < 2 {
		return 0, nil, fmt.Errorf("unexpected stat output: %s", output)
	}

	size, err = parseInt64OrDefault(parts[0], 0)
	if err != nil {
		return 0, nil, fmt.Errorf("parse stat size: %w", err)
	}

	mtime, err := parseInt64OrDefault(parts[1], 0)
	if err != nil {
		return 0, nil, fmt.Errorf("parse stat mtime: %w", err)
	}

	updatedAtTime := time.Unix(mtime, 0)
	return size, &updatedAtTime, nil
}

// ListFiles lists files in the workspace for a given workspace and root path.
func (m *WorkspaceManager) ListFiles(ctx context.Context, workspace, workspaceRoot string) ([]string, error) {
	sandboxName, err := m.SandboxName(workspace)
	if err != nil {
		return nil, fmt.Errorf("resolve sandbox name for workspace %s: %w", workspace, err)
	}

	// Run find command to list files in the workspace root
	// find <workspaceRoot> -type f
	cmd := []string{"find", workspaceRoot, "-type", "f"}
	result, err := m.client.RunCommand(ctx, defaultProvider, sandboxName, cmd)
	if err != nil {
		return nil, fmt.Errorf("list files in workspace %s in sandbox %s: %w", workspaceRoot, sandboxName, err)
	}

	if result.ExitCode != 0 {
		return nil, fmt.Errorf("find command failed with exit code %d: %s", result.ExitCode, string(result.Stderr))
	}

	// Parse output: list of file paths
	output := strings.TrimSpace(string(result.Stdout))
	if output == "" {
		return []string{}, nil
	}

	files := strings.Split(output, "\n")
	var resultFiles []string
	for _, f := range files {
		f = strings.TrimSpace(f)
		if f != "" {
			resultFiles = append(resultFiles, f)
		}
	}
	return resultFiles, nil
}

// parseInt64OrDefault parses a string to int64, returning defaultValue on error.
func parseInt64OrDefault(s string, defaultValue int64) (int64, error) {
	var result int64
	var err error
	// Try to parse as integer
	for _, c := range s {
		if c < '0' || c > '9' {
			return defaultValue, fmt.Errorf("invalid number: %s", s)
		}
	}
	result, err = parseInt64(s)
	if err != nil {
		return defaultValue, err
	}
	return result, nil
}

// parseInt64 is a simple parser for integer strings.
func parseInt64(s string) (int64, error) {
	var result int64
	var neg bool
	if len(s) > 0 && s[0] == '-' {
		neg = true
		s = s[1:]
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, fmt.Errorf("invalid character: %c", c)
		}
		result = result*10 + int64(c-'0')
	}
	if neg {
		result = -result
	}
	return result, nil
}
