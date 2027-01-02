// Package agent implements the core agent loop that resolves skills,
// executes tasks via the workspace, and reports progress.
package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/norman/norman/pkg/budget"
	"github.com/norman/norman/pkg/config"
	"github.com/norman/norman/pkg/credentialstore"
	"github.com/norman/norman/pkg/env"
	"github.com/norman/norman/pkg/llm"
	"github.com/norman/norman/pkg/llm/api"
	"github.com/norman/norman/pkg/logging"
	"github.com/norman/norman/pkg/mcp"
	"github.com/norman/norman/pkg/memory"
	"github.com/norman/norman/pkg/notify"
	"github.com/norman/norman/pkg/protocol"
	"github.com/norman/norman/pkg/scheduler"
	"github.com/norman/norman/pkg/skills"
)

type Loop struct {
	mu            sync.Mutex
	tasks         map[string]*Task   // taskID -> Task state
	store         *memory.Store      // persistent state
	rawSources    *memory.RawSources // raw environment snapshots for context injection
	activator     *skills.Activator
	config        *config.Config
	Ws            env.Workspace                 // single workspace abstraction replacing openShell/openShellClient/workspaceManager
	llmClient     llm.LLM                       // LLM API client (optional, nil = shell-only mode)
	providerCache map[string]*llm.ClientAdapter // cached providers keyed by name
	wsHub         WSHubPublisher
	notifier      *notify.Notifier
	resultsCh     chan scheduler.TaskResult // results from scheduler (nil if not wired)
	budget        *budget.SessionState      // token budget tracker (nil if disabled)
	workspaceDef  *env.WorkspaceDefinition  // workspace identity for system prompt injection
	mcpRegistry   *mcp.Registry             // MCP client registry for multiple MCP servers (keyed by skill name or endpoint)
	systemPrompt  string                    // immutable system prompt (e.g. agent identity/facts) injected as first "system" role message
	debug         bool                      // if true, log detailed message contents before sending to LLM
	processing    bool                      // whether the loop is currently processing (for graceful shutdown)
	guardrails    Guardrails                // security guardrails for tool execution
	credStore     *credentialstore.Store    // temporary credential store for secure credential collection
	// Duplicate call tracking state
	consecutiveDuplicateCalls map[ToolCallSignature]int
	lastToolCallSignature     *ToolCallSignature
}

// WorkspaceConfig returns the merged (system + workspace overrides) config for a given workspace.
func (l *Loop) WorkspaceConfig(workspaceID string) *config.WorkspaceConfig {
	if l.config == nil {
		return &config.WorkspaceConfig{BaseDir: "", Model: "", MaxTokens: 0, Temperature: 0}
	}
	return l.config.MergeWorkspaceConfig(workspaceID, nil)
}

// Model returns the resolved model name for a workspace (system default or override).
func (l *Loop) Model(workspaceID string) string {
	ws := l.WorkspaceConfig(workspaceID)
	return ws.Model
}

// Temperature returns the resolved temperature for a workspace.
func (l *Loop) Temperature(workspaceID string) float64 {
	ws := l.WorkspaceConfig(workspaceID)
	return ws.Temperature
}

// MaxTokens returns the resolved max tokens for a workspace.
func (l *Loop) MaxTokens(workspaceID string) int {
	ws := l.WorkspaceConfig(workspaceID)
	return ws.MaxTokens
}

// ProviderInfo returns the provider metadata from the LLM client, or empty metadata if no LLM client is set.
func (l *Loop) ProviderInfo() llm.ProviderMetadata {
	if l.llmClient != nil {
		return l.llmClient.ProviderInfo()
	}
	return llm.ProviderMetadata{}
}

// SetWorkspaceDefinition assigns the workspace identity to the loop's system prompt context.
func (l *Loop) SetWorkspaceDefinition(def *env.WorkspaceDefinition) {
	l.workspaceDef = def
}

// GetWorkspaceDefinition returns the assigned workspace definition, or nil if not set.
func (l *Loop) GetWorkspaceDefinition() *env.WorkspaceDefinition {
	return l.workspaceDef
}

// ActivateWithSession activates a skill with dependency install inside the given workspace.
// Falls back to local venv if session is nil. Deploys skill files into the workspace first.
func (l *Loop) ActivateWithSession(ctx context.Context, name string, session *env.Session) error {
	if l.activator != nil {
		// Deploy skill files into workspace before activation
		if session != nil {
			_, err := l.activator.DeployToWorkspace(ctx, name, session)
			if err != nil {
				logging.Warn(ctx, "deploy to workspace for skill", slog.String("skill", name), slog.Any("error", err))
				// Non-fatal — continue with activation if files are already present
			}
		}

		_, err := l.activator.Activate(ctx, name, session)
		return err
	}
	return nil
}

// Activator returns the agent's skills activator (for scheduler callback wiring).
func (l *Loop) Activator() *skills.Activator {
	return l.activator
}

// ActivateSkill directly activates a skill by name. This is used by scheduled/deferred tasks
// to activate their associated skill before execution (P4: task→skill mapping).
func (l *Loop) ActivateSkill(ctx context.Context, name string, session *env.Session) error {
	if l.activator == nil {
		return fmt.Errorf("activator not initialized")
	}
	_, err := l.activator.Activate(ctx, name, session) // nil = local venv fallback
	if err != nil {
		logging.Warn(ctx, "activate skill", slog.String("skill", name), slog.Any("error", err))
		return err
	}
	logging.Info(ctx, "activated skill for task execution", slog.String("skill", name))
	return nil
}

// ResolveWorkspace resolves a workspace ID from a session ID.
// Reads workspace_id directly from the session's persisted data.
// If not set (empty string), returns "" — no fallback derivation needed.
func (l *Loop) ResolveWorkspace(sessionID string) string {
	if l.store != nil {
		data, err := l.store.LoadSession(sessionID)
		if err == nil {
			if wid, ok := data["workspace_id"].(string); ok && wid != "" {
				return wid
			}
		}
	}

	return ""
}

// GetSession returns a session for the given workspace ID.
// Returns NotFound error if the session doesn't exist — no auto-creation.
func (l *Loop) GetSession(ctx context.Context, workspaceID string, sessionId string) (*env.Session, error) {
	session, err := l.Ws.GetSession(ctx, sessionId)
	if err != nil {
		return nil, fmt.Errorf("session %s not found for workspace %s: %w", sessionId[:8], workspaceID, err)
	}

	logging.Info(ctx, "using existing session for workspace", slog.String("session_id", sessionId[:8]), slog.String("workspace_id", workspaceID))
	return session, nil
}

// WSHubPublisher sends WebSocket push events.
type WSHubPublisher interface {
	BroadcastEvent(event protocol.WebSocketEvent)
	BroadcastSession(sessionID string, event protocol.WebSocketEvent)
	BroadcastGranular(event protocol.WebSocketEventEvent, taskID, sessionID, message string)
}

// New creates a new agent loop with the given dependencies.
// The workspace parameter implements env.Workspace and encapsulates all
// OpenShell interaction — the loop no longer knows about OpenShell internals.
func New(cfg *config.Config, store *memory.Store, rawSources *memory.RawSources, activator *skills.Activator, wsHub WSHubPublisher, ws env.Workspace) *Loop {
	return &Loop{
		tasks:                     make(map[string]*Task),
		store:                     store,
		rawSources:                rawSources,
		activator:                 activator,
		config:                    cfg,
		Ws:                        ws,
		wsHub:                     wsHub,
		budget:                    nil, // disabled by default; set via SetBudget()
		providerCache:             make(map[string]*llm.ClientAdapter),
		guardrails:                NewGuardrails(),
		credStore:                 credentialstore.NewStore(15 * time.Minute),
		consecutiveDuplicateCalls: make(map[ToolCallSignature]int),
	}
}

// WithNotifier injects a notification notifier into the loop. Returns the modified Loop.
func (l *Loop) WithNotifier(n *notify.Notifier) *Loop {
	l.notifier = n
	return l
}

