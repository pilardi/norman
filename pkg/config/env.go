package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/joho/godotenv"
)

// EnvVar represents a single environment variable that can override configuration.
type EnvVar struct {
	Name     string // e.g., "NORMAN_HOST"
	Type     string // "string", "int", "bool", "float64"
	Default  string // default value (as string)
	EnvKey   string // the actual env var key to read
	HelpText string // description for help output
	Apply    func(sc *SystemConfig, raw string) error
}

// allEnvVars defines every supported NORMAN_* environment variable.
// Env vars take priority over .env file values and config.yaml settings.
var allEnvVars = []EnvVar{
	{
		Name:     "NORMAN_HOST",
		Type:     "string",
		Default:  EmbeddedDefaults().System.Host,
		HelpText: fmt.Sprintf("Server bind address (default: %q)", EmbeddedDefaults().System.Host),
		Apply: func(sc *SystemConfig, raw string) error {
			sc.Host = raw
			return nil
		},
	},
	{
		Name:     "NORMAN_PORT",
		Type:     "int",
		Default:  strconv.Itoa(EmbeddedDefaults().System.ServerPort),
		HelpText: fmt.Sprintf("Server port number (default: %d)", EmbeddedDefaults().System.ServerPort),
		Apply: func(sc *SystemConfig, raw string) error {
			n, err := strconv.Atoi(raw)
			if err != nil {
				return fmt.Errorf("invalid NORMAN_PORT value %q: %w", raw, err)
			}
			sc.ServerPort = n
			return nil
		},
	},
	{
		Name:     "NORMAN_SERVER_URL",
		Type:     "string",
		Default:  "",
		HelpText: "External-facing server URL (e.g., https://norman.example.com). Overrides auto-derived http://host:port URL.",
		Apply: func(sc *SystemConfig, raw string) error {
			sc.ServerURL = raw
			return nil
		},
	},
	{
		Name:     "NORMAN_BASE_DIR",
		Type:     "string",
		Default:  EmbeddedDefaults().System.BaseDir,
		HelpText: fmt.Sprintf("Base directory for all Norman data (default: %s)", "~/.norman"),
		Apply: func(sc *SystemConfig, raw string) error {
			sc.BaseDir = raw
			return nil
		},
	},
	{
		Name:     "NORMAN_VERBOSE",
		Type:     "bool",
		Default:  "false",
		HelpText: "Enable verbose/debug logging (true/false or 1/0)",
		Apply: func(sc *SystemConfig, raw string) error {
			sc.Logging.Verbose = (raw == "true" || raw == "1")
			return nil
		},
	},
	{
		Name:     "NORMAN_STORE_DIR",
		Type:     "string",
		Default:  filepath.Join(filepath.Dir(EmbeddedDefaults().System.BaseDir), "store"),
		HelpText: fmt.Sprintf("Path to the memory store directory (default: %s)", filepath.Join(filepath.Dir(EmbeddedDefaults().System.BaseDir), "store")),
		Apply: func(sc *SystemConfig, raw string) error {
			// This is consumed by the caller; we just return it for discovery.
			_ = os.Setenv("NORMAN_STORE_DIR", raw)
			return nil
		},
	},
	{
		Name:     "NORMAN_RAW_SOURCES_DIR",
		Type:     "string",
		Default:  filepath.Join(filepath.Dir(EmbeddedDefaults().System.BaseDir), "raw_sources"),
		HelpText: fmt.Sprintf("Path to the raw sources store directory (default: %s)", filepath.Join(filepath.Dir(EmbeddedDefaults().System.BaseDir), "raw_sources")),
		Apply: func(sc *SystemConfig, raw string) error {
			_ = os.Setenv("NORMAN_RAW_SOURCES_DIR", raw)
			return nil
		},
	},
}

// GetEnvVarNames returns the list of supported NORMAN_* environment variable names.
func GetEnvVarNames() []string {
	names := make([]string, len(allEnvVars))
	for i, ev := range allEnvVars {
		names[i] = ev.Name
	}
	return names
}

// GetEnvVarHelp returns the help text for a specific env var name.
func GetEnvVarHelp(name string) string {
	for _, ev := range allEnvVars {
		if ev.Name == name {
			return fmt.Sprintf("  %-24s %s", ev.Name, ev.HelpText)
		}
	}
	return ""
}

// loadEnvFile loads environment variables from a .env file.
// Returns an error only if the file exists but cannot be read.
func loadEnvFile(path string) error {
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return nil // File doesn't exist is not an error
		}
		return fmt.Errorf("stat %s: %w", path, err)
	}
	return godotenv.Load(path)
}

// LoadEnvFiles loads .env files from standard locations.
// Priority order (later files override earlier ones):
//  1. Current directory .env
//  2. $NORMAN_BASE_DIR/.env (or $HOME/.norman/.env as default)
func LoadEnvFiles() error {
	// Load from current directory first (highest priority for local overrides)
	if err := loadEnvFile(".env"); err != nil {
		return fmt.Errorf("loading .env: %w", err)
	}

	// Then load from $NORMAN_BASE_DIR/.env
	normanHome := os.Getenv("NORMAN_BASE_DIR")
	if normanHome == "" {
		normanHome = "$HOME/.norman"
	}
	normanDotEnv := filepath.Join(ExpandUserPath(normanHome), ".env")
	if err := loadEnvFile(normanDotEnv); err != nil {
		return fmt.Errorf("loading %s: %w", normanDotEnv, err)
	}

	return nil
}

