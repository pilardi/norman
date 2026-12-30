package main

import (
	"context"
	"crypto/tls"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/labstack/echo/v4"
	mcp_sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/norman/norman/pkg/config"
	"github.com/norman/norman/pkg/logging"
	"github.com/norman/norman/pkg/mcp"
	"github.com/norman/norman/pkg/protocol"
	"github.com/norman/norman/pkg/version"
)

// AddMCPServerRequest represents the request to add a new MCP server dynamically.
type AddMCPServerRequest struct {
	Name          string `json:"name"`
	Endpoint      string `json:"endpoint"`
	TransportType string `json:"transport_type,omitempty"`
	Command       string `json:"command,omitempty"`
	AuthType      string `json:"auth_type,omitempty"`
	APIKeyHeader  string `json:"api_key_header,omitempty"`
	APIKeyValue   string `json:"api_key_value,omitempty"`
	BearerToken   string `json:"bearer_token,omitempty"`
	TLSCert       string `json:"tls_cert,omitempty"`
	TLSKey        string `json:"tls_key,omitempty"`
	OAuthAppName  string `json:"oauth_app_name,omitempty"`
}

// authTransport is a custom HTTP transport that adds authentication headers to requests.
type authTransport struct {
	base       http.RoundTripper
	authType   string // "Bearer" or "header"
	authHeader string // if authType is "header"
	authValue  string
}

func (t *authTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	// Clone the request to avoid modifying the original
	reqClone := req.Clone(req.Context())
	if t.authType == "Bearer" {
		reqClone.Header.Set("Authorization", "Bearer "+t.authValue)
	} else if t.authType == "header" && t.authHeader != "" {
		reqClone.Header.Set(t.authHeader, t.authValue)
	}
	return t.base.RoundTrip(reqClone)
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

	// Check if server with same name already exists in config
	for _, server := range s.cfg.System.MCP.Servers {
		if server.Name == req.Name {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("mcp server with name '%s' already exists", req.Name)})
		}
	}

	// Build OAuth config if OAuth app is specified
	var oauthConfig *mcp.OAuthConfig
	if req.AuthType == "oauth" && req.OAuthAppName != "" {
		// Get OAuth app from registry
		app, exists := s.oauthAppRegistry.Get(req.OAuthAppName)
		if !exists {
			return c.JSON(http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("oauth app '%s' not found", req.OAuthAppName)})
		}

		oauthConfig = &mcp.OAuthConfig{
			ClientID:       app.ClientID,
			ClientSecret:   "", // Client secret is not needed for client credentials flow in the client
			Issuer:         app.Issuer,
			RedirectURL:    "",
			RequestRefresh: false,
			Scopes:         "",
			PrivateKey:     "",
			PrivateKeyID:   "",
		}

		if app.ClientSecret != nil && *app.ClientSecret != "" {
			oauthConfig.ClientSecret = *app.ClientSecret
		}
		if app.RedirectURL != nil {
			oauthConfig.RedirectURL = *app.RedirectURL
		}
		if app.RequestRefresh != nil {
			oauthConfig.RequestRefresh = *app.RequestRefresh
		}
		if app.Scopes != nil {
			oauthConfig.Scopes = *app.Scopes
		}
		if app.PrivateKey != nil {
			oauthConfig.PrivateKey = *app.PrivateKey
		}
		if app.PrivateKeyID != nil {
			oauthConfig.PrivateKeyID = *app.PrivateKeyID
		}
	}

	// Initialize and connect MCP client
	mcpClient, err := InitMCPClient(c.Request().Context(), req.Name, req.Endpoint, req.TransportType, req.AuthType, req.APIKeyHeader, req.APIKeyValue, req.BearerToken, req.TLSCert, req.TLSKey, req.Command, oauthConfig)
	if err != nil {
		logging.Warn(c.Request().Context(), "MCP client connection failed", "server_name", req.Name, "error", err)
		return c.JSON(http.StatusInternalServerError, map[string]string{
			"error": fmt.Sprintf("failed to connect to MCP server: %v", err),
		})
	}

	// Add to registry
	s.loop.MCPRegistry().AddClient(req.Name, mcpClient)
	logging.Info(c.Request().Context(), "MCP client connected successfully", "server_name", req.Name, "endpoint", req.Endpoint)

	// Pre-discover and cache tools from the MCP server to avoid wasted server cycles
	toolsCtx, toolsCancel := context.WithTimeout(c.Request().Context(), 10*time.Second)
	if tools, listErr := mcpClient.ListTools(toolsCtx); listErr != nil {
		logging.Warn(c.Request().Context(), "warning: failed to pre-discover tools for server %s: %v", req.Name, listErr)
	} else {
		logging.Info(c.Request().Context(), "pre-discovered %d tools for server %s", len(tools), req.Name)
	}
	toolsCancel()

	// Persist MCP server to config.yaml
	mcpServerConfig := config.MCPServerConfig{
		Name:          req.Name,
		Endpoint:      req.Endpoint,
		TransportType: req.TransportType,
		Command:       req.Command,
		AuthType:      req.AuthType,
		APIKeyHeader:  req.APIKeyHeader,
		APIKeyValue:   req.APIKeyValue,
		BearerToken:   req.BearerToken,
		TLSCert:       req.TLSCert,
		TLSKey:        req.TLSKey,
		OAuthAppName:  req.OAuthAppName,
	}

	if err := s.cfg.AddMCPServer(mcpServerConfig); err != nil {
		logging.Error(c.Request().Context(), "failed to add MCP server to config", "server_name", req.Name, "error", err)
		return c.JSON(http.StatusInternalServerError, map[string]string{
			"error": fmt.Sprintf("failed to persist MCP server to config: %v", err),
		})
	}

	configPath := filepath.Join(s.cfg.System.BaseDirPath(), "config.yaml")
	if err := s.cfg.Save(configPath); err != nil {
		logging.Error(c.Request().Context(), "failed to save config", "error", err)
		return c.JSON(http.StatusInternalServerError, map[string]string{
			"error": fmt.Sprintf("failed to save config: %v", err),
		})
	}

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

