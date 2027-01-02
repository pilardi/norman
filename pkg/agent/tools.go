package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	mcp_sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/norman/norman/pkg/config"
	"github.com/norman/norman/pkg/credentialstore"
	"github.com/norman/norman/pkg/llm"
	"github.com/norman/norman/pkg/logging"
	"github.com/norman/norman/pkg/mcp"
	"github.com/norman/norman/pkg/protocol"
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
		return l.handleListDir(ctx, sessionId, argsRaw)
	case "find_files":
		return l.handleFindFiles(ctx, sessionId, argsRaw)
	case "publish_file":
		return l.handlePublishFile(ctx, sessionId, argsRaw)
	case "fetch_file":
		return l.handleFetchFile(ctx, sessionId, argsRaw)
	case "ask_user":
		return l.handleAskUser(sessionId, argsRaw)
	case "notify":
		return l.handleNotify(argsRaw)
	case "ask_continue_or_abort":
		return l.handleAskContinueOrAbort(sessionId, argsRaw)
	case "file_diff":
		return l.handleFileDiff(ctx, sessionId, argsRaw)
	case "mcp_add_server":
		return l.handleAddMCPServer(ctx, sessionId, argsRaw)
	case "mcp_inspect":
		return l.handleInspectMCP(ctx, sessionId, argsRaw)
	case "mcp_request_credentials":
		return l.handleRequestMcpCredentials(ctx, sessionId, argsRaw)
	case "mcp_list_tools":
		return l.handleMCPListTools(ctx, sessionId, argsRaw)
	case "mcp_call":
		return l.handleMCPCall(ctx, sessionId, argsRaw)
	default:
		// Unknown tool - return an error instead of executing JSON as bash command
		errMsg := fmt.Sprintf("unknown tool: %s", name)
		return formatToolResult("error", "", errMsg), 1, fmt.Errorf("%s", errMsg)
	}
}

// handleBash executes a shell command inside the workspace.
func (l *Loop) handleBash(ctx context.Context, sessionId string, argsRaw string) (string, int, error) {
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(argsRaw), &args); err != nil {
		return formatToolResult("error", "", fmt.Errorf("parse bash args: %w", err).Error()), 1, fmt.Errorf("parse bash args: %w", err)
	}

	cmd, ok := args["command"].(string)
	if !ok || cmd == "" {
		return formatToolResult("error", "", "bash requires a 'command' field (string)"), 1, fmt.Errorf("bash requires a 'command' field (string)")
	}

	// SECURITY GUARDRAIL: Check for destructive commands
	if l.guardrails.IsDestructiveCommand(cmd) {
		approved, err := l.askPermissionForAction(sessionId, fmt.Sprintf("Destructive shell command: %s", cmd))
		if err != nil {
			return formatToolResult("error", "", fmt.Errorf("bash permission denied: %w", err).Error()), 1, fmt.Errorf("bash permission denied: %w", err)
		}
		if !approved {
			return formatToolResult("error", "", "Action denied by user"), 1, fmt.Errorf("action denied by user")
		}
	}

	output, exitCode, err := l.Ws.RunCommand(ctx, sessionId, cmd)
	return formatToolOutput(output, exitCode, err), exitCode, nil
}

// handleReadFile reads a file inside the workspace and returns its content.
func (l *Loop) handleReadFile(ctx context.Context, sessionId string, argsRaw string) (string, int, error) {
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(argsRaw), &args); err != nil {
		return formatToolResult("error", "", fmt.Errorf("parse read_file args: %w", err).Error()), 1, fmt.Errorf("parse read_file args: %w", err)
	}

	path, ok := args["path"].(string)
	if !ok || path == "" {
		return formatToolResult("error", "", "read_file requires a 'path' field (string)"), 1, fmt.Errorf("read_file requires a 'path' field (string)")
	}

	output, exitCode, err := l.Ws.RunCommand(ctx, sessionId, "cat "+shellEscape(path))
	return formatToolOutput(output, exitCode, err), exitCode, nil
}

// handleWriteFile writes content to a file inside the workspace.
func (l *Loop) handleWriteFile(ctx context.Context, sessionId string, argsRaw string) (string, int, error) {
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(argsRaw), &args); err != nil {
		return formatToolResult("error", "", fmt.Errorf("parse write_file args: %w", err).Error()), 1, fmt.Errorf("parse write_file args: %w", err)
	}

	path, ok := args["path"].(string)
	if !ok || path == "" {
		return formatToolResult("error", "", "write_file requires a 'path' field (string)"), 1, fmt.Errorf("write_file requires a 'path' field (string)")
	}

	content, ok := args["content"].(string)
	if !ok {
		return formatToolResult("error", "", "write_file requires a 'content' field (string)"), 1, fmt.Errorf("write_file requires a 'content' field (string)")
	}

	// SECURITY GUARDRAIL: Check for critical file paths
	if l.guardrails.IsCriticalFile(path) {
		approved, err := l.askPermissionForAction(sessionId, fmt.Sprintf("Write to critical file: %s", path))
		if err != nil {
			return formatToolResult("error", "", fmt.Errorf("write_file permission denied: %w", err).Error()), 1, nil
		}
		if !approved {
			return formatToolResult("error", "", "Action denied by user"), 1, nil
		}
	}

	// Get the session from the WorkspaceManager
	session, err := l.Ws.GetSession(ctx, sessionId)
	if err != nil {
		return formatToolResult("error", "", fmt.Errorf("get session for write_file: %w", err).Error()), 1, nil
	}
	// Use the session's WriteFile method which properly handles file writing
	err = session.WriteFile(ctx, path, content)
	if err != nil {
		return formatToolResult("error", "", fmt.Errorf("write_file: %w", err).Error()), 1, nil
	}
	return formatToolResult("success", "File written successfully.", ""), 0, nil
}

