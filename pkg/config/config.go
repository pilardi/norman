// Package config provides server-driven configuration parsing, validation,
// and defaults for Norman. Configuration is now derived from server interaction
// rather than assumed to exist on the local filesystem.
package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// ExpandUserPath expands both $VAR and ~ prefixes in a path string.
// Unlike os.ExpandEnv, this also handles shell-style tilde expansion.
func ExpandUserPath(path string) string {
	return os.ExpandEnv(strings.ReplaceAll(path, "~", "$HOME"))
}

// SystemConfig holds global defaults shared across all workspaces.
type SystemConfig struct {
	ServerPort int             `yaml:"server_port"`
	Host       string          `yaml:"host"`     // bind address for server (default 127.0.0.1)
	BaseDir    string          `yaml:"base_dir"` // base directory for all Norman data (default: ~/.norman)
	Skills     SkillsConfig    `yaml:"skills"`
	Notify     NotifyConfig    `yaml:"notify"`
	Logging    LoggingConfig   `yaml:"logging"`
	OpenShell  OpenShellConfig `yaml:"openshell"` // OpenShell gateway connection config
	MCP        MCPConfig       `yaml:"mcp"`       // MCP server configurations
	OAuth      OAuthConfig     `yaml:"oauth"`     // OAuth application configurations

	// LLM provider configuration.
	LlmProviders []ProviderConfig `yaml:"llm_providers"`

	// DefaultProvider is the name of the provider used when no explicit provider is selected.
	// If unset, falls back to the first provider in LlmProviders.
	DefaultProvider string `yaml:"default_provider,omitempty"`

	// ServerURL is the external-facing URL for the Norman API (e.g., https://norman.example.com).
	// If set, it overrides the auto-derived http://host:port URL used in context files and agent communication.
	ServerURL string `yaml:"server_url,omitempty"`

	// MaxTurns is the maximum number of LLM turns allowed per task execution.
	// Default is 8 if unset.
	MaxTurns int `yaml:"max_turns,omitempty"`

	// MaxActiveSessions is the maximum number of concurrent active sessions per workspace.
	// Default is 3 if unset.
	MaxActiveSessions int `yaml:"max_active_sessions,omitempty"`

	// MaxTasksPerSession is the maximum number of tasks persisted per session.
	// When exceeded, the oldest task is evicted (LRU). Default is 10 if unset.
	MaxTasksPerSession int `yaml:"max_tasks_per_session,omitempty"`

	// SessionIdleTimeout is the duration after which an idle session is auto-closed.
	// Default is "30m" (30 minutes) if unset.
	SessionIdleTimeout string `yaml:"session_idle_timeout,omitempty" json:"session_idle_timeout,omitempty"`

	// ClientTimeout is the timeout for LLM client HTTP requests.
	// Default is "120s" (120 seconds) if unset.
	ClientTimeout string `yaml:"client_timeout,omitempty" json:"client_timeout,omitempty"`
}

// ProviderConfig describes a named LLM/embedder provider endpoint.
type ProviderConfig struct {
	Name              string         `yaml:"name"`               // identifier, e.g. "default", "local"
	Type              string         `yaml:"type"`               // "openai", "llamacpp", etc.
	Endpoint          string         `yaml:"endpoint"`           // base API URL
	Model             string         `yaml:"model"`              // model name/identifier
	Temperature       float64        `yaml:"temperature"`        // provider default temperature
	MaxTokens         int            `yaml:"max_tokens"`         // provider default max tokens
	ApiKey            string         `yaml:"api_key"`            // provider API key (e.g. OpenAI key)
	EmbeddingEndpoint string         `yaml:"embedding_endpoint"` // embedding route: "/embeddings" or "/api/v1/embeddings"
	ClientTimeout     string         `yaml:"client_timeout"`     // client HTTP request timeout
	Extra             map[string]any `yaml:",inline"`            // type-specific fields (cache_size, etc.)
}

// ResolveProvider returns the provider config matching the given name.
func (sc *SystemConfig) ResolveProvider(name string) (*ProviderConfig, error) {
	for i := range sc.LlmProviders {
		if sc.LlmProviders[i].Name == name {
			return &sc.LlmProviders[i], nil
		}
	}
	return nil, fmt.Errorf("provider %q not found in configured providers", name)
}

