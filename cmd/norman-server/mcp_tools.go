package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/norman/norman/pkg/config"
	"github.com/norman/norman/pkg/credentialstore"
	"github.com/norman/norman/pkg/logging"
	"github.com/norman/norman/pkg/mcp"
	"github.com/norman/norman/pkg/protocol"
)

// AddMCPServerWithAuthRequest represents the request to add a new MCP server dynamically with credential reference.
type AddMCPServerWithAuthRequest struct {
	Name          string `json:"name"`
	Endpoint      string `json:"endpoint"`
	TransportType string `json:"transport_type,omitempty"`
	Command       string `json:"command,omitempty"`
	AuthType      string `json:"auth_type,omitempty"`
	AuthRefID     string `json:"auth_ref_id,omitempty"`
	OAuthAppName  string `json:"oauth_app_name,omitempty"`
}

// AddMCPServerWithAuth dynamically registers an MCP server endpoint with credentials from the temporary store.
func (s *server) AddMCPServerWithAuth(c echo.Context) error {
	var req AddMCPServerWithAuthRequest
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

	// Resolve credentials from temporary store if auth_ref_id is provided and auth_type is not 'none'
	var bearerToken string
	var apiKeyHeader string
	var apiKeyValue string
	var tlsCert string
	var tlsKey string

	if req.AuthType != "none" && req.AuthRefID != "" {
		// Get credential secret from temporary store
		secret, err := s.loop.CredentialStore().GetSecret(req.AuthRefID)
		if err != nil {
			if err == credentialstore.ErrCredentialNotFound || err == credentialstore.ErrCredentialExpired {
				return c.JSON(http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("credential reference '%s' not found or expired", req.AuthRefID)})
			}
			if err == credentialstore.ErrCredentialStatusInvalid {
				return c.JSON(http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("credential reference '%s' is not ready", req.AuthRefID)})
			}
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": fmt.Sprintf("failed to get credential: %v", err)})
		}

		// Parse the credential secret
		var credData map[string]interface{}
		if err := json.Unmarshal([]byte(secret), &credData); err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": fmt.Sprintf("failed to parse credential secret: %v", err)})
		}

		// Extract auth-specific data based on auth_type
		switch req.AuthType {
		case "bearer":
			bearerToken = getStringFromMap(credData, "secret")
		case "api_key":
			apiKeyHeader = getStringFromMap(credData, "header")
			apiKeyValue = getStringFromMap(credData, "secret")
		case "tls_client_cert":
			tlsCert = getStringFromMap(credData, "cert")
			tlsKey = getStringFromMap(credData, "key")
		}
	} else if req.AuthType != "none" && req.AuthRefID == "" {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "auth_ref_id is required when auth_type is not 'none'"})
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
	mcpClient, err := InitMCPClient(c.Request().Context(), req.Name, req.Endpoint, req.TransportType, req.AuthType, apiKeyHeader, apiKeyValue, bearerToken, tlsCert, tlsKey, req.Command, oauthConfig)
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
		APIKeyHeader:  apiKeyHeader,
		APIKeyValue:   apiKeyValue,
		BearerToken:   bearerToken,
		TLSCert:       tlsCert,
		TLSKey:        tlsKey,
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

// InspectMCPRequest represents the request to inspect an MCP server endpoint.
type InspectMCPRequest struct {
	Endpoint      string `json:"endpoint"`
	TransportType string `json:"transport_type,omitempty"`
	AuthType      string `json:"auth_type,omitempty"`
	AuthRefID     string `json:"auth_ref_id,omitempty"`
}

// InspectMCP inspects an MCP server endpoint to understand its type, authentication requirements, and available tools.
func (s *server) InspectMCP(c echo.Context) error {
	var req InspectMCPRequest
	if err := c.Bind(&req); err != nil {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "invalid request body"})
	}

	if req.Endpoint == "" {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "endpoint is required"})
	}

	// Resolve credentials from temporary store if auth_ref_id is provided and auth_type is not 'none'
	var bearerToken string
	var apiKeyHeader string
	var apiKeyValue string
	var tlsCert string
	var tlsKey string

	if req.AuthType != "none" && req.AuthRefID != "" {
		// Get credential secret from temporary store
		secret, err := s.loop.CredentialStore().GetSecret(req.AuthRefID)
		if err != nil {
			if err == credentialstore.ErrCredentialNotFound || err == credentialstore.ErrCredentialExpired {
				return c.JSON(http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("credential reference '%s' not found or expired", req.AuthRefID)})
			}
			if err == credentialstore.ErrCredentialStatusInvalid {
				return c.JSON(http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("credential reference '%s' is not ready", req.AuthRefID)})
			}
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": fmt.Sprintf("failed to get credential: %v", err)})
		}

		// Parse the credential secret
		var credData map[string]interface{}
		if err := json.Unmarshal([]byte(secret), &credData); err != nil {
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": fmt.Sprintf("failed to parse credential secret: %v", err)})
		}

		// Extract auth-specific data based on auth_type
		switch req.AuthType {
		case "bearer":
			bearerToken = getStringFromMap(credData, "secret")
		case "api_key":
			apiKeyHeader = getStringFromMap(credData, "header")
			apiKeyValue = getStringFromMap(credData, "secret")
		case "tls_client_cert":
			tlsCert = getStringFromMap(credData, "cert")
			tlsKey = getStringFromMap(credData, "key")
		}
	} else if req.AuthType != "none" && req.AuthRefID == "" {
		return c.JSON(http.StatusBadRequest, map[string]string{"error": "auth_ref_id is required when auth_type is not 'none'"})
	}

	// Determine transport type from endpoint URL or transportTypeStr
	transportType := mcp.TransportSSE
	if req.TransportType != "" {
		transportType = mcp.TransportType(req.TransportType)
	} else {
		// Infer transport type from endpoint URL
		if strings.Contains(req.Endpoint, "/sse") {
			transportType = mcp.TransportSSE
		} else if strings.Contains(req.Endpoint, "/mcp") || strings.HasSuffix(req.Endpoint, "/mcp") {
			transportType = mcp.TransportStreamable
		}
	}

	// Create a temporary MCP client for inspection
	logging.Info(c.Request().Context(), "inspecting MCP server at endpoint", "endpoint", req.Endpoint)

	// Initialize and connect MCP client for inspection
	mcpClient, err := InitMCPClient(c.Request().Context(), "inspect-"+req.Endpoint, req.Endpoint, req.TransportType, req.AuthType, apiKeyHeader, apiKeyValue, bearerToken, tlsCert, tlsKey, "", nil)
	if err != nil {
		logging.Warn(c.Request().Context(), "MCP inspection failed", "endpoint", req.Endpoint, "error", err)
		return c.JSON(http.StatusInternalServerError, map[string]string{
			"error": fmt.Sprintf("failed to inspect MCP server: %v", err),
		})
	}

	// List tools to get details
	tools, err := mcpClient.ListTools(c.Request().Context())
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

	response := map[string]any{
		"success":     true,
		"endpoint":    req.Endpoint,
		"transport":   string(transportType),
		"auth_type":   req.AuthType,
		"tools_count": toolsCount,
	}

	if toolsCount > 0 {
		response["tools"] = toolsDetails
	}

	return c.JSON(http.StatusOK, response)
}

// getStringFromMap extracts a string value from a map.
func getStringFromMap(data map[string]interface{}, key string) string {
	if val, ok := data[key]; ok {
		if str, ok := val.(string); ok {
			return str
		}
	}
	return ""
}