// ApplyEnvOverrides reads all NORMAN_* environment variables and applies them
// to the given SystemConfig. This function should be called AFTER loading .env
// files and config.yaml, so env vars take final priority.
func ApplyEnvOverrides(sc *SystemConfig) error {
	var errs []string

	for _, ev := range allEnvVars {
		raw := os.Getenv(ev.Name)
		if raw == "" {
			continue // Not set; skip
		}

		if err := ev.Apply(sc, raw); err != nil {
			errs = append(errs, fmt.Sprintf("%s=%q: %v", ev.Name, raw, err))
		}
	}

	if len(errs) > 0 {
		return fmt.Errorf("env var override errors:\n  %s", strings.Join(errs, "\n  "))
	}

	return nil
}

// BuildEnvVarHelpText returns a formatted help string for all NORMAN_* env vars.
func BuildEnvVarHelpText() string {
	var lines []string
	for _, ev := range allEnvVars {
		lines = append(lines, fmt.Sprintf("  %-24s %s", ev.Name, ev.HelpText))
	}
	return strings.Join(lines, "\n")
}

// isNORMANPrefix checks if a string starts with "NORMAN_".
func isNORMANPrefix(s string) bool {
	return strings.HasPrefix(s, "NORMAN_")
}

// ServerEnvVars returns the subset of env vars relevant to the server binary.
// These are the variables that control server behavior (bind address, port, directories, etc.).
func ServerEnvVars() []EnvVar {
	return allEnvVars // Server gets all 7
}

// ClientEnvVars returns the subset of env vars relevant to the thin client CLI.
// The client primarily connects via NORMAN_SERVER_URL; HOST/PORT are fallbacks.
// Directory management (STORE_DIR, RAW_SOURCES_DIR) is a server concern.
func ClientEnvVars() []EnvVar {
	return []EnvVar{
		{
			Name:     "NORMAN_SERVER_URL",
			Type:     "string",
			Default:  "",
			HelpText: "Server URL to connect to (e.g., https://norman.example.com). Primary client connection target.",
			Apply: func(sc *SystemConfig, raw string) error {
				sc.ServerURL = raw
				return nil
			},
		},
		{
			Name:     "NORMAN_HOST",
			Type:     "string",
			Default:  EmbeddedDefaults().System.Host,
			HelpText: fmt.Sprintf("Fallback server bind address (used only when NORMAN_SERVER_URL is not set; default: %q)", EmbeddedDefaults().System.Host),
			Apply: func(sc *SystemConfig, raw string) error {
				sc.Host = raw
				return nil
			},
		},
		{
			Name:     "NORMAN_PORT",
			Type:     "int",
			Default:  strconv.Itoa(EmbeddedDefaults().System.ServerPort),
			HelpText: fmt.Sprintf("Fallback server port (used only when NORMAN_SERVER_URL is not set; default: %d)", EmbeddedDefaults().System.ServerPort),
			Apply: func(sc *SystemConfig, raw string) error {
				n, err := strconv.Atoi(raw)
				if err != nil {
					return fmt.Errorf("invalid NORMAN_PORT value %q: %w", raw, err)
				}
				sc.ServerPort = n
				return nil
			},
		},
		{
			Name:     "NORMAN_VERBOSE",
			Type:     "bool",
			Default:  "false",
			HelpText: "Enable verbose/debug logging (true/false or 1/0) [deprecated: use NORMAN_LOGGING_LEVEL]",
			Apply: func(sc *SystemConfig, raw string) error {
				sc.Logging.Verbose = (raw == "true" || raw == "1")
				return nil
			},
		},
		{
			Name:     "NORMAN_LOGGING_LEVEL",
			Type:     "string",
			Default:  "info",
			HelpText: "Logging level: debug, info, warn, error (default: info)",
			Apply: func(sc *SystemConfig, raw string) error {
				sc.Logging.Level = raw
				return nil
			},
		},
		{
			Name:     "NORMAN_LOGGING_JSON",
			Type:     "bool",
			Default:  "false",
			HelpText: "Enable JSON output format for logs (true/false or 1/0)",
			Apply: func(sc *SystemConfig, raw string) error {
				sc.Logging.JSON = (raw == "true" || raw == "1")
				return nil
			},
		},
	}
}

// ClientEnvVarHelpText returns a formatted help string for client-relevant NORMAN_* env vars.
func ClientEnvVarHelpText() string {
	var lines []string
	for _, ev := range ClientEnvVars() {
		lines = append(lines, fmt.Sprintf("  %-24s %s", ev.Name, ev.HelpText))
	}
	return strings.Join(lines, "\n")
}
