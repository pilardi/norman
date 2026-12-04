package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/norman/norman/pkg/llm"
)

// ToolUsage represents a tool invocation with its name and arguments.
type ToolUsage struct {
	Name      string                 `json:"name"`
	Arguments map[string]interface{} `json:"arguments,omitempty"`
}

// ToolResult represents a structured result from a tool execution.
type ToolResult struct {
	Status  string `json:"status"`
	Message string `json:"message,omitempty"`
	Error   string `json:"error,omitempty"`
}

// formatToolResult formats a tool result as a JSON string.
func formatToolResult(status, message, errorStr string) string {
	result := ToolResult{
		Status: status,
	}
	if message != "" {
		result.Message = message
	}
	if errorStr != "" {
		result.Error = errorStr
	}
	data, _ := json.Marshal(result)
	return string(data)
}

// formatToolOutput formats the tool output as a structured JSON string based on execution result.
func formatToolOutput(output string, exitCode int, err error) string {
	if err != nil {
		return formatToolResult("error", "", err.Error())
	}
	if exitCode != 0 {
		return formatToolResult("error", "", fmt.Sprintf("Command failed with exit code %d. Output: %s", exitCode, output))
	}
	return formatToolResult("success", output, "")
}

// AgentResponse represents the structured response from processing a chat message.
type AgentResponse struct {
	SessionID       string      `json:"session_id"`
	Response        string      `json:"response,omitempty"`
	ThinkingContent string      `json:"thinking_content,omitempty"`
	ToolsUsed       []ToolUsage `json:"tools_used,omitempty"`
	TaskCreated     bool        `json:"task_created"`
	TaskID          string      `json:"task_id,omitempty"`
	TokenUsage      *llm.Usage  `json:"token_usage,omitempty"`
}

// dispatchToolCall dispatches a tool call to the appropriate handler.
func (l *Loop) dispatchToolCall(ctx context.Context, sessionId string, name string, argsRaw string) (string, int, error) {
	switch name {
	case "bash":
		return l.handleBash(ctx, sessionId, argsRaw)
	case "read_file":
		return l.handleReadFile(ctx, sessionId, argsRaw)
	case "write_file":
		return l.handleWriteFile(ctx, sessionId, argsRaw)
	case "list_dir":
		return l.handleListDir(sessionId, argsRaw)
	case "find_files":
		return l.handleFindFiles(sessionId, argsRaw)
	case "ask_user":
		return l.handleAskUser(sessionId, argsRaw)
	case "notify":
		return l.handleNotify(argsRaw)
	case "ask_continue_or_abort":
		return l.handleAskContinueOrAbort(sessionId, argsRaw)
	case "file_diff":
		return l.handleFileDiff(ctx, sessionId, argsRaw)
	case "mcp_list_tools":
		return l.handleMCPListTools(sessionId, argsRaw)
	case "mcp_call":
		return l.handleMCPCall(sessionId, argsRaw)
	default:
		// Fall back to raw RunCommand for activated skill tools
		output, exitCode, err := l.Ws.RunCommand(ctx, sessionId, argsRaw)
		return output, exitCode, err
	}
}

// handleBash executes a shell command inside the workspace.
func (l *Loop) handleBash(ctx context.Context, sessionId string, argsRaw string) (string, int, error) {
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(argsRaw), &args); err != nil {
		return formatToolResult("error", "", fmt.Errorf("parse bash args: %w", err).Error()), 0, fmt.Errorf("parse bash args: %w", err)
	}

	cmd, ok := args["command"].(string)
	if !ok || cmd == "" {
		return formatToolResult("error", "", "bash requires a 'command' field (string)"), 0, fmt.Errorf("bash requires a 'command' field (string)")
	}

	// SECURITY GUARDRAIL: Check for destructive commands
	if isDestructiveCommand(cmd) {
		approved, err := l.askPermissionForAction(sessionId, fmt.Sprintf("Destructive shell command: %s", cmd))
		if err != nil {
			return formatToolResult("error", "", fmt.Errorf("bash permission denied: %w", err).Error()), 0, fmt.Errorf("bash permission denied: %w", err)
		}
		if !approved {
			return formatToolResult("error", "", "Action denied by user"), 0, fmt.Errorf("bash: action denied by user")
		}
	}

	output, exitCode, err := l.Ws.RunCommand(ctx, sessionId, cmd)
	return formatToolOutput(output, exitCode, err), exitCode, err
}