// MCPRegistry returns the MCP client registry, initializing it if necessary.
func (l *Loop) MCPRegistry() *mcp.Registry {
	if l.mcpRegistry == nil {
		l.mcpRegistry = mcp.NewRegistry()
	}
	return l.mcpRegistry
}

// CredentialStore returns the temporary credential store for secure credential collection.
func (l *Loop) CredentialStore() *credentialstore.Store {
	return l.credStore
}

// WithResultsChannel injects a scheduler results channel into the loop for notification delivery.
func (l *Loop) WithResultsChannel(ch chan scheduler.TaskResult) *Loop {
	l.resultsCh = ch
	return l
}

// WithBudget configures the loop with a budget tracker. Returns the modified Loop.
func (l *Loop) WithBudget(cfg *budget.BudgetConfig) *Loop {
	l.budget = budget.NewSessionState(cfg)
	return l
}

// WithLLMClient injects an LLM API client into the loop for multi-turn conversation processing.
func (l *Loop) WithLLMClient(client llm.LLM) *Loop {
	l.llmClient = client
	return l
}

// GetLLMClient returns the LLM API client used by the loop, or nil if not configured.
func (l *Loop) GetLLMClient() llm.LLM {
	return l.llmClient
}

// getProvider returns the ClientAdapter for a given provider name.
// It caches created clients to avoid recreating them on each task execution.
// If the requested name matches the loop's default llmClient, it returns that directly.
func (l *Loop) getProvider(name string) (*llm.ClientAdapter, error) {
	// If no explicit provider requested or no client available, fall back to default.
	if name == "" || l.llmClient == nil {
		// Try to unwrap as ClientAdapter; if it's a different implementation (e.g., mock in tests),
		// return nil to signal "use default" — the caller handles this.
		if ca, ok := l.llmClient.(*llm.ClientAdapter); ok {
			return ca, nil
		}
		return nil, nil
	}

	// Check cache first.
	if cached, ok := l.providerCache[name]; ok {
		return cached, nil
	}

	// Create new provider and cache it.
	client, err := llm.GetProviderByName(l.config.System, name)
	if err != nil {
		return nil, fmt.Errorf("failed to get provider %q: %w", name, err)
	}

	l.providerCache[name] = client
	return client, nil
}

// logf logs with a [llm][{provider}] prefix using the current LLM client's provider name.
func (l *Loop) logf(ctx context.Context, format string, args ...any) {
	if l.llmClient == nil {
		logging.Debug(ctx, "llm log", slog.String("format", fmt.Sprintf(format, args...)))
		return
	}
	name := l.llmClient.ProviderInfo().Name
	if name == "" {
		name = "unknown"
	}
	logging.Debug(ctx, "llm log", slog.String("provider", name), slog.String("format", fmt.Sprintf(format, args...)))
}

// WithDebug enables verbose debug logging of messages sent to the LLM.
func (l *Loop) WithDebug(on bool) *Loop {
	l.debug = on
	return l
}

// WithSystemPrompt sets the immutable system prompt injected as the first "system" role message.
func (l *Loop) WithSystemPrompt(s string) *Loop {
	l.systemPrompt = s
	return l
}

// WithMCPServersSummary appends the MCP servers summary to the system prompt.
// This provides the LLM with a complete list of available MCP servers and their tools.
func (l *Loop) WithMCPServersSummary() *Loop {
	if l.mcpRegistry != nil {
		summary := l.mcpRegistry.GetServersSummary()
		if summary != "No MCP servers are currently configured." {
			l.systemPrompt = l.systemPrompt + "\n\n" + summary
		}
	}
	return l
}

// SendMessage processes a chat message and returns a structured response.
// This is the only public entry point for processing chat messages in the agent loop.
// Chat messages do NOT create tasks; they are processed within the session context.
func (l *Loop) SendMessage(ctx context.Context, sessionID string, message string, providerName *string, toolChoice *string, tools *[]string, excludeTools *[]string, skills *[]string, excludeSkills *[]string, model *string, temperature *float64, maxTokens *int, stopSequences *[]string, presencePenalty *float32, frequencyPenalty *float32, maxTurns *int) (*AgentResponse, error) {
	// Resolve workspace from session ID.
	workspaceID := l.ResolveWorkspace(sessionID)

	// If the session has no workspace_id, fail immediately with a clear error.
	if workspaceID == "" {
		return nil, fmt.Errorf("session has no workspace_id attached")
	}

	// Ensure the session is in the WorkspaceManager's session map.
	_, err := l.Ws.LoadSession(ctx, workspaceID, sessionID)
	if err != nil {
		return nil, fmt.Errorf("ensure session for send message: %w", err)
	}

	// Process the chat message synchronously via LLM.
	resp, err := l.processChatMessage(ctx, sessionID, workspaceID, message, providerName, toolChoice, tools, excludeTools, skills, excludeSkills, model, temperature, maxTokens, stopSequences, presencePenalty, frequencyPenalty, maxTurns)
	if err != nil {
		return nil, err
	}

	logging.Info(ctx, "sendMessage response", slog.Int("response_len", len(resp.Response)), slog.Any("token_usage", resp.TokenUsage))

	return resp, nil
}