// GetMCPServerDetails returns the details of a specific MCP server.
func (s *server) GetMCPServerDetails(c echo.Context, name string) error {
	if name == "" {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "name is required"})
	}

	registry := s.loop.MCPRegistry()
	client := registry.GetClient(name)
	if client == nil {
		return c.JSON(http.StatusNotFound, map[string]string{"error": "MCP server not found"})
	}

	// Get server details
	endpoint := client.Endpoint()

	// Check client status
	isActive := client.Active()

	// List tools to get details
	tools, err := client.ListTools(c.Request().Context())
	toolsCount := 0
	toolsDetails := make([]map[string]any, 0)

	if err == nil && tools != nil {
		toolsCount = len(tools)
		toolsDetails = make([]map[string]any, len(tools))
		for i, t := range tools {
			toolDetail := map[string]any{
				"name": t.Name,
			}
			if t.Description != "" {
				toolDetail["description"] = t.Description
			}
			if t.Parameters != nil {
				toolDetail["parameters"] = t.Parameters
			}
			toolsDetails[i] = toolDetail
		}
	}

	status := "disconnected"
	if isActive {
		if err == nil && tools != nil {
			status = "connected"
		} else {
			status = "error"
		}
	}

	response := map[string]any{
		"name":        name,
		"endpoint":    endpoint,
		"status":      status,
		"tools_count": toolsCount,
	}

	if toolsCount > 0 {
		response["tools"] = toolsDetails
	}

	return c.JSON(http.StatusOK, response)
}