// handleReadFile reads a file inside the workspace and returns its content.
func (l *Loop) handleReadFile(ctx context.Context, sessionId string, argsRaw string) (string, int, error) {
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(argsRaw), &args); err != nil {
		return formatToolResult("error", "", fmt.Errorf("parse read_file args: %w", err).Error()), 0, fmt.Errorf("parse read_file args: %w", err)
	}

	path, ok := args["path"].(string)
	if !ok || path == "" {
		return formatToolResult("error", "", "read_file requires a 'path' field (string)"), 0, fmt.Errorf("read_file requires a 'path' field (string)")
	}

	output, exitCode, err := l.Ws.RunCommand(ctx, sessionId, "cat "+shellEscape(path))
	return formatToolOutput(output, exitCode, err), exitCode, err
}

// handleWriteFile writes content to a file inside the workspace.
func (l *Loop) handleWriteFile(ctx context.Context, sessionId string, argsRaw string) (string, int, error) {
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(argsRaw), &args); err != nil {
		return formatToolResult("error", "", fmt.Errorf("parse write_file args: %w", err).Error()), 0, fmt.Errorf("parse write_file args: %w", err)
	}

	path, ok := args["path"].(string)
	if !ok || path == "" {
		return formatToolResult("error", "", "write_file requires a 'path' field (string)"), 0, fmt.Errorf("write_file requires a 'path' field (string)")
	}

	content, ok := args["content"].(string)
	if !ok {
		return formatToolResult("error", "", "write_file requires a 'content' field (string)"), 0, fmt.Errorf("write_file requires a 'content' field (string)")
	}

	// SECURITY GUARDRAIL: Check for critical file paths
	if isCriticalFile(path) {
		approved, err := l.askPermissionForAction(sessionId, fmt.Sprintf("Write to critical file: %s", path))
		if err != nil {
			return formatToolResult("error", "", fmt.Errorf("write_file permission denied: %w", err).Error()), 1, fmt.Errorf("write_file permission denied: %w", err)
		}
		if !approved {
			return formatToolResult("error", "", "Action denied by user"), 1, fmt.Errorf("write_file: action denied by user")
		}
	}

	// Get the session from the WorkspaceManager
	session, err := l.Ws.GetSession(ctx, sessionId)
	if err != nil {
		return formatToolResult("error", "", fmt.Errorf("get session for write_file: %w", err).Error()), 1, fmt.Errorf("get session for write_file: %w", err)
	}
	// Use the session's WriteFile method which properly handles file writing
	err = session.WriteFile(ctx, path, content)
	if err != nil {
		return formatToolResult("error", "", fmt.Errorf("write_file: %w", err).Error()), 1, fmt.Errorf("write_file: %w", err)
	}
	return formatToolResult("success", "File written successfully.", ""), 0, nil
}

// handleAskUser asks the connected user a question and waits for their response.
// Returns the user's answer as a string (or an error if no response within timeout).
func (l *Loop) handleAskUser(sessionId string, argsRaw string) (string, int, error) {
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(argsRaw), &args); err != nil {
		return formatToolResult("error", "", fmt.Errorf("parse ask_user args: %w", err).Error()), 0, fmt.Errorf("parse ask_user args: %w", err)
	}

	question, ok := args["question"].(string)
	if !ok || question == "" {
		return formatToolResult("error", "", "ask_user requires a 'question' field (string)"), 0, fmt.Errorf("ask_user requires a 'question' field (string)")
	}

	if l.notifier == nil {
		return formatToolResult("error", "", "ask_user: notifier not configured"), 0, fmt.Errorf("ask_user: notifier not configured")
	}

	// Use the blocking variant that waits for a user response via WebSocket.
	resp, err := l.notifier.AskUserBlockingForSession(sessionId, question)
	if err != nil {
		return formatToolResult("error", "", err.Error()), 0, err
	}
	return formatToolResult("success", resp, ""), 0, nil
}

