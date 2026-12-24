package skills

import (
	"context"
	"encoding/base64"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/norman/norman/pkg/env"
	"github.com/norman/norman/pkg/logging"
)

// SkillFile represents a file to be uploaded as part of a skill.
type SkillFile struct {
	Name       string
	Content    string
	Executable bool
}

// SkillState represents the activation state of a skill.
type SkillState string

const (
	SkillActive SkillState = "active"
)

// Valid returns true if s is a known SkillState value.
// Only "active" is valid — deactivated skills are removed from the registry, not marked.
func (s SkillState) Valid() bool {
	switch s {
	case SkillActive:
		return true
	default:
		return false
	}
}

// Activator manages progressive activation of skill tools into agent context.
type Activator struct {
	registry  map[string]SkillEntry // name → entry, loaded at startup
	active    map[string]SkillState // currently active skill names → their state
	order     []string              // insertion-ordered list of active skill names (FIFO)
	maxActive int                   // max concurrent active skills
}

// NewActivator creates a new activator with the given registry and max active limit.
func NewActivator(registry map[string]SkillEntry, maxActive int) *Activator {
	if maxActive <= 0 {
		maxActive = 3 // default: allow up to 3 concurrent skills
	}
	return &Activator{
		registry:  registry,
		active:    make(map[string]SkillState),
		maxActive: maxActive,
	}
}

// Activate activates a skill's tools into the current context.
// If session is non-nil, dependencies are installed inside that OpenShell sandbox.
// Returns the injected tool definitions as a string (for prompt injection).
func (a *Activator) Activate(name string, session *env.Session) (string, error) {
	entry, ok := a.registry[name]
	if !ok {
		return "", fmt.Errorf("skill '%s' not found in registry", name)
	}

	// Install dependencies before activation (non-fatal)
	if len(entry.Dependencies) > 0 {
		if err := InstallDependencies(entry, session); err != nil {
			// Log warning but don't block activation
			logging.Error(context.Background(), "[skills] dependency install failed", "skill_name", name, "error", err)
		}
	}

	// Check if already active (idempotent)
	if state, ok := a.active[name]; ok && state == SkillActive {
		return "", nil // already active, nothing to inject
	}

	// If at capacity, deactivate the oldest (first inserted) skill
	activeCount := len(a.active)
	if activeCount >= a.maxActive && activeCount > 0 {
		oldest := a.order[0] // FIFO: first inserted is evicted first
		_ = a.Deactivate(oldest)
	}

	a.active[name] = SkillActive
	a.order = append(a.order, name)
	return formatToolInjection(entry), nil
}

