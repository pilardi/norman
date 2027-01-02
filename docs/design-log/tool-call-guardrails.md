# Tool Call Guardrails Design Document

## Status
Draft

## Overview

This document proposes the implementation of tool call safeguard guardrails for the agent loop to prevent issues with runaway tool calls, parser hiccups, malformed JSON, hallucinated arguments, and infinite loops from LLM models (particularly when using local models like Qwen/GGUF with `llama.cpp`).

## Problem Statement

When models generate tool calls, several issues can occur:

1. **Per-Response Parallel Tool Calls**: Models may emit 15+ tool calls in a single turn, usually looping or shotgun-guessing rather than reasoning carefully. This increases the chance of parser hiccups, malformed JSON, or hallucinated arguments.

2. **State-Mutating Tools**: For tools that perform writes, deletes, or API mutations, parallel execution can lead to non-deterministic side effects that are difficult to roll back.

3. **Sequential Turn Limits**: Without step limits, autonomous or debugging tasks can run indefinitely, wasting resources and potentially causing infinite loops.

4. **Duplicate Tool Calls**: Models may call the exact same tool with the same arguments 2-3 times in a row, indicating a looping behavior that should be detected and stopped.

5. **Incomplete Tool Calls**: SSE streaming can result in incomplete tool call arguments (e.g., `{`) being accumulated and passed to tools, causing validation failures.

## Guidelines Reference

The following guidelines from MCP/LLM best practices inform this design:

### 1. Per Single Response (Parallel `tool_calls` in One Turn)

- **Safe default:** 3 to 5 (max 8–10 if toolset is purely read-only lookups)
- **State-mutating tools:** Cap at 1 per turn (or disable `parallel_tool_calls: false`)

### 2. Across the Entire Loop (Sequential Turns / Steps)

- **Interactive chat:** 5 to 8 steps before returning control to the user (or summarizing progress and asking to continue)
- **Autonomous / debugging tasks:** 10 to 15 steps hard ceiling, paired with a duplicate-call detector

### 3. Practical Guardrails When Enforcing the Cap

- If enforcing a max of `N` per turn and the model returns `N + 2`:
  1. Execute the first `N` and send back synthetic `role: "tool"` errors (`"Skipped: exceeded max 5 tool calls per turn. Re-issue only the remaining calls needed."`) for the extra ones, **or**
  2. Reject the turn cleanly and retry with `parallel_tool_calls: false` / a brief prompt nudge.

- Use `parallel_tool_calls: false` when testing local parsers to stabilize Qwen/GGUF setups.

## Proposed Architecture

### 1. Tool Call Guardrails Configuration

Create a new configuration structure `ToolCallGuardrails` that can be configured per-workspace or globally:

```go
// pkg/agent/guardrails.go

type ToolCallGuardrails struct {
	// MaxToolCallsPerTurn limits the number of tool calls per single response
	MaxToolCallsPerTurn int
	
	// MaxStateMutatingToolCallsPerTurn limits state-mutating tools per turn
	MaxStateMutatingToolCallsPerTurn int
	
	// StateMutatingToolPatterns lists regex patterns for state-mutating tools
	StateMutatingToolPatterns []string
	
	// MaxConsecutiveDuplicateCalls limits identical tool+arg calls in a row
	MaxConsecutiveDuplicateCalls int
	
	// MaxInteractiveSteps limits steps for interactive chat
	MaxInteractiveSteps int
	
	// MaxAutonomousSteps limits steps for autonomous/debugging tasks
	MaxAutonomousSteps int
	
	// EnableParallelToolCalls controls whether parallel_tool_calls is enabled
	EnableParallelToolCalls bool
}

// DefaultToolCallGuardrails returns the default guardrails configuration
func DefaultToolCallGuardrails() *ToolCallGuardrails {
	return &ToolCallGuardrails{
		MaxToolCallsPerTurn:              5,
		MaxStateMutatingToolCallsPerTurn: 1,
		StateMutatingToolPatterns: []string{
			`.*create.*`,
			`.*update.*`,
			`.*delete.*`,
			`.*remove.*`,
			`.*mcp_add_server.*`,
			`.*mcp_remove_server.*`,
			`.*mutate.*`,
			`.*write.*`,
		},
		MaxConsecutiveDuplicateCalls:     2,
		MaxInteractiveSteps:              8,
		MaxAutonomousSteps:               15,
		EnableParallelToolCalls:          false, // Default to false for stability
	}
}
```