// handleNotify sends a notification to the connected user via all channels.
func (l *Loop) handleNotify(argsRaw string) (string, int, error) {
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(argsRaw), &args); err != nil {
		return formatToolResult("error", "", fmt.Errorf("parse notify args: %w", err).Error()), 0, fmt.Errorf("parse notify args: %w", err)
	}

	title, ok := args["title"].(string)
	if !ok || title == "" {
		return formatToolResult("error", "", "notify requires a 'title' field (string)"), 0, fmt.Errorf("notify requires a 'title' field (string)")
	}

	body, ok := args["body"].(string)
	if !ok {
		return formatToolResult("error", "", "notify requires a 'body' field (string)"), 0, fmt.Errorf("notify requires a 'body' field (string)")
	}

	if l.notifier == nil {
		return formatToolResult("error", "", "notify: notifier not configured"), 0, fmt.Errorf("notify: notifier not configured")
	}

	if err := l.notifier.Push(title, body); err != nil {
		return formatToolResult("error", "", err.Error()), 0, err
	}

	return formatToolResult("success", fmt.Sprintf("Notification sent: %s", title), ""), 0, nil
}

// handleAskContinueOrAbort asks the user whether to continue or abort the current task.
func (l *Loop) handleAskContinueOrAbort(sessionId string, argsRaw string) (string, int, error) {
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(argsRaw), &args); err != nil {
		return formatToolResult("error", "", fmt.Errorf("parse ask_continue_or_abort args: %w", err).Error()), 0, fmt.Errorf("parse ask_continue_or_abort args: %w", err)
	}

	message, ok := args["message"].(string)
	if !ok || message == "" {
		return formatToolResult("error", "", "ask_continue_or_abort requires a 'message' field (string)"), 0, fmt.Errorf("ask_continue_or_abort requires a 'message' field (string)")
	}

	if l.notifier == nil {
		return formatToolResult("error", "", "ask_continue_or_abort: notifier not configured"), 0, fmt.Errorf("ask_continue_or_abort: notifier not configured")
	}

	// Ask for continue or abort
	askMsg := fmt.Sprintf("%s\n\nContinue or abort?", message)
	resp, err := l.notifier.AskUserBlockingForSession(sessionId, askMsg)
	if err != nil {
		return formatToolResult("error", "", err.Error()), 0, err
	}

	// Normalize the response
	resp = strings.ToLower(strings.TrimSpace(resp))
	switch resp {
	case "continue", "yes", "y", "c":
		return formatToolResult("success", "continue", ""), 0, nil
	case "abort", "no", "n", "a":
		return formatToolResult("success", "abort", ""), 0, nil
	default:
		return formatToolResult("error", "", fmt.Sprintf("unclear response '%s' — expected continue or abort", resp)), 0, fmt.Errorf("unclear response '%s' — expected continue or abort", resp)
	}
}

// handleFileDiff reads a file and returns its current content for comparison.
func (l *Loop) handleFileDiff(ctx context.Context, sessionId string, argsRaw string) (string, int, error) {
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(argsRaw), &args); err != nil {
		return formatToolResult("error", "", fmt.Errorf("parse file_diff args: %w", err).Error()), 0, fmt.Errorf("parse file_diff args: %w", err)
	}

	path, ok := args["path"].(string)
	if !ok || path == "" {
		return formatToolResult("error", "", "file_diff requires a 'path' field (string)"), 0, fmt.Errorf("file_diff requires a 'path' field (string)")
	}

	// Read the file via cat command in the workspace.
	output, exitCode, err := l.Ws.RunCommand(ctx, sessionId, "cat "+shellEscape(path))
	if err != nil {
		return formatToolResult("error", "", fmt.Errorf("file_diff read error: %w", err).Error()), exitCode, fmt.Errorf("file_diff read error: %w", err)
	}

	return formatToolResult("success", fmt.Sprintf("# File: %s\n%s", path, output), ""), 0, nil
}

