# Design Document: Migration to `log/slog` for Structured Logging

## Status
- **Phase 1**: Infrastructure Setup - ✅ Completed
- **Phase 2**: CLI and Server Integration - ✅ Completed
- **Phase 3**: Code Migration - 🔄 In Progress (`pkg/agent/loop.go`, `pkg/agent/tasks.go` migrated; remaining packages pending)
- **Target Go Version**: 1.21+ (requires `log/slog` standard library)

## Background

### Current Logging Situation

The Norman codebase currently uses the legacy `log` package (`log.Printf`, `log.Fatalf`, etc.) with custom string prefixes for context:

```go
log.Printf("[llm][%s] "+format, append([]any{name}, args...)...)
log.Printf("[env] Created workspace '%s' → sandbox name='%s' (passed: %q)", workspace, sb.Name, sandboxName)
log.Printf("[WARN] failed to persist provider config: %v", err)
```

**Current Configuration (Pre-Migration):**
- `LoggingConfig.Verbose bool` - when true, enables debug output
- **Problem**: Verbose/debug mode is "too noisy" - all debug messages are shown, making it hard to find specific issues or filter by context

**New Configuration (Post-Migration):**
- `LoggingConfig.Level string` - log level: "debug", "info", "warn", "error" (default: "info")
- `LoggingConfig.JSON bool` - enable JSON output format
- **Environment Variables**: `NORMAN_LOGGING_LEVEL`, `NORMAN_LOGGING_JSON`
- **CLI Flags**: `--log-level` (`-l`), `--log-json`

**Current Log Examples:**
```
[llm][llamacpp] SSE raw data: {"delta": "hello", "finish_reason": null}
[env] Created workspace 'api-migration' → sandbox name='ws-api-migration-1234' (passed: "api-migration")
[WARN] failed to persist provider config: permission denied
[server] FATAL: OpenShell gateway connection failed at 127.0.0.1:8090: connection refused
```

### Why Migrate to `log/slog`?

1. **Structured Logging**: Key-value pairs make logs searchable and filterable without parsing complex string prefixes
2. **Log Levels**: Fine-grained control over what gets logged (DEBUG, INFO, WARN, ERROR) instead of a binary "verbose" flag
3. **Default Healthy Log**: INFO level by default avoids the "too noisy" problem while still providing operational visibility
4. **JSON Support**: Optional JSON output for log aggregation systems (ELK, Datadog, CloudWatch, etc.)
5. **Standard Library**: No external dependencies, fully supported in Go 1.21+

---

## Proposed Logging Architecture

### 1. Log Levels

| Level | Use Case | Default |
|-------|----------|---------|
| **DEBUG** | Detailed diagnostic logs (LLM SSE parsing, internal state changes, task execution details) | ❌ Disabled |
| **INFO** | Normal operational logs (startup, workspace/session creation, API requests) | ✅ Enabled (Healthy Default) |
| **WARN** | Non-fatal issues that don't require immediate action (failed skill discovery, persistence warnings) | ✅ Enabled |
| **ERROR** | Fatal or critical issues that need attention (connection failures, config errors) | ✅ Enabled |

### 2. Recommended Logging Format

For a TUI/server application like Norman, **text format with structured fields** is the recommended default:

- **Text format** is more readable for local debugging and TUI integration
- **Structured fields** (key-value pairs) allow filtering and searching without parsing complex JSON
- **JSON format** is available via the `--log-json` flag or `NORMAN_LOGGING_JSON` environment variable for log aggregation systems (ELK, Datadog, CloudWatch, etc.)

You can configure `slog` to output JSON when needed via the `slog.JSONHandler` (enabled via `--log-json`), but the default `slog.TextHandler` is ideal for this project.

**Text Format Example:**
```
time=2026-12-12T19:51:00-05:00 level=INFO msg="Created workspace" workspace="api-migration" sandbox="ws-api-migration-1234" sandboxName="api-migration"
time=2026-12-12T19:51:01-05:00 level=DEBUG msg="SSE raw data" provider="llamacpp" data="{"delta": "hello", "finish_reason": null}"
time=2026-12-12T19:51:02-05:00 level=WARN msg="failed to persist provider config" error="permission denied"
time=2026-12-12T19:51:03-05:00 level=ERROR msg="OpenShell gateway connection failed" address="127.0.0.1:8090" error="connection refused"
```

**JSON Format Example:**
```json
{"time":"2026-12-12T19:51:00-05:00","level":"INFO","msg":"Created workspace","workspace":"api-migration","sandbox":"ws-api-migration-1234","sandboxName":"api-migration"}
{"time":"2026-12-12T19:51:01-05:00","level":"DEBUG","msg":"SSE raw data","provider":"llamacpp","data":"{\"delta\": \"hello\", \"finish_reason\": null}"}
{"time":"2026-12-12T19:51:02-05:00","level":"WARN","msg":"failed to persist provider config","error":"permission denied"}
{"time":"2026-12-12T19:51:03-05:00","level":"ERROR","msg":"OpenShell gateway connection failed","address":"127.0.0.1:8090","error":"connection refused"}
```

---

