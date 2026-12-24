// Package logging provides structured logging using log/slog.
package logging

import (
	"context"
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
func LevelFromString(levelStr string) Level {
	switch strings.ToLower(levelStr) {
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

// traceContextKey is a custom type for context keys to avoid collisions.
type traceContextKey struct{}

// TraceContext holds tracing data for a request/task/session/workspace.
type TraceContext struct {
	RequestID   string
	SessionID   string
	WorkspaceID string
	TaskID      string
	TraceID     string
}

// WithTraceContext adds trace context to the given context.
func WithTraceContext(ctx context.Context, tc *TraceContext) context.Context {
	return context.WithValue(ctx, traceContextKey{}, tc)
}

// TraceContextFrom extracts trace context from the given context.
func TraceContextFrom(ctx context.Context) *TraceContext {
	if tc, ok := ctx.Value(traceContextKey{}).(*TraceContext); ok {
		return tc
	}
	return nil
}

// Debug logs a debug message with trace context from the given context.
func Debug(ctx context.Context, msg string, args ...any) {
	if Logger == nil || !Logger.Enabled(ctx, slog.LevelDebug) {
		return
	}

	if tc := TraceContextFrom(ctx); tc != nil {
		attr := make([]any, 0, 10)
		if tc.TraceID != "" {
			attr = append(attr, slog.String("trace_id", tc.TraceID))
		}
		if tc.RequestID != "" {
			attr = append(attr, slog.String("request_id", tc.RequestID))
		}
		if tc.SessionID != "" {
			attr = append(attr, slog.String("session_id", tc.SessionID))
		}
		if tc.WorkspaceID != "" {
			attr = append(attr, slog.String("workspace_id", tc.WorkspaceID))
		}
		if tc.TaskID != "" {
			attr = append(attr, slog.String("task_id", tc.TaskID))
		}
		// Append original args
		attr = append(attr, args...)
		Logger.Debug(msg, attr...)
	} else {
		Logger.Debug(msg, args...)
	}
}

// Info logs an info message with trace context from the given context.
func Info(ctx context.Context, msg string, args ...any) {
	if Logger == nil || !Logger.Enabled(ctx, slog.LevelInfo) {
		return
	}

	if tc := TraceContextFrom(ctx); tc != nil {
		attr := make([]any, 0, 10)
		if tc.TraceID != "" {
			attr = append(attr, slog.String("trace_id", tc.TraceID))
		}
		if tc.RequestID != "" {
			attr = append(attr, slog.String("request_id", tc.RequestID))
		}
		if tc.SessionID != "" {
			attr = append(attr, slog.String("session_id", tc.SessionID))
		}
		if tc.WorkspaceID != "" {
			attr = append(attr, slog.String("workspace_id", tc.WorkspaceID))
		}
		if tc.TaskID != "" {
			attr = append(attr, slog.String("task_id", tc.TaskID))
		}
		attr = append(attr, args...)
		Logger.Info(msg, attr...)
	} else {
		Logger.Info(msg, args...)
	}
}

// Warn logs a warn message with trace context from the given context.
func Warn(ctx context.Context, msg string, args ...any) {
	if Logger == nil || !Logger.Enabled(ctx, slog.LevelWarn) {
		return
	}

	if tc := TraceContextFrom(ctx); tc != nil {
		attr := make([]any, 0, 10)
		if tc.TraceID != "" {
			attr = append(attr, slog.String("trace_id", tc.TraceID))
		}
		if tc.RequestID != "" {
			attr = append(attr, slog.String("request_id", tc.RequestID))
		}
		if tc.SessionID != "" {
			attr = append(attr, slog.String("session_id", tc.SessionID))
		}
		if tc.WorkspaceID != "" {
			attr = append(attr, slog.String("workspace_id", tc.WorkspaceID))
		}
		if tc.TaskID != "" {
			attr = append(attr, slog.String("task_id", tc.TaskID))
		}
		attr = append(attr, args...)
		Logger.Warn(msg, attr...)
	} else {
		Logger.Warn(msg, args...)
	}
}

// Error logs an error message with trace context from the given context.
func Error(ctx context.Context, msg string, args ...any) {
	if Logger == nil || !Logger.Enabled(ctx, slog.LevelError) {
		return
	}

	if tc := TraceContextFrom(ctx); tc != nil {
		attr := make([]any, 0, 10)
		if tc.TraceID != "" {
			attr = append(attr, slog.String("trace_id", tc.TraceID))
		}
		if tc.RequestID != "" {
			attr = append(attr, slog.String("request_id", tc.RequestID))
		}
		if tc.SessionID != "" {
			attr = append(attr, slog.String("session_id", tc.SessionID))
		}
		if tc.WorkspaceID != "" {
			attr = append(attr, slog.String("workspace_id", tc.WorkspaceID))
		}
		if tc.TaskID != "" {
			attr = append(attr, slog.String("task_id", tc.TaskID))
		}
		attr = append(attr, args...)
		Logger.Error(msg, attr...)
	} else {
		Logger.Error(msg, args...)
	}
}