// handleListDir lists the contents of a directory inside the workspace.
func (l *Loop) handleListDir(sessionId string, argsRaw string) (string, int, error) {
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(argsRaw), &args); err != nil {
		return formatToolResult("error", "", fmt.Errorf("parse list_dir args: %w", err).Error()), 0, fmt.Errorf("parse list_dir args: %w", err)
	}

	path, ok := args["path"].(string)
	if !ok || path == "" {
		return formatToolResult("error", "", "list_dir requires a 'path' field (string)"), 0, fmt.Errorf("list_dir requires a 'path' field (string)")
	}

	cmd := "ls -la " + shellEscape(path)
	output, exitCode, err := l.Ws.RunCommand(context.Background(), sessionId, cmd)
	return formatToolOutput(output, exitCode, err), exitCode, err
}

// handleFindFiles searches for files matching a glob pattern inside the workspace.
func (l *Loop) handleFindFiles(sessionId string, argsRaw string) (string, int, error) {
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(argsRaw), &args); err != nil {
		return formatToolResult("error", "", fmt.Errorf("parse find_files args: %w", err).Error()), 0, fmt.Errorf("parse find_files args: %w", err)
	}

	pattern, ok := args["pattern"].(string)
	if !ok || pattern == "" {
		return formatToolResult("error", "", "find_files requires a 'pattern' field (string)"), 0, fmt.Errorf("find_files requires a 'pattern' field (string)")
	}

	cmd := "find . -name " + shellEscape(pattern)
	output, exitCode, err := l.Ws.RunCommand(context.Background(), sessionId, cmd)
	if err != nil {
		return formatToolResult("error", "", err.Error()), exitCode, err
	}

	// If no files found, return a meaningful message to avoid LLM failure loops
	if strings.TrimSpace(output) == "" {
		return formatToolResult("success", fmt.Sprintf("No files found matching pattern '%s'", pattern), ""), 0, nil
	}

	return formatToolResult("success", output, ""), exitCode, nil
}

// handleMCPListTools lists available tools from the connected MCP server.
func (l *Loop) handleMCPListTools(sessionId string, argsRaw string) (string, int, error) {
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(argsRaw), &args); err != nil {
		return formatToolResult("error", "", fmt.Errorf("parse mcp_list_tools args: %w", err).Error()), 0, fmt.Errorf("parse mcp_list_tools args: %w", err)
	}

	if l.mcpClient == nil {
		return formatToolResult("error", "", "mcp_list_tools: MCP client not configured"), 0, fmt.Errorf("mcp_list_tools: MCP client not configured")
	}

	// Optional endpoint override (for multi-endpoint scenarios).
	// Currently unused in the MVP; kept for schema completeness.
	_ = args["endpoint"] // endpoint override (unused in MVP)

	tools, err := l.mcpClient.ListTools(context.Background())
	if err != nil {
		return formatToolResult("error", "", fmt.Errorf("mcp_list_tools: %w", err).Error()), 0, fmt.Errorf("mcp_list_tools: %w", err)
	}

	// Format as JSON for structured return.
	result, _ := json.Marshal(tools)
	return formatToolResult("success", string(result), ""), 0, nil
}

// handleMCPCall invokes a tool on the connected MCP server by name with typed arguments.
func (l *Loop) handleMCPCall(sessionId string, argsRaw string) (string, int, error) {
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(argsRaw), &args); err != nil {
		return formatToolResult("error", "", fmt.Errorf("parse mcp_call args: %w", err).Error()), 0, fmt.Errorf("parse mcp_call args: %w", err)
	}

	name, ok := args["name"].(string)
	if !ok || name == "" {
		return formatToolResult("error", "", "mcp_call requires a 'name' field (string)"), 0, fmt.Errorf("mcp_call requires a 'name' field (string)")
	}

	if l.mcpClient == nil {
		return formatToolResult("error", "", "mcp_call: MCP client not configured"), 0, fmt.Errorf("mcp_call: MCP client not configured")
	}

	// Extract arguments (optional — some tools take no args).
	var toolArgs map[string]any
	if rawArgs, ok := args["arguments"].(map[string]interface{}); ok {
		toolArgs = make(map[string]any, len(rawArgs))
		for k, v := range rawArgs {
			toolArgs[k] = v
		}
	}

	result, err := l.mcpClient.CallTool(context.Background(), name, toolArgs)
	if err != nil {
		return formatToolResult("error", "", fmt.Errorf("mcp_call %q: %w", name, err).Error()), 0, fmt.Errorf("mcp_call %q: %w", name, err)
	}

	// Format result as JSON.
	output, _ := json.Marshal(result)
	return formatToolResult("success", string(output), ""), 0, nil
}

