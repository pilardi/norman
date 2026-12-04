package agent

import (
	"regexp"
	"strings"
)

// Guardrails defines the interface for security guardrails.
type Guardrails interface {
	IsDestructiveCommand(cmd string) bool
	IsCriticalFile(path string) bool
}

// guardrailsImpl implements the Guardrails interface.
type guardrailsImpl struct{}

// NewGuardrails creates a new Guardrails instance.
func NewGuardrails() Guardrails {
	return &guardrailsImpl{}
}

// IsDestructiveCommand checks if a shell command contains destructive patterns.
func (g *guardrailsImpl) IsDestructiveCommand(cmd string) bool {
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

// IsCriticalFile checks if a file path is a critical system or configuration file.
func (g *guardrailsImpl) IsCriticalFile(path string) bool {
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