// processChatMessage processes a chat message using the LLM without creating a task.
// It loads session history, builds messages, calls the LLM, and returns the response.
func (l *Loop) processChatMessage(ctx context.Context, sessionID string, workspaceID string, message string, providerName *string, toolChoice *string, tools *[]string, excludeTools *[]string, skills *[]string, excludeSkills *[]string, modelOverride *string, temperatureOverride *float64, maxTokensOverride *int, stopSequences *[]string, presencePenalty *float32, frequencyPenalty *float32, maxTurnsOverride *int) (*AgentResponse, error) {
	// Sanitize user message: scan for secrets, store them in the credential store,
	// and replace them with credential reference IDs so the LLM can use them as auth_ref_id.
	sanitizedMsg, _ := SanitizeUserMessage(ctx, message, l.credStore, workspaceID)

	// Persist user message to session history
	userTurn := map[string]interface{}{
		"role":    "user",
		"content": sanitizedMsg,
	}
	// Add provider from LLM client's ProviderMetadata
	if l.llmClient != nil {
		providerInfo := l.llmClient.ProviderInfo()
		if providerInfo.Name != "" {
			userTurn["provider"] = providerInfo.Name
		}
	}
	if err := l.store.PersistSessionTurn(ctx, sessionID, userTurn); err != nil {
		logging.Warn(ctx, "failed to persist user turn", slog.String("session_id", sessionID), slog.Any("error", err))
	}

	// Build conversation messages from session history + raw sources + skills
	messages, _, _ := l.buildChatMessages(sessionID, sanitizedMsg)

	// Resolve model/temperature/max_tokens — use workspace defaults.
	model := l.Model(workspaceID)
	temp := l.Temperature(workspaceID)
	maxTokens := l.MaxTokens(workspaceID)

	// Validate provider early — if explicitly requested but doesn't exist, fail hard.
	providerNameStr := ""
	if providerName != nil {
		providerNameStr = *providerName
	}
	if providerNameStr != "" {
		pc, err := l.config.System.ResolveProvider(providerNameStr)
		if err != nil {
			return nil, fmt.Errorf("provider %q not found: %w", providerNameStr, err)
		}
		// Provider exists — apply its settings.
		model = pc.Model
		temp = pc.Temperature
		maxTokens = pc.MaxTokens
	}

	// Apply explicit overrides from request.
	if modelOverride != nil && *modelOverride != "" {
		model = *modelOverride
	}
	if temperatureOverride != nil {
		temp = *temperatureOverride
	}
	if maxTokensOverride != nil {
		maxTokens = *maxTokensOverride
	}

	// Resolve the LLM client for this provider (cached).
	var provider llm.LLM
	if providerNameStr != "" {
		p, err := l.getProvider(providerNameStr)
		if err != nil {
			return nil, fmt.Errorf("resolve provider for chat: %w", err)
		}
		provider = p
	}
	// If no specific provider resolved (empty name), fall back to the default client.
	if provider == nil && l.llmClient != nil {
		provider = l.llmClient
	}

	// Fail early if no provider is available.
	if provider == nil {
		return nil, fmt.Errorf("no LLM provider configured; cannot process chat message")
	}

	// Multi-turn loop: max l.config.System.MaxTurns iterations to prevent infinite loops.
	var fullOutput strings.Builder
	var thinkingContentBuilder strings.Builder
	tokenUsage := &llm.Usage{}
	toolsUsed := make([]ToolUsage, 0)
	// Collect tool rounds for final assistant turn persistence
	var toolRounds []map[string]interface{}

	maxTurnsLimit := l.config.System.MaxTurns
	for turn := 0; ; turn++ {
		if turn >= maxTurnsLimit {
			// Ask user whether to continue or abort
			if l.notifier == nil {
				logging.Warn(ctx, "notifier not configured, aborting at max turns", slog.Int("max_turns", maxTurnsLimit))
				// Build response with max turns error message
				resp := &AgentResponse{
					SessionID:       sessionID,
					Response:        fmt.Sprintf("Error: reached max turns (%d) without completing", maxTurnsLimit),
					ThinkingContent: "",
					ToolsUsed:       toolsUsed,
					TokenUsage:      tokenUsage,
				}
				return resp, nil
			}
			askMsg := fmt.Sprintf("Reached max turns (%d) without completing. Continue or abort?", maxTurnsLimit)
			resp, err := l.notifier.AskUserBlockingForSession(sessionID, askMsg)
			if err != nil {
				logging.Error(ctx, "failed to ask user for continue/abort", slog.Any("error", err))
				// Fallback to abort
				resp = "abort"
			}
			resp = strings.ToLower(strings.TrimSpace(resp))
			if resp == "continue" || resp == "yes" || resp == "y" || resp == "c" {
				// Extend turns limit
				maxTurnsLimit += 10
				logging.Info(ctx, "user chose to continue, extending max_turns limit", slog.Int("max_turns", maxTurnsLimit))
				continue
			} else {
				// Abort
				logging.Info(ctx, "user chose to abort at max turns", slog.Int("max_turns", maxTurnsLimit))
				// Build response with max turns error message
				resp := &AgentResponse{
					SessionID:       sessionID,
					Response:        fmt.Sprintf("Error: reached max turns (%d) without completing (user aborted)", maxTurnsLimit),
					ThinkingContent: "",
					ToolsUsed:       toolsUsed,
					TokenUsage:      tokenUsage,
				}
				return resp, nil
			}
		}
		// Log turn progress
		logging.Info(ctx, "turn used tokens", slog.Int("turn", turn+1), slog.Int("tokens_used", tokenUsage.TotalTokens), slog.Int("cumulative_tokens", tokenUsage.TotalTokens))

		// Build tools from active skills and pass to LLM.
		allTools := l.buildTools(skills, excludeSkills)

		// Filter tools based on tools and excludeTools parameters.
		var filteredTools []llm.Tool
		if tools != nil && len(*tools) > 0 {
			// Only include tools in the explicit list
			toolSet := make(map[string]bool)
			for _, t := range *tools {
				toolSet[t] = true
			}
			for _, t := range allTools {
				if toolSet[t.Name] {
					filteredTools = append(filteredTools, t)
				}
			}
		} else if excludeTools != nil && len(*excludeTools) > 0 {
			// Exclude tools in the list
			excludeSet := make(map[string]bool)
			for _, t := range *excludeTools {
				excludeSet[t] = true
			}
			for _, t := range allTools {
				if !excludeSet[t.Name] {
					filteredTools = append(filteredTools, t)
				}
			}
		} else {
			// No filtering, use all tools
			filteredTools = allTools
		}

		// Debug: log what's being sent to the LLM.
		if l.debug {
			var logProvider string
			if provider != nil {
				logProvider = provider.ProviderInfo().Name
			}
			logging.Debug(ctx, "sending messages to model", slog.Int("messages_count", len(messages)), slog.String("provider", logProvider), slog.String("model", model))
			for i, m := range messages {
				preview := m.Content
				if len(preview) > 200 {
					preview = preview[:200] + "..."
				}
				// For tool messages, include the tool name
				if m.Role == "tool" && m.Name != "" {
					logging.Debug(ctx, "message detail", slog.Int("index", i), slog.String("role", m.Role), slog.String("name", m.Name), slog.String("content", preview))
				} else {
					logging.Debug(ctx, "message detail", slog.Int("index", i), slog.String("role", m.Role), slog.String("content", preview))
				}
			}
		}

		// Use streaming: yield chunks in real-time via WebSocket, accumulate full text.
		req := llm.CompletionRequest{
			Messages:    messages,
			Tools:       filteredTools,
			Model:       model,
			Temperature: temp,
			MaxTokens:   maxTokens,
		}

		// Apply toolChoice if provided.
		if toolChoice != nil && *toolChoice != "" {
			req.ToolChoice = *toolChoice
		}

		// Apply stopSequences if provided.
		if stopSequences != nil && len(*stopSequences) > 0 {
			req.StopSequences = *stopSequences
		}

		// Apply presencePenalty if provided.
		if presencePenalty != nil {
			req.PresencePenalty = *presencePenalty
		}

		// Apply frequencyPenalty if provided.
		if frequencyPenalty != nil {
			req.FrequencyPenalty = *frequencyPenalty
		}

		stream, err := provider.Stream(ctx, req)
		if err != nil {
			logging.Error(ctx, "LLM stream failed", slog.Int("turn", turn), slog.Any("error", err))
			return nil, fmt.Errorf("LLM API error at turn %d: %v", turn, err)
		}

		var fullText strings.Builder
		done := false

		// Accumulate tool calls captured during streaming.
		callsByID := make(map[string]*llm.ToolCallAccum)
		var currentID string // persistent across chunks (not reset per iteration)

		// Track consecutive empty chunks to detect stalled generation
		consecutiveEmptyChunks := 0
		maxConsecutiveEmptyChunks := 100 // Threshold for stalled generation

		for !done {
			// Check for context cancellation to support interruption
			select {
			case <-ctx.Done():
				logging.Warn(ctx, "stream interrupted by context cancellation")
				_ = stream.Close()
				return nil, fmt.Errorf("streaming interrupted: %w", ctx.Err())
			default:
			}

			chunk, err := stream.Next()
			if err != nil {
				logging.Error(ctx, "stream read error", slog.Int("turn", turn), slog.Any("error", err))
				_ = stream.Close()
				return nil, fmt.Errorf("streaming failed at turn %d: %v", turn, err)
			}
			// Track token usage if available (including from [DONE] chunk)
			if chunk.Usage != nil {
				tokenUsage.PromptTokens += chunk.Usage.PromptTokens
				tokenUsage.CompletionTokens += chunk.Usage.CompletionTokens
				tokenUsage.TotalTokens += chunk.Usage.TotalTokens

				// Copy cached tokens
				if chunk.Usage.CachedTokens > 0 {
					tokenUsage.CachedTokens = chunk.Usage.CachedTokens
				}

				// Copy timing fields
				tokenUsage.CacheN = chunk.Usage.CacheN
				tokenUsage.PromptN = chunk.Usage.PromptN
				tokenUsage.PredictN = chunk.Usage.PredictN
				tokenUsage.PromptMS = chunk.Usage.PromptMS
				tokenUsage.PredictMS = chunk.Usage.PredictMS
				tokenUsage.PromptPerTokenMS = chunk.Usage.PromptPerTokenMS
				tokenUsage.PredictPerTokenMS = chunk.Usage.PredictPerTokenMS
				tokenUsage.PromptPerSecond = chunk.Usage.PromptPerSecond
				tokenUsage.PredictPerSecond = chunk.Usage.PredictPerSecond
			}

			// Check for stalled generation: consecutive empty chunks
			// A chunk is considered empty if Delta == "", ReasoningContent == "", no ToolCalls, and no Usage, and not [done]
			isEmptyChunk := chunk.Delta == "" && chunk.ReasoningContent == "" && len(chunk.ToolCalls) == 0 && chunk.Usage == nil && chunk.FinishReason != "[done]"
			if isEmptyChunk {
				consecutiveEmptyChunks++
				if consecutiveEmptyChunks >= maxConsecutiveEmptyChunks {
					logging.Warn(ctx, "stalled generation detected: consecutive empty chunks", slog.Int("consecutive_empty_chunks", consecutiveEmptyChunks))
					_ = stream.Close()
					return nil, fmt.Errorf("streaming stalled: received %d consecutive empty chunks without payload progress", consecutiveEmptyChunks)
				}
			} else {
				consecutiveEmptyChunks = 0 // Reset counter on meaningful chunk
			}

			// Only stop reading at the [DONE] sentinel.
			if chunk.FinishReason == "[done]" {
				done = true
				continue
			}

			// Distinguish between thinking/reasoning content and final answer content.
			isThinking := chunk.ReasoningContent != ""

			if isThinking {
				// Accumulate and broadcast thinking/reasoning chunk to client in real-time.
				if chunk.ReasoningContent != "" {
					thinkingContentBuilder.WriteString(chunk.ReasoningContent)
					reasoningMsg := chunk.ReasoningContent
					l.wsHub.BroadcastSession(sessionID, protocol.WebSocketEvent{
						Event:   protocol.ThinkingProgress,
						Message: &reasoningMsg,
					})
				}
			} else if chunk.Delta != "" {
				// Broadcast final answer chunk to client in real-time (lower perceived latency).
				chunkMsg := chunk.Delta
				fullText.WriteString(chunkMsg)
				l.wsHub.BroadcastSession(sessionID, protocol.WebSocketEvent{
					Event:   protocol.TaskProgress,
					Message: &chunkMsg,
				})
			}

			// Accumulate tool calls captured from delta.tool_calls field.
			if len(chunk.ToolCalls) > 0 {
				for _, tc := range chunk.ToolCalls {
					if tc.ID != "" {
						currentID = tc.ID
						if _, ok := callsByID[currentID]; !ok {
							callsByID[currentID] = &llm.ToolCallAccum{Name: tc.Name}
						}
					}
					// Append args from ALL chunks (including continuation chunks with no ID)
					if len(tc.Arguments) > 0 && currentID != "" {
						callsByID[currentID].Args = append(callsByID[currentID].Args, tc.Arguments...)
					}
				}
			}
		}

		_ = stream.Close()

		responseText := fullText.String()

		// Build final tool calls by concatenating streamed arguments per ID.
		var toolCalls []llm.ToolCall
		for id, acc := range callsByID {
			toolCalls = append(toolCalls, llm.ToolCall{
				ID:        id,
				Name:      acc.Name,
				Arguments: json.RawMessage(acc.Args),
			})
		}

		// Validate accumulated args; filter out tool calls with missing names, IDs, or invalid JSON arguments.
		validCalls := []llm.ToolCall{}
		invalidToolResponses := []llm.Message{}
		for _, tc := range toolCalls {
			// Skip tool calls with no name or ID
			if tc.Name == "" && tc.ID == "" {
				logging.Warn(ctx, "skipping tool call with no name or id", slog.String("tool_call_args", string(tc.Arguments)))
				continue
			}
			// Validate that accumulated arguments form a valid JSON object
			if len(tc.Arguments) > 0 {
				if !json.Valid(tc.Arguments) {
					logging.Warn(ctx, "tool call has invalid JSON arguments", slog.String("tool_call_id", tc.ID), slog.String("tool_call_name", tc.Name), slog.String("tool_call_args", string(tc.Arguments)))
					// Generate error response for the LLM to acknowledge invalid arguments
					errResp := llm.Message{
						Role:    "tool",
						Name:    tc.Name,
						ID:      tc.ID,
						Content: fmt.Sprintf("Invalid JSON arguments for tool '%s': %s. Please provide valid JSON arguments.", tc.Name, string(tc.Arguments)),
					}
					invalidToolResponses = append(invalidToolResponses, errResp)
					continue
				}
			}
			validCalls = append(validCalls, tc)
		}
		if len(validCalls) > 0 {
			toolCalls = validCalls
		}

		// If no tool calls were accumulated or validated, and we have response text, try parsing from text
		if len(toolCalls) == 0 && responseText != "" {
			toolCalls = llm.ParseToolCalls(llm.Message{Role: "assistant", Content: responseText})
		}

		// Apply guardrails: cap tool calls and generate synthetic responses for exceeded limits
		guardedToolCalls, syntheticResponses := ValidateAndCapToolCalls(ctx, toolCalls, &l.guardrails, toolsUsed)

		if len(guardedToolCalls) > 0 {
			toolCalls = guardedToolCalls
		}

		hasToolCalls := len(toolCalls) > 0
		hasSyntheticResponses := len(syntheticResponses) > 0
		hasInvalidToolResponses := len(invalidToolResponses) > 0

		if hasToolCalls || hasSyntheticResponses || hasInvalidToolResponses {
			// Add assistant response to messages for next turn with tool_calls (if any)
			if hasToolCalls {
				messages = append(messages, llm.Message{
					Role:      "assistant",
					Content:   responseText,
					ToolCalls: toolCalls,
				})
			} else if responseText != "" {
				// If no tool calls but we have response text, add it as assistant message
				messages = append(messages, llm.Message{
					Role:    "assistant",
					Content: responseText,
				})
			}

			// Add synthetic tool responses for capped/skipped tool calls
			messages = append(messages, syntheticResponses...)

			// Add error responses for tool calls with invalid JSON arguments
			messages = append(messages, invalidToolResponses...)

			// Execute tool calls in the workspace (only for valid tool calls)
			if hasToolCalls {

				// Add synthetic tool responses for capped/skipped tool calls
				messages = append(messages, syntheticResponses...)

				// Execute tool calls in the workspace
				// Track tools used, but only add to toolsUsed if not already present
				for _, tc := range toolCalls {
					// Track tool usage for this turn
					args := tc.ParseArguments()

					// Check if this tool invocation is already tracked
					alreadyTracked := false
					for _, tu := range toolsUsed {
						if tu.Name == tc.Name {
							// Compare arguments using reflect.DeepEqual to handle uncomparable types like maps and slices
							argsMatch := true
							for k, v := range args {
								tuArg, tuArgExists := tu.Arguments[k]
								if !tuArgExists || !reflect.DeepEqual(tuArg, v) {
									argsMatch = false
									break
								}
							}
							if argsMatch {
								alreadyTracked = true
								break
							}
						}
					}

					if !alreadyTracked {
						toolsUsed = append(toolsUsed, ToolUsage{
							Name:      tc.Name,
							Arguments: args,
						})
					}

					// Duplicate call detection
					sig := ToolCallSignature{
						ToolName:  tc.Name,
						Arguments: string(tc.Arguments),
					}
					_, count, isDuplicate := l.guardrails.IsDuplicateCall(sig, l.consecutiveDuplicateCalls, l.lastToolCallSignature)
					if isDuplicate {
						logging.Warn(ctx, "duplicate tool call detected", slog.String("tool_name", tc.Name), slog.Int("consecutive_count", count))
						// Generate synthetic response for duplicate call violation
						synthResp := GenerateSyntheticToolResponse(tc, fmt.Sprintf("duplicate tool call detected (same tool and arguments called %d times consecutively). Please change approach or abort.", count))
						messages = append(messages, synthResp)
						// Update last signature to this duplicate
						l.lastToolCallSignature = &sig
						continue
					}
					// Update last signature for non-duplicate calls
					l.lastToolCallSignature = &sig

					// Pre-execution broadcast with tool detail
					l.wsHub.BroadcastSession(sessionID, protocol.WebSocketEvent{
						Event:   protocol.AgentStep,
						Message: strPtr(fmt.Sprintf("Executing tool: %s (args: %.60s...)", tc.Name, string(tc.Arguments))),
					})

					output, exitCode, execErr := l.dispatchToolCall(ctx, sessionID, tc.Name, string(tc.Arguments))
					if execErr != nil {
						logging.Error(ctx, "tool failed", slog.String("tool_invocation_id", tc.ID), slog.String("tool_name", tc.Name), slog.Int("exit_code", exitCode), slog.Any("error", execErr))
						// Check if it's an internal error (e.g., session not found, workspace not found)
						errMsg := fmt.Sprintf("%v", execErr)
						if strings.Contains(errMsg, "session") && strings.Contains(errMsg, "not found") ||
							strings.Contains(errMsg, "workspace") && strings.Contains(errMsg, "not found") {
							logging.Error(ctx, "internal error during tool", slog.String("tool_invocation_id", tc.ID), slog.String("tool_name", tc.Name), slog.Any("error", execErr))
							return nil, fmt.Errorf("internal error: %v", execErr)
						}
					} else if exitCode != 0 {
						logging.Warn(ctx, "tool returned non-zero exit code", slog.String("tool_invocation_id", tc.ID), slog.String("tool_name", tc.Name), slog.Int("exit_code", exitCode))
					} else {
						logging.Info(ctx, "tool executed successfully", slog.String("tool_invocation_id", tc.ID), slog.String("tool_name", tc.Name))
					}

					// Post-execution broadcast with result status
					status := "success"
					if execErr != nil || exitCode != 0 {
						status = "failed"
					}
					l.wsHub.BroadcastSession(sessionID, protocol.WebSocketEvent{
						Event:   protocol.AgentStep,
						Message: strPtr(fmt.Sprintf("Tool '%s' completed: %s (exit %d)", tc.Name, status, exitCode)),
					})

					// Add tool result as a message in the conversation
					messages = append(messages, llm.Message{
						Role:    "tool",
						Name:    tc.Name,
						ID:      tc.ID,
						Content: output,
					})

					// Collect tool call and response for final assistant turn
					toolCall := map[string]interface{}{
						"id":   tc.ID,
						"type": "function",
						"function": map[string]interface{}{
							"name":      tc.Name,
							"arguments": string(tc.Arguments),
						},
					}
					toolResponse := map[string]interface{}{
						"role":      "tool",
						"content":   output,
						"arguments": string(tc.Arguments),
					}
					if tc.Name != "" {
						toolResponse["name"] = tc.Name
					}
					if tc.ID != "" {
						toolResponse["id"] = tc.ID
					}
					// Add provider from LLM client's ProviderMetadata
					if l.llmClient != nil {
						providerInfo := l.llmClient.ProviderInfo()
						if providerInfo.Name != "" {
							toolResponse["provider"] = providerInfo.Name
						}
					}
					toolRounds = append(toolRounds, map[string]interface{}{
						"call":     toolCall,
						"response": toolResponse,
					})
				}

				// Keepalive heartbeat between turns — prevents idle-timeout deletion
				l.Ws.UpdateActivity(ctx, workspaceID)

				continue // Loop back for another turn
			} else {
				// No valid tool calls, but we have synthetic or invalid tool responses
				// Continue the loop to let the LLM process these responses
				continue
			}
		}

		// No tool calls, no synthetic responses, no invalid tool responses — accumulate final text and return full output
		fullOutput.WriteString(responseText)
		break
	}

	// Persist final assistant turn with tool rounds and token usage
	finalAssistantTurn := map[string]interface{}{
		"role":    "assistant",
		"content": fullOutput.String(),
	}
	if len(toolRounds) > 0 {
		// Extract tool_calls from toolRounds
		toolCallsJSON := make([]map[string]interface{}, len(toolRounds))
		toolResponsesJSON := make([]map[string]interface{}, len(toolRounds))
		for j, tr := range toolRounds {
			toolCallsJSON[j] = tr["call"].(map[string]interface{})
			toolResponsesJSON[j] = tr["response"].(map[string]interface{})
		}
		finalAssistantTurn["tool_calls"] = toolCallsJSON
		finalAssistantTurn["tool_responses"] = toolResponsesJSON
	}
	// Add token_usage if available
	if tokenUsage.TotalTokens > 0 || tokenUsage.PromptTokens > 0 || tokenUsage.CompletionTokens > 0 || tokenUsage.CachedTokens > 0 {
		finalAssistantTurn["token_usage"] = map[string]interface{}{
			"cached_tokens":     tokenUsage.CachedTokens,
			"completion_tokens": tokenUsage.CompletionTokens,
			"prompt_tokens":     tokenUsage.PromptTokens,
			"total_tokens":      tokenUsage.TotalTokens,
		}
	}
	// Add provider from LLM client's ProviderMetadata
	if l.llmClient != nil {
		providerInfo := l.llmClient.ProviderInfo()
		if providerInfo.Name != "" {
			finalAssistantTurn["provider"] = providerInfo.Name
		}
	}
	// Add trace context
	if tc := logging.TraceContextFrom(ctx); tc != nil {
		if tc.RequestID != "" {
			finalAssistantTurn["request_id"] = tc.RequestID
		}
		if tc.TaskID != "" {
			finalAssistantTurn["task_id"] = tc.TaskID
		}
	}

	if err := l.store.PersistSessionTurn(ctx, sessionID, finalAssistantTurn); err != nil {
		logging.Warn(ctx, "failed to persist final assistant turn", slog.String("session_id", sessionID), slog.Any("error", err))
	}

	// Build response.
	resp := &AgentResponse{
		SessionID:       sessionID,
		Response:        fullOutput.String(),
		ThinkingContent: thinkingContentBuilder.String(),
		ToolsUsed:       toolsUsed,
		TokenUsage:      tokenUsage,
	}

	return resp, nil
}

