package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/norman/norman/pkg/budget"
	"github.com/norman/norman/pkg/llm"
	"github.com/norman/norman/pkg/logging"
	"github.com/norman/norman/pkg/notify"
	"github.com/norman/norman/pkg/protocol"
	"github.com/norman/norman/pkg/skills"
)

// Task represents a single agent task with its state and metadata.
type Task struct {
	ID           string
	Prompt       string
	Status       protocol.TaskStatus
	Workspace    string
	SessionId    string
	Output       []byte
	Error        string
	ProviderName string // LLM provider name used for this task (empty = workspace default)
	RetryCount   int
	CreatedAt    time.Time
	RichOutput   *protocol.RichOutput      // structured metadata about the final output
	TokenUsage   *llm.Usage                // token usage for this task
	events       []protocol.WebSocketEvent // granular event log for ?type=events REST access
}

func (l *Loop) Submit(ctx context.Context, prompt string, workspaceID string, sessionID string) (*Task, error) {
	taskID := uuid.New().String()

	// Enrich trace context with WorkspaceID and TaskID
	if tc := logging.TraceContextFrom(ctx); tc != nil {
		tc.WorkspaceID = workspaceID
		tc.TaskID = taskID
		ctx = logging.WithTraceContext(ctx, tc)
	}

	// Enforce per-session task cap (configurable via max_tasks_per_session).
	if l.config != nil && l.config.System.MaxTasksPerSession > 0 {
		l.mu.Lock()
		count := 0
		for _, t := range l.tasks {
			if t.SessionId == sessionID {
				count++
			}
		}
		if count >= l.config.System.MaxTasksPerSession {
			l.mu.Unlock()
			// Evict the oldest task for this session before adding the new one.
			if err := l.evictOldestTask(ctx, sessionID); err != nil {
				logging.Error(ctx, "failed to evict oldest task for session", slog.String("session_id", sessionID), slog.Any("error", err))
			}
		} else {
			l.mu.Unlock()
		}
	}

	task := &Task{
		ID:        taskID,
		Prompt:    prompt,
		Status:    protocol.TaskStatusPending,
		Workspace: workspaceID,
		SessionId: sessionID,
		CreatedAt: time.Now(),
	}

	l.mu.Lock()
	l.tasks[taskID] = task
	l.mu.Unlock()

	// Persist initial state
	if err := l.store.SaveTask(taskID, taskToMap(task)); err != nil {
		logging.Error(ctx, "failed to persist task", slog.String("task_id", taskID), slog.Any("error", err))
	}

	// Push progress event (session-aware)
	l.wsHub.BroadcastSession(task.SessionId, protocol.WebSocketEvent{
		Event:   protocol.AgentStep,
		TaskId:  &taskID,
		Message: strPtr(fmt.Sprintf("Task %s submitted", taskID)),
		Step:    intPtr(0),
	})

	go l.execute(ctx, task)
	return task, nil
}

func (l *Loop) GetTask(taskID string) (*Task, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	task, ok := l.tasks[taskID]
	if !ok {
		return nil, fmt.Errorf("task %s not found", taskID)
	}
	return task, nil
}

func (l *Loop) CancelTask(taskID string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	task, ok := l.tasks[taskID]
	if !ok {
		return fmt.Errorf("task %s not found", taskID)
	}

	if task.Status == protocol.TaskStatusRunning || task.Status == protocol.TaskStatusPending {
		task.Status = protocol.TaskStatusCancelled
		return l.store.SaveTask(taskID, taskToMap(task))
	}
	return fmt.Errorf("task %s is not cancellable (status: %s)", taskID, task.Status)
}

func (l *Loop) evictOldestTask(ctx context.Context, sessionID string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	// Delegate disk deletion to the store; remove from in-memory map after.
	if err := l.store.DeleteOldestTaskBySession(ctx, sessionID); err != nil {
		return err
	}

	// Remove matching task from in-memory state (agent owns this cache).
	for id, task := range l.tasks {
		if task.SessionId == sessionID {
			delete(l.tasks, id)
			break
		}
	}

	return nil
}

// DeleteTask permanently removes a task from memory and persists the deletion.
func (l *Loop) DeleteTask(taskID string) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	_, ok := l.tasks[taskID]
	if !ok {
		return fmt.Errorf("task %s not found", taskID)
	}

	delete(l.tasks, taskID)
	return l.store.DeleteTask(taskID)
}

// CreateTask creates an emergent task programmatically from the agent's planning loop.
// Unlike Submit (which is called by the server API layer), this is the agent-side
// method for creating tasks during conversation processing. It accepts optional config
func (l *Loop) CreateTask(ctx context.Context, prompt string, config map[string]string) (*Task, error) {
	taskID := uuid.New().String()

	// Resolve workspace from config or default to empty string.
	workspaceID := ""
	if ws, ok := config["workspace_id"]; ok && ws != "" {
		workspaceID = ws
	}

	// Warn if no workspace was resolved (the task will still be created but will fail at execution).
	if workspaceID == "" {
		logging.Warn(ctx, "CreateTask called without workspace_id", slog.Any("warning", "task will fail during workspace execution"))
	}

	// Parse priority from config (default: "normal").
	var priority protocol.TaskCreateRequestPriority
	switch strings.ToLower(config["priority"]) {
	case "low":
		priority = protocol.TaskCreateRequestPriorityLow
	case "high":
		priority = protocol.TaskCreateRequestPriorityHigh
	default:
		priority = protocol.TaskCreateRequestPriorityNormal
	}

	task := &Task{
		ID:        taskID,
		Prompt:    prompt,
		Status:    protocol.TaskStatusPending,
		Workspace: workspaceID,
		SessionId: "", // emergent tasks are not bound to a specific session
		CreatedAt: time.Now(),
	}

	// Store priority as metadata for the task.
	if err := l.store.SaveTask(taskID, map[string]interface{}{
		"id":         taskID,
		"prompt":     prompt,
		"status":     string(task.Status),
		"workspace":  workspaceID,
		"priority":   string(priority),
		"created_at": task.CreatedAt.Format(time.RFC3339),
	}); err != nil {
		logging.Error(ctx, "failed to persist task", slog.String("task_id", taskID), slog.Any("error", err))
	}

	// Broadcast progress event (carries session_id so consumers can filter).
	l.wsHub.BroadcastEvent(protocol.WebSocketEvent{
		Event:     protocol.TaskProgress,
		TaskId:    &taskID,
		SessionId: strPtr(""), // empty for emergent tasks — global scope
		Message:   strPtr(fmt.Sprintf("Emergent task %s created", taskID[:8])),
		Step:      intPtr(0),
	})

	// Execute synchronously (blocks until completion).
	l.execute(ctx, task)

	return task, nil
}