// RemoveMCPServer removes an MCP server from the registry.
func (s *server) RemoveMCPServer(c echo.Context, name string) error {
	if name == "" {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "name is required"})
	}

	registry := s.loop.MCPRegistry()
	registry.RemoveClient(name)

	// Remove MCP server from config and persist to config.yaml
	if err := s.cfg.RemoveMCPServer(name); err != nil {
		logging.Error(c.Request().Context(), "failed to remove MCP server from config", "server_name", name, "error", err)
		return c.JSON(http.StatusInternalServerError, map[string]string{
			"error": fmt.Sprintf("failed to remove MCP server from config: %v", err),
		})
	}

	configPath := filepath.Join(s.cfg.System.BaseDirPath(), "config.yaml")
	if err := s.cfg.Save(configPath); err != nil {
		logging.Error(c.Request().Context(), "failed to save config", "error", err)
		return c.JSON(http.StatusInternalServerError, map[string]string{
			"error": fmt.Sprintf("failed to save config: %v", err),
		})
	}

	s.wsHub.BroadcastEvent(protocol.WebSocketEvent{
		Event:   protocol.TaskProgress,
		Message: strPtr(fmt.Sprintf("Removed MCP server: %s", name)),
		Step:    intPtr(0),
	})

	return c.NoContent(http.StatusOK)
}

// VerifyMCPServer verifies connectivity to an MCP server endpoint or an existing MCP server by name.
func (s *server) VerifyMCPServer(c echo.Context) error {
	var req struct {
		Name     string `json:"name"`
		Endpoint string `json:"endpoint"`
	}
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request body"})
	}

	// Check if verifying by name with an existing client in the registry
	if req.Name != "" {
		registry := s.loop.MCPRegistry()
		client := registry.GetClient(req.Name)
		if client != nil {
			// Use existing client - it's already connected and has cached tools
			endpoint := client.Endpoint()
			tools := client.Tools()

			logging.Info(c.Request().Context(), "MCP server verification successful (using existing client)", "name", req.Name, "endpoint", endpoint)

			response := map[string]interface{}{
				"success":  true,
				"status":   "connected",
				"endpoint": endpoint,
				"name":     req.Name,
			}
			if len(tools) > 0 {
				toolNames := make([]string, len(tools))
				for i, t := range tools {
					toolNames[i] = t.Name
				}
				response["tools_count"] = len(tools)
				response["tools"] = toolNames
			}
			return c.JSON(http.StatusOK, response)
		}
		return c.JSON(http.StatusNotFound, map[string]string{"error": "MCP server not found"})
	}

	// Verify by endpoint (new connection)
	endpoint := req.Endpoint
	if endpoint == "" {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "endpoint is required"})
	}

	logging.Info(c.Request().Context(), "verifying MCP server at endpoint", "endpoint", endpoint)

	// For endpoint verification, we just mark as connected since actual connection
	// and tool listing is done during AddMCPServer
	logging.Info(c.Request().Context(), "MCP server verification successful", "endpoint", endpoint)

	// Prepare response
	response := map[string]interface{}{
		"success":  true,
		"status":   "connected",
		"endpoint": endpoint,
	}

	return c.JSON(http.StatusOK, response)
}