// buildChatMessages builds conversation messages from session history + raw sources + skills for chat messages.
func (l *Loop) buildChatMessages(sessionID string, message string) ([]llm.Message, int, int) {
	var messages []llm.Message

	// 0. System prompt (agent identity/facts — immutable at runtime)
	if l.systemPrompt != "" {
		messages = append(messages, llm.Message{
			Role:    "system",
			Content: l.systemPrompt,
		})
	}

	// 1. Raw environment context (injected once)
	if l.rawSources != nil {
		sources, err := l.rawSources.ListAll()
		if err == nil && len(sources) > 0 {
			var ctxParts []string
			ctxParts = append(ctxParts, "## Environment Context")
			ctxParts = append(ctxParts, "")
			for _, s := range sources {
				ctxParts = append(ctxParts, fmt.Sprintf("### %s (%s)", s.Name, s.ID))
				ctxParts = append(ctxParts, fmt.Sprintf("_Created: %s | Category: %s_", s.CreatedAt.Format(time.RFC3339), s.Category))
				ctxParts = append(ctxParts, "")
				ctxParts = append(ctxParts, "```")
				ctxParts = append(ctxParts, s.Content)
				ctxParts = append(ctxParts, "```")
				ctxParts = append(ctxParts, "")
			}
			messages = append(messages, llm.Message{
				Role:    "user",
				Content: strings.Join(ctxParts, "\n"),
			})
		}
	}

	// 2. Active skills context
	if l.activator != nil {
		activeSkills := l.activator.Active()
		if len(activeSkills) > 0 {
			var skillContexts []string
			for _, entry := range l.activator.Registry() {
				if contains(activeSkills, entry.Name) {
					skillContexts = append(skillContexts, fmt.Sprintf("### Skill: %s\n%s", entry.Name, entry.Description))
				}
			}
			if len(skillContexts) > 0 {
				messages = append(messages, llm.Message{
					Role:    "user",
					Content: strings.Join(skillContexts, "\n\n"),
				})
			}
		}
	}

	// 2.5. Workspace identity bootstrap (grounding context)
	if l.workspaceDef != nil {
		var wsParts []string
		wsParts = append(wsParts, "[SESSION BOOTSTRAP]")
		wsParts = append(wsParts, "")
		wsParts = append(wsParts, "## Workspace Identity")
		wsParts = append(wsParts, "")
		wsParts = append(wsParts, "You are operating inside a **workspace** — a bounded project environment with a specific purpose.")
		wsParts = append(wsParts, "")
		wsParts = append(wsParts, "A workspace is defined by:")
		wsParts = append(wsParts, "- **Purpose**: "+l.workspaceDef.Purpose)
		if len(l.workspaceDef.Scope) > 0 {
			wsParts = append(wsParts, fmt.Sprintf("- **Scope**: %s", strings.Join(l.workspaceDef.Scope, ", ")))
		}
		if len(l.workspaceDef.Tags) > 0 {
			wsParts = append(wsParts, fmt.Sprintf("- **Tags**: %s", strings.Join(l.workspaceDef.Tags, ", ")))
		}
		wsParts = append(wsParts, "")
		wsParts = append(wsParts, "Reference this identity when creating wiki entries or evaluating decisions.")

		messages = append(messages, llm.Message{
			Role:    "user",
			Content: strings.Join(wsParts, "\n"),
		})
	}

	// 3. Session history (conversation turns)
	turns, err := l.store.LoadSessionTurns(sessionID)
	if err == nil {
		for _, t := range turns {
			role, _ := t["role"].(string)
			content, _ := t["content"].(string)
			if role != "" {
				msg := llm.Message{
					Role: role,
				}
				if content != "" {
					msg.Content = content
				}

				// Load tool_calls for assistant messages
				if role == "assistant" {
					if toolCallsRaw, ok := t["tool_calls"].([]interface{}); ok && len(toolCallsRaw) > 0 {
						for _, tcRaw := range toolCallsRaw {
							tcMap, ok := tcRaw.(map[string]interface{})
							if !ok {
								continue
							}
							id, _ := tcMap["id"].(string)
							fnRaw, _ := tcMap["function"].(map[string]interface{})
							name, _ := fnRaw["name"].(string)
							argsRaw, _ := fnRaw["arguments"].(string)

							msg.ToolCalls = append(msg.ToolCalls, llm.ToolCall{
								ID:        id,
								Name:      name,
								Arguments: []byte(argsRaw),
							})
						}
					}

					// Load tool_responses for assistant messages and append them as tool messages
					if toolResponsesRaw, ok := t["tool_responses"].([]interface{}); ok && len(toolResponsesRaw) > 0 {
						for _, trRaw := range toolResponsesRaw {
							trMap, ok := trRaw.(map[string]interface{})
							if !ok {
								continue
							}
							// Extract tool response details
							respContent, _ := trMap["content"].(string)
							respName, _ := trMap["name"].(string)
							respID, _ := trMap["id"].(string)

							// Append tool response message
							toolMsg := llm.Message{
								Role:    "tool",
								Content: respContent,
							}
							if respName != "" {
								toolMsg.Name = respName
							}
							if respID != "" {
								toolMsg.ID = respID
							}
							messages = append(messages, toolMsg)
						}
					}
				}

				// Load name and id for tool messages (legacy separate tool turns)
				if role == "tool" {
					if name, ok := t["name"].(string); ok && name != "" {
						msg.Name = name
					}
					if id, ok := t["id"].(string); ok && id != "" {
						msg.ID = id
					}
				}

				messages = append(messages, msg)
			}
		}
	}

	// 4. Current user message (the chat message)
	// Check if the last message in messages is already a user message with the same content
	lastIsUserWithSameContent := false
	if len(messages) > 0 {
		lastMsg := messages[len(messages)-1]
		if lastMsg.Role == "user" && lastMsg.Content == message {
			lastIsUserWithSameContent = true
		}
	}

	if !lastIsUserWithSameContent {
		messages = append(messages, llm.Message{
			Role:    "user",
			Content: message,
		})
	}

	return messages, budget.CountTokensFromTurns(nil), 0 // tokens estimated by caller if needed
}