func (l *Loop) execute(ctx context.Context, task *Task) {
	defer func() {
		l.mu.Lock()
		if task.Status == protocol.TaskStatusRunning || task.Status == protocol.TaskStatusPending {
			task.Status = protocol.TaskStatusFailed
			task.Error = "execution cancelled or context expired"
		}
		l.mu.Unlock()

		if err := l.store.SaveTask(task.ID, taskToMap(task)); err != nil {
			logging.Error(ctx, "failed to persist final state for task", slog.String("task_id", task.ID), slog.Any("error", err))
		}
	}()

	// Validate workspace — tasks without a workspace cannot execute in the workspace.
	if task.Workspace == "" {
		task.Status = protocol.TaskStatusFailed
		task.Error = "no workspace resolved; cannot execute task without a workspace context"
		l.pushCompletion(ctx, task)
		return
	}

	// No workspace configured — coding error, must not recover.
	if l.Ws == nil {
		logging.Error(ctx, "no workspace configured; task execution cannot proceed")
		task.Status = protocol.TaskStatusFailed
		task.Error = "no workspace configured; task execution cannot proceed"
		l.pushCompletion(ctx, task)
		return
	}

	// Budget threshold check at planning cycle start (before skill resolution).
	// This ensures early detection of budget breaches and triggers summarization
	// when WarnThreshold is hit, not just after API calls.
	if l.budget != nil {
		l.checkAndCompress(ctx, task.ID)
	}

	// Phase 1: Skill resolution and activation (session-aware)
	l.wsHub.BroadcastSession(task.SessionId, protocol.WebSocketEvent{
		Event:   protocol.AgentStep,
		TaskId:  &task.ID,
		Message: strPtr("Resolving skills..."),
		Step:    intPtr(1),
	})

	skillsToActivate := l.resolveSkills(ctx, task.Prompt, nil, nil)
	if l.activator != nil {
		for _, name := range skillsToActivate {
			_, err := l.activator.Activate(ctx, name, nil) // nil = local venv fallback
			if err != nil {
				logging.Error(ctx, "failed to activate skill", slog.String("skill", name), slog.Any("error", err))
			}
		}

		activeSkills := l.activator.Active()
		l.wsHub.BroadcastSession(task.SessionId, protocol.WebSocketEvent{
			Event:   protocol.AgentStep,
			TaskId:  &task.ID,
			Message: strPtr(fmt.Sprintf("Activated skills: %s", strings.Join(activeSkills, ", "))),
			Step:    intPtr(2),
		})
	} else {
		l.wsHub.BroadcastSession(task.SessionId, protocol.WebSocketEvent{
			Event:   protocol.AgentStep,
			TaskId:  &task.ID,
			Message: strPtr("Activated skills: (none)"),
			Step:    intPtr(2),
		})
	}

	// Phase 2: Execute — multi-turn agent loop with LLM using existing workspace.
	l.wsHub.BroadcastSession(task.SessionId, protocol.WebSocketEvent{
		Event:   protocol.AgentStep,
		TaskId:  &task.ID,
		Message: strPtr("Executing task..."),
		Step:    intPtr(3),
	})

	// Set task status to running before starting the LLM loop
	l.mu.Lock()
	task.Status = protocol.TaskStatusRunning
	l.mu.Unlock()

	// Run LLM-based multi-turn loop against the existing workspace.
	output, err := l.executeWithLLM(ctx, task)
	if err != nil {
		task.Status = protocol.TaskStatusFailed
		task.Error = err.Error()
		return
	}
	task.Output = output

	l.pushCompletion(ctx, task)

	// Final budget check after task completion
	if l.budget != nil {
		l.checkAndCompress(ctx, task.ID)
	}
}