// handleAskUser asks the connected user a question and waits for their response.
// Returns the user's answer as a string (or an error if no response within timeout).
func (l *Loop) handleAskUser(sessionId string, argsRaw string) (string, int, error) {
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(argsRaw), &args); err != nil {
		return formatToolResult("error", "", fmt.Errorf("parse ask_user args: %w", err).Error()), 1, fmt.Errorf("parse ask_user args: %w", err)
	}

	question, ok := args["question"].(string)
	if !ok || question == "" {
		return formatToolResult("error", "", "ask_user requires a 'question' field (string)"), 1, fmt.Errorf("ask_user requires a 'question' field (string)")
	}

	if l.notifier == nil {
		return formatToolResult("error", "", "ask_user: notifier not configured"), 1, fmt.Errorf("ask_user: notifier not configured")
	}

	// Use the blocking variant that waits for a user response via WebSocket.
	resp, err := l.notifier.AskUserBlockingForSession(sessionId, question)
	if err != nil {
		return formatToolResult("error", "", err.Error()), 1, err
	}
	return formatToolResult("success", resp, ""), 0, nil
}

// handleNotify sends a notification to the connected user via all channels.
func (l *Loop) handleNotify(argsRaw string) (string, int, error) {
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(argsRaw), &args); err != nil {
		return formatToolResult("error", "", fmt.Errorf("parse notify args: %w", err).Error()), 1, fmt.Errorf("parse notify args: %w", err)
	}

	title, ok := args["title"].(string)
	if !ok || title == "" {
		return formatToolResult("error", "", "notify requires a 'title' field (string)"), 1, fmt.Errorf("notify requires a 'title' field (string)")
	}

	body, ok := args["body"].(string)
	if !ok {
		return formatToolResult("error", "", "notify requires a 'body' field (string)"), 1, fmt.Errorf("notify requires a 'body' field (string)")
	}

	if l.notifier == nil {
		return formatToolResult("error", "", "notify: notifier not configured"), 1, fmt.Errorf("notify: notifier not configured")
	}

	if err := l.notifier.Push(title, body); err != nil {
		return formatToolResult("error", "", err.Error()), 1, err
	}

	return formatToolResult("success", fmt.Sprintf("Notification sent: %s", title), ""), 0, nil
}

// handleAskContinueOrAbort asks the user whether to continue or abort the current task.
func (l *Loop) handleAskContinueOrAbort(sessionId string, argsRaw string) (string, int, error) {
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(argsRaw), &args); err != nil {
		return formatToolResult("error", "", fmt.Errorf("parse ask_continue_or_abort args: %w", err).Error()), 1, fmt.Errorf("parse ask_continue_or_abort args: %w", err)
	}

	message, ok := args["message"].(string)
	if !ok || message == "" {
		return formatToolResult("error", "", "ask_continue_or_abort requires a 'message' field (string)"), 1, fmt.Errorf("ask_continue_or_abort requires a 'message' field (string)")
	}

	if l.notifier == nil {
		return formatToolResult("error", "", "ask_continue_or_abort: notifier not configured"), 1, fmt.Errorf("ask_continue_or_abort: notifier not configured")
	}

	// Ask for continue or abort
	askMsg := fmt.Sprintf("%s\n\nContinue or abort?", message)
	answers := []string{"continue", "abort"}
	resp, err := l.notifier.AskUserBlockingForSessionWithOptions(sessionId, askMsg, answers)
	if err != nil {
		return formatToolResult("error", "", err.Error()), 1, err
	}

	// Normalize the response
	resp = strings.ToLower(strings.TrimSpace(resp))
	switch resp {
	case "continue", "yes", "y", "c":
		return formatToolResult("success", "continue", ""), 0, nil
	case "abort", "no", "n", "a", "cancel", "cancelled", "esc", "quit":
		return formatToolResult("success", "abort", ""), 0, nil
	default:
		// If the response contains "continue" or "abort" as keywords, try to extract them
		if strings.Contains(resp, "continue") {
			return formatToolResult("success", "continue", ""), 0, nil
		}
		if strings.Contains(resp, "abort") || strings.Contains(resp, "stop") || strings.Contains(resp, "cancel") || strings.Contains(resp, "quit") {
			return formatToolResult("success", "abort", ""), 0, nil
		}
		// Otherwise, return the response as-is with a status indicating it's not a clear decision
		return formatToolResult("needs_clarification", fmt.Sprintf("unclear response '%s' — expected continue or abort", resp), ""), 1, fmt.Errorf("unclear response '%s' — expected continue or abort", resp)
	}
}

