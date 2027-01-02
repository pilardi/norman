package agent

import (
	"context"
	"log/slog"
	"regexp"
	"strings"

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