// buildTools converts active skills into llm.Tool definitions for the LLM API.
// Generic in-workspace tools (bash, read_file, write_file) and host-interaction
// tools (ask_user, notify) are always included; activated skills are appended.
func (l *Loop) buildTools(skills *[]string, excludeSkills *[]string) []llm.Tool {
	var tools []llm.Tool

	// Always-available generic tools (in-workspace I/O and command execution).
	tools = append(tools, llm.Tool{
		Name:        "bash",
		Description: "Execute a shell command inside the workspace environment. Returns combined stdout/stderr output.",
		Parameters: makeSchema(map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"command": map[string]interface{}{
					"type":        "string",
					"description": "The shell command to execute (e.g., 'ls -la /tmp')",
				},
			},
			"required":             []string{"command"},
			"additionalProperties": false,
		}),
	})

	tools = append(tools, llm.Tool{
		Name:        "read_file",
		Description: "Read the contents of a file inside the workspace environment.",
		Parameters: makeSchema(map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"path": map[string]interface{}{
					"type":        "string",
					"description": "Absolute or relative path to the file to read (e.g., '/tmp/data.txt')",
				},
			},
			"required":             []string{"path"},
			"additionalProperties": false,
		}),
	})

	tools = append(tools, llm.Tool{
		Name:        "write_file",
		Description: "Write content to a file inside the workspace environment. Creates parent directories if needed.",
		Parameters: makeSchema(map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"path": map[string]interface{}{
					"type":        "string",
					"description": "Absolute or relative path to the file to write (e.g., '/tmp/output.txt')",
				},
				"content": map[string]interface{}{
					"type":        "string",
					"description": "The content to write to the file",
				},
			},
			"required":             []string{"path", "content"},
			"additionalProperties": false,
		}),
	})

	// Read-only in-workspace filesystem tools.
	tools = append(tools, llm.Tool{
		Name:        "list_dir",
		Description: "List the contents of a directory inside the workspace environment.",
		Parameters: makeSchema(map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"path": map[string]interface{}{
					"type":        "string",
					"description": "Absolute or relative path to the directory to list (e.g., '/tmp/data')",
				},
			},
			"required":             []string{"path"},
			"additionalProperties": false,
		}),
	})

	tools = append(tools, llm.Tool{
		Name:        "find_files",
		Description: "Search for files matching a pattern inside the workspace environment.",
		Parameters: makeSchema(map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"pattern": map[string]interface{}{
					"type":        "string",
					"description": "Glob or filename pattern to search for (e.g., '*.log', 'config.*')",
				},
			},
			"required":             []string{"pattern"},
			"additionalProperties": false,
		}),
	})

	// Workspace-scoped file transfer tools (upload sandbox → server path, download server path → sandbox path).
	// Results return path + size metadata only; file bytes never enter LLM context.
	tools = append(tools, llm.Tool{
		Name:        "publish_file",
		Description: "Publish a file from the sandbox workspace into server-side storage, returning the server path and size metadata. Use this to export generated artifacts (images, archives) so the user can access them as workspace-scoped file links.",
		Parameters: makeSchema(map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"workspace": map[string]interface{}{
					"type":        "string",
					"description": "Workspace name the file belongs to (e.g., 'my-project')",
				},
				"sandbox_path": map[string]interface{}{
					"type":        "string",
					"description": "Absolute sandbox-side path to upload (e.g., '/tmp/artifact.zip')",
				},
				"name": map[string]interface{}{
					"type":        "string",
					"description": "Optional file basename override (defaults to sandbox path basename)",
				},
			},
			"required":             []string{"workspace", "sandbox_path"},
			"additionalProperties": false,
		}),
	})

	tools = append(tools, llm.Tool{
		Name:        "fetch_file",
		Description: "Fetch a server-side workspace file into a sandbox path, returning the sandbox path and size metadata. Use this to pull workspace artifacts back into the sandbox for further processing. File bytes never enter LLM context.",
		Parameters: makeSchema(map[string]interface{}{
			"type": "object",
			"properties": map[string]interface{}{
				"workspace": map[string]interface{}{
					"type":        "string",
					"description": "Workspace name the file belongs to (e.g., 'my-project')",
				},
				"path": map[string]interface{}{
					"type":        "string",
					"description": "Workspace-scoped file path/filename to fetch (e.g., 'artifact.zip')",
				},
				"local_path": map[string]interface{}{
					"type":        "string",
					"description": "Optional sandbox-side destination path (defaults to path basename in cwd)",
				},
			},
			"required":             []string{"workspace", "path"},
			"additionalProperties": false,
		}),
	})

	// Always-available host-interaction tools (bidirectional user communication).
	if l.notifier != nil {
		tools = append(tools, llm.Tool{
			Name:        "ask_user",
			Description: "Ask the connected user an open-ended question and wait for their free-text typed response. Use this for questions that require free-text answers (e.g., 'What is your favorite color?', 'What is the address?'). Do NOT use this for continue/abort decisions.",
			Parameters: makeSchema(map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"question": map[string]interface{}{
						"type":        "string",
						"description": "The open-ended question to ask the user. This should be a question that requires a free-text answer, not a yes/no or continue/abort decision.",
					},
				},
				"required":             []string{"question"},
				"additionalProperties": false,
			}),
		})

		tools = append(tools, llm.Tool{
			Name:        "notify",
			Description: "Send a notification to the connected user via WebSocket/bell/Slack.",
			Parameters: makeSchema(map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"title": map[string]interface{}{
						"type":        "string",
						"description": "Notification title (e.g., 'Build complete')",
					},
					"body": map[string]interface{}{
						"type":        "string",
						"description": "Notification body text",
					},
				},
				"required":             []string{"title", "body"},
				"additionalProperties": false,
			}),
		})

		tools = append(tools, llm.Tool{
			Name:        "ask_continue_or_abort",
			Description: "Ask the user whether to continue with the current task or abort it. This tool is ONLY for binary continue/abort decisions. It expects the user to respond with 'continue', 'abort', 'yes', 'no', etc. Do NOT use this for open-ended questions like 'what is your favorite color?' or 'what is the address?'. For open-ended questions, use 'ask_user' instead.",
			Parameters: makeSchema(map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"message": map[string]interface{}{
						"type":        "string",
						"description": "Context or message to present to the user before asking them to continue or abort the task. This tool is strictly for continue/abort decisions.",
					},
				},
				"required":             []string{"message"},
				"additionalProperties": false,
			}),
		})
	}

	// Remote MCP tools (discoverable at runtime).
	if l.mcpRegistry != nil {
		// Get the list of available MCP servers for the LLM reference
		availableServers := l.mcpRegistry.Keys()
		var serversDesc string
		if len(availableServers) > 0 {
			serversDesc = "Available MCP servers: " + strings.Join(availableServers, ", ")
		} else {
			serversDesc = "No MCP servers are configured."
		}

		// MCP management tools (discoverable at runtime).
		tools = append(tools, llm.Tool{
			Name:        "mcp_add_server",
			Description: "Dynamically register a new MCP server endpoint. You can optionally provide credentials for MCP servers that require authentication. You can get credentials from the user using 'mcp_request_credentials' and use the returned credential reference ID as auth_ref_id.",
			Parameters: makeSchema(map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"name": map[string]interface{}{
						"type":        "string",
						"description": "Name for the MCP server (e.g., 'my-mcp-server')",
					},
					"endpoint": map[string]interface{}{
						"type":        "string",
						"description": "MCP server endpoint URI (e.g., 'http://localhost:3001/sse')",
					},
					"transport_type": map[string]interface{}{
						"type":        "string",
						"description": "Transport type for the MCP server (e.g., 'sse', 'streamable', 'stdio', 'command'). Optional.",
					},
					"command": map[string]interface{}{
						"type":        "string",
						"description": "Command to execute for stdio transport. Required if transport_type is 'stdio' or 'command'.",
					},
					"auth_type": map[string]interface{}{
						"type":        "string",
						"description": "Type of authentication (e.g., 'bearer', 'api_key', 'tls_client_cert', 'oauth', 'none').",
					},
					"auth_ref_id": map[string]interface{}{
						"type":        "string",
						"description": "Credential reference ID from the temporary store (format: NORM_XXXXXXXX_XXXXXXXX_XXXXXXXX_XXXXXXXX). Required if auth_type is not 'none'.",
					},
					"oauth_app_name": map[string]interface{}{
						"type":        "string",
						"description": "OAuth app name to use for OAuth authentication. Required if auth_type is 'oauth'.",
					},
				},
				"required":             []string{"name", "endpoint"},
				"additionalProperties": false,
			}),
		})

		tools = append(tools, llm.Tool{
			Name:        "mcp_inspect",
			Description: "Inspect an MCP server endpoint to understand its type, authentication requirements, and available tools. Use this before creating an MCP server to understand what it provides and whether it needs authentication. If authentication is required, you can get credentials from the user using 'mcp_request_credentials' and use the returned credential reference ID as auth_ref_id.",
			Parameters: makeSchema(map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"endpoint": map[string]interface{}{
						"type":        "string",
						"description": "MCP server endpoint URI to inspect (e.g., 'http://localhost:3001/sse')",
					},
					"transport_type": map[string]interface{}{
						"type":        "string",
						"description": "Transport type for the MCP server (e.g., 'sse', 'streamable', 'stdio', 'command'). Optional.",
					},
					"auth_type": map[string]interface{}{
						"type":        "string",
						"description": "Type of authentication to test (e.g., 'bearer', 'api_key', 'tls_client_cert', 'oauth', 'none').",
					},
					"auth_ref_id": map[string]interface{}{
						"type":        "string",
						"description": "Credential reference ID from the temporary store (format: NORM_XXXXXXXX_XXXXXXXX_XXXXXXXX_XXXXXXXX). Optional, only if auth_type requires credentials.",
					},
				},
				"required":             []string{"endpoint"},
				"additionalProperties": false,
			}),
		})

		tools = append(tools, llm.Tool{
			Name:        "mcp_request_credentials",
			Description: "Request MCP credentials from the user when an MCP server requires authentication. Returns a credential reference ID that can be used with 'mcp_add_server' or 'mcp_inspect'.",
			Parameters: makeSchema(map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"purpose": map[string]interface{}{
						"type":        "string",
						"description": "Description of what the credentials are for (e.g., 'YouTube API access', 'GitHub MCP server authentication')",
					},
					"auth_type": map[string]interface{}{
						"type":        "string",
						"description": "Type of authentication required (e.g., 'bearer', 'api_key', 'tls_client_cert', 'oauth')",
					},
				},
				"required":             []string{"purpose", "auth_type"},
				"additionalProperties": false,
			}),
		})

		tools = append(tools, llm.Tool{
			Name:        "mcp_list_tools",
			Description: "List available tools from a specific MCP server. IMPORTANT: You MUST specify either 'server_name' or 'endpoint'. " + serversDesc,
			Parameters: makeSchema(map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"server_name": map[string]interface{}{
						"type":        "string",
						"description": "Name of the MCP server or skill to query. MUST be one of the available MCP servers.",
					},
					"endpoint": map[string]interface{}{
						"type":        "string",
						"description": "MCP server endpoint URI (used if server_name is not provided). MUST match a configured MCP server endpoint.",
					},
				},
				"required":             []string{}, // Either server_name or endpoint is required, but at least one must be provided
				"additionalProperties": false,
			}),
		})

		tools = append(tools, llm.Tool{
			Name:        "mcp_call",
			Description: "Invoke a tool on a specific MCP server by name with typed arguments. IMPORTANT: Before calling this tool, you MUST first call 'mcp_list_tools' with the same server_name/endpoint to discover the available tools and their parameter schemas. Then use the discovered schema to construct the 'arguments' object for this tool. " + serversDesc,
			Parameters: makeSchema(map[string]interface{}{
				"type": "object",
				"properties": map[string]interface{}{
					"server_name": map[string]interface{}{
						"type":        "string",
						"description": "Name of the MCP server or skill to invoke the tool on. MUST be one of the available MCP servers.",
					},
					"endpoint": map[string]interface{}{
						"type":        "string",
						"description": "MCP server endpoint URI (used if server_name is not provided). MUST match a configured MCP server endpoint.",
					},
					"name": map[string]interface{}{
						"type":        "string",
						"description": "The name of the MCP tool to invoke (e.g., 'search_files'). MUST be discovered first via 'mcp_list_tools'.",
					},
					"arguments": map[string]interface{}{
						"type":        "object",
						"description": "Typed arguments to pass to the tool. The schema for these arguments MUST be discovered first by calling 'mcp_list_tools' with the same server_name/endpoint. Do not guess the parameters.",
					},
				},
				"required":             []string{"name"},
				"additionalProperties": false,
			}),
		})

		// Note: We do not dynamically inject discovered MCP tools into the LLM's tool definitions.
		// The LLM should only use 'mcp_list_tools' to discover tools for a specific MCP server,
		// and 'mcp_call' to invoke those tools with the appropriate 'server_name' and 'tool_name' parameters.
		// This prevents the LLM from trying to call MCP tools directly by name as if they were native tools.
	}

	if l.activator == nil {
		return tools
	}

	// Build skill filter sets if provided
	var skillsSet map[string]bool
	if skills != nil && len(*skills) > 0 {
		skillsSet = make(map[string]bool)
		for _, s := range *skills {
			skillsSet[s] = true
		}
	}

	var excludeSkillsSet map[string]bool
	if excludeSkills != nil && len(*excludeSkills) > 0 {
		excludeSkillsSet = make(map[string]bool)
		for _, s := range *excludeSkills {
			excludeSkillsSet[s] = true
		}
	}

	for _, entry := range l.activator.Registry() {
		// Check exclude_skills first
		if excludeSkillsSet != nil && excludeSkillsSet[entry.Name] {
			continue
		}

		// Check if skill is activated
		if !contains(l.activator.Active(), entry.Name) {
			continue
		}

		// If skills list is provided, only include skills in that list
		if skillsSet != nil && !skillsSet[entry.Name] {
			continue
		}

		// If the skill defines typed tool schemas, use them; otherwise fall back to generic {args}.
		if len(entry.Tools) > 0 {
			for _, td := range entry.Tools {
				var params *api.Schema
				if td.Parameters != nil {
					params = td.Parameters
				} else {
					params = makeSchema(map[string]interface{}{
						"type": "object",
						"properties": map[string]interface{}{
							"args": map[string]interface{}{
								"type":        "string",
								"description": "Tool-specific arguments",
							},
						},
						"additionalProperties": false,
					})
				}
				tools = append(tools, llm.Tool{
					Name:        td.Name,
					Description: td.Description,
					Parameters:  params,
				})
			}
		} else {
			// Backward compatible: generic {args} for skills without explicit tool defs.
			tools = append(tools, llm.Tool{
				Name:        entry.Name,
				Description: entry.Description,
				Parameters: makeSchema(map[string]interface{}{
					"type": "object",
					"properties": map[string]interface{}{
						"args": map[string]interface{}{
							"type":        "string",
							"description": "Tool-specific arguments",
						},
					},
					"additionalProperties": false,
				}),
			})
		}
	}

	return tools
}