// executeWithLLM runs a multi-turn agent loop using the LLM client.
// It builds context from session history + raw sources + skills, calls the LLM,
func (l *Loop) executeWithLLM(ctx context.Context, task *Task) ([]byte, error) {
	// Build conversation messages from session history + raw sources + skills
	messages, _, _ := l.buildMessages(ctx, task)

	// Ensure the session is in the WorkspaceManager's session map.
	_, err := l.Ws.LoadSession(ctx, task.Workspace, task.SessionId)
	if err != nil {
		task.Status = protocol.TaskStatusFailed
		task.Error = fmt.Sprintf("ensure session for execute task: %v", err)
		l.pushCompletion(ctx, task)
		return task.Output, nil
	}

	// Resolve model/temperature/max_tokens — use workspace defaults.
	model := l.Model(task.Workspace)
	temp := l.Temperature(task.Workspace)
	maxTokens := l.MaxTokens(task.Workspace)

	// Validate provider early — if explicitly requested but doesn't exist, fail hard.
	if task.ProviderName != "" {
		pc, err := l.config.System.ResolveProvider(task.ProviderName)
		if err != nil {
			return nil, fmt.Errorf("provider %q not found: %w", task.ProviderName, err)
		}
		// Provider exists — apply its settings.
		model = pc.Model
		temp = pc.Temperature
		maxTokens = pc.MaxTokens
	}

	// Resolve the LLM client for this task's provider (cached).
	// Falls back to the loop's default llmClient if no specific provider is set.
	var provider llm.LLM
	if task.ProviderName != "" {
		p, err := l.getProvider(task.ProviderName)
		if err != nil {
			return nil, fmt.Errorf("resolve provider for task %s: %w", task.ID, err)
		}
		provider = p
	}
	// If no specific provider resolved (empty name), fall back to the default client.
	if provider == nil && l.llmClient != nil {
		provider = l.llmClient
	}

	// Fail early if no provider is available.
	if provider == nil {
		return nil, fmt.Errorf("no LLM provider configured; cannot execute task")
	}

	// Multi-turn loop: max l.config.System.MaxTurns iterations to prevent infinite loops.
	// task.Output accumulates both text responses and tool call results.
	var fullOutput strings.Builder
	maxTurnsLimit := l.config.System.MaxTurns
	for turn := 0; ; turn++ {
		if turn >= maxTurnsLimit {
			// Ask user whether to continue or abort
			if l.notifier == nil {
				logging.Warn(ctx, "notifier not configured, aborting at max turns", slog.Int("max_turns", maxTurnsLimit))
				task.Status = protocol.TaskStatusFailed
				task.Error = fmt.Sprintf("reached max turns (%d) without completing", maxTurnsLimit)
				// Granular event: turn.failed
				l.emitStored(task.ID, protocol.WebSocketEvent{
					Event:     protocol.TurnFailed,
					TaskId:    &task.ID,
					SessionId: &task.SessionId,
					Message:   strPtr(fmt.Sprintf("max turns (%d) reached without completion", maxTurnsLimit)),
				})
				return task.Output, nil
			}
			askMsg := fmt.Sprintf("Reached max turns (%d) without completing. Continue or abort?", maxTurnsLimit)
			resp, err := l.notifier.AskUserBlockingForSession(task.SessionId, askMsg)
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
				task.Status = protocol.TaskStatusFailed
				task.Error = fmt.Sprintf("reached max turns (%d) without completing (user aborted)", maxTurnsLimit)
				// Granular event: turn.failed
				l.emitStored(task.ID, protocol.WebSocketEvent{
					Event:     protocol.TurnFailed,
					TaskId:    &task.ID,
					SessionId: &task.SessionId,
					Message:   strPtr(fmt.Sprintf("max turns (%d) reached without completion (user aborted)", maxTurnsLimit)),
				})
				return task.Output, nil
			}
		}
		l.wsHub.BroadcastSession(task.SessionId, protocol.WebSocketEvent{
			Event:   protocol.AgentStep,
			TaskId:  &task.ID,
			Message: strPtr(fmt.Sprintf("LLM turn %d/%d", turn+1, maxTurnsLimit)),
			Step:    intPtr(6 + turn),
		})

		// Build tools from active skills and pass to LLM.
		allTools := l.buildTools(nil, nil)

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
		stream, err := provider.Stream(ctx, llm.CompletionRequest{
			Messages:    messages,
			Tools:       allTools,
			Model:       model,
			Temperature: temp,
			MaxTokens:   maxTokens,
		})
		if err != nil {
			logging.Error(ctx, "LLM stream failed", slog.Int("turn", turn), slog.Any("error", err))
			task.Status = protocol.TaskStatusFailed
			task.Error = fmt.Sprintf("LLM API error: %v", err)
			return nil, fmt.Errorf("LLM API error at turn %d: %v", turn, err)
		}

		var fullText strings.Builder
		var usage llm.Usage
		done := false

		// Accumulate tool calls captured during streaming.
		// Arguments stream incrementally across chunks; we group by ID
		// and concatenate so the final JSON object is complete.
		callsByID := make(map[string]*llm.ToolCallAccum)
		var currentID string // persistent across chunks (not reset per iteration)

		for !done {
			chunk, err := stream.Next()
			if err != nil {
				logging.Error(ctx, "stream read error", slog.Int("turn", turn), slog.Any("error", err))
				task.Status = protocol.TaskStatusFailed
				task.Error = fmt.Sprintf("streaming failed at turn %d: %v", turn, err)
				// Granular event: turn.failed (stored + pushed via scope=events WebSocket clients)
				l.emitStored(task.ID, protocol.WebSocketEvent{
					Event:     protocol.TurnFailed,
					TaskId:    &task.ID,
					SessionId: &task.SessionId,
					Message:   strPtr(fmt.Sprintf("stream error at turn %d: %v", turn, err)),
				})
				_ = stream.Close()
				return nil, fmt.Errorf("streaming failed at turn %d: %v", turn, err)
			}
			// Track token usage if available (including from [DONE] chunk)
			if chunk.Usage != nil {
				usage.PromptTokens += chunk.Usage.PromptTokens
				usage.CompletionTokens += chunk.Usage.CompletionTokens
				usage.TotalTokens += chunk.Usage.TotalTokens
			}

			// Only stop reading at the [DONE] sentinel.
			// finish_reason="tool_calls"/"stop" signals the model is done generating,
			// but arguments stream incrementally as delta content — we must keep
			// consuming chunks until [DONE] to capture all argument fragments.
			if chunk.FinishReason == "[done]" {
				done = true
				continue
			}

			// Distinguish between thinking/reasoning content and final answer content.
			// Models like OpenAI's o1/o3 provide reasoning_content separately from content.
			isThinking := chunk.ReasoningContent != ""

			if isThinking {
				// Broadcast thinking/reasoning chunk to client in real-time.
				if chunk.ReasoningContent != "" {
					reasoningMsg := chunk.ReasoningContent
					l.wsHub.BroadcastSession(task.SessionId, protocol.WebSocketEvent{
						Event:   protocol.ThinkingProgress,
						TaskId:  &task.ID,
						Message: &reasoningMsg,
						Step:    intPtr(6 + turn),
					})
				}
			} else if chunk.Delta != "" {
				// Broadcast final answer chunk to client in real-time (lower perceived latency).
				// Only non-empty deltas are sent; empty-string chunks come from
				// tool-call / role-assignment events that carry no content.
				chunkMsg := chunk.Delta
				fullText.WriteString(chunkMsg)
				l.wsHub.BroadcastSession(task.SessionId, protocol.WebSocketEvent{
					Event:   protocol.TaskProgress,
					TaskId:  &task.ID,
					Message: &chunkMsg,
					Step:    intPtr(6 + turn),
				})
			}

			// Accumulate tool calls captured from delta.tool_calls field.
			// Arguments stream incrementally across chunks; group by ID and concatenate.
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
		l.logf(ctx, "accumulated response text: %q", responseText)

		// Store task token usage
		task.TokenUsage = &usage

		// Track token usage for budget and save to session JSON
		if l.store != nil && task.SessionId != "" {
			maxTokens := l.MaxTokens(task.Workspace)

			// Calculate cumulative token usage
			cumulativeTokens := usage.TotalTokens
			if l.budget != nil {
				cumulativeTokens = l.budget.TokenCount + usage.TotalTokens
			} else {
				// If budget is not configured, read current token_budget_used from session JSON
				sessionData, err := l.store.LoadSession(task.SessionId)
				if err == nil {
					if tokenBudgetUsed, ok := sessionData["token_budget_used"].(float64); ok {
						cumulativeTokens = int(tokenBudgetUsed) + usage.TotalTokens
					}
				}
			}

			logging.Info(ctx, "turn used tokens", slog.Int("turn", turn+1), slog.Int("tokens_used", usage.TotalTokens), slog.Int("cumulative_tokens", cumulativeTokens))

			// Save budget state to session JSON
			if err := l.store.SaveSessionBudget(task.SessionId, cumulativeTokens, maxTokens); err != nil {
				logging.Error(ctx, "failed to save budget state to session", slog.String("session_id", task.SessionId), slog.Any("error", err))
			}
		}

		// Build final tool calls by concatenating streamed arguments per ID.
		var toolCalls []llm.ToolCall
		for id, acc := range callsByID {
			toolCalls = append(toolCalls, llm.ToolCall{
				ID:        id,
				Name:      acc.Name,
				Arguments: json.RawMessage(acc.Args),
			})
			l.logf(ctx, "accumulated tool call args (id=%s): %q", id, string(acc.Args))
		}

		// Validate accumulated args; discard incomplete ones and fall back to text parsing.
		validCalls := []llm.ToolCall{}
		for _, tc := range toolCalls {
			var m map[string]interface{}
			if err := json.Unmarshal(tc.Arguments, &m); err != nil {
				logging.Warn(ctx, "discarding incomplete tool call", slog.String("tool_call_id", tc.ID), slog.Any("error", err))
				continue // invalid JSON — fall back to text parsing below
			}
			validCalls = append(validCalls, tc)
		}
		if len(validCalls) == 0 {
			// If we accumulated tool calls but all failed validation, fail the task
			// instead of silently completing with empty output.
			if len(toolCalls) > 0 {
				task.Status = protocol.TaskStatusFailed
				task.Error = fmt.Sprintf("failed to parse %d tool call(s): arguments incomplete or invalid", len(toolCalls))
				l.pushCompletion(ctx, task)
				return task.Output, nil
			}
			toolCalls = llm.ParseToolCalls(llm.Message{Role: "assistant", Content: responseText})
		} else {
			toolCalls = validCalls
		}

		if len(toolCalls) > 0 {
			// Execute tool calls in the workspace (item #6: enhanced WS events)
			for _, tc := range toolCalls {
				// Pre-execution broadcast with tool detail
				l.wsHub.BroadcastSession(task.SessionId, protocol.WebSocketEvent{
					Event:   protocol.AgentStep,
					TaskId:  &task.ID,
					Message: strPtr(fmt.Sprintf("Executing tool: %s (args: %.60s...)", tc.Name, string(tc.Arguments))),
					Step:    intPtr(7 + turn),
				})

				// Granular event: item.started (stored + pushed via scope=events WebSocket clients)
				l.emitStored(task.ID, protocol.WebSocketEvent{
					Event:     protocol.ItemStarted,
					TaskId:    &task.ID,
					SessionId: &task.SessionId,
					Message:   strPtr(fmt.Sprintf("tool:%s", tc.Name)),
				})

				output, exitCode, execErr := l.dispatchToolCall(ctx, task.SessionId, tc.Name, string(tc.Arguments))
				if execErr != nil {
					logging.Error(ctx, "tool failed", slog.String("tool_invocation_id", tc.ID), slog.String("tool_name", tc.Name), slog.Int("exit_code", exitCode), slog.Any("error", execErr))
					// Check if it's an internal error (e.g., session not found, workspace not found)
					errMsg := fmt.Sprintf("%v", execErr)
					if strings.Contains(errMsg, "session") && strings.Contains(errMsg, "not found") ||
						strings.Contains(errMsg, "workspace") && strings.Contains(errMsg, "not found") {
						logging.Error(ctx, "internal error during tool", slog.String("tool_invocation_id", tc.ID), slog.String("tool_name", tc.Name), slog.Any("error", execErr))
						task.Status = protocol.TaskStatusFailed
						task.Error = fmt.Sprintf("internal error: %v", execErr)
						// Granular event: turn.failed
						l.emitStored(task.ID, protocol.WebSocketEvent{
							Event:     protocol.TurnFailed,
							TaskId:    &task.ID,
							SessionId: &task.SessionId,
							Message:   strPtr(fmt.Sprintf("internal error during tool %s: %v", tc.Name, execErr)),
						})
						return task.Output, nil
					}
				} else if exitCode != 0 {
					logging.Warn(ctx, "tool returned non-zero exit code", slog.String("tool_name", tc.Name), slog.Int("exit_code", exitCode))
				}

				// Post-execution broadcast with result status (item #6)
				status := "success"
				if execErr != nil || exitCode != 0 {
					status = "failed"
				}
				l.wsHub.BroadcastSession(task.SessionId, protocol.WebSocketEvent{
					Event:   protocol.AgentStep,
					TaskId:  &task.ID,
					Message: strPtr(fmt.Sprintf("Tool '%s' completed: %s (exit %d)", tc.Name, status, exitCode)),
					Step:    intPtr(7 + turn),
				})

				// Granular event: item.completed (stored + pushed via scope=events WebSocket clients)
				l.emitStored(task.ID, protocol.WebSocketEvent{
					Event:     protocol.ItemCompleted,
					TaskId:    &task.ID,
					SessionId: &task.SessionId,
					Message:   strPtr(fmt.Sprintf("tool:%s status:%s", tc.Name, status)),
				})

				// Persist tool call result for replay/debugging (item #5 companion)
				if err := l.store.PersistToolCallResult(task.ID, tc.Name, string(tc.Arguments), output, exitCode); err != nil {
					logging.Error(ctx, "failed to persist tool call result", slog.String("tool_name", tc.Name), slog.Any("error", err))
				}

				// Add tool result as a message in the conversation
				messages = append(messages, llm.Message{
					Role:    "tool",
					Name:    tc.Name,
					ID:      tc.ID,
					Content: output,
				})
			}

			// Accumulate assistant text in task output
			fullOutput.WriteString(responseText)

			// Add assistant response to messages for next turn
			messages = append(messages, llm.Message{
				Role:    "assistant",
				Content: responseText,
			})

			// Persist the assistant turn (item #5)
			turnMap := map[string]interface{}{
				"role":    "assistant",
				"content": responseText,
			}
			if err := l.store.PersistTurn(task.ID, turnMap); err != nil {
				logging.Error(ctx, "failed to persist turn", slog.Int("turn", turn+1), slog.Any("error", err))
			}

			// Keepalive heartbeat between turns (item #7) — prevents idle-timeout deletion
			l.Ws.UpdateActivity(ctx, task.Workspace)

			continue // Loop back for another turn
		}

		// No tool calls — accumulate final text and return full output
		fullOutput.WriteString(responseText)
		task.Output = []byte(fullOutput.String())
		l.logf(ctx, "setting task.Output to: %q", string(task.Output))
		task.Status = protocol.TaskStatusCompleted

		// Populate RichOutput metadata from accumulated output.
		if richOut := l.detectRichOutput(task.Output); richOut != nil {
			task.RichOutput = richOut
		}

		// Persist the final assistant turn (item #5)
		turnMap := map[string]interface{}{
			"role":    "assistant",
			"content": string(task.Output),
		}
		if err := l.store.PersistTurn(task.ID, turnMap); err != nil {
			logging.Error(ctx, "failed to persist final turn for task", slog.String("task_id", task.ID), slog.Any("error", err))
		}

		// Granular event: turn.completed (stored + pushed via scope=events WebSocket clients)
		l.emitStoredWithRichOutput(ctx, task.ID, protocol.WebSocketEvent{
			Event:     protocol.TurnCompleted,
			TaskId:    &task.ID,
			SessionId: &task.SessionId,
			Message:   strPtr(fmt.Sprintf("turn %d/%d completed with %d bytes output", turn+1, maxTurnsLimit, len(task.Output))),
		}, task.RichOutput)

		return task.Output, nil
	}
}