### 2. Tool Call Validation and Capping

After tool calls are accumulated and validated for JSON correctness, apply the guardrails:

```go
// In pkg/agent/loop.go, after tool call validation

// Validate against guardrails
guardedToolCalls, syntheticResponses := validateAndCapToolCalls(
	ctx, 
	toolCalls, 
	loop.guardrails,
	toolsUsed, // Track for duplicate detection
)

// If there are synthetic responses, add them to the messages
for _, synthResp := range syntheticResponses {
	messages = append(messages, synthResp)
}

// Execute guarded tool calls
for _, tc := range guardedToolCalls {
	// ... existing tool execution logic ...
}
```

### 3. State-Mutating Tool Detection

```go
func isStateMutatingTool(toolName string, guardrails *ToolCallGuardrails) bool {
	for _, pattern := range guardrails.StateMutatingToolPatterns {
		matched, _ := regexp.MatchString(pattern, toolName)
		if matched {
			return true
		}
	}
	return false
}
```

### 4. Duplicate Call Detection

Track `(tool_name, arguments)` pairs across consecutive turns:

```go
type ToolCallSignature struct {
	ToolName  string
	Arguments string // Canonicalized JSON string of arguments
}

// In the loop state:
type Loop struct {
	// ... existing fields ...
	consecutiveDuplicateCalls map[ToolCallSignature]int
	lastToolCallSignature     *ToolCallSignature
}

func isDuplicateCall(sig ToolCallSignature, guardrails *ToolCallGuardrails, state *LoopState) bool {
	if state.lastToolCallSignature != nil && *state.lastToolCallSignature == sig {
		state.consecutiveDuplicateCalls[sig]++
		if state.consecutiveDuplicateCalls[sig] >= guardrails.MaxConsecutiveDuplicateCalls {
			return true
		}
	} else {
		state.consecutiveDuplicateCalls[sig] = 1
	}
	state.lastToolCallSignature = &sig
	return false
}
```

### 5. Synthetic Tool Response Generation

For tool calls that are capped or skipped due to guardrail violations:

```go
func generateSyntheticToolResponse(tc llm.ToolCall, reason string) llm.Message {
	content := fmt.Sprintf("Skipped: %s. Re-issue only the remaining calls needed.", reason)
	return llm.Message{
		Role:    "tool",
		Name:    tc.Name,
		ID:      tc.ID,
		Content: content,
	}
}
```

Example synthetic responses:
- `"Skipped: exceeded max 5 tool calls per turn. Re-issue only the remaining calls needed."`
- `"Skipped: exceeded max 1 state-mutating tool call per turn. Re-issue only the remaining calls needed."`
- `"Skipped: duplicate tool call detected (same tool and arguments called 3 times consecutively). Please change approach or abort."`

### 6. LLM Client `parallel_tool_calls` Support

Update `pkg/llm/client.go` to support the `parallel_tool_calls` request parameter:

```go
// In pkg/llm/client.go's request body construction
if req.EnableParallelToolCalls != nil {
	body["parallel_tool_calls"] = *req.EnableParallelToolCalls
} else {
	// Default to false for stability with local models
	body["parallel_tool_calls"] = false
}
```

### 7. Stalled Stream Detection (Consecutive Empty-Chunk Cap)

Track consecutive empty chunks to detect stalled LLM streams (e.g., when the server is busy or unhealthy and keeps returning empty chunks like `{"choices":[{"finish_reason":null,"index":0,"delta":{"tool_calls":[]}}]...}`):

```go
// In pkg/agent/loop.go stream processing loop

// Track consecutive empty chunks to detect stalled generation
consecutiveEmptyChunks := 0
maxConsecutiveEmptyChunks := 100 // Threshold for stalled generation

for !done {
	// ... stream.Next() and usage tracking ...
	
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
	
	// ... rest of loop ...
}
```

## Implementation Status

### Phase 1: Configuration and Detection Utilities ✅ COMPLETED

1. Created `pkg/agent/guardrails.go` with `Guardrails` struct and default configuration
2. Implemented `IsDestructiveCommand()` and `IsCriticalFile()` methods for security guardrails
3. Added `EnableParallelToolCalls *bool` field to `CompletionRequest` in `pkg/llm/api/types.go`
4. Added `parallel_tool_calls` support to `pkg/llm/client.go` request body construction (defaults to `false`)

