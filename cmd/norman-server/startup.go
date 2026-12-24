package main

import (
	"context"
	"log/slog"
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

	logging.Debug(context.Background(), "──────────────────────────────────────────────")
	logging.Debug(context.Background(), "  Norman Agent Server — Startup Diagnostics")
	logging.Debug(context.Background(), "──────────────────────────────────────────────")

	// Config source
	cfgPath := config.DefaultConfigPath()
	configExists := fileExists(cfgPath)
	if configExists {
		info, err := os.Stat(cfgPath)
		if err == nil {
			logging.Debug(context.Background(), "  [config] Loaded from config file", slog.String("path", cfgPath), slog.String("modified", info.ModTime().Format(time.RFC3339)))
		} else {
			logging.Debug(context.Background(), "  [config] Loaded from config file with stat error", slog.String("path", cfgPath), slog.Any("error", err))
		}
	} else {
		logging.Debug(context.Background(), "  [config] No config file at path — using embedded defaults", slog.String("path", cfgPath))
	}

	// Provider info
	if srv.providerName != "" {
		provCfg, err := srv.cfg.System.ResolveProvider(srv.providerName)
		if err != nil {
			logging.Warn(context.Background(), "  [provider] WARNING: resolved provider not found", slog.String("provider", srv.providerName), slog.Any("error", err))
		} else {
			logging.Debug(context.Background(), "  [provider] Active provider", slog.String("name", srv.providerName), slog.String("type", provCfg.Type), slog.String("model", provCfg.Model))
			if provCfg.Endpoint != "" {
				logging.Debug(context.Background(), "                endpoint", slog.String("endpoint", maskSecret(provCfg.Endpoint)))
			}
			if provCfg.MaxTokens > 0 {
				logging.Debug(context.Background(), "                max_tokens", slog.Int("max_tokens", provCfg.MaxTokens))
			}
			if provCfg.Temperature > 0 {
				logging.Debug(context.Background(), "                temperature", slog.Float64("temperature", provCfg.Temperature))
			}
		}
	} else {
		logging.Debug(context.Background(), "  [provider] No provider configured — using OpenAI-compatible defaults")
	}

	// Server bind info
	logging.Info(context.Background(), "  [server] Listening on server", slog.String("host", srv.cfg.System.Host), slog.Int("port", srv.cfg.System.ServerPort))
	if srv.cfg.System.ServerURL != "" {
		logging.Info(context.Background(), "  [server] External URL", slog.String("url", maskSecret(srv.cfg.System.ServerURL)))
	}

	// OpenShell gateway
	gwAddr := srv.cfg.System.OpenShell.Address
	if gwAddr == "" {
		logging.Debug(context.Background(), "  [openshell] Gateway address auto-resolved from metadata.json")
	} else {
		logging.Debug(context.Background(), "  [openshell] Gateway", slog.String("address", gwAddr))
	}

	// Memory store
	storeDir := os.Getenv("NORMAN_STORE_DIR")
	if storeDir == "" {
		storeDir = filepath.Join(srv.cfg.System.BaseDirPath(), "store")
	}
	logging.Debug(context.Background(), "  [memory] Store directory", slog.String("directory", storeDir))

	// Raw sources
	rawSourcesDir := os.Getenv("NORMAN_RAW_SOURCES_DIR")
	if rawSourcesDir == "" {
		rawSourcesDir = filepath.Join(srv.cfg.System.BaseDirPath(), "raw_sources")
	}
	logging.Debug(context.Background(), "  [raw-sources] Directory", slog.String("directory", rawSourcesDir))

	// Skills
	logging.Debug(context.Background(), "  [skills] Discovery paths", slog.Any("paths", srv.cfg.System.Skills.DiscoveryPaths))
	logging.Debug(context.Background(), "  [skills] Max active skills", slog.Int("max_active", srv.cfg.System.Skills.MaxActive))

	// Scheduler
	taskCount, lastTick := srv.scheduler.Status()
	logging.Debug(context.Background(), "  [scheduler] Loaded tasks", slog.Int("count", taskCount), slog.String("last_tick", lastTick.Format(time.RFC3339)))

	// Notification
	logging.Debug(context.Background(), "  [notify] Bell enabled", slog.Bool("enabled", srv.cfg.System.Notify.BellEnabled))
	if srv.cfg.System.Notify.SlackWebhook != "" {
		logging.Debug(context.Background(), "  [notify] Slack webhook: configured")
	}
	logging.Debug(context.Background(), "  [notify] Rate limit", slog.Int("rate_limit_per_min", srv.cfg.System.Notify.RateLimitPerMin))

	// Uptime
	uptime := time.Since(startTime)
	logging.Debug(context.Background(), "  [timing] Startup completed in", slog.String("uptime", uptime.Round(time.Millisecond).String()))
	logging.Debug(context.Background(), "──────────────────────────────────────────────")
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