// GetTaskEvents returns the granular event log for a task (used by ?type=events REST).
func (l *Loop) GetTaskEvents(taskID string) []protocol.WebSocketEvent {
	l.mu.Lock()
	defer l.mu.Unlock()
	task, ok := l.tasks[taskID]
	if !ok {
		return nil
	}
	return task.events
}

// buildTools converts active skills into llm.Tool definitions for the LLM API.
// Generic in-workspace tools (bash, read_file, write_file) and host-interaction
func (l *Loop) emitStored(taskID string, evt protocol.WebSocketEvent) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if task, ok := l.tasks[taskID]; ok {
		task.events = append(task.events, evt)
	}
	l.wsHub.BroadcastGranular(evt.Event, taskID, *evt.SessionId, *evt.Message)
}

// emitStoredWithRichOutput records a granular event in the task's event log
func (l *Loop) emitStoredWithRichOutput(ctx context.Context, taskID string, evt protocol.WebSocketEvent, richOut *protocol.RichOutput) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if task, ok := l.tasks[taskID]; ok {
		task.events = append(task.events, evt)
	}

	// Include rich_output in the event if available
	if richOut != nil {
		evt.RichOutput = richOut
	}

	// Debug log: log RichOutput data
	if richOut != nil {
		contentType := "<nil>"
		if richOut.ContentType != nil {
			contentType = *richOut.ContentType
		}
		renderHint := "<nil>"
		if richOut.RenderHint != nil {
			renderHint = string(*richOut.RenderHint)
		}
		logging.Info(ctx, "emitStoredWithRichOutput", slog.String("task_id", taskID), slog.String("content_type", contentType), slog.String("render_hint", renderHint), slog.Any("structured_data", richOut.StructuredData))
	}

	// Broadcast the event with all its fields (including rich_output and session_id) to all clients
	l.wsHub.BroadcastEvent(evt)
}