// handleFileDiff reads a file and returns its current content for comparison.
func (l *Loop) handleFileDiff(ctx context.Context, sessionId string, argsRaw string) (string, int, error) {
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(argsRaw), &args); err != nil {
		return formatToolResult("error", "", fmt.Errorf("parse file_diff args: %w", err).Error()), 1, fmt.Errorf("parse file_diff args: %w", err)
	}

	path, ok := args["path"].(string)
	if !ok || path == "" {
		return formatToolResult("error", "", "file_diff requires a 'path' field (string)"), 1, fmt.Errorf("file_diff requires a 'path' field (string)")
	}

	// Read the file via cat command in the workspace.
	output, exitCode, err := l.Ws.RunCommand(ctx, sessionId, "cat "+shellEscape(path))
	if err != nil {
		return formatToolResult("error", "", fmt.Errorf("file_diff read error: %w", err).Error()), exitCode, err
	}

	return formatToolResult("success", fmt.Sprintf("# File: %s\n%s", path, output), ""), 0, nil
}

// handleListDir lists the contents of a directory inside the workspace.
func (l *Loop) handleListDir(ctx context.Context, sessionId string, argsRaw string) (string, int, error) {
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(argsRaw), &args); err != nil {
		return formatToolResult("error", "", fmt.Errorf("parse list_dir args: %w", err).Error()), 1, fmt.Errorf("parse list_dir args: %w", err)
	}

	path, ok := args["path"].(string)
	if !ok || path == "" {
		return formatToolResult("error", "", "list_dir requires a 'path' field (string)"), 1, fmt.Errorf("list_dir requires a 'path' field (string)")
	}

	cmd := "ls -la " + shellEscape(path)
	output, exitCode, err := l.Ws.RunCommand(ctx, sessionId, cmd)
	return formatToolOutput(output, exitCode, err), exitCode, err
}

// handleFindFiles searches for files matching a glob pattern inside the workspace.
func (l *Loop) handleFindFiles(ctx context.Context, sessionId string, argsRaw string) (string, int, error) {
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(argsRaw), &args); err != nil {
		return formatToolResult("error", "", fmt.Errorf("parse find_files args: %w", err).Error()), 1, fmt.Errorf("parse find_files args: %w", err)
	}

	pattern, ok := args["pattern"].(string)
	if !ok || pattern == "" {
		return formatToolResult("error", "", "find_files requires a 'pattern' field (string)"), 1, fmt.Errorf("find_files requires a 'pattern' field (string)")
	}

	cmd := "find . -name " + shellEscape(pattern)
	output, exitCode, err := l.Ws.RunCommand(ctx, sessionId, cmd)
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
func (l *Loop) handleMCPListTools(ctx context.Context, sessionId string, argsRaw string) (string, int, error) {
	logging.Debug(ctx, "mcp_list_tools: starting tool listing", slog.String("args", argsRaw))

	var args map[string]interface{}
	if err := json.Unmarshal([]byte(argsRaw), &args); err != nil {
		return formatToolResult("error", "", fmt.Errorf("parse mcp_list_tools args: %w", err).Error()), 1, fmt.Errorf("parse mcp_list_tools args: %w", err)
	}

	// Determine which MCP server to query
	var key string
	if endpoint, ok := args["endpoint"].(string); ok && endpoint != "" {
		key = endpoint
	} else if serverName, ok := args["server_name"].(string); ok && serverName != "" {
		key = serverName
	} else {
		// Fallback: if no key provided, and we have exactly one client, use it.
		if l.mcpRegistry != nil {
			clients := l.mcpRegistry.Keys()
			if len(clients) == 1 {
				key = clients[0]
			} else if len(clients) > 1 {
				return formatToolResult("error", "", "mcp_list_tools: Multiple MCP servers configured. Please specify 'server_name' or 'endpoint'."), 1, fmt.Errorf("multiple MCP servers configured")
			}
		}
	}

	if l.mcpRegistry == nil {
		return formatToolResult("error", "", "mcp_list_tools: No MCP clients configured"), 1, fmt.Errorf("mcp_list_tools: No MCP clients configured")
	}

	client := l.mcpRegistry.GetClient(key)
	if client == nil {
		// Provide helpful error message listing available MCP clients
		availableKeys := l.mcpRegistry.Keys()
		var keysStr string
		if len(availableKeys) > 0 {
			keysStr = "Available MCP servers: " + strings.Join(availableKeys, ", ")
		} else {
			keysStr = "No MCP clients are configured."
		}
		errMsg := fmt.Sprintf("mcp_list_tools: MCP client not found for key %s. %s", key, keysStr)
		return formatToolResult("error", "", errMsg), 1, fmt.Errorf("%s", errMsg)
	}

	logging.Debug(ctx, "mcp_list_tools: listing tools for server", slog.String("server", key))
	tools, err := client.ListTools(ctx)
	if err != nil {
		return formatToolResult("error", "", fmt.Errorf("mcp_list_tools: %w", err).Error()), 1, err
	}

	// Format as JSON for structured return.
	result, _ := json.Marshal(tools)
	logging.Debug(ctx, "mcp_list_tools: tool listing completed", slog.String("server", key), slog.Int("tool_count", len(tools)))
	return formatToolResult("success", string(result), ""), 0, nil
}