## Implementation Plan

### Step 1: Create a Centralized Logger Package

Created `pkg/logging/logger.go` to centralize `log/slog` configuration:

```go
// Package logging provides structured logging using log/slog.
package logging

import (
	"log/slog"
	"os"
	"strings"
)

// Level defines the logging levels.
type Level int

const (
	LevelDebug Level = iota
	LevelInfo
	LevelWarn
	LevelError
)

// LevelFromString converts a string level to a Level constant.
func LevelFromString(level string) Level {
	switch strings.ToLower(level) {
	case "debug":
		return LevelDebug
	case "warn":
		return LevelWarn
	case "error":
		return LevelError
	case "info", "":
		return LevelInfo
	default:
		return LevelInfo
	}
}

// Logger is the structured logger instance.
var Logger *slog.Logger

// Init initializes the logger with the given level and format.
// level: LevelDebug, LevelInfo, LevelWarn, LevelError
// jsonFormat: true for JSON output, false for text output
func Init(level Level, jsonFormat bool) {
	var handlerOpts slog.HandlerOptions
	switch level {
	case LevelDebug:
		handlerOpts.Level = slog.LevelDebug
	case LevelInfo:
		handlerOpts.Level = slog.LevelInfo
	case LevelWarn:
		handlerOpts.Level = slog.LevelWarn
	case LevelError:
		handlerOpts.Level = slog.LevelError
	default:
		handlerOpts.Level = slog.LevelInfo
	}

	var handler slog.Handler
	if jsonFormat {
		handler = slog.NewJSONHandler(os.Stderr, &handlerOpts)
	} else {
		handler = slog.NewTextHandler(os.Stderr, &handlerOpts)
	}

	Logger = slog.New(handler)
}

// Debug, Info, Warn, Error are convenience methods.
func Debug(msg string, args ...any) {
	Logger.Debug(msg, args...)
}

func Info(msg string, args ...any) {
	Logger.Info(msg, args...)
}

func Warn(msg string, args ...any) {
	Logger.Warn(msg, args...)
}

func Error(msg string, args ...any) {
	Logger.Error(msg, args...)
}
```

### Step 2: Update Configuration to Support Log Levels

Updated `pkg/config/config.go` to support log levels instead of just `Verbose bool`:

```go
// LoggingConfig holds logging settings.
type LoggingConfig struct {
	Level string `yaml:"level"` // "debug", "info", "warn", "error" (default: "info")
	JSON  bool   `yaml:"json"`  // enable JSON output format
}
```

Updated `pkg/config/env.go` to handle the new `NORMAN_LOGGING_LEVEL` and `NORMAN_LOGGING_JSON` environment variables:

```go
// Environment variable mappings:
// NORMAN_LOGGING_LEVEL -> LoggingConfig.Level
// NORMAN_LOGGING_JSON -> LoggingConfig.JSON
```

### Step 3: HTTP Request Logging with `request_id`

Updated `cmd/norman-server/routes.go` to add `request_id` to HTTP request logs via Echo middleware:

```go
// Request logging middleware with request_id
e.Use(middleware.RequestLoggerWithConfig(middleware.RequestLoggerConfig{
	LogStatus:  true,
	LogLatency: true,
	LogMethod:  true,
	LogURI:     true,
	LogValuesFunc: func(c echo.Context, v middleware.RequestLoggerValues) error {
		requestID := c.Response().Header().Get(echo.HeaderXRequestID)
		if requestID == "" {
			requestID = uuid.New().String()
		}

		statusText := http.StatusText(v.Status)
		logging.Info("HTTP request",
			slog.String("request_id", requestID),
			slog.String("method", v.Method),
			slog.String("uri", v.URI),
			slog.Int("status", v.Status),
			slog.String("status_text", statusText),
			slog.Duration("latency", v.Latency),
		)
		return nil
	},
}))
```

### Step 4: Migrate Existing `log.Printf` Calls to `slog`

Replace legacy `log.Printf` calls with structured `slog` calls using the centralized `logging` package:

**Before (legacy `log`):**
```go
log.Printf("[llm][%s] SSE raw data: %s", s.providerName, rawData)
log.Printf("[env] Created workspace '%s' → sandbox name='%s' (passed: %q)", workspace, sb.Name, sandboxName)
log.Printf("[WARN] failed to persist provider config: %v", err)
```

**After (`log/slog` via `logging` package):**
```go
logging.Debug("SSE raw data", slog.String("provider", s.providerName), slog.String("data", string(rawData)))
logging.Info("Created workspace", slog.String("workspace", workspace), slog.String("sandbox", sb.Name), slog.String("sandboxName", sandboxName))
logging.Warn("failed to persist provider config", slog.Any("error", err))
```

---

## Files Modified

### New Files
- `pkg/logging/logger.go` - Centralized `log/slog` logger implementation

### Configuration Files
- `pkg/config/config.go` - Added `Level` and `JSON` fields to `LoggingConfig`, removed `Verbose` field
- `pkg/config/env.go` - Added environment variable mappings for `NORMAN_LOGGING_LEVEL` and `NORMAN_LOGGING_JSON`, removed `NORMAN_VERBOSE`
- `pkg/config/config_test.go` - Updated tests to use `NORMAN_LOGGING_LEVEL` instead of `NORMAN_VERBOSE`

