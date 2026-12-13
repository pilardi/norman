# Design Document: Migration to `log/slog` for Structured Logging

## Status
- **Draft**: Initial design document for `log/slog` migration
- **Target Go Version**: 1.21+ (requires `log/slog` standard library)

## Background

### Current Logging Situation

The Norman codebase currently uses the legacy `log` package (`log.Printf`, `log.Fatalf`, etc.) with custom string prefixes for context:

```go
log.Printf("[llm][%s] "+format, append([]any{name}, args...)...)
log.Printf("[env] Created workspace '%s' → sandbox name='%s' (passed: %q)", workspace, sb.Name, sandboxName)
log.Printf("[WARN] failed to persist provider config: %v", err)
```

**Current Configuration:**
- `LoggingConfig.Verbose bool` - when true, enables debug output
- **Problem**: Verbose/debug mode is "too noisy" - all debug messages are shown, making it hard to find specific issues or filter by context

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
| **INFO** | Normal operational logs (startup, workspace/session creation, API requests) | ✅ Enabled |
| **WARN** | Non-fatal issues that don't require immediate action (failed skill discovery, persistence warnings) | ✅ Enabled |
| **ERROR** | Fatal or critical issues that need attention (connection failures, config errors) | ✅ Enabled |

### 2. Recommended Logging Format

For a TUI/server application like Norman, **text format with structured fields** is recommended over pure JSON:

- **Text format** is more readable for local debugging and TUI integration
- **Structured fields** (key-value pairs) allow filtering and searching without parsing complex JSON
- **JSON format** is only needed if you're integrating with log aggregation systems (ELK, Datadog, CloudWatch, etc.)

You can configure `slog` to output JSON when needed via the `slog.JSONHandler`, but the default `slog.TextHandler` is ideal for this project.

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

Create `pkg/logging/logger.go` to centralize `log/slog` configuration:

```go
// Package logging provides structured logging using log/slog.
package logging

import (
	"log/slog"
	"os"
)

// Level defines the logging levels.
type Level int

const (
	LevelDebug Level = iota
	LevelInfo
	LevelWarn
	LevelError
)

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

Update `pkg/config/config.go` to support log levels instead of just `Verbose bool`:

```go
// LoggingConfig holds logging settings.
type LoggingConfig struct {
	Level    string `yaml:"level"` // "debug", "info", "warn", "error" (default: "info")
	JSON     bool   `yaml:"json"`  // enable JSON output format
	Verbose  bool   `yaml:"verbose"` // deprecated: use level="debug" instead
}
```

Update `pkg/config/env.go` to handle the new `LOGGING_LEVEL` and `LOGGING_JSON` environment variables:

```go
// Environment variable mappings:
// NORMAN_LOGGING_LEVEL -> LoggingConfig.Level
// NORMAN_LOGGING_JSON -> LoggingConfig.JSON
// NORMAN_VERBOSE -> LoggingConfig.Verbose (deprecated, but maintained for backward compatibility)
```

### Step 3: Migrate Existing `log.Printf` Calls to `slog`

Replace legacy `log.Printf` calls with structured `slog` calls:

**Before (legacy `log`):**
```go
log.Printf("[llm][%s] SSE raw data: %s", s.providerName, rawData)
log.Printf("[env] Created workspace '%s' → sandbox name='%s' (passed: %q)", workspace, sb.Name, sandboxName)
log.Printf("[WARN] failed to persist provider config: %v", err)
```

**After (`log/slog`):**
```go
slog.Debug("SSE raw data", slog.String("provider", s.providerName), slog.String("data", string(rawData)))
slog.Info("Created workspace", slog.String("workspace", workspace), slog.String("sandbox", sb.Name), slog.String("sandboxName", sandboxName))
slog.Warn("failed to persist provider config", slog.Error(err))
```

Or using the centralized logger:
```go
logging.Debug("SSE raw data", slog.String("provider", s.providerName), slog.String("data", string(rawData)))
logging.Info("Created workspace", slog.String("workspace", workspace), slog.String("sandbox", sb.Name), slog.String("sandboxName", sandboxName))
logging.Warn("failed to persist provider config", slog.Any("error", err))
```

### Step 4: Update Server Bootstrap to Initialize Logger

In `cmd/norman-server/bootstrap.go`:

```go
// Initialize logger based on config
loggingLevel := logging.LevelInfo
if cfg.System.Logging.Level != "" {
	switch strings.ToLower(cfg.System.Logging.Level) {
	case "debug":
		loggingLevel = logging.LevelDebug
	case "warn":
		loggingLevel = logging.LevelWarn
	case "error":
		loggingLevel = logging.LevelError
	case "info", "":
		loggingLevel = logging.LevelInfo
	default:
		loggingLevel = logging.LevelInfo
	}
} else if cfg.System.Logging.Verbose {
	// Backward compatibility for verbose flag
	loggingLevel = logging.LevelDebug
}