// detectRichOutput analyzes accumulated task output and returns a RichOutput struct
func (l *Loop) detectRichOutput(output []byte) *protocol.RichOutput {
	trimmed := strings.TrimSpace(string(output))
	if len(trimmed) == 0 {
		return nil
	}

	richOut := &protocol.RichOutput{}

	// Detect content type and render hint.
	contentType, renderHint := detectContentType(trimmed)
	richOut.ContentType = strPtr(contentType)
	richOut.RenderHint = &renderHint

	// If output is valid JSON, populate StructuredData.
	var jsonMap map[string]interface{}
	if err := json.Unmarshal([]byte(trimmed), &jsonMap); err == nil {
		richOut.StructuredData = &jsonMap
	} else if renderHint == protocol.Markdown || renderHint == protocol.Text || renderHint == protocol.Html {
		// For markdown, text, html, populate StructuredData with the content.
		contentMap := map[string]interface{}{
			"content": trimmed,
		}
		richOut.StructuredData = &contentMap
	}

	return richOut
}

func detectContentType(s string) (contentType string, renderHint protocol.RichOutputRenderHint) {
	trimmed := strings.TrimSpace(s)

	// Check for JSON first (most specific structured format).
	if isJSON(trimmed) {
		return "json", protocol.Json
	}

	// Check for HTML.
	if hasHTMLTags(trimmed) {
		return "html", protocol.Html
	}

	// Check for markdown (headers, code blocks, lists).
	if hasMarkdown(trimmed) {
		return "markdown", protocol.Markdown
	}

	// Default to text.
	return "text", protocol.Text
}
func isJSON(s string) bool {
	var js json.RawMessage
	return json.Unmarshal([]byte(s), &js) == nil
}

