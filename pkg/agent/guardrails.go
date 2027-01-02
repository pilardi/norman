package agent

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"strings"

	"github.com/norman/norman/pkg/llm"
	"github.com/norman/norman/pkg/logging"
)

// Guardrails defines the safeguard configurations for tool calls and file operations.
type Guardrails struct {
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

	// DestructiveCommandPatterns lists regex patterns for destructive shell commands
	DestructiveCommandPatterns []string

	// CriticalFilePatterns lists regex patterns for critical file paths
	CriticalFilePatterns []string
}

// NewGuardrails returns the default guardrails configuration
func NewGuardrails() Guardrails {
	return Guardrails{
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
		MaxConsecutiveDuplicateCalls: 2,
		MaxInteractiveSteps:          8,
		MaxAutonomousSteps:           15,
		EnableParallelToolCalls:      false, // Default to false for stability
		DestructiveCommandPatterns: []string{
			`^rm\s+-rf\s+`,
			`^mkfs\.`,
			`^fdisk\s+-l`,
			`^dd\s+if=`,
			`^chmod\s+[-0-7]+s\s+`,
			`^chown\s+[-0-9]+:[-0-9]+\s+`,
			`^userdel\s+`,
			`^groupdel\s+`,
			`^passwd\s+-d\s+`,
			`^>+\s+/dev/`,
			`^mkswap\s+`,
		},
		CriticalFilePatterns: []string{
			`^/etc/passwd$`,
			`^/etc/shadow$`,
			`^/etc/sudoers$`,
			`^/etc/ssh/sshd_config$`,
			`^/root/`,
			`^/var/lib/docker/`,
			`^/var/lib/containers/`,
			`^\./\.git/`,
			`^\.\./\.git/`,
		},
	}
}

// IsDestructiveCommand checks if a command matches any of the destructive command patterns.
func (g *Guardrails) IsDestructiveCommand(cmd string) bool {
	for _, pattern := range g.DestructiveCommandPatterns {
		matched, err := regexp.MatchString(pattern, cmd)
		if err != nil {
			logging.Warn(context.Background(), "invalid regex pattern in destructive command patterns", slog.String("pattern", pattern))
			continue
		}
		if matched {
			return true
		}
	}
	return false
}

// IsCriticalFile checks if a file path matches any of the critical file patterns.
func (g *Guardrails) IsCriticalFile(path string) bool {
	// Normalize path
	path = strings.TrimSpace(path)
	for _, pattern := range g.CriticalFilePatterns {
		matched, err := regexp.MatchString(pattern, path)
		if err != nil {
			logging.Warn(context.Background(), "invalid regex pattern in critical file patterns", slog.String("pattern", pattern))
			continue
		}
		if matched {
			return true
		}
	}
	return false
}

// ToolCallSignature represents a tool call for duplicate detection
type ToolCallSignature struct {
	ToolName  string
	Arguments string // Canonicalized JSON string of arguments
}

// GenerateSyntheticToolResponse creates a synthetic tool response for capped/skipped tool calls
func GenerateSyntheticToolResponse(tc llm.ToolCall, reason string) llm.Message {
	content := fmt.Sprintf("Skipped: %s. Re-issue only the remaining calls needed.", reason)
	return llm.Message{
		Role:    "tool",
		Name:    tc.Name,
		ID:      tc.ID,
		Content: content,
	}
}

// ValidateAndCapToolCalls applies guardrails to tool calls and returns capped tool calls and synthetic responses
func ValidateAndCapToolCalls(ctx context.Context, toolCalls []llm.ToolCall, guardrails *Guardrails, toolsUsed []ToolUsage) ([]llm.ToolCall, []llm.Message) {
	if len(toolCalls) == 0 {
		return toolCalls, nil
	}

	guardedToolCalls := make([]llm.ToolCall, 0)
	syntheticResponses := make([]llm.Message, 0)

	// Count state-mutating tool calls
	stateMutatingCount := 0

	for _, tc := range toolCalls {
		// Check if tool is state-mutating
		isMutating := false
		for _, pattern := range guardrails.StateMutatingToolPatterns {
			matched, err := regexp.MatchString(pattern, tc.Name)
			if err != nil {
				logging.Warn(ctx, "invalid regex pattern in state-mutating tool patterns", slog.String("pattern", pattern))
				continue
			}
			if matched {
				isMutating = true
				break
			}
		}

		// Check per-turn tool call limit
		if len(guardedToolCalls) >= guardrails.MaxToolCallsPerTurn {
			syntheticResponses = append(syntheticResponses, GenerateSyntheticToolResponse(tc, fmt.Sprintf("exceeded max %d tool calls per turn", guardrails.MaxToolCallsPerTurn)))
			continue
		}

		// Check state-mutating tool call limit
		if isMutating {
			if stateMutatingCount >= guardrails.MaxStateMutatingToolCallsPerTurn {
				syntheticResponses = append(syntheticResponses, GenerateSyntheticToolResponse(tc, fmt.Sprintf("exceeded max %d state-mutating tool call per turn", guardrails.MaxStateMutatingToolCallsPerTurn)))
				continue
			}
			stateMutatingCount++
		}

		guardedToolCalls = append(guardedToolCalls, tc)
	}

	return guardedToolCalls, syntheticResponses
}

// IsDuplicateCall checks if a tool call is a duplicate of the last tool call
func (g *Guardrails) IsDuplicateCall(sig ToolCallSignature, consecutiveCounts map[ToolCallSignature]int, lastSig *ToolCallSignature) (*ToolCallSignature, int, bool) {
	if lastSig != nil && *lastSig == sig {
		consecutiveCounts[sig]++
		if consecutiveCounts[sig] >= g.MaxConsecutiveDuplicateCalls {
			return &sig, consecutiveCounts[sig], true
		}
	} else {
		consecutiveCounts[sig] = 1
	}
	return &sig, consecutiveCounts[sig], false
}