// DeploySkillToWorkspaceFromSource ensures a skill's files are present inside the given OpenShell sandbox.
// It handles both git-based skills (from sourceURL and version) and uploaded files.
// If the skill is already deployed in this workspace, it is a no-op (idempotent).
// For git-based skills: clones into /workspace/skills/<name>/ and runs install.sh.
// For uploaded files: writes files into /workspace/skills/<name>/ and parses SKILL.md.
// Returns the deployed SkillEntry or an error.
func (a *Activator) DeploySkillToWorkspaceFromSource(name string, session *env.Session, sourceURL string, version string, files []SkillFile) (*SkillEntry, error) {
	if session == nil {
		return nil, fmt.Errorf("DeploySkillToWorkspaceFromSource requires a non-nil session")
	}

	workspaceName := session.Workspace()
	ctx := context.Background()

	skillDir := filepath.Join("/workspace", "skills", name)

	// Check if skill is already deployed in this workspace
	checkCmd := fmt.Sprintf("test -d %s && echo 'exists'", skillDir)
	output, err := session.Exec(ctx, []string{"bash", "-c", checkCmd})
	var entry SkillEntry
	if err == nil && strings.Contains(strings.TrimSpace(output), "exists") {
		logging.Info(context.Background(), "[skills] skill already deployed, skipping deploy", "skill_name", name, "workspace_name", workspaceName)
		entry, err = readSkillMetadata(skillDir)
		if err != nil {
			return nil, fmt.Errorf("parse SKILL.md in workspace '%s': %w", workspaceName, err)
		}
		// Update with provided source URL and version if available
		if sourceURL != "" {
			entry.SourceURL = sourceURL
		}
		if version != "" {
			entry.Version = version
		}
		return &entry, nil
	}

	// Handle uploaded files
	if len(files) > 0 {
		logging.Info(context.Background(), "[skills] uploading files for skill", "files_count", len(files), "skill_name", name, "workspace_name", workspaceName)
		for _, f := range files {
			fullPath := filepath.Join(skillDir, f.Name)
			// Create directory if needed
			dir := filepath.Dir(fullPath)
			mkdirCmd := fmt.Sprintf("mkdir -p %s", dir)
			_, _ = session.Exec(ctx, []string{"bash", "-c", mkdirCmd})

			// Write file via session.Exec using base64 encoding
			encoded := base64.StdEncoding.EncodeToString([]byte(f.Content))
			decodeCmd := fmt.Sprintf("echo '%s' | base64 -d > %s", encoded, fullPath)
			_, err = session.Exec(ctx, []string{"bash", "-c", decodeCmd})
			if err != nil {
				return nil, fmt.Errorf("write file %s in workspace '%s': %w", f.Name, workspaceName, err)
			}

			if f.Executable {
				chmodCmd := fmt.Sprintf("chmod +x %s", fullPath)
				_, _ = session.Exec(ctx, []string{"bash", "-c", chmodCmd})
			}
		}
	}

	// Handle git-based skill: clone into /workspace/skills/<name>/
	if sourceURL != "" {
		logging.Info(context.Background(), "[skills] cloning skill", "source_url", sourceURL, "workspace_name", workspaceName, "skill_dir", skillDir)
		// Clone into workspace via session.Exec
		cloneCmd := fmt.Sprintf("git clone --depth 1 %s %s && cd %s && git checkout %s 2>/dev/null || true",
			sourceURL, skillDir, skillDir, version)
		output, err = session.Exec(ctx, []string{"bash", "-c", cloneCmd})
		if err != nil {
			return nil, fmt.Errorf("git clone into workspace '%s': %w (output: %s)", workspaceName, err, output)
		}
	}

	// Run platform-specific install if SKILL.md references it (e.g., graphify install --platform agents)
	installCmd := fmt.Sprintf("cd %s && if [ -f install.sh ]; then bash install.sh; fi", skillDir)
	output, err = session.Exec(ctx, []string{"bash", "-c", installCmd})
	if err != nil {
		logging.Info(context.Background(), "[skills] platform install step", "skill_name", name, "workspace_name", workspaceName, "output", output)
	}

	// Parse and return the deployed entry
	entry, err = readSkillMetadata(skillDir)
	if err != nil {
		return nil, fmt.Errorf("parse SKILL.md in workspace '%s': %w", workspaceName, err)
	}

	// Update with provided source URL and version if available
	if sourceURL != "" {
		entry.SourceURL = sourceURL
	}
	if version != "" {
		entry.Version = version
	}

	return &entry, nil
}