logging.Init(loggingLevel, cfg.System.Logging.JSON)
```

---

## Files to be Modified

### New Files
- `pkg/logging/logger.go` - Centralized `log/slog` logger implementation

### Configuration Files
- `pkg/config/config.go` - Add `Level` and `JSON` fields to `LoggingConfig`
- `pkg/config/env.go` - Add environment variable mappings for `LOGGING_LEVEL` and `LOGGING_JSON`

### Server Files
- `cmd/norman-server/bootstrap.go` - Initialize logger based on config
- `cmd/norman-server/main.go` - Pass log level/JSON config to bootstrap

### Core Package Files (Migration to `slog`)
- `pkg/llm/client.go` - Migrate `log.Printf` to `logging.Debug/Info/Warn/Error`
- `pkg/llm/internal/llamacpp/provider.go` - Migrate `log.Printf` to `logging.Debug/Info/Warn/Error`
- `pkg/llm/internal/sse/sse_reader.go` - Migrate `log.Printf` to `logging.Debug/Info/Warn/Error`
- `pkg/env/workspace.go` - Migrate `log.Printf` to `logging.Debug/Info/Warn/Error`
- `pkg/env/client.go` - Migrate `log.Printf` to `logging.Debug/Info/Warn/Error`
- `pkg/agent/tasks.go` - Migrate `log.Printf` to `logging.Debug/Info/Warn/Error`
- `pkg/agent/loop.go` - Migrate `log.Printf` to `logging.Debug/Info/Warn/Error`
- `pkg/scheduler/scheduler.go` - Migrate `log.Printf` to `logging.Debug/Info/Warn/Error`
- `pkg/skills/activate.go` - Migrate `log.Printf` to `logging.Debug/Info/Warn/Error`
- `pkg/skills/discover.go` - Migrate `log.Printf` to `logging.Debug/Info/Warn/Error`
- `pkg/notify/notifier.go` - Migrate `log.Printf` to `logging.Debug/Info/Warn/Error`

### CLI Files
- `cmd/norman/main.go` - Update verbose flag to support `--log-level` and `--log-json` flags
- `cmd/norman/config.go` - Update `logging.verbose` config key to `logging.level` and `logging.json`

---

## Backward Compatibility

### Configuration File Compatibility
The `LoggingConfig.Verbose bool` field will be maintained for backward compatibility with existing `config.yaml` files:

```yaml
logging:
  verbose: true  # deprecated but still supported
  # level: "debug"  # new preferred way
  # json: false
```

If `verbose: true` is set but `level` is not specified, the logger will default to `LevelDebug`.

### CLI Flag Compatibility
The `--verbose` flag will be maintained for backward compatibility:

```bash
norman-server --verbose  # equivalent to --log-level debug
norman-server --log-level debug --log-json
```

---

## Migration Phases

### Phase 1: Infrastructure Setup
1. Create `pkg/logging/logger.go`
2. Update `pkg/config/config.go` to add `Level` and `JSON` fields to `LoggingConfig`
3. Update `pkg/config/env.go` to handle new environment variables
4. Update `cmd/norman-server/bootstrap.go` to initialize the logger

### Phase 2: CLI and Server Integration
1. Update `cmd/norman-server/main.go` to support `--log-level` and `--log-json` flags
2. Update `cmd/norman/main.go` (client) to support `--log-level` and `--log-json` flags
3. Update `cmd/norman/config.go` to handle `logging.level` and `logging.json` config keys

### Phase 3: Code Migration
1. Migrate `pkg/llm/...` files to `log/slog`
2. Migrate `pkg/env/...` files to `log/slog`
3. Migrate `pkg/agent/...` files to `log/slog`
4. Migrate `pkg/scheduler/...` files to `log/slog`
5. Migrate `pkg/skills/...` files to `log/slog`
6. Migrate `pkg/notify/...` files to `log/slog`

### Phase 4: Deprecation and Cleanup
1. Mark `LoggingConfig.Verbose` as deprecated in documentation
2. Add migration notes to `config.yaml` examples
3. Consider removing `verbose` support in a future major release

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

## Open Questions

1. **Should we support log file output?** Currently, logs go to `os.Stderr`. Should we add a `logging.file` option to write logs to a file?
2. **Should we add request ID tracing for API logs?** For the server, we could add a `request_id` field to all logs generated during an API request.
3. **Should we support log rotation?** For production deployments, log rotation might be needed. This could be handled by external tools (e.g., `logrotate`) or added to the logger package.

---

## References

- [Go `log/slog` documentation](https://pkg.go.dev/log/slog)
- [Go `slog.TextHandler`](https://pkg.go.dev/log/slog#TextHandler)
- [Go `slog.JSONHandler`](https://pkg.go.dev/log/slog#JSONHandler)