// Validate checks that all SystemConfig fields have valid values.
func (sc *SystemConfig) Validate() error {
	if sc.ServerPort < 1 || sc.ServerPort > 65535 {
		return fmt.Errorf("system.server_port must be between 1 and 65535, got %d", sc.ServerPort)
	}
	if sc.Skills.MaxActive < 0 {
		return fmt.Errorf("system.skills.max_active must be >= 0, got %d", sc.Skills.MaxActive)
	}
	// Validate builtin_skills references only known built-in skill directories.
	for _, name := range sc.Skills.BuiltInSkills {
		if name == "" {
			return fmt.Errorf("system.skills.builtin_skills must not contain empty entries")
		}
	}
	if sc.Notify.RateLimitPerMin < 1 {
		return fmt.Errorf("system.notify.rate_limit_per_minute must be >= 1, got %d", sc.Notify.RateLimitPerMin)
	}
	if sc.MaxTurns < 1 {
		return fmt.Errorf("system.max_turns must be >= 1, got %d", sc.MaxTurns)
	}
	if sc.MaxActiveSessions < 0 {
		return fmt.Errorf("system.max_active_sessions must be >= 0, got %d", sc.MaxActiveSessions)
	}
	if sc.MaxTasksPerSession < 0 {
		return fmt.Errorf("system.max_tasks_per_session must be >= 0, got %d", sc.MaxTasksPerSession)
	}

	for i, p := range sc.LlmProviders {
		if p.Name == "" {
			return fmt.Errorf("llm_providers[%d]: name is required", i)
		}
		if p.Type == "" {
			return fmt.Errorf("llm_providers[%d].%s: type is required", i, p.Name)
		}
		if p.Model == "" {
			return fmt.Errorf("llm_providers[%d].%s: model is required", i, p.Name)
		}
		if p.Type == "openai" && p.ApiKey == "" {
			return fmt.Errorf("llm_providers[%d].%s: api_key is required for openai providers", i, p.Name)
		}
		if p.Temperature < 0 || p.Temperature > 2 {
			return fmt.Errorf("llm_providers[%d].%s: temperature must be between 0 and 2, got %.2f", i, p.Name, p.Temperature)
		}
		if p.MaxTokens < 1 {
			return fmt.Errorf("llm_providers[%d].%s: max_tokens must be >= 1, got %d", i, p.Name, p.MaxTokens)
		}
	}

	return nil
}

// WorkspaceConfig holds per-workspace overrides.
// Each workspace can override model, token budget, skill set, etc.
type WorkspaceConfig struct {
	BaseDir        string   `yaml:"base_dir"`        // e.g., "~/workspaces" or derived from environment
	Model          string   `yaml:"model"`           // per-workspace model (empty = use system default)
	MaxTokens      int      `yaml:"max_tokens"`      // per-workspace token budget
	Temperature    float64  `yaml:"temperature"`     // per-workspace temperature
	SkillOverrides []string `yaml:"skill_overrides"` // per-workspace skill activation list
	SystemPrompt   string   `yaml:"system_prompt"`   // per-workspace system prompt override
}

// Config is the top-level configuration returned by the server.
// It merges SystemConfig defaults with per-workspace overrides.
type Config struct {
	System     *SystemConfig               `yaml:"system"`
	Workspaces map[string]*WorkspaceConfig `yaml:"workspaces,omitempty"` // workspace_id -> WorkspaceConfig
}

// SkillsConfig holds skill-related settings.
type SkillsConfig struct {
	DiscoveryPaths []string `yaml:"discovery_paths"` // external paths to scan for SKILL.md files (user-added)
	MaxActive      int      `yaml:"max_active"`      // max concurrent active skills (0 = unlimited)
	BuiltInSkills  []string `yaml:"builtin_skills"`  // names of built-in skills to include in discovery
}

// SkillsPath returns the canonical path for storing uploaded/installed skills:
// $NORMAN_BASE_DIR/skills/.
func (sc *SystemConfig) SkillsPath() string {
	return filepath.Join(sc.BaseDirPath(), "skills")
}

// NotifyConfig holds notification delivery settings.
type NotifyConfig struct {
	BellEnabled     bool   `yaml:"bell_enabled"`          // ring terminal bell on notifications
	SlackWebhook    string `yaml:"slack_webhook"`         // optional Slack webhook URL
	RateLimitPerMin int    `yaml:"rate_limit_per_minute"` // max notifications per minute (default 10)
}

// LoggingConfig holds logging settings.
type LoggingConfig struct {
	Level string `yaml:"level"` // "debug", "info", "warn", "error" (default: "info")
	JSON  bool   `yaml:"json"`  // enable JSON output format
}