### Phase 2: Tool Call Validation and Capping ✅ COMPLETED

1. Implemented `ValidateAndCapToolCalls()` function in `pkg/agent/guardrails.go`
2. Added logic to cap tool calls to `MaxToolCallsPerTurn` (default 5)
3. Added logic to enforce `MaxStateMutatingToolCallsPerTurn` (default 1)
4. Implemented `GenerateSyntheticToolResponse()` for generating synthetic tool responses
5. Integrated guardrail validation into `pkg/agent/loop.go` after JSON validation
6. Synthetic tool responses are added to messages for capped/skipped tool calls

### Phase 3: Duplicate Call Detection ✅ COMPLETED

1. Added `consecutiveDuplicateCalls` and `lastToolCallSignature` to the `Loop` struct for duplicate call tracking state
2. Implemented `IsDuplicateCall()` method on `Guardrails` struct
3. Integrated duplicate detection into the tool execution loop in `pkg/agent/loop.go`
4. Generate synthetic responses for duplicate call violations: `"Skipped: duplicate tool call detected (same tool and arguments called N times consecutively). Please change approach or abort."`

### Phase 4: Stalled Stream Detection (Consecutive Empty-Chunk Cap) ✅ COMPLETED

1. Added `consecutiveEmptyChunks` counter and `maxConsecutiveEmptyChunks` threshold (default 100) to the stream processing loop in `pkg/agent/loop.go`
2. Implemented empty chunk detection logic: a chunk is considered empty if `Delta == ""`, `ReasoningContent == ""`, `len(ToolCalls) == 0`, `Usage == nil`, and `FinishReason != "[done]"`
3. Added guardrail check that aborts the stream and returns an error when the threshold is reached: `"streaming stalled: received N consecutive empty chunks without payload progress"`
4. Added logging warning for stalled generation detection: `"stalled generation detected: consecutive empty chunks"`

### Phase 5: Step/Turn Limit Tracking

1. Extend the existing `maxTurnsLimit` mechanism to support interactive vs autonomous step categories
2. Add step counting and tracking across turns
3. Implement user prompting for step limit reach (already partially implemented)

## Configuration Integration

The guardrails configuration should be integrated with the existing workspace configuration system:

```yaml
# In config or workspace definition
guardrails:
  max_tool_calls_per_turn: 5
  max_state_mutating_tool_calls_per_turn: 1
  state_mutating_tool_patterns:
    - ".*create.*"
    - ".*update.*"
    - ".*delete.*"
  max_consecutive_duplicate_calls: 2
  max_interactive_steps: 8
  max_autonomous_steps: 15
  enable_parallel_tool_calls: false
```

## Error Handling and User Experience

When guardrails are triggered:

1. **Per-turn tool call cap exceeded**: Execute first N calls, return synthetic tool responses for remaining calls with clear instructions to re-issue
2. **State-mutating tool cap exceeded**: Execute first state-mutating call, return synthetic responses for others
3. **Duplicate call detected**: Return synthetic response indicating the loop behavior and suggest changing approach or aborting
4. **Step limit reached**: Use existing notifier to ask user whether to continue or abort

## Testing Strategy

1. **Unit tests for guardrails configuration and validation functions**
2. **Integration tests with mock LLM responses containing multiple tool calls**
3. **Tests for state-mutating tool detection patterns**
4. **Tests for duplicate call detection across turns**
5. **End-to-end tests with local models (llama.cpp) to verify stability improvements**

## Future Enhancements

1. **Dynamic guardrail adjustment**: Adjust guardrail limits based on model type (e.g., stricter limits for local GGUF models)
2. **Tool call categorization**: Automatic categorization of tools as read-only vs state-mutating based on tool descriptions
3. **Guardrail metrics and logging**: Track guardrail triggers to identify models or workflows that frequently hit limits
4. **Adaptive parallel_tool_calls**: Automatically enable/disable `parallel_tool_calls` based on model performance and parser stability

## Related Documents

- `docs/design-log/llm-api-tooling-integration.md`
- `docs/design-log/agent-core-tasks-sessions.md`
- `requirements.md`