// DeployToWorkspace ensures a skill's files are present inside the given OpenShell sandbox.
// If the skill is already deployed in this workspace, it is a no-op (idempotent).
// For git-based skills: clones into /workspace/skills/<name>/ and runs install.sh.
// For binary skills (BinaryPath set): copies the host binary to ~/.local/bin/<name>.
// Returns the deployed SkillEntry or an error.
func (a *Activator) DeployToWorkspace(name string, session *env.Session) (*SkillEntry, error) {
	if session == nil {
		return nil, fmt.Errorf("DeployToWorkspace requires a non-nil session")
	}

	workspaceName := session.Workspace()
	ctx := context.Background()

	// Get entry from registry to find source_url/version/binary_path
	entry, ok := a.registry[name]
	if !ok {
		return nil, fmt.Errorf("skill '%s' not found in registry", name)
	}

	// Binary skills: copy pre-built binary to ~/.local/bin/<name>
	if entry.BinaryPath != "" {
		return a.deployBinary(name, session, &entry, ctx)
	}

	// Git-based skill: clone into /workspace/skills/<name>/
	skillDir := filepath.Join("/workspace", "skills", name)

	// Check if skill is already deployed in this workspace
	checkCmd := fmt.Sprintf("test -d %s && echo 'exists'", skillDir)
	output, err := session.Exec(ctx, []string{"bash", "-c", checkCmd})
	if err == nil && strings.Contains(strings.TrimSpace(output), "exists") {
		logging.Info(context.Background(), "[skills] skill already deployed, skipping clone", "skill_name", name, "workspace_name", workspaceName)
		entry, err := readSkillMetadata(skillDir)
		if err != nil {
			return nil, fmt.Errorf("parse SKILL.md in workspace '%s': %w", workspaceName, err)
		}
		return &entry, nil
	}

	// Clone into workspace via session.Exec
	cloneCmd := fmt.Sprintf("git clone --depth 1 %s %s && cd %s && git checkout %s 2>/dev/null || true",
		entry.SourceURL, skillDir, skillDir, entry.Version)
	output, err = session.Exec(ctx, []string{"bash", "-c", cloneCmd})
	if err != nil {
		return nil, fmt.Errorf("git clone into workspace '%s': %w (output: %s)", workspaceName, err, output)
	}

	// Run platform-specific install if SKILL.md references it (e.g., graphify install --platform agents)
	installCmd := fmt.Sprintf("cd %s && if [ -f install.sh ]; then bash install.sh; fi", skillDir)
	output, err = session.Exec(ctx, []string{"bash", "-c", installCmd})
	if err != nil {
		logging.Info(context.Background(), "[skills] platform install step", "skill_name", name, "workspace_name", workspaceName, "output", output)
	}

	// Parse and return the deployed entry
	entry, err = readSkillMetadata(skillDir)
	if err != nil {
		return nil, fmt.Errorf("parse SKILL.md in workspace '%s': %w", workspaceName, err)
	}
	return &entry, nil
}

// deployBinary copies a pre-built host binary into the sandbox at ~/.local/bin/<name>.
func (a *Activator) deployBinary(name string, session *env.Session, entry *SkillEntry, ctx context.Context) (*SkillEntry, error) {
	workspaceName := session.Workspace()
	targetPath := filepath.Join("~", ".local", "bin", name)

	// Check if already deployed (idempotent)
	checkCmd := fmt.Sprintf("test -f %s && echo 'exists'", targetPath)
	output, err := session.Exec(ctx, []string{"bash", "-c", checkCmd})
	if err == nil && strings.Contains(strings.TrimSpace(output), "exists") {
		logging.Info(context.Background(), "[skills] skill already deployed, skipping copy", "skill_name", name, "workspace_name", workspaceName)
		return entry, nil
	}

	// Copy binary from host path into workspace home directory
	copyCmd := fmt.Sprintf("cp %s %s && chmod +x %s", entry.BinaryPath, targetPath, targetPath)
	output, err = session.Exec(ctx, []string{"bash", "-c", copyCmd})
	if err != nil {
		return nil, fmt.Errorf("copy binary '%s' into workspace '%s': %w (output: %s)", name, workspaceName, err, output)
	}

	// Ensure ~/.local/bin is in PATH by appending to .bashrc
	pathCmd := `grep -q '$HOME/.local/bin' "$HOME/.bashrc" 2>/dev/null || echo 'export PATH="$HOME/.local/bin:$PATH"' >> "$HOME/.bashrc"`
	output, err = session.Exec(ctx, []string{"bash", "-c", pathCmd})
	if err != nil {
		logging.Info(context.Background(), "[skills] PATH injection", "skill_name", name, "workspace_name", workspaceName, "output", output)
	}

	logging.Info(context.Background(), "[skills] deployed binary skill", "skill_name", name, "target_path", targetPath, "workspace_name", workspaceName)
	return entry, nil
}

// Deactivate removes a skill from active context.
func (a *Activator) Deactivate(name string) error {
	if _, ok := a.active[name]; !ok {
		return fmt.Errorf("skill '%s' is not currently active", name)
	}
	delete(a.active, name)
	for i, n := range a.order {
		if n == name {
			a.order = append(a.order[:i], a.order[i+1:]...)
			break
		}
	}
	return nil
}

// DeactivateAll removes all active skills, reclaiming token budget.
func (a *Activator) DeactivateAll() {
	a.active = make(map[string]SkillState)
	a.order = nil
}