// OpenShellConfig holds OpenShell gateway connection settings.
type OpenShellConfig struct {
	Address string `yaml:"address"` // explicit gateway address (e.g., "127.0.0.1:8090")
}

// MCPServerConfig holds configuration for a single MCP server endpoint.
type MCPServerConfig struct {
	Name          string `yaml:"name"`                     // identifier for the MCP server
	Endpoint      string `yaml:"endpoint"`                 // MCP server SSE endpoint URL
	TransportType string `yaml:"transport_type,omitempty"` // transport type: sse, streamable, stdio, command
	Command       string `yaml:"command,omitempty"`        // Command to execute for stdio/command transports
	AuthType      string `yaml:"auth_type,omitempty"`      // auth type: none, bearer, api_key, tls_client_cert, oauth
	APIKeyHeader  string `yaml:"api_key_header,omitempty"` // Header name for API key
	APIKeyValue   string `yaml:"api_key_value,omitempty"`  // API key value
	BearerToken   string `yaml:"bearer_token,omitempty"`   // Bearer token for authentication
	TLSCert       string `yaml:"tls_cert,omitempty"`       // TLS client certificate content (PEM format)
	TLSKey        string `yaml:"tls_key,omitempty"`        // TLS client private key content (PEM format)
	OAuthAppName  string `yaml:"oauth_app_name,omitempty"` // Name of the OAuth application to use for this MCP server
}

// MCPConfig holds MCP server settings.
type MCPConfig struct {
	Servers []MCPServerConfig `yaml:"servers"` // list of MCP server configurations
}

// OAuthAppConfig holds configuration for a single OAuth application.
type OAuthAppConfig struct {
	Name           string  `yaml:"name"`                      // identifier for the OAuth application
	ClientID       string  `yaml:"client_id"`                 // OAuth client ID
	ClientSecret   *string `yaml:"client_secret,omitempty"`   // OAuth client secret
	Issuer         string  `yaml:"issuer"`                    // OAuth issuer URL
	RedirectURL    *string `yaml:"redirect_url,omitempty"`    // OAuth redirect URL
	RequestRefresh *bool   `yaml:"request_refresh,omitempty"` // Request refresh token
	Scopes         *string `yaml:"scopes,omitempty"`          // OAuth scopes
	PrivateKey     *string `yaml:"private_key,omitempty"`     // Private key for JWT Bearer Assertions (RFC 7523)
	PrivateKeyID   *string `yaml:"private_key_id,omitempty"`  // Optional key ID for JWT header
}

// OAuthConfig holds OAuth application settings.
type OAuthConfig struct {
	Apps []OAuthAppConfig `yaml:"apps"` // list of OAuth application configurations
}

// DefaultSystemConfig returns a SystemConfig with embedded defaults applied.
func DefaultSystemConfig() *SystemConfig {
	return EmbeddedDefaults().System
}

// DefaultWorkspaceConfig returns a WorkspaceConfig with embedded defaults applied.
func DefaultWorkspaceConfig() *WorkspaceConfig {
	return &WorkspaceConfig{
		BaseDir:        EmbeddedDefaults().System.BaseDir,
		Model:          "",         // empty = use system default
		MaxTokens:      0,          // zero = use system default
		Temperature:    0,          // zero = use system default
		SkillOverrides: []string{}, // empty = use all discovered skills
		SystemPrompt:   "",         // empty = use system default
	}
}

// DefaultConfig returns a Config with sensible defaults applied.
func DefaultConfig() *Config {
	return &Config{
		System:     DefaultSystemConfig(),
		Workspaces: make(map[string]*WorkspaceConfig),
	}
}

// Load reads config from a file path and returns it with defaults merged in.
func Load(path string) (*Config, error) {
	c := DefaultConfig()

	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config file: %w", err)
	}

	if err := yaml.Unmarshal(data, c); err != nil {
		return nil, fmt.Errorf("parse YAML: %w", err)
	}

	// Apply defaults for zero-valued fields in SystemConfig
	if c.System.ServerPort == 0 {
		c.System.ServerPort = EmbeddedDefaults().System.ServerPort
	}
	if c.System.Skills.MaxActive == 0 {
		c.System.Skills.MaxActive = EmbeddedDefaults().System.Skills.MaxActive
	}
	if len(c.System.Skills.BuiltInSkills) == 0 {
		c.System.Skills.BuiltInSkills = append([]string{}, EmbeddedDefaults().System.Skills.BuiltInSkills...)
	}

	return c, nil
}