### Server Files
- `cmd/norman-server/bootstrap.go` - Initialize logger based on `Logging.Level`, removed `Verbose` fallback logic
- `cmd/norman-server/routes.go` - Added `request_id` to HTTP request logs via Echo middleware using `github.com/google/uuid`
- `cmd/norman-server/config.go` - Updated to use `LoggingConfig{Level: "info", JSON: false}`
- `cmd/norman-server/startup.go` - Updated to check `logging.LevelFromString(srv.cfg.System.Logging.Level)`
- `cmd/norman-server/main.go` - Replaced `verbose` flag with `--log-level` (`-l`) and `--log-json` CLI flags

### Agent Package Files (Migrated)
- `pkg/agent/loop.go` - Migrated `log.Printf` to `logging.Debug/Info/Warn/Error`
- `pkg/agent/tasks.go` - Migrated `log.Printf` to `logging.Debug/Info/Warn/Error`

---

## Backward Compatibility

**Note:** Backward compatibility with the `verbose` flag has been intentionally removed to simplify the configuration. The new configuration uses `Level` and `JSON` fields only:

```yaml
logging:
  level: "debug"  # "debug", "info", "warn", "error"
  json: false
```

### CLI Flags

The `--verbose` flag has been replaced with:

```bash
norman-server --log-level debug    # equivalent to previous --verbose
norman-server --log-level info --log-json
```

---

## Migration Phases

### Phase 1: Infrastructure Setup - ✅ Completed
1. Created `pkg/logging/logger.go`
2. Updated `pkg/config/config.go` to add `Level` and `JSON` fields to `LoggingConfig`, removed `Verbose`
3. Updated `pkg/config/env.go` to handle new environment variables `NORMAN_LOGGING_LEVEL` and `NORMAN_LOGGING_JSON`, removed `NORMAN_VERBOSE`
4. Updated `cmd/norman-server/bootstrap.go` to initialize the logger based on `Logging.Level`

### Phase 2: CLI and Server Integration - ✅ Completed
1. Updated `cmd/norman-server/main.go` to support `--log-level` (`-l`) and `--log-json` flags, removed `--verbose` flag
2. Updated `cmd/norman-server/routes.go` to add `request_id` to HTTP request logs via Echo middleware
3. Updated `cmd/norman-server/config.go` and `cmd/norman-server/startup.go` to use the new logging configuration

### Phase 3: Code Migration - 🔄 In Progress
1. ✅ Migrated `pkg/agent/loop.go` to `log/slog` via `logging` package
2. ✅ Migrated `pkg/agent/tasks.go` to `log/slog` via `logging` package
3. 🔄 Migrate `pkg/llm/...` files to `log/slog` (pending: `pkg/llm/client.go`, `pkg/llm/internal/llamacpp/provider.go`, `pkg/llm/internal/sse/sse_reader.go`)
4. 🔄 Migrate `pkg/env/...` files to `log/slog` (pending: `pkg/env/workspace.go`, `pkg/env/client.go`)
5. 🔄 Migrate `pkg/scheduler/...` files to `log/slog` (pending: `pkg/scheduler/scheduler.go`)
6. 🔄 Migrate `pkg/skills/...` files to `log/slog` (pending: `pkg/skills/activate.go`, `pkg/skills/discover.go`)
7. 🔄 Migrate `pkg/notify/...` files to `log/slog` (pending: `pkg/notify/notifier.go`)

### Phase 4: Deprecation and Cleanup - N/A
No deprecation phase needed as backward compatibility with `verbose` was removed entirely.

---

## Benefits Summary

| Feature | Current `log` Package | `log/slog` |
|---------|----------------------|------------|
| Log Levels | Binary (verbose/non-verbose) | DEBUG, INFO, WARN, ERROR |
| Structured Fields | Custom string prefixes | Key-value pairs |
| JSON Output | Manual implementation | Built-in `slog.JSONHandler` |
| Text Output | Basic `log.Printf` | Formatted `slog.TextHandler` |
| Standard Library | Yes (`log`) | Yes (`log/slog`) |
| Filter/Search | String matching | Field-based filtering |

---

## Decisions Made

| Question | Decision |
|----------|----------|
| **Should we support log file output?** | ❌ No. Logs go to `os.Stderr`. Log file output will be handled by external tools (e.g., `logrotate`, container logging). |
| **Should we add request ID tracing for API logs?** | ✅ Yes. Added `request_id` field to all HTTP request logs generated via Echo middleware using `github.com/google/uuid`. |
| **Should we support log rotation?** | ❌ No. Log rotation will be handled by external tools (e.g., `logrotate`, container logging). |

---

## References

- [Go `log/slog` documentation](https://pkg.go.dev/log/slog)
- [Go `slog.TextHandler`](https://pkg.go.dev/log/slog#TextHandler)
- [Go `slog.JSONHandler`](https://pkg.go.dev/log/slog#JSONHandler)