// makeSchema builds a typed *api.Schema from a map[string]interface{} definition.
// This ensures consistent JSON serialization compatible with llama-server's schema parser.
func makeSchema(m map[string]interface{}) *api.Schema {
	if m == nil {
		return nil
	}
	s := &api.Schema{
		Type:        getString(m, "type"),
		Description: getString(m, "description"),
	}

	// Handle additionalProperties
	if ap, ok := m["additionalProperties"].(bool); ok {
		s.AdditionalProperties = &ap
	}

	// Handle enum
	if en, ok := m["enum"].([]interface{}); ok {
		for _, e := range en {
			if sStr, ok := e.(string); ok {
				s.Enum = append(s.Enum, sStr)
			}
		}
	}

	// Handle items
	if items, ok := m["items"].(map[string]interface{}); ok {
		s.Items = makeSchema(items)
	}

	if props, ok := m["properties"].(map[string]interface{}); ok {
		s.Properties = make(map[string]*api.Schema)
		for k, v := range props {
			if sub, ok := v.(map[string]interface{}); ok {
				s.Properties[k] = makeSchema(sub)
			}
		}
	}
	if req, ok := m["required"].([]interface{}); ok {
		for _, r := range req {
			if name, ok := r.(string); ok {
				s.Required = append(s.Required, name)
			}
		}
	}
	return s
}