// handleMCPCall invokes a tool on the connected MCP server by name with typed arguments.
func (l *Loop) handleMCPCall(ctx context.Context, sessionId string, argsRaw string) (string, int, error) {
	logging.Debug(ctx, "mcp_call: starting tool invocation", slog.String("args", argsRaw))

	var args map[string]interface{}
	if err := json.Unmarshal([]byte(argsRaw), &args); err != nil {
		return formatToolResult("error", "", fmt.Errorf("parse mcp_call args: %w", err).Error()), 1, fmt.Errorf("parse mcp_call args: %w", err)
	}

	// Determine which MCP server to query
	var key string
	if endpoint, ok := args["endpoint"].(string); ok && endpoint != "" {
		key = endpoint
	} else if serverName, ok := args["server_name"].(string); ok && serverName != "" {
		key = serverName
	} else {
		// Fallback: if no key provided, and we have exactly one client, use it.
		if l.mcpRegistry != nil {
			clients := l.mcpRegistry.Keys()
			if len(clients) == 1 {
				key = clients[0]
			} else if len(clients) > 1 {
				return formatToolResult("error", "", "mcp_call: Multiple MCP servers configured. Please specify 'server_name' or 'endpoint'."), 1, fmt.Errorf("multiple MCP servers configured")
			}
		}
	}

	name, ok := args["name"].(string)
	if !ok || name == "" {
		return formatToolResult("error", "", "mcp_call requires a 'name' field (string)"), 1, fmt.Errorf("mcp_call requires a 'name' field (string)")
	}

	if l.mcpRegistry == nil {
		return formatToolResult("error", "", "mcp_call: No MCP clients configured"), 1, fmt.Errorf("mcp_call: No MCP clients configured")
	}

	client := l.mcpRegistry.GetClient(key)
	if client == nil {
		// Provide helpful error message listing available MCP clients
		availableKeys := l.mcpRegistry.Keys()
		var keysStr string
		if len(availableKeys) > 0 {
			keysStr = "Available MCP servers: " + strings.Join(availableKeys, ", ")
		} else {
			keysStr = "No MCP clients are configured."
		}
		errMsg := fmt.Sprintf("mcp_call: MCP client not found for key %s. %s", key, keysStr)
		return formatToolResult("error", "", errMsg), 1, fmt.Errorf("%s", errMsg)
	}

	// Extract arguments (optional — some tools take no args).
	var toolArgs map[string]any
	if rawArgs, ok := args["arguments"].(map[string]interface{}); ok {
		toolArgs = make(map[string]any, len(rawArgs))
		for k, v := range rawArgs {
			toolArgs[k] = v
		}
	}

	logging.Debug(ctx, "mcp_call: invoking tool", slog.String("server", key), slog.String("tool", name))
	result, err := client.CallTool(ctx, name, toolArgs)
	if err != nil {
		return formatToolResult("error", "", fmt.Errorf("mcp_call %q: %w", name, err).Error()), 1, err
	}

	// Extract result content: prefer StructuredContent, fallback to Content text.
	var output string
	if result.StructuredContent != nil {
		outputBytes, err := json.Marshal(result.StructuredContent)
		if err == nil {
			output = string(outputBytes)
		}
	}

	if output == "" && len(result.Content) > 0 {
		for _, content := range result.Content {
			if tc, ok := content.(*mcp_sdk.TextContent); ok {
				output = tc.Text
				break
			}
		}
	}

	if output == "" {
		output = "No content returned"
	}

	logging.Debug(ctx, "mcp_call: tool invocation completed", slog.String("server", key), slog.String("tool", name))
	return formatToolResult("success", output, ""), 0, nil
}

