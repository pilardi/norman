package main

import (
	"context"
	"fmt"

	"github.com/norman/norman/pkg/client"
	"github.com/norman/norman/pkg/protocol"
	"github.com/urfave/cli/v3"
)

// listMCPServers lists all registered MCP servers.
func listMCPServers(ctx context.Context, cmd *cli.Command) error {
	c, err := client.GetProtocolClient()
	if err != nil {
		return fmt.Errorf("failed to create API client: %w", err)
	}

	resp, err := c.ListMCPServers(ctx)
	if err != nil {
		return fmt.Errorf("failed to list MCP servers: %w", err)
	}

	parsed, err := protocol.ParseListMCPServersResponse(resp)
	if err != nil {
		return fmt.Errorf("failed to parse response: %w", err)
	}

	servers := parsed.GetJSON200()
	if servers == nil || len(*servers) == 0 {
		fmt.Println("No MCP servers registered.")
		return nil
	}

	fmt.Printf("Registered MCP servers (%d):\n\n", len(*servers))
	for _, s := range *servers {
		name := "unknown"
		if s.Name != nil {
			name = *s.Name
		}
		fmt.Printf("  🌐 %s\n", name)
	}
	fmt.Println()

	return nil
}

// addMCPServer adds a new MCP server dynamically.
func addMCPServer(ctx context.Context, cmd *cli.Command) error {
	name := cmd.Args().First()
	if name == "" {
		return fmt.Errorf("usage: norman mcp add <name> --endpoint <url>")
	}

	endpoint := cmd.String("endpoint")
	if endpoint == "" {
		return fmt.Errorf("--endpoint is required")
	}

	transportType := cmd.String("transport-type")
	command := cmd.String("command")
	authType := cmd.String("auth-type")
	apiKeyHeader := cmd.String("api-key-header")
	apiKeyValue := cmd.String("api-key-value")
	bearerToken := cmd.String("bearer-token")
	tlsCert := cmd.String("tls-cert")
	tlsKey := cmd.String("tls-key")
	oauthClientID := cmd.String("oauth-client-id")
	oauthClientSecret := cmd.String("oauth-client-secret")
	oauthIssuer := cmd.String("oauth-issuer")
	oauthRedirectURL := cmd.String("oauth-redirect-url")
	oauthRequestRefresh := cmd.Bool("oauth-request-refresh")

	req := protocol.AddMCPServerJSONRequestBody{
		Name:                name,
		Endpoint:            endpoint,
		TransportType:       nil,
		Command:             nil,
		AuthType:            nil,
		ApiKeyHeader:        nil,
		ApiKeyValue:         nil,
		BearerToken:         nil,
		TlsCert:             nil,
		TlsKey:              nil,
		OauthClientId:       nil,
		OauthClientSecret:   nil,
		OauthIssuer:         nil,
		OauthRedirectUrl:    nil,
		OauthRequestRefresh: nil,
	}

	// Set transport type if provided
	if transportType != "" && transportType != "sse" {
		transportTypeVal := protocol.AddMCPServerJSONBodyTransportType(transportType)
		req.TransportType = &transportTypeVal
	}

	// Set command if provided
	if command != "" {
		req.Command = &command
	}

	// Set auth fields if provided
	if authType != "" && authType != "none" {
		authTypeVal := protocol.AddMCPServerJSONBodyAuthType(authType)
		req.AuthType = &authTypeVal
	}
	if apiKeyHeader != "" {
		req.ApiKeyHeader = &apiKeyHeader
	}
	if apiKeyValue != "" {
		req.ApiKeyValue = &apiKeyValue
	}
	if bearerToken != "" {
		req.BearerToken = &bearerToken
	}
	if tlsCert != "" {
		req.TlsCert = &tlsCert
	}
	if tlsKey != "" {
		req.TlsKey = &tlsKey
	}

	// Set OAuth fields if provided
	if oauthClientID != "" {
		req.OauthClientId = &oauthClientID
	}
	if oauthClientSecret != "" {
		req.OauthClientSecret = &oauthClientSecret
	}
	if oauthIssuer != "" {
		req.OauthIssuer = &oauthIssuer
	}
	if oauthRedirectURL != "" {
		req.OauthRedirectUrl = &oauthRedirectURL
	}
	if oauthRequestRefresh {
		req.OauthRequestRefresh = &oauthRequestRefresh
	}

	c, err := client.GetProtocolClient()
	if err != nil {
		return fmt.Errorf("failed to create API client: %w", err)
	}

	resp, err := c.AddMCPServer(ctx, req)
	if err != nil {
		return fmt.Errorf("failed to add MCP server: %w", err)
	}

	parsed, err := protocol.ParseAddMCPServerResponse(resp)
	if err != nil {
		return fmt.Errorf("failed to parse response: %w", err)
	}

	if parsed.GetJSON201() == nil {
		body := string(parsed.GetBody())
		return fmt.Errorf("failed to add MCP server: status %d, body: %s", resp.StatusCode, body)
	}

	fmt.Printf("Successfully added MCP server '%s' at %s\n", name, endpoint)
	if authType != "" && authType != "none" {
		fmt.Printf("  Authentication: %s\n", authType)
	}
	return nil
}