func getString(m map[string]interface{}, key string) string {
	if v, ok := m[key].(string); ok {
		return v
	}
	return ""
}

// buildMessages assembles conversation messages from session history, raw sources, and skills.
// AddDiscoveryPaths appends new discovery paths to the config's skill discovery list.
// This is the server-driven mechanism for expanding where skills are scanned at runtime.
// Returns an error if any path is empty or invalid.
func (l *Loop) AddDiscoveryPaths(paths []string) error {
	if l.config == nil || l.config.System == nil {
		return fmt.Errorf("config not available")
	}

	if len(paths) == 0 {
		return fmt.Errorf("paths array must not be empty")
	}

	for _, p := range paths {
		p = strings.TrimSpace(p)
		if p == "" {
			return fmt.Errorf("empty discovery path in input")
		}
	}

	l.config.System.Skills.DiscoveryPaths = append(l.config.System.Skills.DiscoveryPaths, paths...)
	return nil
}

func strPtr(s string) *string { return &s }
func intPtr(i int) *int       { return &i }

// contains checks if a string slice contains a value.
func contains(slice []string, val string) bool {
	for _, s := range slice {
		if s == val {
			return true
		}
	}
	return false
}

// MarkActive signals that a workspace is currently in use (updates last activity).
func (l *Loop) MarkActive(ctx context.Context, workspace string) {
	l.mu.Lock()
	l.processing = true
	l.mu.Unlock()
	if l.workspaceDef != nil && l.workspaceDef.Name == workspace {
		logging.Info(ctx, "workspace marked active", slog.String("workspace", workspace))
	}
}

// MarkIdle signals that a workspace has no active sessions (start idle timer).
func (l *Loop) MarkIdle(ctx context.Context, workspace string) {
	l.mu.Lock()
	l.processing = false
	l.mu.Unlock()
	if l.workspaceDef != nil && l.workspaceDef.Name == workspace {
		logging.Info(ctx, "workspace marked idle", slog.String("workspace", workspace))
	}
}

// IsProcessing returns whether the loop is currently processing a task or session.
// Useful for graceful shutdown: callers can check this before blocking on long operations.
func (l *Loop) IsProcessing() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.processing
}

// serverURL returns the configured Norman server URL for agent tool dispatch
// (exec/curl to server endpoints). Config-driven: cfg.System.ServerURL, with
// host/port fallback when the URL field is empty. Returns an error if the
// config is nil (shell-only mode) — no hardcoded addresses.
func (l *Loop) serverURL() (string, error) {
	if l.config == nil {
		return "", fmt.Errorf("server URL not configured — config is nil (shell-only mode)")
	}
	if url := l.config.System.ServerURL; url != "" {
		return url, nil
	}
	return fmt.Sprintf("http://%s:%d", l.config.System.Host, l.config.System.ServerPort), nil
}