// shellEscape wraps a string for safe inclusion in a single-quoted shell argument.
func shellEscape(s string) string {
	return strings.ReplaceAll(s, "'", "'\\''")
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

// handlePublishFile uploads a sandbox file into server-side workspace storage
// via the file API. The tool dispatches a curl POST to the server upload
// endpoint (same pattern as roger — exec/curl inside the sandbox). The result
// returns path + size metadata only; file bytes never enter LLM context.
func (l *Loop) handlePublishFile(ctx context.Context, sessionId string, argsRaw string) (string, int, error) {
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(argsRaw), &args); err != nil {
		return formatToolResult("error", "", fmt.Errorf("parse publish_file args: %w", err).Error()), 1, fmt.Errorf("parse publish_file args: %w", err)
	}

	workspace, ok := args["workspace"].(string)
	if !ok || workspace == "" {
		return formatToolResult("error", "", "publish_file requires a 'workspace' field (string)"), 1, fmt.Errorf("publish_file requires a 'workspace' field (string)")
	}
	sandboxPath, ok := args["sandbox_path"].(string)
	if !ok || sandboxPath == "" {
		return formatToolResult("error", "", "publish_file requires a 'sandbox_path' field (string)"), 1, fmt.Errorf("publish_file requires a 'sandbox_path' field (string)")
	}

	workspaceStorePath, ok := args["workspace_store_path"].(string)
	if !ok || workspaceStorePath == "" {
		return formatToolResult("error", "", "publish_file requires a 'workspace_store_path' field (string)"), 1, fmt.Errorf("publish_file requires a 'workspace_store_path' field (string)")
	}

	serverURL, err := l.serverURL()
	if err != nil {
		return formatToolResult("error", "", fmt.Errorf("publish_file server URL: %w", err).Error()), 1, err
	}

	// Build the curl command to upload the file from the sandbox path to the workspace store path.
	// The upload endpoint expects application/octet-stream with the file content in the request body
	// and workspace_path as a query parameter.
	cmd := fmt.Sprintf(
		"curl -s -X POST '%s/api/workspaces/%s/files/upload?workspace_path=%s' -H 'Content-Type:application/octet-stream' --data-binary '@%s'",
		serverURL, workspace, workspaceStorePath, sandboxPath,
	)

	output, exitCode, err := l.Ws.RunCommand(ctx, sessionId, cmd)
	if err != nil {
		return formatToolResult("error", "", fmt.Errorf("publish_file %s: %w", workspace, err).Error()), 1, err
	}
	if exitCode != 0 {
		return formatToolResult("error", "", fmt.Sprintf("publish_file curl failed (exit %d). Output: %s", exitCode, output)), exitCode, nil
	}

	// Parse the server response JSON into WorkspaceFileMetadata.
	var metadata protocol.WorkspaceFileMetadata
	if err := json.Unmarshal([]byte(output), &metadata); err != nil {
		return formatToolResult("error", "", fmt.Errorf("parse publish_file response: %w", err).Error()), 1, err
	}

	path := ""
	if metadata.Path != nil {
		path = *metadata.Path
	}
	size := 0
	if metadata.SizeBytes != nil {
		size = *metadata.SizeBytes
	}

	return formatToolResult("success", fmt.Sprintf("Published file %s (%d bytes)", path, size), ""), exitCode, nil
}

// handleFetchFile downloads a server-side workspace file into a sandbox path
// via the file API. The tool dispatches a curl GET to the server download
// endpoint (-o writes bytes into the sandbox file). The result returns path +
// size metadata only; file bytes never enter LLM context.
func (l *Loop) handleFetchFile(ctx context.Context, sessionId string, argsRaw string) (string, int, error) {
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(argsRaw), &args); err != nil {
		return formatToolResult("error", "", fmt.Errorf("parse fetch_file args: %w", err).Error()), 1, fmt.Errorf("parse fetch_file args: %w", err)
	}

	workspace, ok := args["workspace"].(string)
	if !ok || workspace == "" {
		return formatToolResult("error", "", "fetch_file requires a 'workspace' field (string)"), 1, fmt.Errorf("fetch_file requires a 'workspace' field (string)")
	}
	path, ok := args["path"].(string)
	if !ok || path == "" {
		return formatToolResult("error", "", "fetch_file requires a 'path' field (string)"), 1, fmt.Errorf("fetch_file requires a 'path' field (string)")
	}

	// Optional sandbox-side destination; defaults to the path basename in cwd.
	localPath := filepath.Base(path)
	if lp, ok := args["local_path"].(string); ok && lp != "" {
		localPath = lp
	}

	serverURL, err := l.serverURL()
	if err != nil {
		return formatToolResult("error", "", fmt.Errorf("fetch_file server URL: %w", err).Error()), 1, err
	}

	// URL-escape the path parameter for safe URL segment inclusion.
	escapedPath := url.QueryEscape(path)

	cmd := fmt.Sprintf(
		"curl -s %s/api/workspaces/%s/files/%s -o %s",
		serverURL, workspace, escapedPath, shellEscape(localPath),
	)

	output, exitCode, err := l.Ws.RunCommand(ctx, sessionId, cmd)
	if err != nil {
		return formatToolResult("error", "", fmt.Errorf("fetch_file %s: %w", workspace, err).Error()), 1, err
	}
	if exitCode != 0 {
		return formatToolResult("error", "", fmt.Sprintf("fetch_file curl failed (exit %d). Output: %s", exitCode, output)), exitCode, nil
	}

	// Stat the downloaded sandbox file for size metadata.
	statCmd := fmt.Sprintf("stat -c %%s %s", shellEscape(localPath))
	statOutput, statExitCode, statErr := l.Ws.RunCommand(ctx, sessionId, statCmd)
	if statErr != nil {
		return formatToolResult("error", "", fmt.Errorf("fetch_file stat: %w", statErr).Error()), 1, statErr
	}
	if statExitCode != 0 {
		return formatToolResult("error", "", fmt.Sprintf("fetch_file stat failed (exit %d). Output: %s", statExitCode, statOutput)), statExitCode, nil
	}

	sizeStr := strings.TrimSpace(statOutput)
	size, err := strconv.Atoi(sizeStr)
	if err != nil {
		return formatToolResult("error", "", fmt.Errorf("parse fetch_file size: %w", err).Error()), 1, err
	}

	return formatToolResult("success", fmt.Sprintf("Fetched file %s (%d bytes)", localPath, size), ""), statExitCode, nil
}