func hasHTMLTags(s string) bool {
	return strings.Contains(s, "<") && strings.Contains(s, ">")
}
func hasMarkdown(s string) bool {
	// Detect common markdown patterns: headings (#), code blocks (```), lists (-/1.), bold (**), inline code (`).
	// Check for code blocks first
	if strings.Contains(s, "```") {
		return true
	}
	// Check for headings (any # followed by space or end of line)
	if strings.Contains(s, "# ") || strings.Contains(s, "## ") || strings.Contains(s, "### ") ||
		strings.Contains(s, "#### ") || strings.Contains(s, "##### ") || strings.Contains(s, "###### ") {
		return true
	}
	// Check for lists ( - or * or number at start of line or after newline)
	if strings.Contains(s, "\n- ") || strings.Contains(s, "\n* ") || strings.Contains(s, "\n1. ") ||
		strings.Contains(s, "\n2. ") || strings.Contains(s, "\n3. ") || strings.Contains(s, "\n4. ") ||
		strings.Contains(s, "\n5. ") || strings.Contains(s, "\n6. ") || strings.Contains(s, "\n7. ") ||
		strings.Contains(s, "\n8. ") || strings.Contains(s, "\n9. ") || strings.Contains(s, "\n10. ") {
		return true
	}
	// Check for bold/italic
	if strings.Contains(s, "**") || strings.Contains(s, "*") || strings.Contains(s, "__") {
		return true
	}
	// Check for inline code
	if strings.Contains(s, "`") {
		return true
	}
	return false
}
func (l *Loop) buildMessages(ctx context.Context, task *Task) ([]llm.Message, int, int) {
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
	if task.SessionId != "" {
		turns, err := l.store.LoadSessionTurns(task.SessionId)
		if err == nil {
			for _, t := range turns {
				role, _ := t["role"].(string)
				content, _ := t["content"].(string)
				if role != "" && content != "" {
					messages = append(messages, llm.Message{
						Role:    role,
						Content: content,
					})
				}
			}
		}
	}

	// 4. Current user message (the task prompt)
	// Sanitize task prompt: scan for secrets, store them in the credential store,
	// and replace them with credential reference IDs so the LLM can use them as auth_ref_id.
	sanitizedPrompt, _ := SanitizeUserMessage(ctx, task.Prompt, l.credStore, task.Workspace)
	messages = append(messages, llm.Message{
		Role:    "user",
		Content: sanitizedPrompt,
	})

	return messages, budget.CountTokensFromTurns(nil), 0 // tokens estimated by caller if needed
}