// BaseDirPath returns the configured base directory for all Norman data,
// expanding any ~ prefix or $VAR references via os.ExpandEnv.
func (sc *SystemConfig) BaseDirPath() string {
	return ExpandUserPath(sc.BaseDir)
}

// ConfigPath returns the canonical path used for loading the YAML config file.
func (sc *SystemConfig) ConfigPath() string {
	return filepath.Join(sc.BaseDirPath(), "config.yaml")
}

// DefaultConfigPath returns the default config path without a SystemConfig instance.
func DefaultConfigPath() string {
	return ExpandUserPath("~/.norman/config.yaml")
}

// LoadDefault reads from the standard config path (~/.norman/config.yaml) or
// $NORMAN_BASE_DIR/config.yaml if NORMAN_BASE_DIR is set.
// If the file does not exist, returns DefaultConfig() instead of an error.
// Also loads .env files and applies NORMAN_* environment variable overrides.
//
// Priority order (highest to lowest):
//  1. NORMAN_* environment variables (read directly from os.Environ)
//  2. .env files (current dir, then $NORMAN_BASE_DIR/.env)
//  3. config.yaml
//  4. Embedded defaults
func LoadDefault() (*Config, error) {
	// Step 1: Load .env files (lower priority than env vars).
	if err := LoadEnvFiles(); err != nil {
		// Non-fatal: log warning but continue with embedded defaults.
		fmt.Fprintf(os.Stderr, "[config] WARNING: failed to load .env files: %v\n", err)
	}

	// Determine config path: use NORMAN_BASE_DIR if set, otherwise fallback to ~/.norman/config.yaml.
	normanHome := os.Getenv("NORMAN_BASE_DIR")
	if normanHome == "" {
		normanHome = ExpandUserPath("~/.norman")
	}
	configPath := filepath.Join(normanHome, "config.yaml")
	if err := os.MkdirAll(filepath.Dir(configPath), 0755); err != nil {
		return nil, fmt.Errorf("create config dir: %w", err)
	}

	path := configPath

	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			c := EmbeddedDefaults()
			if err := ApplyEnvOverrides(c.System); err != nil {
				fmt.Fprintf(os.Stderr, "[config] WARNING: %v\n", err)
			}
			return c, nil
		}
		return nil, fmt.Errorf("read config file: %w", err)
	}

	c := DefaultConfig()
	if err := yaml.Unmarshal(data, c); err != nil {
		return nil, fmt.Errorf("parse YAML: %w", err)
	}

	// Apply defaults for zero-valued fields
	if c.System.ServerPort == 0 {
		c.System.ServerPort = EmbeddedDefaults().System.ServerPort
	}
	if c.System.Skills.MaxActive == 0 {
		c.System.Skills.MaxActive = EmbeddedDefaults().System.Skills.MaxActive
	}
	if len(c.System.Skills.BuiltInSkills) == 0 {
		c.System.Skills.BuiltInSkills = append([]string{}, EmbeddedDefaults().System.Skills.BuiltInSkills...)
	}
	if c.System.SessionIdleTimeout == "" {
		c.System.SessionIdleTimeout = EmbeddedDefaults().System.SessionIdleTimeout
	}

	// Step 2: Apply NORMAN_* env var overrides (highest priority).
	if err := ApplyEnvOverrides(c.System); err != nil {
		fmt.Fprintf(os.Stderr, "[config] WARNING: %v\n", err)
	}

	return c, nil
}

// Save writes the Config back to a file path.
func (c *Config) Save(path string) error {
	data, err := yaml.Marshal(c)
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("create parent dir: %w", err)
	}

	return os.WriteFile(path, data, 0644)
}

// Validate checks required fields and returns errors.
func (c *Config) Validate() error {
	if err := c.System.Validate(); err != nil {
		return err
	}

	// Validate per-workspace configs
	for wsID, ws := range c.Workspaces {
		if ws.MaxTokens > 0 && ws.MaxTokens < 1024 {
			return fmt.Errorf("workspace %s: max_tokens must be >= 1024, got %d", wsID, ws.MaxTokens)
		}
		if ws.Temperature != 0 && (ws.Temperature < 0 || ws.Temperature > 2) {
			return fmt.Errorf("workspace %s: temperature must be between 0 and 2, got %.2f", wsID, ws.Temperature)
		}
	}

	return nil
}