// handleRequestMcpCredentials requests MCP credentials from the user via a WebSocket popup.
// It generates a cred_ref_id, stores a pending request, sends a credential_request WebSocket event,
// and waits for the credential_response event or a timeout.
func (l *Loop) handleRequestMcpCredentials(ctx context.Context, sessionId string, argsRaw string) (string, int, error) {
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(argsRaw), &args); err != nil {
		return formatToolResult("error", "", fmt.Errorf("parse request_mcp_credentials args: %w", err).Error()), 1, fmt.Errorf("parse request_mcp_credentials args: %w", err)
	}

	purpose, ok := args["purpose"].(string)
	if !ok || purpose == "" {
		return formatToolResult("error", "", "request_mcp_credentials requires a 'purpose' field (string)"), 1, fmt.Errorf("request_mcp_credentials requires a 'purpose' field (string)")
	}

	authType, ok := args["auth_type"].(string)
	if !ok || authType == "" {
		authType = "bearer" // Default to bearer if not specified
	}

	// Resolve workspace from session ID
	workspaceID := l.ResolveWorkspace(sessionId)

	// Generate cred_ref_id and create pending credential entry scoped to workspace
	credRefID, err := l.credStore.CreatePending(ctx, workspaceID, purpose, authType)
	if err != nil {
		return formatToolResult("error", "", fmt.Errorf("create pending credential: %w", err).Error()), 1, err
	}

	// Send credential_request WebSocket event to the client session
	event := protocol.WebSocketEvent{
		Event:     protocol.CredentialRequest,
		SessionId: &sessionId,
		RichOutput: &protocol.RichOutput{
			StructuredData: &map[string]interface{}{
				"cred_ref_id":     credRefID,
				"purpose":         purpose,
				"auth_type":       authType,
				"timeout_seconds": 300, // 5 minutes default timeout
			},
		},
	}

	if l.wsHub != nil {
		l.wsHub.BroadcastSession(sessionId, event)
	}

	// Wait for credential_response or timeout
	timeout := 5 * time.Minute

	startTime := time.Now()
	for {
		// Check if the credential is ready
		status, err := l.credStore.GetStatus(ctx, workspaceID, credRefID)
		if err != nil {
			if err == credentialstore.ErrCredentialNotFound {
				return formatToolResult("error", "", "credential request not found or expired"), 1, fmt.Errorf("credential request not found or expired")
			}
			return formatToolResult("error", "", fmt.Errorf("get credential status: %w", err).Error()), 1, err
		}

		if status == credentialstore.CredentialStatusReady {
			// Credential is ready, return the cred_ref_id and status to the LLM
			result := map[string]interface{}{
				"cred_ref_id": credRefID,
				"status":      "ready",
			}
			resultJSON, _ := json.Marshal(result)
			return formatToolResult("success", string(resultJSON), ""), 0, nil
		}

		if status == credentialstore.CredentialStatusExpired {
			return formatToolResult("error", "", "credential request expired"), 1, fmt.Errorf("credential request expired")
		}

		// Check if timeout has been reached
		elapsed := time.Since(startTime)
		if elapsed >= timeout {
			return formatToolResult("error", "", "credential request timed out"), 1, fmt.Errorf("credential request timed out after %v", timeout)
		}

		// Wait for a short period before checking again
		time.Sleep(500 * time.Millisecond)
	}
}

