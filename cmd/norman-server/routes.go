// Package main implements the Norman Agent Server — a single long-running process
// exposing HTTP API + WebSocket events via Echo.
package main

import (
	"log/slog"
	"net/http"

	"github.com/google/uuid"
	"github.com/labstack/echo/v4"
	"github.com/labstack/echo/v4/middleware"
	"github.com/norman/norman/pkg/logging"
	"github.com/norman/norman/pkg/protocol"
)

// traceContextMiddleware is an Echo middleware that extracts trace context from the request and injects it into the request context.
func traceContextMiddleware(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		// Extract request_id
		requestID := c.Request().Header.Get(echo.HeaderXRequestID)
		if requestID == "" {
			requestID = uuid.New().String()
		}

		// Extract session_id from query parameters or path
		sessionID := c.QueryParam("session_id")
		if sessionID == "" {
			// Try path params
			sessionID = c.Param("session_id")
			if sessionID == "" {
				sessionID = c.Param("id")
			}
		}

		// Extract workspace_id from query parameters or path
		workspaceID := c.QueryParam("workspace_id")
		if workspaceID == "" {
			workspaceID = c.Param("workspace_id")
			if workspaceID == "" {
				workspaceID = c.Param("workspace")
			}
		}

		// Extract task_id from query parameters or path
		taskID := c.QueryParam("task_id")
		if taskID == "" {
			taskID = c.Param("task_id")
			if taskID == "" {
				taskID = c.Param("task")
			}
		}

		// Extract trace_id from header
		traceID := c.Request().Header.Get("X-Trace-ID")
		if traceID == "" {
			traceID = c.Request().Header.Get("traceparent")
		}

		// Create trace context
		tc := &logging.TraceContext{
			RequestID:   requestID,
			SessionID:   sessionID,
			WorkspaceID: workspaceID,
			TaskID:      taskID,
			TraceID:     traceID,
		}

		// Inject trace context into the request context
		req := c.Request().WithContext(logging.WithTraceContext(c.Request().Context(), tc))
		c.SetRequest(req)

		// Also set the request_id in the response header
		c.Response().Header().Set(echo.HeaderXRequestID, requestID)

		return next(c)
	}
}

// registerRoutes registers all HTTP API routes on the Echo router.
func registerRoutes(e *echo.Echo, srv *server) {
	e.Use(middleware.Recover())

	// Trace context middleware - runs before handlers to inject trace context into request context
	e.Use(traceContextMiddleware)

	// Request logging middleware with request_id
	e.Use(middleware.RequestLoggerWithConfig(middleware.RequestLoggerConfig{
		LogStatus:  true,
		LogLatency: true,
		LogMethod:  true,
		LogURI:     true,
		LogValuesFunc: func(c echo.Context, v middleware.RequestLoggerValues) error {
			statusText := http.StatusText(v.Status)
			// Use the request's context which now has the trace context injected
			ctx := c.Request().Context()
			logging.Info(ctx, "HTTP request",
				slog.String("method", v.Method),
				slog.String("uri", v.URI),
				slog.Int("status", v.Status),
				slog.String("status_text", statusText),
				slog.Duration("latency", v.Latency),
			)

			return nil
		},
	}))

	// --- Custom routes not covered by auto-generated handlers ---

	// Debug route to verify routing
	e.POST("/api/sessions/:id/debug", func(c echo.Context) error {
		return c.String(200, "DEBUG route matched, id="+c.Param("id"))
	})

	// Global skills registry (GET /api/skills/registry)
	e.GET("/api/skills/registry", srv.GetSkillsRegistry)

	// Workspace-level skill install (POST /api/workspaces/:ws/skills/install)
	e.POST("/api/workspaces/:ws/skills/install", srv.InstallSkillToWorkspace)

	// --- MCP Server Management Routes ---

	// List registered MCP servers (GET /api/mcp/servers)
	e.GET("/api/mcp/servers", srv.ListMCPServers)

	// Add a new MCP server dynamically (POST /api/mcp/servers)
	e.POST("/api/mcp/servers", srv.AddMCPServer)

	// Remove an MCP server dynamically (DELETE /api/mcp/servers/:name)
	e.DELETE("/api/mcp/servers/:name", srv.RemoveMCPServer)

	// Sync MCP skills to the skills registry (POST /api/mcp/skills/sync)
	e.POST("/api/mcp/skills/sync", srv.SyncMCPSkillsToRegistry)

	// --- Register all auto-generated API handlers (echo-based), including /ws. ---
	protocol.RegisterHandlers(e, srv)

	// Override the auto-generated /ws GET handler: Echo's default writes "OK"
	// after WebSocket upgrade already wrote headers, causing a superfluous
	// WriteHeader warning. Set Committed before and after Upgrade() to
	// prevent the GET template from writing a body.
	e.GET("/ws", func(c echo.Context) error {
		// Prevent Echo's GET template from writing "OK" body — Upgrade()
		// writes 101 headers directly to the underlying http.ResponseWriter,
		// bypassing Echo's Response object. Set Committed early and after.
		c.Response().Committed = true
		err := srv.ConnectWebSocket(c, protocol.ConnectWebSocketParams{SessionId: c.QueryParam("session_id")})
		if err != nil {
			return err
		}
		// Re-confirm committed — Upgrade() may have bypassed our flag.
		c.Response().Committed = true
		return nil
	})
}