// shellEscape wraps a string for safe inclusion in a single-quoted shell argument.
func shellEscape(s string) string {
	return strings.ReplaceAll(s, "'", "'\\''")
}

// isDestructiveCommand checks if a shell command contains destructive patterns.
func isDestructiveCommand(cmd string) bool {
	// Patterns that indicate destructive actions
	destructivePatterns := []string{
		`rm\s+-rf\s+`,
		`rm\s+-r\s+`,
		`rm\s+--no-preserve-root\s+`,
		`mkfs\.`,
		`mkfs\/`,
		`dd\s+if=/dev/zero`,
		`dd\s+if=/dev/urandom`,
		`dd\s+if=\S+\s+of=/dev/`,
		`\bformat\b`,
		`\bwipe\b`,
		`chmod\s+777\s+-R`,
		`chmod\s+-R\s+777`,
		`chown\s+-R\s+`,
		`>\s+/[^/\s]+`,           // overwrite to root-level files
		`\|\s*(sh|bash|zsh)\s*$`, // pipe to shell execution
		`curl\s+.*\|\s*(sh|bash)`,
		`wget\s+.*\|\s*(sh|bash)`,
	}

	for _, pattern := range destructivePatterns {
		re := regexp.MustCompile(`(?i)` + pattern)
		if re.MatchString(cmd) {
			return true
		}
	}
	return false
}

// isCriticalFile checks if a file path is a critical system or configuration file.
func isCriticalFile(path string) bool {
	// Normalize path
	path = strings.TrimSpace(path)

	// Check for system directories
	criticalPrefixes := []string{
		"/etc/",
		"/usr/",
		"/var/",
		"/sbin/",
		"/bin/",
		"/lib/",
		"/boot/",
		"/root/",
	}

	for _, prefix := range criticalPrefixes {
		if strings.HasPrefix(path, prefix) {
			return true
		}
	}

	// Check for critical configuration files
	criticalFiles := []string{
		".bashrc", ".profile", ".zshrc", ".bash_profile",
		"package.json", "go.mod", "Cargo.toml", "requirements.txt", "Pipfile", "pyproject.toml",
		"Dockerfile", "docker-compose.yml", "docker-compose.yaml",
		".env", ".env.local", ".env.production", ".env.development",
		"config.yaml", "config.yml", "config.json", "settings.py", "settings.json",
		"Makefile", "CMakeLists.txt", "build.gradle", "pom.xml",
		".git/config", ".git/refs/", ".git/objects/",
	}

	// Check exact file name or suffix
	baseName := strings.TrimPrefix(path, "./")
	baseName = strings.TrimPrefix(baseName, "/")
	parts := strings.Split(baseName, "/")
	fileName := parts[len(parts)-1]

	for _, criticalFile := range criticalFiles {
		if fileName == criticalFile || strings.HasSuffix(path, "/"+criticalFile) || strings.HasSuffix(path, criticalFile) {
			return true
		}
	}

	return false
}

// askPermissionForAction asks the user for approval to perform a destructive action.
// Returns true if approved, false if denied.
func (l *Loop) askPermissionForAction(sessionId string, actionDescription string) (bool, error) {
	if l.notifier == nil {
		return false, fmt.Errorf("permission required but notifier not configured")
	}

	// Ask for permission
	resp, err := l.notifier.AskUserBlockingForSession(sessionId, fmt.Sprintf(
		"Approve or deny this action?\nAction: %s", actionDescription))
	if err != nil {
		return false, err
	}

	// Normalize the response
	resp = strings.ToLower(strings.TrimSpace(resp))
	switch resp {
	case "approve", "approved", "yes", "y":
		return true, nil
	case "deny", "denied", "no", "n":
		return false, nil
	default:
		return false, fmt.Errorf("unclear response '%s' — treating as denied", resp)
	}
}