// handleAddMCPServer dynamically registers a new MCP server endpoint. Optionally, it can use credentials from the temporary store for MCP servers that require authentication.
func (l *Loop) handleAddMCPServer(ctx context.Context, sessionId string, argsRaw string) (string, int, error) {
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(argsRaw), &args); err != nil {
		return formatToolResult("error", "", fmt.Errorf("parse add_mcp_server args: %w", err).Error()), 1, fmt.Errorf("parse add_mcp_server args: %w", err)
	}

	name, ok := args["name"].(string)
	if !ok || name == "" {
		return formatToolResult("error", "", "add_mcp_server requires a 'name' field (string)"), 1, fmt.Errorf("add_mcp_server requires a 'name' field (string)")
	}

	endpoint, ok := args["endpoint"].(string)
	if !ok || endpoint == "" {
		return formatToolResult("error", "", "add_mcp_server requires an 'endpoint' field (string)"), 1, fmt.Errorf("add_mcp_server requires an 'endpoint' field (string)")
	}

	transportType, _ := args["transport_type"].(string)
	command, _ := args["command"].(string)
	authType, _ := args["auth_type"].(string)
	authRefID, _ := args["auth_ref_id"].(string)
	oauthAppName, _ := args["oauth_app_name"].(string)

	// Resolve workspace from session ID
	workspaceID := l.ResolveWorkspace(sessionId)

	// Check if server with same name already exists in config
	for _, server := range l.config.System.MCP.Servers {
		if server.Name == name {
			return formatToolResult("error", "", fmt.Sprintf("mcp server with name '%s' already exists", name)), 1, fmt.Errorf("mcp server with name '%s' already exists", name)
		}
	}

	// Resolve credentials from temporary store if auth_ref_id is provided and auth_type is not 'none'
	var bearerToken string
	var apiKeyHeader string
	var apiKeyValue string
	var tlsCert string
	var tlsKey string

	if authType != "" && authType != "none" && authRefID != "" {
		// Get credential secret from temporary store scoped to workspace
		secret, err := l.credStore.GetSecret(ctx, workspaceID, authRefID)
		if err != nil {
			if err == credentialstore.ErrCredentialNotFound || err == credentialstore.ErrCredentialExpired {
				return formatToolResult("error", "", fmt.Sprintf("credential reference '%s' not found or expired", authRefID)), 1, fmt.Errorf("credential reference '%s' not found or expired", authRefID)
			}
			if err == credentialstore.ErrCredentialStatusInvalid {
				return formatToolResult("error", "", fmt.Sprintf("credential reference '%s' is not ready", authRefID)), 1, fmt.Errorf("credential reference '%s' is not ready", authRefID)
			}
			return formatToolResult("error", "", fmt.Sprintf("failed to get credential: %v", err)), 1, fmt.Errorf("failed to get credential: %v", err)
		}

		// Extract auth-specific data based on auth_type
		// The secret store only keeps a string, not a JSON object
		switch authType {
		case "bearer":
			bearerToken = secret
		case "api_key":
			apiKeyValue = secret
			// apiKeyHeader is not stored in the secret store
		case "tls_client_cert":
			// tls_cert and tls_key are not stored as JSON in the secret store
		}
	} else if authType != "" && authType != "none" && authRefID == "" {
		return formatToolResult("error", "", "auth_ref_id is required when auth_type is not 'none'"), 1, fmt.Errorf("auth_ref_id is required when auth_type is not 'none'")
	}

	// Build OAuth config if OAuth app is specified
	var oauthConfig *mcp.OAuthConfig
	if authType == "oauth" {
		// For now, we don't support OAuth app registry lookup in the LLM tool handlers.
		// OAuth configuration should be done via the HTTP API or pre-configured in config.yaml.
		// We pass nil for oauthConfig, and the MCP client will handle OAuth if configured elsewhere.
		oauthConfig = nil
	}

	// Initialize and connect MCP client
	mcpClient, err := mcp.InitMCPClient(ctx, name, endpoint, transportType, authType, apiKeyHeader, apiKeyValue, bearerToken, tlsCert, tlsKey, command, oauthConfig)
	if err != nil {
		logging.Warn(ctx, "MCP client connection failed", "server_name", name, "error", err)
		return formatToolResult("error", "", fmt.Sprintf("failed to connect to MCP server: %v", err)), 1, fmt.Errorf("failed to connect to MCP server: %v", err)
	}

	// Add to registry
	l.mcpRegistry.AddClient(name, mcpClient)
	logging.Info(ctx, "MCP client connected successfully", "server_name", name, "endpoint", endpoint)

	// Pre-discover and cache tools from the MCP server to avoid wasted server cycles
	toolsCtx, toolsCancel := context.WithTimeout(ctx, 10*time.Second)
	if tools, listErr := mcpClient.ListTools(toolsCtx); listErr != nil {
		logging.Warn(ctx, "warning: failed to pre-discover tools for server %s: %v", name, listErr)
	} else {
		logging.Info(ctx, "pre-discovered %d tools for server %s", len(tools), name)
	}
	toolsCancel()

	// Persist MCP server to config.yaml
	mcpServerConfig := config.MCPServerConfig{
		Name:          name,
		Endpoint:      endpoint,
		TransportType: transportType,
		Command:       command,
		AuthType:      authType,
		APIKeyHeader:  apiKeyHeader,
		APIKeyValue:   apiKeyValue,
		BearerToken:   bearerToken,
		TLSCert:       tlsCert,
		TLSKey:        tlsKey,
		OAuthAppName:  oauthAppName,
	}

	if err := l.config.AddMCPServer(mcpServerConfig); err != nil {
		logging.Error(ctx, "failed to add MCP server to config", "server_name", name, "error", err)
		return formatToolResult("error", "", fmt.Sprintf("failed to persist MCP server to config: %v", err)), 1, fmt.Errorf("failed to persist MCP server to config: %v", err)
	}

	configPath := filepath.Join(l.config.System.BaseDirPath(), "config.yaml")
	if err := l.config.Save(configPath); err != nil {
		logging.Error(ctx, "failed to save config", "error", err)
		return formatToolResult("error", "", fmt.Sprintf("failed to save config: %v", err)), 1, fmt.Errorf("failed to save config: %v", err)
	}

	// Broadcast event
	if l.wsHub != nil {
		l.wsHub.BroadcastEvent(protocol.WebSocketEvent{
			Event:   protocol.TaskProgress,
			Message: strPtr(fmt.Sprintf("Connected to MCP server '%s' at %s", name, endpoint)),
			Step:    intPtr(0),
		})
	}

	result := map[string]interface{}{
		"success":  true,
		"name":     name,
		"endpoint": endpoint,
	}
	resultJSON, _ := json.Marshal(result)
	return formatToolResult("success", string(resultJSON), ""), 0, nil
}