// removeMCPServer removes an MCP server from the registry.
func removeMCPServer(ctx context.Context, cmd *cli.Command) error {
	name := cmd.Args().First()
	if name == "" {
		return fmt.Errorf("usage: norman mcp remove <name>")
	}

	c, err := client.GetProtocolClient()
	if err != nil {
		return fmt.Errorf("failed to create API client: %w", err)
	}

	resp, err := c.RemoveMCPServer(ctx, name)
	if err != nil {
		return fmt.Errorf("failed to remove MCP server: %w", err)
	}

	parsed, err := protocol.ParseRemoveMCPServerResponse(resp)
	if err != nil {
		return fmt.Errorf("failed to parse response: %w", err)
	}

	if resp.StatusCode != 200 {
		body := string(parsed.GetBody())
		return fmt.Errorf("failed to remove MCP server: status %d, body: %s", resp.StatusCode, body)
	}

	fmt.Printf("Successfully removed MCP server '%s'\n", name)
	return nil
}

// syncMCPSkills syncs MCP skills to the skills registry.
func syncMCPSkills(ctx context.Context, cmd *cli.Command) error {
	c, err := client.GetProtocolClient()
	if err != nil {
		return fmt.Errorf("failed to create API client: %w", err)
	}

	resp, err := c.SyncMCPSkills(ctx)
	if err != nil {
		return fmt.Errorf("failed to sync MCP skills: %w", err)
	}

	parsed, err := protocol.ParseSyncMCPSkillsResponse(resp)
	if err != nil {
		return fmt.Errorf("failed to parse response: %w", err)
	}

	if parsed.GetJSON200() == nil {
		body := string(parsed.GetBody())
		return fmt.Errorf("failed to sync MCP skills: status %d, body: %s", resp.StatusCode, body)
	}

	result := make(map[string]interface{})
	if parsed.JSON200.Message != nil {
		result["message"] = *parsed.JSON200.Message
	}
	if parsed.JSON200.Success != nil {
		result["success"] = *parsed.JSON200.Success
	}
	if parsed.JSON200.SyncedCount != nil {
		result["synced_count"] = float64(*parsed.JSON200.SyncedCount)
	}
	if parsed.JSON200.SkillsByServer != nil {
		result["skills_by_server"] = *parsed.JSON200.SkillsByServer
	}

	if success, ok := result["success"].(bool); ok && success {
		syncedCount := 0
		if count, ok := result["synced_count"].(float64); ok {
			syncedCount = int(count)
		}

		fmt.Printf("Successfully synced %d MCP skill(s) to the skills registry.\n", syncedCount)

		if skillsByServer, ok := result["skills_by_server"].(map[string]int); ok && len(skillsByServer) > 0 {
			fmt.Println("\nSkills by server:")
			for serverKey, count := range skillsByServer {
				fmt.Printf("  - %s: %d skill(s)\n", serverKey, count)
			}
		}
	} else {
		message := "No MCP skills found"
		if msg, ok := result["message"].(string); ok {
			message = msg
		}
		fmt.Printf("Message: %s\n", message)
	}

	return nil
}