// MergeWorkspaceConfig merges a workspace config into the system defaults.
// Returns a resolved WorkspaceConfig with all zero-values filled from the first provider's defaults.
func (c *Config) MergeWorkspaceConfig(workspaceID string, ws *WorkspaceConfig) *WorkspaceConfig {
	result := DefaultWorkspaceConfig()

	// Use the default provider (if set) as the system-level default source.
	// No implicit fallback to first provider — if no default_provider is configured,
	// workspace defaults remain empty (empty model/zero temp signals "use system defaults").
	var selected *ProviderConfig
	if c.System.DefaultProvider != "" {
		pc, err := c.System.ResolveProvider(c.System.DefaultProvider)
		if err == nil {
			selected = pc
		}
	}
	if selected != nil {
		if result.Model == "" {
			result.Model = selected.Model
		}
		if result.Temperature == 0 && selected.Temperature > 0 {
			result.Temperature = selected.Temperature
		}
		if result.MaxTokens == 0 && selected.MaxTokens > 0 {
			result.MaxTokens = selected.MaxTokens
		}
	}

	// If no workspace-level overrides are provided, return the defaults immediately.
	if ws == nil {
		return result
	}

	// Workspace-level overrides take precedence
	if ws.Model != "" {
		result.Model = ws.Model
	}
	if ws.MaxTokens > 0 {
		result.MaxTokens = ws.MaxTokens
	}
	if ws.Temperature > 0 {
		result.Temperature = ws.Temperature
	}
	if len(ws.SkillOverrides) > 0 {
		result.SkillOverrides = ws.SkillOverrides
	}
	if ws.SystemPrompt != "" {
		result.SystemPrompt = ws.SystemPrompt
	}

	return result
}

// SaveWorkspaceConfig writes a workspace config to the server-side registry.
func (c *Config) SaveWorkspaceConfig(workspaceID string, path string) error {
	data, err := yaml.Marshal(c.Workspaces[workspaceID])
	if err != nil {
		return fmt.Errorf("marshal workspace config: %w", err)
	}

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("create parent dir: %w", err)
	}

	return os.WriteFile(path, data, 0644)
}

// LoadWorkspaceConfig reads a workspace config from the server-side registry.
func LoadWorkspaceConfig(path string) (*WorkspaceConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read workspace config: %w", err)
	}

	ws := DefaultWorkspaceConfig()
	if err := yaml.Unmarshal(data, ws); err != nil {
		return nil, fmt.Errorf("parse workspace config: %w", err)
	}

	return ws, nil
}

// AddMCPServer adds an MCP server configuration to the system config.
func (c *Config) AddMCPServer(server MCPServerConfig) error {
	// Check if server with same name already exists
	for _, s := range c.System.MCP.Servers {
		if s.Name == server.Name {
			return fmt.Errorf("mcp server with name '%s' already exists", server.Name)
		}
	}
	c.System.MCP.Servers = append(c.System.MCP.Servers, server)
	return nil
}

// RemoveMCPServer removes an MCP server configuration from the system config.
func (c *Config) RemoveMCPServer(name string) error {
	newServers := make([]MCPServerConfig, 0)
	found := false
	for _, s := range c.System.MCP.Servers {
		if s.Name == name {
			found = true
			continue
		}
		newServers = append(newServers, s)
	}
	if !found {
		return fmt.Errorf("mcp server with name '%s' not found", name)
	}
	c.System.MCP.Servers = newServers
	return nil
}

// AddOAuthApp adds an OAuth application configuration to the system config.
func (c *Config) AddOAuthApp(app OAuthAppConfig) error {
	// Check if app with same name already exists
	for _, a := range c.System.OAuth.Apps {
		if a.Name == app.Name {
			return fmt.Errorf("oauth app with name '%s' already exists", app.Name)
		}
	}
	c.System.OAuth.Apps = append(c.System.OAuth.Apps, app)
	return nil
}

// RemoveOAuthApp removes an OAuth application configuration from the system config.
func (c *Config) RemoveOAuthApp(name string) error {
	newApps := make([]OAuthAppConfig, 0)
	found := false
	for _, a := range c.System.OAuth.Apps {
		if a.Name == name {
			found = true
			continue
		}
		newApps = append(newApps, a)
	}
	if !found {
		return fmt.Errorf("oauth app with name '%s' not found", name)
	}
	c.System.OAuth.Apps = newApps
	return nil
}