// Active returns the list of currently active skill names.
func (a *Activator) Active() []string {
	names := make([]string, 0, len(a.active))
	for name, state := range a.active {
		if state == SkillActive {
			names = append(names, name)
		}
	}
	return names
}

// GetState returns the activation state of a skill.
func (a *Activator) GetState(name string) (SkillState, bool) {
	state, ok := a.active[name]
	return state, ok
}

// formatToolInjection formats a skill's tools into a prompt-injection string.
func formatToolInjection(entry SkillEntry) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "\n## Active Skill: %s\n", entry.Name)
	fmt.Fprintf(&sb, "%s\n", entry.Description)

	if len(entry.Tools) > 0 {
		sb.WriteString("\n**Available Tools:**\n")
		for _, tool := range entry.Tools {
			fmt.Fprintf(&sb, "- `%s`\n", tool.Name)
		}
	}

	return sb.String()
}

// MatchSkill checks if a skill should be auto-activated based on task keywords.
func MatchSkill(entry SkillEntry, taskKeywords []string) bool {
	if entry.Activation == "auto" {
		return true // always active for auto skills
	}

	// For on-demand/manual: check if any keyword matches the skill name or tools
	lowerName := strings.ToLower(entry.Name)
	lowerDesc := strings.ToLower(entry.Description)

	for _, kw := range taskKeywords {
		if strings.Contains(lowerName, strings.ToLower(kw)) ||
			strings.Contains(lowerDesc, strings.ToLower(kw)) {
			return true
		}
	}

	return false
}

// WorkspaceContext represents the workspace identity used for skill activation matching.
type WorkspaceContext struct {
	Name    string
	Purpose string
	Scope   []string
	Tags    []string
}

// MatchSkillWithWorkspace checks if a skill should be activated based on both
// task keywords AND workspace context (tags/purpose). This enables proactive
// skill activation grounded in the workspace's domain identity.
func MatchSkillWithWorkspace(entry SkillEntry, taskKeywords []string, ws *WorkspaceContext) bool {
	if entry.Activation == "auto" {
		return true // always active for auto skills
	}

	// For on-demand/manual: check if any keyword matches the skill name or tools
	lowerName := strings.ToLower(entry.Name)
	lowerDesc := strings.ToLower(entry.Description)

	matched := false
	for _, kw := range taskKeywords {
		if strings.Contains(lowerName, strings.ToLower(kw)) ||
			strings.Contains(lowerDesc, strings.ToLower(kw)) {
			matched = true
			break
		}
	}

	// If workspace context is provided, boost match score by checking workspace tags/purpose/scope
	if ws != nil && !matched {
		lowerPurpose := strings.ToLower(ws.Purpose)
		lowerName := strings.ToLower(entry.Name)
		lowerDesc := strings.ToLower(entry.Description)

		// Check if any tag matches the skill name, description, or purpose
		for _, tag := range ws.Tags {
			if strings.Contains(lowerName, strings.ToLower(tag)) ||
				strings.Contains(lowerDesc, strings.ToLower(tag)) ||
				strings.Contains(lowerPurpose, strings.ToLower(tag)) {
				return true
			}
		}

		// Check if any scope item matches the skill name or description
		for _, scope := range ws.Scope {
			if strings.Contains(lowerName, strings.ToLower(scope)) ||
				strings.Contains(lowerDesc, strings.ToLower(scope)) {
				return true
			}
		}

		// Direct purpose keyword match (e.g., "grpc" in purpose matches "grpc-client")
		for _, kw := range strings.Fields(lowerPurpose) {
			if len(kw) >= 3 && (strings.Contains(lowerName, kw) || strings.Contains(lowerDesc, kw)) {
				return true
			}
		}
	}

	return matched
}

// Registry returns the full skill registry map.
func (a *Activator) Registry() map[string]SkillEntry {
	return a.registry
}

// ToolRegistry is the interface that the agent loop uses to query available tools.
type ToolRegistry interface {
	// GetTools returns tool definitions for a specific skill by name.
	GetTools(name string) ([]string, error)
	// ListActive returns currently active skill names.
	ListActive() []string
}