// verifyMCPServer verifies connectivity to an MCP server.
func verifyMCPServer(ctx context.Context, cmd *cli.Command) error {
	nameOrEndpoint := cmd.Args().First()
	if nameOrEndpoint == "" {
		return fmt.Errorf("usage: norman mcp verify <name_or_endpoint>")
	}

	// Check if it's an endpoint (starts with http:// or https://)
	isEndpoint := len(nameOrEndpoint) >= 7 && (nameOrEndpoint[:7] == "http://" || nameOrEndpoint[:8] == "https://")

	req := protocol.VerifyMCPServerJSONRequestBody{}
	if !isEndpoint {
		req.Name = &nameOrEndpoint
	} else {
		req.Endpoint = &nameOrEndpoint
	}

	c, err := client.GetProtocolClient()
	if err != nil {
		return fmt.Errorf("failed to create API client: %w", err)
	}

	resp, err := c.VerifyMCPServer(ctx, req)
	if err != nil {
		return fmt.Errorf("failed to verify MCP server: %w", err)
	}

	parsed, err := protocol.ParseVerifyMCPServerResponse(resp)
	if err != nil {
		return fmt.Errorf("failed to parse response: %w", err)
	}

	if parsed.GetJSON200() == nil {
		body := string(parsed.GetBody())
		return fmt.Errorf("verification failed: status %d, body: %s", resp.StatusCode, body)
	}

	result := make(map[string]interface{})
	if parsed.JSON200.Success != nil {
		result["success"] = *parsed.JSON200.Success
	}
	if parsed.JSON200.Name != nil {
		result["name"] = *parsed.JSON200.Name
	}
	if parsed.JSON200.Endpoint != nil {
		result["endpoint"] = *parsed.JSON200.Endpoint
	}
	if parsed.JSON200.Status != nil {
		result["status"] = *parsed.JSON200.Status
	}
	if parsed.JSON200.ToolsCount != nil {
		result["tools_count"] = float64(*parsed.JSON200.ToolsCount)
	}
	if parsed.JSON200.Tools != nil {
		result["tools"] = *parsed.JSON200.Tools
	}

	if success, ok := result["success"].(bool); ok && success {
		fmt.Printf("✓ MCP server verification successful\n")

		if name, ok := result["name"].(string); ok {
			fmt.Printf("  Name: %s\n", name)
		}
		if endpoint, ok := result["endpoint"].(string); ok {
			fmt.Printf("  Endpoint: %s\n", endpoint)
		}
		if toolsCount, ok := result["tools_count"].(float64); ok {
			fmt.Printf("  Tools available: %d\n", int(toolsCount))
			if tools, ok := result["tools"].([]string); ok && len(tools) > 0 {
				fmt.Println("  Tools:")
				for _, toolName := range tools {
					fmt.Printf("    - %s\n", toolName)
				}
			}
		} else {
			fmt.Println("  Tools available: unknown (server did not return tool list)")
		}
	} else {
		errorMsg := "Verification failed"
		if err, ok := result["error"].(string); ok {
			errorMsg = err
		}
		fmt.Printf("✗ %s\n", errorMsg)
	}

	return nil
}

// getMCPServerDetails gets the details of a specific MCP server.
func getMCPServerDetails(ctx context.Context, cmd *cli.Command) error {
	name := cmd.Args().First()
	if name == "" {
		return fmt.Errorf("usage: norman mcp get <name>")
	}

	c, err := client.GetProtocolClient()
	if err != nil {
		return fmt.Errorf("failed to create API client: %w", err)
	}

	resp, err := c.GetMCPServerDetails(ctx, name)
	if err != nil {
		return fmt.Errorf("failed to get MCP server details: %w", err)
	}

	parsed, err := protocol.ParseGetMCPServerDetailsResponse(resp)
	if err != nil {
		return fmt.Errorf("failed to parse response: %w", err)
	}

	if parsed.GetJSON200() == nil {
		body := string(parsed.GetBody())
		return fmt.Errorf("failed to get MCP server details: status %d, body: %s", resp.StatusCode, body)
	}

	details := parsed.GetJSON200()

	fmt.Printf("MCP Server Details: %s\n", *details.Name)
	fmt.Printf("  Endpoint: %s\n", *details.Endpoint)
	fmt.Printf("  Status: %s\n", *details.Status)
	fmt.Printf("  Tools available: %d\n", *details.ToolsCount)

	if details.Tools != nil && len(*details.Tools) > 0 {
		fmt.Println("  Tools:")
		for _, tool := range *details.Tools {
			toolName := "unknown"
			if tool.Name != nil {
				toolName = *tool.Name
			}

			fmt.Printf("    - %s", toolName)
			if tool.Description != nil && *tool.Description != "" {
				fmt.Printf(": %s", *tool.Description)
			}
			fmt.Println()

			if tool.Parameters != nil && len(*tool.Parameters) > 0 {
				fmt.Printf("      Parameters: %v\n", *tool.Parameters)
			}
		}
	}

	return nil
}
