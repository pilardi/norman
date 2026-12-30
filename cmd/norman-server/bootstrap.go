// Package main implements the Norman Agent Server — a single long-running process
// exposing HTTP API + WebSocket events via Echo.
package main

import (
	"context"
	"crypto/tls"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	v1 "github.com/NVIDIA/OpenShell/sdk/go/openshell/v1"
	"github.com/google/uuid"
	mcp_sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/norman/norman/pkg/agent"
	"github.com/norman/norman/pkg/config"
	"github.com/norman/norman/pkg/env"
	"github.com/norman/norman/pkg/llm"
	"github.com/norman/norman/pkg/logging"
	"github.com/norman/norman/pkg/mcp"
	"github.com/norman/norman/pkg/memory"
	"github.com/norman/norman/pkg/notify"
	"github.com/norman/norman/pkg/protocol"
	"github.com/norman/norman/pkg/scheduler"
	"github.com/norman/norman/pkg/skills"
)

// bootstrap initializes all server dependencies and returns the fully-configured
// server struct ready for route registration.
func bootstrap(logLevel string, logJSON bool, selectedProvider string) *server {
	cfg, err := config.LoadDefault()
	if err != nil {
		logging.Error(context.Background(), "failed to load config: %v", err)
		os.Exit(1)
	}

	// Apply CLI flags (passed from main).
	if logLevel != "" {
		cfg.System.Logging.Level = logLevel
	}
	if logJSON {
		cfg.System.Logging.JSON = logJSON
	}

	// Create LLM client — provider resolution is handled internally by the factory.
	// If no provider is configured, create an empty adapter that will fail any LLM call.
	// We don't want shortcuts or fallbacks to a default client; the server must simply
	// fail if the provider is not defined, but the server itself should be able to start
	// so configuration can be performed.
	llmClient, providerName, err := llm.NewProviderFromConfig(cfg.System, selectedProvider)
	if err != nil {
		logging.Warn(context.Background(), "warning: %v; using empty LLM adapter that will fail any LLM call", err)
		llmClient = llm.NewClientAdapter(llm.NewNoProviderLLM())
	}

	// Initialize memory store — path derived from environment, not hardcoded.
	// The server communicates with the environment via OpenShell; the store
	// location is now configurable and can be passed in or auto-detected.
	storeDir := os.Getenv("NORMAN_STORE_DIR")
	if storeDir == "" {
		storeDir = filepath.Join(cfg.System.BaseDirPath(), "store") // fallback for local dev
	}
	store, err := memory.NewStore(storeDir)
	if err != nil {
		logging.Error(context.Background(), "failed to init memory store: %v", err)
		os.Exit(1)
	}

	// Discover skills: built-in + external discovery paths.
	var allPaths []string
	for _, name := range cfg.System.Skills.BuiltInSkills {
		allPaths = append(allPaths, "builtin://"+name)
	}
	allPaths = append(allPaths, cfg.System.Skills.DiscoveryPaths...)
	skillsResult, err := skills.Discover(allPaths)
	if err != nil {
		logging.Warn(context.Background(), "warning: skill discovery failed: %v (continuing without skills)", err)
	}

	// Build registry map
	registry := make(map[string]skills.SkillEntry)
	for _, entry := range skillsResult.Skills {
		registry[entry.Name] = entry
	}

	// Initialize activator
	activator := skills.NewActivator(registry, cfg.System.Skills.MaxActive)

	// Initialize WebSocket hub
	wsHub := NewWSHub()
	go wsHub.Run()

	// Extract server address from config (used for listen only).
	_ = cfg.System.ServerPort // port is used in main.go after bootstrap returns
	_ = cfg.System.Host       // host is used in main.go after bootstrap returns

	// Resolve OpenShell gateway address: env var > metadata.json.
	openShellAddr := cfg.System.OpenShell.Address
	if openShellAddr == "" {
		openShellAddr = env.ResolveGatewayAddress()
	}

	// Load mTLS certificates from the same gateway directory as metadata.json.
	metadataPath := filepath.Join(os.ExpandEnv("$HOME"), ".config", "openshell", "gateways", "openshell")
	tlsConfig := env.ResolveMTLSConfig(metadataPath)

	// Create real OpenShell SDK client with TLS config if available.
	// If the client fails to connect, the server refuses to start (no fake fallback).
	openShellClient, err := env.NewClientWithTLS(openShellAddr, tlsConfig)
	if err != nil {
		logging.Error(context.Background(), "[server] FATAL: OpenShell gateway connection failed at %s: %v\nServer refusing to start.", openShellAddr, err)
		os.Exit(1)
	}

	// Create workspace manager — handles sandbox creation with context file
	// injection, and workspace-scoped file transfer (PullFileFromSandbox /
	// PushFileToSandbox) via the Workspace interface.
	serverURL := cfg.System.ServerURL
	if serverURL == "" {
		serverURL = fmt.Sprintf("http://%s:%d", cfg.System.Host, cfg.System.ServerPort)
	}
	wsManager := env.NewWorkspaceManager(openShellClient, serverURL)

	// Initialize raw sources store for environment snapshots (context injection).
	rawSourcesDir := os.Getenv("NORMAN_RAW_SOURCES_DIR")
	if rawSourcesDir == "" {
		rawSourcesDir = filepath.Join(cfg.System.BaseDirPath(), "raw_sources") // fallback for local dev
	}
	rawSources, err := memory.NewRawSources(rawSourcesDir)
	if err != nil {
		logging.Error(context.Background(), "failed to init raw sources store: %v", err)
		os.Exit(1)
	}

	// Create agent loop with workspace abstraction.
	loop := agent.New(cfg, store, rawSources, activator, wsHub, wsManager)

	// Wire LLM client into the agent loop.
	if llmClient != nil {
		loop = loop.WithLLMClient(llmClient)
	}

	// Inject immutable facts (identity, origin, capabilities) as system prompt.
	loop = loop.WithSystemPrompt(agent.ParseFacts().AsSystemPrompt())

	// Initialize MCP clients for skills with MCP endpoints
	if skillsResult != nil {
		for _, skillEntry := range skillsResult.Skills {
			if skillEntry.MCPEndpoint != "" {
				logging.Info(context.Background(), "initializing MCP client for skill %s with endpoint: %s", skillEntry.Name, skillEntry.MCPEndpoint)
				impl := &mcp_sdk.Implementation{Name: "norman-agent", Version: "v1.0.0"}
				mcpClient := mcp.NewClient(impl, skillEntry.MCPEndpoint, nil, mcp.TransportSSE, "", nil)

				// Connect MCP client
				connCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)

				if err := mcpClient.Connect(connCtx); err != nil {
					logging.Warn(context.Background(), "warning: MCP client connection failed for skill %s: %v (MCP tools for this skill will not be available)", skillEntry.Name, err)
				} else {
					loop.MCPRegistry().AddClient(skillEntry.Name, mcpClient)
					logging.Info(context.Background(), "MCP client connected successfully for skill %s to %s", skillEntry.Name, skillEntry.MCPEndpoint)
				}
				cancel()
			}
		}
	}

	// Initialize MCP clients from config
	for _, mcpServer := range cfg.System.MCP.Servers {
		if mcpServer.Endpoint == "" {
			continue
		}
		logging.Info(context.Background(), "initializing MCP client for server %s with endpoint: %s", mcpServer.Name, mcpServer.Endpoint)
		impl := &mcp_sdk.Implementation{Name: "norman-agent", Version: "v1.0.0"}

		// Determine transport type
		transportType := mcp.TransportSSE
		if mcpServer.TransportType != "" {
			transportType = mcp.TransportType(mcpServer.TransportType)
		} else {
			// Infer transport type from endpoint URL
			if strings.Contains(mcpServer.Endpoint, "/sse") {
				transportType = mcp.TransportSSE
			} else if strings.Contains(mcpServer.Endpoint, "/mcp") || strings.HasSuffix(mcpServer.Endpoint, "/mcp") {
				transportType = mcp.TransportStreamable
			}
		}

		// Create base HTTP client with custom transport if authentication is provided
		var httpClient *http.Client
		baseTransport := &http.Transport{
			TLSClientConfig: &tls.Config{},
		}

		if mcpServer.AuthType == "bearer" && mcpServer.BearerToken != "" {
			customTransport := &authTransport{
				base:      baseTransport,
				authType:  "Bearer",
				authValue: mcpServer.BearerToken,
			}
			httpClient = &http.Client{
				Transport: customTransport,
			}
		} else if mcpServer.AuthType == "api_key" && mcpServer.APIKeyValue != "" {
			headerName := mcpServer.APIKeyHeader
			if headerName == "" {
				headerName = "X-API-Key"
			}
			customTransport := &authTransport{
				base:       baseTransport,
				authType:   "header",
				authHeader: headerName,
				authValue:  mcpServer.APIKeyValue,
			}
			httpClient = &http.Client{
				Transport: customTransport,
			}
		} else if mcpServer.AuthType == "tls_client_cert" && mcpServer.TLSCert != "" && mcpServer.TLSKey != "" {
			// Parse TLS cert and key
			cert, err := tls.X509KeyPair([]byte(mcpServer.TLSCert), []byte(mcpServer.TLSKey))
			if err != nil {
				logging.Warn(context.Background(), "warning: failed to parse TLS cert/key for server %s: %v (MCP tools for this server will not be available)", mcpServer.Name, err)
				continue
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

		// Build OAuth config if OAuth app is specified
		var oauthConfig *mcp.OAuthConfig
		if mcpServer.AuthType == "oauth" && mcpServer.OAuthAppName != "" {
			// Get OAuth app from registry (will be populated after OAuth apps are loaded)
			// For now, we'll skip OAuth-configured MCP servers until OAuth apps are loaded
			logging.Warn(context.Background(), "warning: MCP server %s requires OAuth app '%s' but OAuth apps are not yet loaded", mcpServer.Name, mcpServer.OAuthAppName)
			// We'll handle OAuth-configured MCP servers after OAuth apps are loaded
			continue
		}

		mcpClient := mcp.NewClient(impl, mcpServer.Endpoint, httpClient, transportType, mcpServer.Command, oauthConfig)

		// Connect MCP client
		connCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)

		if err := mcpClient.Connect(connCtx); err != nil {
			logging.Warn(context.Background(), "warning: MCP client connection failed for server %s: %v (MCP tools for this server will not be available)", mcpServer.Name, err)
		} else {
			loop.MCPRegistry().AddClient(mcpServer.Name, mcpClient)
			logging.Info(context.Background(), "MCP client connected successfully for server %s to %s", mcpServer.Name, mcpServer.Endpoint)

			// Pre-discover and cache tools from the MCP server to avoid wasted server cycles
			toolsCtx, toolsCancel := context.WithTimeout(context.Background(), 10*time.Second)
			if tools, err := mcpClient.ListTools(toolsCtx); err != nil {
				logging.Warn(context.Background(), "warning: failed to pre-discover tools for server %s: %v", mcpServer.Name, err)
			} else {
				logging.Info(context.Background(), "pre-discovered %d tools for server %s", len(tools), mcpServer.Name)
			}
			toolsCancel()
		}
		cancel()
	}

	// Initialize logger based on config
	loggingLevel := logging.LevelInfo
	if cfg.System.Logging.Level != "" {
		loggingLevel = logging.LevelFromString(cfg.System.Logging.Level)
	}

	logging.Init(loggingLevel, cfg.System.Logging.JSON)

	// Enable debug message logging if debug level is set.
	isDebug := loggingLevel == logging.LevelDebug
	if isDebug {
		loop = loop.WithDebug(true)
	}

	// Initialize notification notifier from config
	notifier := notify.New(wsHub, cfg.System.Notify.BellEnabled, cfg.System.Notify.SlackWebhook, cfg.System.Notify.RateLimitPerMin)

	// Initialize scheduler and wire results into loop's notification path
	resultsCh := make(chan scheduler.TaskResult, 100) // buffered to avoid blocking
	sched := scheduler.NewScheduler(resultsCh)

	// Wire OpenShell Exec() into the scheduler's runCommand adapter
	sched.WithRunCommand(func(ctx context.Context, provider, workspace string, cmd []string) (*v1.ExecResult, error) {
		return openShellClient.RunCommand(ctx, provider, workspace, cmd)
	})

	// Wire OutputHandler to push WS events for real-time progress updates.
	sched.WithOutputHandler(func(result string, err error) {
		msg := result
		if err != nil {
			msg = fmt.Sprintf("Task completed with error: %v", err)
		}
		wsHub.BroadcastEvent(protocol.WebSocketEvent{
			Event:   protocol.TaskProgress,
			Message: strPtr(msg),
		})
	})

	loop = loop.WithNotifier(notifier).WithResultsChannel(resultsCh)

	// Build server with all dependencies
	registryPath := filepath.Join(cfg.System.BaseDirPath(), "skills_registry.json")
	reg := skills.NewRegistry(registryPath)

	srv := &server{
		cfg:              cfg,
		store:            store,
		rawSources:       rawSources,
		activator:        activator,
		loop:             loop,
		wsHub:            wsHub,
		notifier:         notifier,
		scheduler:        sched,
		registry:         reg,
		workspaceManager: wsManager,
		workspaces:       make(map[string]*protocol.Workspace),
		startTime:        time.Now(),
		oauthAppRegistry: NewOAuthAppRegistry(),
	}

	// Seed registry from activator's current entries (host-installed skills)
	for name, entry := range activator.Registry() {
		_ = reg.Register(name, skills.RegistryEntry{
			SourceURL:             entry.SourceURL,
			Version:               entry.Version,
			Description:           entry.Description,
			InstalledInWorkspaces: []string{},
		})
	}

	// Load persisted OAuth apps from config into the OAuth app registry
	for _, oauthAppConfig := range cfg.System.OAuth.Apps {
		app := &OAuthApp{
			Name:         oauthAppConfig.Name,
			ClientID:     oauthAppConfig.ClientID,
			Issuer:       oauthAppConfig.Issuer,
			ClientSecret: oauthAppConfig.ClientSecret,
		}

		if oauthAppConfig.RedirectURL != nil {
			app.RedirectURL = oauthAppConfig.RedirectURL
		}
		if oauthAppConfig.RequestRefresh != nil {
			app.RequestRefresh = oauthAppConfig.RequestRefresh
		}
		if oauthAppConfig.Scopes != nil {
			app.Scopes = oauthAppConfig.Scopes
		}
		if oauthAppConfig.PrivateKey != nil {
			app.PrivateKey = oauthAppConfig.PrivateKey
		}
		if oauthAppConfig.PrivateKeyID != nil {
			app.PrivateKeyID = oauthAppConfig.PrivateKeyID
		}

		if err := srv.oauthAppRegistry.Add(app); err != nil {
			logging.Warn(context.Background(), "warning: failed to add OAuth app to registry: %v", err)
		} else {
			logging.Info(context.Background(), "loaded OAuth app from config: %s", oauthAppConfig.Name)
		}
	}

	// Re-initialize MCP clients that require OAuth apps (now that OAuth apps are loaded)
	for _, mcpServer := range cfg.System.MCP.Servers {
		if mcpServer.Endpoint == "" {
			continue
		}
		if mcpServer.AuthType == "oauth" && mcpServer.OAuthAppName != "" {
			// Check if OAuth app exists in registry
			_, exists := srv.oauthAppRegistry.Get(mcpServer.OAuthAppName)
			if !exists {
				logging.Warn(context.Background(), "warning: MCP server %s requires OAuth app '%s' which is not configured", mcpServer.Name, mcpServer.OAuthAppName)
				continue
			}

			logging.Info(context.Background(), "initializing OAuth-configured MCP client for server %s with endpoint: %s", mcpServer.Name, mcpServer.Endpoint)
			impl := &mcp_sdk.Implementation{Name: "norman-agent", Version: "v1.0.0"}

			// Determine transport type
			transportType := mcp.TransportSSE
			if mcpServer.TransportType != "" {
				transportType = mcp.TransportType(mcpServer.TransportType)
			} else {
				// Infer transport type from endpoint URL
				if strings.Contains(mcpServer.Endpoint, "/sse") {
					transportType = mcp.TransportSSE
				} else if strings.Contains(mcpServer.Endpoint, "/mcp") || strings.HasSuffix(mcpServer.Endpoint, "/mcp") {
					transportType = mcp.TransportStreamable
				}
			}

			// Build OAuth config
			app, _ := srv.oauthAppRegistry.Get(mcpServer.OAuthAppName)
			oauthConfig := &mcp.OAuthConfig{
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

			// Create HTTP client with no custom auth transport for OAuth apps
			httpClient := &http.Client{
				Transport: &http.Transport{
					TLSClientConfig: &tls.Config{},
				},
			}

			mcpClient := mcp.NewClient(impl, mcpServer.Endpoint, httpClient, transportType, mcpServer.Command, oauthConfig)

			// Connect MCP client
			connCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)

			if err := mcpClient.Connect(connCtx); err != nil {
				logging.Warn(context.Background(), "warning: OAuth-configured MCP client connection failed for server %s: %v (MCP tools for this server will not be available)", mcpServer.Name, err)
			} else {
				loop.MCPRegistry().AddClient(mcpServer.Name, mcpClient)
				logging.Info(context.Background(), "OAuth-configured MCP client connected successfully for server %s to %s", mcpServer.Name, mcpServer.Endpoint)

				// Pre-discover and cache tools from the MCP server to avoid wasted server cycles
				toolsCtx, toolsCancel := context.WithTimeout(context.Background(), 10*time.Second)
				if tools, err := mcpClient.ListTools(toolsCtx); err != nil {
					logging.Warn(context.Background(), "warning: failed to pre-discover tools for OAuth-configured server %s: %v", mcpServer.Name, err)
				} else {
					logging.Info(context.Background(), "pre-discovered %d tools for OAuth-configured server %s", len(tools), mcpServer.Name)
				}
				toolsCancel()
			}
			cancel()
		}
	}

	// Append MCP servers summary to the system prompt to provide the LLM with a complete list of available MCP servers and their tools.
	srv.loop = srv.loop.WithMCPServersSummary()

	// Store resolved provider name for startup diagnostics.
	srv.providerName = providerName

	// Load persisted workspaces from disk on startup
	if loaded, err := store.ListWorkspaces(); err != nil {
		logging.Error(context.Background(), "server: failed to load workspaces from disk: %v", err)
	} else {
		for _, wsMap := range loaded {
			if name, ok := wsMap["name"].(string); ok {
				ws := &protocol.Workspace{
					Id:     nil,
					Name:   strPtr(name),
					Path:   strPtr(wsMap["path"].(string)),
					Status: (*protocol.WorkspaceStatus)(strPtr(wsMap["status"].(string))),
				}
				if idStr, ok := wsMap["id"].(string); ok {
					id, err := uuid.Parse(idStr)
					if err == nil {
						ws.Id = &id
					}
				}
				if purpose, ok := wsMap["purpose"].(string); ok {
					ws.Purpose = strPtr(purpose)
				}
				if scope, ok := wsMap["scope"].([]interface{}); ok {
					strSlice := make([]string, len(scope))
					for i, v := range scope {
						if s, ok := v.(string); ok {
							strSlice[i] = s
						}
					}
					ws.Scope = &strSlice
				}
				if tags, ok := wsMap["tags"].([]interface{}); ok {
					strSlice := make([]string, len(tags))
					for i, v := range tags {
						if s, ok := v.(string); ok {
							strSlice[i] = s
						}
					}
					ws.Tags = &strSlice
				}
				if createdAtStr, ok := wsMap["created_at"].(string); ok {
					if createdAt, err := time.Parse(time.RFC3339, createdAtStr); err == nil {
						ws.CreatedAt = &createdAt
					}
				}
				if updatedAtStr, ok := wsMap["updated_at"].(string); ok {
					if updatedAt, err := time.Parse(time.RFC3339, updatedAtStr); err == nil {
						ws.UpdatedAt = &updatedAt
					}
				}
				srv.workspaces[name] = ws
			}
		}
		logging.Info(context.Background(), "server: loaded persisted workspaces from disk", slog.Int("count", len(srv.workspaces)))
	}

	// Load persisted scheduled tasks into the scheduler on startup.
	if scheduled, err := store.LoadScheduledTasks(); err != nil {
		logging.Error(context.Background(), "scheduler: failed to load scheduled tasks from disk", slog.Any("error", err))
	} else if scheduled != nil {
		for _, entryMap := range scheduled {
			entry, ok := entryMap.(map[string]interface{})
			if !ok {
				continue
			}
			name, _ := entry["name"].(string)
			schedule, _ := entry["schedule"].(string)
			command, _ := entry["command"].(string)
			active, _ := entry["active"].(bool)
			entryID, _ := entry["id"].(string)

			if entryID == "" || name == "" {
				continue
			}

			schedEntry := scheduler.TaskEntry{
				ID:       entryID,
				Name:     name,
				Schedule: schedule,
				Command:  command,
				State:    stateToSchedulerState(active),
			}
			if err := sched.Add(schedEntry); err != nil {
				logging.Error(context.Background(), "scheduler: failed to add task %s: %v", entryID[:8], err)
			}
		}
		logging.Info(context.Background(), "scheduler: loaded %d persisted scheduled tasks from disk", len(scheduled))
	}

	return srv
}

// stateToSchedulerState converts a legacy bool active flag to SchedulerTaskState.
func stateToSchedulerState(active bool) scheduler.SchedulerTaskState {
	if active {
		return scheduler.TaskScheduled
	}
	return scheduler.TaskCompleted
}