func (l *Loop) checkAndCompress(ctx context.Context, taskID string) {
	if l.budget == nil {
		return
	}

	state := l.budget.CurrentState()
	if state == budget.BudgetNone {
		return
	}

	logging.Info(ctx, "budget threshold triggered", slog.String("state", state.String()), slog.String("task_id", taskID), slog.Float64("used_percent", l.budget.UsedFraction()*100))

	// Idempotency: skip compression if already compressed; still log and notify.
	if l.budget.Compressed {
		logging.Info(ctx, "session already compressed for task, skipping re-compression", slog.String("task_id", taskID[:8]))
		l.pushThresholdNotification(ctx, taskID, state)
		return
	}

	// Archive full transcript before compression
	if err := l.store.ArchiveSession(ctx, taskID, turnsToInterface(l.budget.Turns)); err != nil {
		logging.Error(ctx, "failed to archive session", slog.String("task_id", taskID), slog.Any("error", err))
	}

	// Broadcast WebSocket notification (session-aware)
	l.mu.Lock()
	task := l.tasks[taskID]
	sessionID := ""
	if task != nil {
		sessionID = task.SessionId
	}
	l.mu.Unlock()

	l.wsHub.BroadcastSession(sessionID, protocol.WebSocketEvent{
		Event:     protocol.ContextBudgetWarning,
		TaskId:    &taskID,
		Message:   strPtr(fmt.Sprintf("Context budget at %.0f%% — compressing session", l.budget.UsedFraction()*100)),
		Threshold: strPtr(fmt.Sprintf("%.0f%%", l.budget.UsedFraction()*100)),
	})

	// Push notification via notifier path (threshold event logging)
	l.pushThresholdNotification(ctx, taskID, state)

	// Run compression (aggressive if critical threshold hit)
	aggressive := state == budget.BudgetCritical
	compressor := budget.NewCompressor(nil, l.budget.Budget) // nil client = no-op in tests
	result, err := compressor.Summarize(ctx, l.budget, aggressive)
	if err != nil {
		logging.Error(ctx, "compression failed for task", slog.String("task_id", taskID), slog.Any("error", err))
	} else {
		logging.Info(ctx, "compressed turns", slog.Int("compressed_count", result.CompressedCount), slog.Int("kept_count", result.KeptCount), slog.Int("tokens_saved", result.TokensSaved))
	}
}

func (l *Loop) pushThresholdNotification(ctx context.Context, taskID string, state budget.BudgetState) {
	if l.notifier == nil {
		return
	}

	var severity notify.NotificationSeverity
	switch state {
	case budget.BudgetCritical:
		severity = notify.NotificationError
	case budget.BudgetWarn:
		severity = notify.NotificationWarn
	default:
		severity = notify.NotificationInfo
	}

	n := notify.Notification{
		TaskID: taskID,
		Title:  fmt.Sprintf("Budget threshold [%s]", state.String()),
		Body: fmt.Sprintf("Token usage at %.0f%% of budget (%d/%d tokens). Threshold triggered.",
			l.budget.UsedFraction()*100, l.budget.TokenCount, l.budget.Budget.MaxTokens),
		Severity:  severity,
		Timestamp: time.Now(),
	}

	if err := l.notifier.Notify(ctx, n); err != nil {
		logging.Error(ctx, "notifier failed for threshold event", slog.String("task_id", taskID[:8]), slog.Any("error", err))
	}
}

func turnsToInterface(turns []budget.Turn) []interface{} {
	result := make([]interface{}, len(turns))
	for i, t := range turns {
		result[i] = map[string]interface{}{
			"role":       t.Role,
			"content":    t.Content,
			"tokens":     t.Tokens,
			"pinned":     t.Pinned,
			"created_at": t.CreatedAt.Format(time.RFC3339),
		}
	}
	return result
}

func (l *Loop) pushCompletion(ctx context.Context, task *Task) {
	l.mu.Lock()
	defer l.mu.Unlock()

	// Debug log: log RichOutput data for task completion
	if task.RichOutput != nil {
		contentType := "<nil>"
		if task.RichOutput.ContentType != nil {
			contentType = *task.RichOutput.ContentType
		}
		renderHint := "<nil>"
		if task.RichOutput.RenderHint != nil {
			renderHint = string(*task.RichOutput.RenderHint)
		}
		logging.Info(ctx, "pushCompletion", slog.String("task_id", task.ID), slog.String("content_type", contentType), slog.String("render_hint", renderHint), slog.Any("structured_data", task.RichOutput.StructuredData))
	}

	completionEvent := protocol.WebSocketEvent{
		Event:      protocol.TaskComplete,
		TaskId:     &task.ID,
		SessionId:  &task.SessionId,
		Message:    strPtr(fmt.Sprintf("Task %s completed with status: %s", task.ID[:8], task.Status)),
		RichOutput: task.RichOutput,
	}

	if task.Error != "" {
		completionEvent.Event = protocol.TaskFailed
		completionEvent.Message = strPtr(task.Error)
	}

	// Broadcast the event with all its fields (including rich_output and session_id) to all clients
	l.wsHub.BroadcastEvent(completionEvent)

	// Push notification via notifier (if configured)
	if l.notifier != nil {
		var severity notify.NotificationSeverity
		if task.Error != "" {
			severity = notify.NotificationError
		} else if task.Status == protocol.TaskStatusCompleted {
			severity = notify.NotificationInfo
		}

		n := notify.Notification{
			TaskID: task.ID,
			Title:  fmt.Sprintf("Task %s", task.ID[:8]),
			Body: func() string {
				if task.Error != "" {
					return task.Error
				}
				trimmed := strings.TrimSpace(string(task.Output))
				if trimmed == "" {
					return "completed"
				}
				return trimmed
			}(),
			Severity:  severity,
			Timestamp: time.Now(),
		}

		if err := l.notifier.Notify(ctx, n); err != nil {
			logging.Error(ctx, "notifier failed for task", slog.String("task_id", task.ID), slog.Any("error", err))
		}
	}

	// Also drain scheduler results channel (non-blocking) to push notifications
	if l.resultsCh != nil {
		select {
		case result := <-l.resultsCh:
			if result.Err != nil {
				n := notify.Notification{
					TaskID:    result.TaskID,
					Title:     fmt.Sprintf("Task %s", result.TaskID[:8]),
					Body:      result.Err.Error(),
					Severity:  notify.NotificationWarn,
					Timestamp: time.Now(),
				}
				if l.notifier != nil {
					_ = l.notifier.Notify(ctx, n)
				}
			} else if result.Output != "" {
				n := notify.Notification{
					TaskID:    result.TaskID,
					Title:     fmt.Sprintf("Task %s", result.TaskID[:8]),
					Body:      result.Output,
					Severity:  notify.NotificationInfo,
					Timestamp: time.Now(),
				}
				if l.notifier != nil {
					_ = l.notifier.Notify(ctx, n)
				}
			}
		default:
			// No pending results — non-blocking drain complete
		}
	}
}