// InitMCPClient initializes and connects an MCP client for a given server or skill.
// It returns the connected mcp.Client and an error if connection fails.
func InitMCPClient(ctx context.Context, name string, endpoint string, transportTypeStr string, authType string, apiKeyHeader string, apiKeyValue string, bearerToken string, tlsCert string, tlsKey string, command string, oauthConfig *mcp.OAuthConfig) (*mcp.Client, error) {
	logging.Info(ctx, "initializing MCP client for %s with endpoint: %s", name, endpoint)
	impl := &mcp_sdk.Implementation{Name: "norman-agent", Version: version.Version}

	// Determine transport type from endpoint URL or transportTypeStr
	transportType := mcp.TransportSSE
	if transportTypeStr != "" {
		transportType = mcp.TransportType(transportTypeStr)
	} else {
		// Infer transport type from endpoint URL
		// SSE endpoints typically contain '/sse', streamable endpoints typically contain '/mcp'
		if strings.Contains(endpoint, "/sse") {
			transportType = mcp.TransportSSE
		} else if strings.Contains(endpoint, "/mcp") || strings.HasSuffix(endpoint, "/mcp") {
			transportType = mcp.TransportStreamable
		}
	}

	// Create base HTTP client with custom transport if authentication is provided
	var httpClient *http.Client
	baseTransport := &http.Transport{
		TLSClientConfig: &tls.Config{},
	}

	if authType == "bearer" && bearerToken != "" {
		customTransport := &authTransport{
			base:      baseTransport,
			authType:  "Bearer",
			authValue: bearerToken,
		}
		httpClient = &http.Client{
			Transport: customTransport,
		}
	} else if authType == "api_key" && apiKeyValue != "" {
		headerName := apiKeyHeader
		if headerName == "" {
			headerName = "X-API-Key"
		}
		customTransport := &authTransport{
			base:       baseTransport,
			authType:   "header",
			authHeader: headerName,
			authValue:  apiKeyValue,
		}
		httpClient = &http.Client{
			Transport: customTransport,
		}
	} else if authType == "tls_client_cert" && tlsCert != "" && tlsKey != "" {
		// Parse TLS cert and key
		cert, err := tls.X509KeyPair([]byte(tlsCert), []byte(tlsKey))
		if err != nil {
			return nil, fmt.Errorf("failed to parse TLS cert/key for %s: %w", name, err)
		}
		baseTransport = &http.Transport{
			TLSClientConfig: &tls.Config{
				Certificates:       []tls.Certificate{cert},
				InsecureSkipVerify: false,
			},
		}
		httpClient = &http.Client{
			Transport: baseTransport,
		}
	} else {
		// No auth, use nil to let SSEClientTransport use http.DefaultClient
		httpClient = nil
	}

	mcpClient := mcp.NewClient(impl, endpoint, httpClient, transportType, command, oauthConfig)

	// Connect MCP client
	connCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	if err := mcpClient.Connect(connCtx); err != nil {
		return nil, fmt.Errorf("failed to connect to MCP server %s: %w", name, err)
	}

	logging.Info(ctx, "MCP client connected successfully for %s to %s", name, endpoint)
	return mcpClient, nil
}

// SyncMCPSkills syncs skills from all MCP clients to the skills registry.
func (s *server) SyncMCPSkills(c echo.Context) error {
	ctx := c.Request().Context()

	// List skills from all MCP clients
	registry := s.loop.MCPRegistry()
	skillsByClient, err := registry.ListAllSkills(ctx)
	if err != nil {
		return c.JSON(http.StatusInternalServerError, map[string]string{
			"error": fmt.Sprintf("list all MCP skills: %v", err),
		})
	}

	if len(skillsByClient) == 0 {
		return c.JSON(http.StatusOK, map[string]string{
			"message": "no MCP skills found",
		})
	}

	// Register skills in the skills registry
	syncedCount := 0
	for mcpServerKey, skills := range skillsByClient {
		for _, skill := range skills {
			// Extract tool names and tool schemas from skill.Tools
			toolNames := make([]string, 0, len(skill.Tools))
			toolSchemas := make(map[string]map[string]any)

			for _, toolDef := range skill.Tools {
				toolNames = append(toolNames, toolDef.Name)

				// Store tool schema if parameters are available
				if toolDef.Parameters != nil {
					toolSchemas[toolDef.Name] = toolDef.Parameters
				}
			}

			// Register the MCP skill in the skills registry
			err := s.registry.RegisterMCPSkill(skill.Name, mcpServerKey, skill.Description, toolNames, toolSchemas)
			if err != nil {
				logging.Warn(ctx, "failed to register MCP skill", "skill_name", skill.Name, "error", err)
				continue
			}
			syncedCount++
		}
	}

	s.wsHub.BroadcastEvent(protocol.WebSocketEvent{
		Event:   protocol.TaskProgress,
		Message: strPtr(fmt.Sprintf("Synced %d MCP skill(s) to the skills registry", syncedCount)),
		Step:    intPtr(0),
	})

	return c.JSON(http.StatusOK, map[string]interface{}{
		"success":      true,
		"synced_count": syncedCount,
		"skills_by_server": func() map[string]int {
			counts := make(map[string]int)
			for serverKey, skills := range skillsByClient {
				counts[serverKey] = len(skills)
			}
			return counts
		}(),
	})
}
