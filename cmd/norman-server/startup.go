package main

import (
	"os"
	"path/filepath"
	"time"

	"github.com/norman/norman/pkg/config"
	"github.com/norman/norman/pkg/logging"
)

// printStartupInfo prints diagnostic information about the server startup when debug logging is enabled.
// It encapsulates all startup logging in a single place rather than scattering it across bootstrap/main.
func printStartupInfo(srv *server, startTime time.Time) {
	loggingLevel := logging.LevelFromString(srv.cfg.System.Logging.Level)
	if loggingLevel != logging.LevelDebug {
		return
	}

	logging.Debug("──────────────────────────────────────────────")
	logging.Debug("  Norman Agent Server — Startup Diagnostics")
	logging.Debug("──────────────────────────────────────────────")

	// Config source
	cfgPath := config.DefaultConfigPath()
	configExists := fileExists(cfgPath)
	if configExists {
		info, err := os.Stat(cfgPath)
		if err == nil {
			logging.Debug("  [config] Loaded from: %s (modified: %s)", cfgPath, info.ModTime().Format(time.RFC3339))
		} else {
			logging.Debug("  [config] Loaded from: %s (stat error: %v)", cfgPath, err)
		}
	} else {
		logging.Debug("  [config] No config file at %s — using embedded defaults", cfgPath)
	}

	// Provider info
	if srv.providerName != "" {
		provCfg, err := srv.cfg.System.ResolveProvider(srv.providerName)
		if err != nil {
			logging.Warn("  [provider] WARNING: resolved provider %q not found: %v", srv.providerName, err)
		} else {
			logging.Debug("  [provider] Active provider: %s (type=%s, model=%s)",
				srv.providerName, provCfg.Type, provCfg.Model)
			if provCfg.Endpoint != "" {
				logging.Debug("                endpoint: %s", maskSecret(provCfg.Endpoint))
			}
			if provCfg.MaxTokens > 0 {
				logging.Debug("                max_tokens: %d", provCfg.MaxTokens)
			}
			if provCfg.Temperature > 0 {
				logging.Debug("                temperature: %.2f", provCfg.Temperature)
			}
		}
	} else {
		logging.Debug("  [provider] No provider configured — using OpenAI-compatible defaults")
	}

	// Server bind info
	logging.Info("  [server] Listening on %s:%d", srv.cfg.System.Host, srv.cfg.System.ServerPort)
	if srv.cfg.System.ServerURL != "" {
		logging.Info("  [server] External URL: %s", maskSecret(srv.cfg.System.ServerURL))
	}

	// OpenShell gateway
	gwAddr := srv.cfg.System.OpenShell.Address
	if gwAddr == "" {
		logging.Debug("  [openshell] Gateway address auto-resolved from metadata.json")
	} else {
		logging.Debug("  [openshell] Gateway: %s", gwAddr)
	}

	// Memory store
	storeDir := os.Getenv("NORMAN_STORE_DIR")
	if storeDir == "" {
		storeDir = filepath.Join(srv.cfg.System.BaseDirPath(), "store")
	}
	logging.Debug("  [memory] Store directory: %s", storeDir)

	// Raw sources
	rawSourcesDir := os.Getenv("NORMAN_RAW_SOURCES_DIR")
	if rawSourcesDir == "" {
		rawSourcesDir = filepath.Join(srv.cfg.System.BaseDirPath(), "raw_sources")
	}
	logging.Debug("  [raw-sources] Directory: %s", rawSourcesDir)

	// Skills
	logging.Debug("  [skills] Discovery paths: %v", srv.cfg.System.Skills.DiscoveryPaths)
	logging.Debug("  [skills] Max active skills: %d", srv.cfg.System.Skills.MaxActive)

	// Scheduler
	taskCount, lastTick := srv.scheduler.Status()
	logging.Debug("  [scheduler] Loaded tasks: %d (last tick: %s)", taskCount, lastTick.Format(time.RFC3339))

	// Notification
	logging.Debug("  [notify] Bell enabled: %v", srv.cfg.System.Notify.BellEnabled)
	if srv.cfg.System.Notify.SlackWebhook != "" {
		logging.Debug("  [notify] Slack webhook: configured")
	}
	logging.Debug("  [notify] Rate limit: %d/min", srv.cfg.System.Notify.RateLimitPerMin)

	// Uptime
	uptime := time.Since(startTime)
	logging.Debug("  [timing] Startup completed in %s", uptime.Round(time.Millisecond))
	logging.Debug("──────────────────────────────────────────────")
}

// fileExists returns true if the file exists and is a regular file.
func fileExists(path string) bool {
	info, err := os.Stat(path)
	if err != nil {
		return false
	}
	return !info.IsDir()
}

// maskSecret redacts the last 4 characters of a value for display purposes.
func maskSecret(s string) string {
	if len(s) <= 4 {
		return "****"
	}
	return s[:len(s)-4] + "****"
}