// resolveSkills determines which skills should be activated for a given prompt.
func (l *Loop) resolveSkills(ctx context.Context, prompt string, explicitSkills *[]string, excludeSkills *[]string) []string {
	var result []string

	if l.activator == nil {
		return result
	}

	// Build skill filter sets if provided
	var skillsSet map[string]bool
	if explicitSkills != nil && len(*explicitSkills) > 0 {
		skillsSet = make(map[string]bool)
		for _, s := range *explicitSkills {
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

	// If explicit skills list is provided, return only those skills (bypassing keyword matching)
	if len(skillsSet) > 0 {
		for s := range skillsSet {
			result = append(result, s)
		}
		return result
	}

	// Dynamic MCP skill discovery: query the MCPRegistry for available skills/tools
	// This ensures MCP skills are available for keyword matching even if not pre-synced
	mcpSkills := make(map[string]skills.SkillEntry)
	if l.mcpRegistry != nil {
		skillsByClient, err := l.mcpRegistry.ListAllSkills(ctx)
		if err == nil && len(skillsByClient) > 0 {
			for _, mcpSkillsList := range skillsByClient {
				for _, mcpSkill := range mcpSkillsList {
					// Create a temporary skill entry for the MCP skill
					entry := skills.SkillEntry{
						Name:        mcpSkill.Name,
						Description: mcpSkill.Description,
						Activation:  "on_demand",
						Tools:       make([]skills.ToolDef, 0),
					}
					for _, toolDef := range mcpSkill.Tools {
						entry.Tools = append(entry.Tools, skills.ToolDef{
							Name:        toolDef.Name,
							Description: toolDef.Description,
						})
					}
					mcpSkills[mcpSkill.Name] = entry
				}
			}
		}
	}

	// Match on keywords from the prompt against skill names/descriptions
	keywords := extractKeywords(prompt)

	// For MVP: iterate over the full registry and match skills by keyword overlap
	for _, entry := range l.activator.Registry() {
		// Check exclude_skills first
		if excludeSkillsSet != nil && excludeSkillsSet[entry.Name] {
			continue
		}
		if skills.MatchSkill(entry, keywords) {
			result = append(result, entry.Name)
		}
	}

	// Also match against dynamically discovered MCP skills
	for _, entry := range mcpSkills {
		// Check exclude_skills first
		if excludeSkillsSet != nil && excludeSkillsSet[entry.Name] {
			continue
		}
		if skills.MatchSkill(entry, keywords) {
			result = append(result, entry.Name)
		}
	}

	// Workspace-aware activation: also match skills against workspace tags/purpose
	// This enables proactive skill activation grounded in the workspace's domain identity.
	if l.workspaceDef != nil && (len(l.workspaceDef.Tags) > 0 || len(l.workspaceDef.Scope) > 0) {
		wsCtx := &skills.WorkspaceContext{
			Name:    l.workspaceDef.Name,
			Purpose: l.workspaceDef.Purpose,
			Scope:   l.workspaceDef.Scope,
			Tags:    l.workspaceDef.Tags,
		}
		for _, entry := range l.activator.Registry() {
			// Check exclude_skills first
			if excludeSkillsSet != nil && excludeSkillsSet[entry.Name] {
				continue
			}
			if !contains(result, entry.Name) && skills.MatchSkillWithWorkspace(entry, keywords, wsCtx) {
				result = append(result, entry.Name)
			}
		}
		// Also match MCP skills against workspace context
		for _, entry := range mcpSkills {
			// Check exclude_skills first
			if excludeSkillsSet != nil && excludeSkillsSet[entry.Name] {
				continue
			}
			if !contains(result, entry.Name) && skills.MatchSkillWithWorkspace(entry, keywords, wsCtx) {
				result = append(result, entry.Name)
			}
		}
	}

	return result
}

func extractKeywords(prompt string) []string {
	words := strings.Fields(strings.ToLower(prompt))
	var keywords []string
	for _, w := range words {
		if len(w) > 2 { // skip very short tokens
			keywords = append(keywords, w)
		}
	}
	return keywords
}

func taskToMap(t *Task) map[string]interface{} {
	m := map[string]interface{}{
		"id":          t.ID,
		"prompt":      t.Prompt,
		"status":      string(t.Status),
		"workspace":   t.Workspace,
		"session_id":  t.SessionId,
		"output":      string(t.Output),
		"error":       t.Error,
		"retry_count": t.RetryCount,
		"created_at":  t.CreatedAt.Format(time.RFC3339Nano),
	}
	if t.Status == protocol.TaskStatusCompleted {
		m["completed_at"] = time.Now().Format(time.RFC3339)
	}
	return m
}