// handleInspectMCP inspects an MCP server endpoint to understand its type, authentication requirements, and available tools.
func (l *Loop) handleInspectMCP(ctx context.Context, sessionId string, argsRaw string) (string, int, error) {
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(argsRaw), &args); err != nil {
		return formatToolResult("error", "", fmt.Errorf("parse inspect_mcp args: %w", err).Error()), 1, fmt.Errorf("parse inspect_mcp args: %w", err)
	}

	endpoint, ok := args["endpoint"].(string)
	if !ok || endpoint == "" {
		return formatToolResult("error", "", "inspect_mcp requires an 'endpoint' field (string)"), 1, fmt.Errorf("inspect_mcp requires an 'endpoint' field (string)")
	}

	transportType, _ := args["transport_type"].(string)
	authType, _ := args["auth_type"].(string)
	authRefID, _ := args["auth_ref_id"].(string)

	// Resolve workspace from session ID
	workspaceID := l.ResolveWorkspace(sessionId)

	// Resolve credentials from temporary store if auth_ref_id is provided and auth_type is not 'none'
	var bearerToken string
	var apiKeyHeader string
	var apiKeyValue string
	var tlsCert string
	var tlsKey string

	if authType != "" && authType != "none" && authRefID != "" {
		// Get credential secret from temporary store scoped to workspace
		secret, err := l.credStore.GetSecret(ctx, workspaceID, authRefID)
		if err != nil {
			if err == credentialstore.ErrCredentialNotFound || err == credentialstore.ErrCredentialExpired {
				return formatToolResult("error", "", fmt.Sprintf("credential reference '%s' not found or expired", authRefID)), 1, fmt.Errorf("credential reference '%s' not found or expired", authRefID)
			}
			if err == credentialstore.ErrCredentialStatusInvalid {
				return formatToolResult("error", "", fmt.Sprintf("credential reference '%s' is not ready", authRefID)), 1, fmt.Errorf("credential reference '%s' is not ready", authRefID)
			}
			return formatToolResult("error", "", fmt.Sprintf("failed to get credential: %v", err)), 1, fmt.Errorf("failed to get credential: %v", err)
		}

		// Extract auth-specific data based on auth_type
		// The secret store only keeps a string, not a JSON object
		switch authType {
		case "bearer":
			bearerToken = secret
		case "api_key":
			apiKeyValue = secret
			// apiKeyHeader is not stored in the secret store
		case "tls_client_cert":
			// tls_cert and tls_key are not stored as JSON in the secret store
		}
	} else if authType != "" && authType != "none" && authRefID == "" {
		return formatToolResult("error", "", "auth_ref_id is required when auth_type is not 'none'"), 1, fmt.Errorf("auth_ref_id is required when auth_type is not 'none'")
	}

	// Determine transport type from endpoint URL or transportTypeStr
	mcpTransportType := mcp.TransportSSE
	if transportType != "" {
		mcpTransportType = mcp.TransportType(transportType)
	} else {
		// Infer transport type from endpoint URL
		if strings.Contains(endpoint, "/sse") {
			mcpTransportType = mcp.TransportSSE
		} else if strings.Contains(endpoint, "/mcp") || strings.HasSuffix(endpoint, "/mcp") {
			mcpTransportType = mcp.TransportStreamable
		}
	}

	// Create a temporary MCP client for inspection
	logging.Info(ctx, "inspecting MCP server at endpoint", "endpoint", endpoint)

	// Initialize and connect MCP client for inspection
	mcpClient, err := mcp.InitMCPClient(ctx, "inspect-"+endpoint, endpoint, transportType, authType, apiKeyHeader, apiKeyValue, bearerToken, tlsCert, tlsKey, "", nil)
	if err != nil {
		logging.Warn(ctx, "MCP inspection failed", "endpoint", endpoint, "error", err)
		return formatToolResult("error", "", fmt.Sprintf("failed to inspect MCP server: %v", err)), 1, fmt.Errorf("failed to inspect MCP server: %v", err)
	}

	// List tools to get details
	tools, err := mcpClient.ListTools(ctx)
	toolsCount := 0
	toolsDetails := make([]map[string]any, 0)

	if err == nil && tools != nil {
		toolsCount = len(tools)
		toolsDetails = make([]map[string]any, len(tools))
		for i, t := range tools {
			toolDetail := map[string]any{
				"name": t.Name,
			}
			if t.Description != "" {
				toolDetail["description"] = t.Description
			}
			if t.Parameters != nil {
				toolDetail["parameters"] = t.Parameters
			}
			toolsDetails[i] = toolDetail
		}
	}

	result := map[string]any{
		"success":     true,
		"endpoint":    endpoint,
		"transport":   string(mcpTransportType),
		"auth_type":   authType,
		"tools_count": toolsCount,
	}

	if toolsCount > 0 {
		result["tools"] = toolsDetails
	}

	resultJSON, _ := json.Marshal(result)
	return formatToolResult("success", string(resultJSON), ""), 0, nil
}
