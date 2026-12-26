package main

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/labstack/echo/v4"
	mcp_sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/norman/norman/pkg/logging"
	"github.com/norman/norman/pkg/mcp"
	"github.com/norman/norman/pkg/protocol"
)

// AddMCPServerRequest represents the request to add a new MCP server dynamically.
type AddMCPServerRequest struct {
	Name     string `json:"name"`
	Endpoint string `json:"endpoint"`
}

// AddMCPServer dynamically registers an MCP server endpoint and connects to it.
func (s *server) AddMCPServer(c echo.Context) error {
	var req AddMCPServerRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request body"})
	}

	if req.Name == "" {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "name is required"})
	}
	if req.Endpoint == "" {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "endpoint is required"})
	}

	// Initialize MCP client
	logging.Info(context.Background(), "initializing MCP client for server %s with endpoint: %s", req.Name, req.Endpoint)
	impl := &mcp_sdk.Implementation{Name: "norman-agent", Version: "v1.0.0"}
	mcpClient := mcp.NewClient(impl, req.Endpoint)

	// Connect MCP client
	connCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := mcpClient.Connect(connCtx); err != nil {
		logging.Warn(context.Background(), "warning: MCP client connection failed for server %s: %v (MCP tools for this server will not be available)", req.Name, err)
		return c.JSON(http.StatusInternalServerError, map[string]string{
			"error": fmt.Sprintf("failed to connect to MCP server: %v", err),
		})
	}

	// Add to registry
	s.loop.MCPRegistry().AddClient(req.Name, mcpClient)
	logging.Info(context.Background(), "MCP client connected successfully for server %s to %s", req.Name, req.Endpoint)

	s.wsHub.BroadcastEvent(protocol.WebSocketEvent{
		Event:   protocol.TaskProgress,
		Message: strPtr(fmt.Sprintf("Connected to MCP server '%s' at %s", req.Name, req.Endpoint)),
		Step:    intPtr(0),
	})

	return c.JSON(http.StatusCreated, map[string]interface{}{
		"success":  true,
		"name":     req.Name,
		"endpoint": req.Endpoint,
	})
}

// ListMCPServers returns the list of registered MCP servers.
func (s *server) ListMCPServers(c echo.Context) error {
	registry := s.loop.MCPRegistry()
	keys := registry.Keys()

	servers := make([]map[string]string, len(keys))
	for i, key := range keys {
		servers[i] = map[string]string{
			"name": key,
		}
	}

	return c.JSON(http.StatusOK, servers)
}

// RemoveMCPServer removes an MCP server from the registry.
func (s *server) RemoveMCPServer(c echo.Context) error {
	name := c.Param("name")
	if name == "" {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "name is required"})
	}

	registry := s.loop.MCPRegistry()
	registry.RemoveClient(name)

	s.wsHub.BroadcastEvent(protocol.WebSocketEvent{
		Event:   protocol.TaskProgress,
		Message: strPtr(fmt.Sprintf("Removed MCP server: %s", name)),
		Step:    intPtr(0),
	})

	return c.NoContent(http.StatusOK)
}
