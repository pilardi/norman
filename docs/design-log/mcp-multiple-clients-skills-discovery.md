---
title: "MCP Multiple Clients & Skills Discovery - Progressive Disclosure"
type: design-log
date: 2026-12-28
related: [workspaces-skills-memory-system.md, llm-api-tooling-integration.md]
---

# MCP Multiple Clients & Skills Discovery - Progressive Disclosure Implementation

## Overview
This document captures the design, implementation, and current state of supporting multiple MCP (Model Context Protocol) clients in Norman, enabling skills with different MCP endpoints to expose their tools concurrently. It also details the progressive disclosure of MCP tools, including what has been implemented and what remains to be addressed for true progressive disclosure of MCP tools.

---

## Current State & Limitations (Initial)

### 1. Single MCP Client in Agent Loop
Initially, the agent loop (`pkg/agent/loop.go`) had a single `mcpClient *mcp.Client` field, injected via the `WithMCPClient(c *mcp.Client)` method. The `mcp_list_tools` and `mcp_call` tools were only exposed to the LLM if `l.mcpClient != nil`.

### 2. MCP Endpoints in Skill Manifests Were Not Wired
Skills can declare `mcp_endpoint` and `mcp_capabilities` in their manifests (see `pkg/skills/discover.go`'s `Entry.MCPEndpoint` and `Entry.MCPCapabilities`). However, the bootstrap process (`cmd/norman-server/bootstrap.go`) did not create or connect `mcp.Client` instances from these skill configurations. The `mcpClient` field in the loop remained `nil` by default.

### 3. Multi-Endpoint Parameter Was Unused
The `mcp_list_tools` tool schema included an `endpoint` parameter for "multi-endpoint scenarios", but the handler code explicitly ignored it.

### 4. No MCP Server Configuration in Config Initially
The configuration structure had a `SkillsConfig` with `builtin_skills` and `discovery_paths`, but there was no configuration section for standalone MCP servers or an `mcp_servers` array.

---

## Proposal: MCP Client Registry Pattern

To scale gracefully with multiple skills—each potentially having its own MCP endpoint—we replaced the single `mcpClient` in the agent loop with an **MCP Client Registry**. This registry manages multiple `mcp.Client` instances, keyed by a unique identifier (e.g., skill name or endpoint URI).

### 1. Create an MCP Client Registry (`pkg/mcp/registry.go`)

This registry handles the lifecycle and routing of multiple MCP clients:

- `Registry.AddClient(key string, client *mcp.Client)` - adds or updates an MCP client
- `Registry.RemoveClient(key string)` - removes an MCP client
- `Registry.GetClient(key string) *mcp.Client` - returns the MCP client for a given key
- `Registry.Keys() []string` - returns all registered client keys

### 2. Update the Agent Loop to Use the Registry (`pkg/agent/loop.go`)

Replace the single `mcpClient *mcp.Client` field in the `Loop` struct with `mcpRegistry *mcp.Registry`:

```go
// In the Loop struct:
mcpRegistry     *mcp.Registry          // MCP client registry for multiple MCP servers (keyed by skill name or endpoint)
```

Provide a method to access or initialize the registry:
```go
func (l *Loop) MCPRegistry() *mcp.Registry {
	if l.mcpRegistry == nil {
		l.mcpRegistry = mcp.NewRegistry()
	}
	return l.mcpRegistry
}
```

### 3. Update `mcp_list_tools` and `mcp_call` Handlers (`pkg/agent/tools.go`)

Update the handlers to accept a `server_name` or `endpoint` parameter and route to the correct MCP client in the registry.

**Update the `InputSchema` for both tools** to include:
```yaml
properties:
  server_name:
    type: string
    description: Name of the MCP server or skill to query
  endpoint:
    type: string
    description: Optional MCP server endpoint URI (fallback if server_name not provided)
```

**Update `handleMCPListTools`:**
Resolves the MCP client key and routes to the correct client in the registry.

**Update `handleMCPCall`:**
Applies the same `key` resolution logic at the top, then retrieves the client via `l.mcpRegistry.GetClient(key)` and calls `client.CallTool(ctx, name, toolArgs)`.

---

## Installing MCP Servers Without a Skills Manifest

To connect Norman to a remote MCP server without a skills manifest, the following approaches have been implemented:

### Option A: Dynamic MCP Client Registration via API ✅ IMPLEMENTED

Added a dynamic registration mechanism via REST API endpoints:
- **GET `/api/mcp/servers`**: List all registered MCP servers
- **POST `/api/mcp/servers`**: Dynamically add a new MCP server endpoint (supports authentication: none, bearer, api_key, tls_client_cert)
- **DELETE `/api/mcp/servers/:name`**: Remove an MCP server from the registry

### Option B: Configuration File for MCP Endpoints ✅ IMPLEMENTED

Added a configuration section in Norman's config file for raw MCP endpoints:

In `pkg/config/config.go`:
```go
// MCPServerConfig holds configuration for a single MCP server endpoint.
type MCPServerConfig struct {
	Name     string `yaml:"name"`     // identifier for the MCP server
	Endpoint string `yaml:"endpoint"` // MCP server SSE endpoint URL
}

// MCPConfig holds MCP server settings.
type MCPConfig struct {
	Servers []MCPServerConfig `yaml:"servers"` // list of MCP server configurations
}
```

In `pkg/config/config_defaults.yaml`:
```yaml
system:
  mcp:
    servers: []
```

During bootstrap (`cmd/norman-server/bootstrap.go`), Norman iterates over this configuration, creates `mcp.Client` instances, connects them, and adds them to the registry.

---

## Evaluation: Pulling Skills Directly from an MCP Endpoint

Reference: `https://modelcontextprotocol.io/extensions/skills/overview`

In the MCP ecosystem, "Skills" are an emerging standard for packaging and discovering capabilities (tools, resources, prompts) as first-class entities. An MCP server that supports the **Skills extension** typically exposes:
- A `skills/list` (or namespaced `mcp/skills/list`) method to return available skills with metadata.
- A `skills/get` (or `mcp/skills/get`) method to retrieve the detailed definition of a specific skill.

### Can Norman pull skills directly from an MCP endpoint?

Conceptually, **yes**—if the MCP endpoint supports the MCP Skills extension. However, as of the current Norman architecture and the MCP Go SDK v1.8.0, the `ClientSession` does **not** have native `ListSkills` or `GetSkill` methods. The available session methods are: `CallTool`, `Close`, `Complete`, `GetPrompt`, `InitializeResult`, `ListPrompts`, `ListResourceTemplates`, `ListResources`, `ListTools`, `NotifyProgress`, `Ping`, `Prompts`, `ReadResource`, `ResourceTemplates`, `Resources`, `SetLoggingLevel`, `Subscribe`, `Tools`, `Unsubscribe`, `Wait`.

### Current State: Pulling Skills from the MCP Server

According to the MCP Go SDK v1.8.0 and the MCP protocol specification, **skills are not a core part of the MCP protocol's session methods**. Skills are typically exposed in one of these ways:

### Approach 1: Skills as Tools
MCP servers often expose skills as tools with specific naming conventions:
- Tools named `skill:<skill_name>:<action>`
- Tools with `skill:` prefix or namespace
- Tools returned by `tools/list` that have skill-related metadata

You can discover skills by calling `ListTools()` and filtering tools that match skill naming conventions or have skill-related metadata.

### Approach 2: `skills/list` Tool
Some MCP servers implement a `skills:list` or `skills/list` tool as part of their tool set. You can check for this by calling `ListTools()` and looking for a tool named `skills:list`, `skills/list`, or `list_skills`.

### Approach 3: MCP Server Capabilities
Check the server's capabilities during the `Initialize` phase to see if it declares skill-related capabilities.

---

## Current State: Implemented Features

### 1. MCP Client Registry Pattern ✅ IMPLEMENTED

The system uses an **MCP Client Registry** (`pkg/mcp/registry.go`) that manages multiple `mcp.Client` instances, keyed by a unique identifier (e.g., skill name or endpoint URI).

- `Registry.AddClient(key string, client *mcp.Client)` - adds or updates an MCP client
- `Registry.RemoveClient(key string)` - removes an MCP client
- `Registry.GetClient(key string) *mcp.Client` - returns the MCP client for a given key
- `Registry.Keys() []string` - returns all registered client keys

### 2. Dynamic MCP Server Registration ✅ IMPLEMENTED

MCP servers can be registered dynamically via REST API endpoints:
- `GET /api/mcp/servers` - List all registered MCP servers
- `POST /api/mcp/servers` - Dynamically add a new MCP server endpoint (with authentication support: none, bearer, api_key, tls_client_cert)
- `DELETE /api/mcp/servers/:name` - Remove an MCP server from the registry

MCP servers can also be configured statically in the Norman config file under `system.mcp.servers`.

### 3. MCP Tool Routing via `mcp_list_tools` and `mcp_call` ✅ IMPLEMENTED

The `buildTools` function in `pkg/agent/loop.go` adds two MCP routing tools when `l.mcpRegistry != nil`:

- **`mcp_list_tools`**: Lists available tools from a connected MCP server. Accepts `server_name` or `endpoint` parameters to route to the correct MCP client.
- **`mcp_call`**: Invokes a tool on a connected MCP server by name with typed arguments. Accepts `server_name`, `endpoint`, `name`, and `arguments` parameters.

The `dispatchToolCall` function in `pkg/agent/tools.go` routes these tools to:
- `handleMCPListTools(ctx, sessionId, argsRaw)` - calls `client.ListTools(ctx)` on the MCP registry client
- `handleMCPCall(ctx, sessionId, argsRaw)` - calls `client.CallTool(ctx, name, toolArgs)` on the MCP registry client

### 4. Skills Registry MCP Skill Integration ✅ IMPLEMENTED

The skills registry (`pkg/skills/registry.go`) has been extended to support MCP skills:
- `Registry.RegisterMCPSkill(name, mcpServerKey, description, tools []string)` - registers an MCP skill
- `Registry.GetMCPSkills()` - returns all skills registered as MCP skills

The `SyncMCPSkills` handler (`cmd/norman-server/mcp.go`) syncs skills from all MCP clients to the skills registry via `POST /api/mcp/skills/sync`.

---

## Progress on Progressive Disclosure: Resolved Gaps

### Gap 1: Tool Schemas vs. Tool Names (Incomplete Tool Definitions) ✅ ADDRESSED

**Current State:** 
Initially, the `SyncMCPSkills` server handler extracted `toolNames` from `skill.Tools` (which was a `[]string`) and registered them via `s.registry.RegisterMCPSkill(skill.Name, mcpServerKey, skill.Description, toolNames)`.

The `mcp_call` tool's `arguments` parameter was defined as a generic `object`.

**Resolution:** 
Full tool schemas (not just names) are now fetched and used during tool discovery. The `ListAllTools()` method in `mcp.Registry` returns cached tools with their full parameter schemas (`Parameters` field as `map[string]any`). The `mcp_list_tools` and `mcp_call` tool schemas include instructions for the LLM to use `mcp_list_tools` with `server_name` to discover the tools for a specific MCP server, and `mcp_call` with `server_name` and `tool_name` to invoke those tools.

### Gap 2: Sync Timing vs. Dynamic Discovery (Batch vs. Progressive) ✅ IMPLEMENTED

**Current State:** 
Initially, MCP skills were synced to the skills registry via the `POST /api/mcp/skills/sync` endpoint (triggered manually or via automation). The `resolveSkills` method in `pkg/agent/tasks.go` used `l.activator.Registry()` which included MCP skills that were synced to the skills registry.

**Resolution:** 
The skill/tool discovery is now **dynamic at task execution time**. The `resolveSkills` phase in `pkg/agent/tasks.go` has been enhanced to dynamically query the `MCPRegistry.ListAllSkills(ctx)` to discover available tools and skills at the start of the task execution loop, rather than relying on a pre-run `mcp sync` command. Temporary skill entries are created for discovered MCP skills to enable keyword matching and workspace-aware activation phases.

### Gap 3: Tool Schema Discovery Flow for the LLM ✅ IMPLEMENTED

**Current State:** 
Initially, the LLM had access to `mcp_list_tools` and `mcp_call` tools. When the LLM wanted to use an MCP tool, it had to:
1. Call `mcp_list_tools` with `server_name` or `endpoint` to discover available tools and their schemas.
2. Call `mcp_call` with `server_name`, `name`, and `arguments` to invoke the tool.

**Resolution:** 
The tool discovery flow has been enhanced with progressive disclosure. Instead of dynamically injecting discovered MCP tools into the LLM's tool definitions (which caused the LLM to treat them as native tools), the system now provides a high-level list of available MCP servers with their tool counts in the system prompt via `WithMCPServersSummary()`. The LLM uses the progressive disclosure summary and the `mcp_list_tools`/`mcp_call` routing tools to discover and invoke MCP tools.

---

## Summary of Implemented Work for Progressive Disclosure & Configuration Persistence

The following gaps have been addressed to support progressive disclosure for MCP tooling and configuration persistence:

1. **Pre-discovery at startup**: The system now proactively discovers and caches all available MCP tools from all configured MCP servers at startup via `ListTools(ctx)` in `bootstrap.go`.

2. **Progressive disclosure in system prompt**: The `GetServersSummary()` method in `pkg/mcp/registry.go` and `WithMCPServersSummary()` method in `pkg/agent/loop.go` provide a high-level list of available MCP servers with their descriptions and tool counts, preventing prompt clogging.

3. **Dynamic skill discovery at task execution time**: The `resolveSkills` phase in `pkg/agent/tasks.go` dynamically queries the `MCPRegistry.ListAllSkills(ctx)` to discover available tools and skills at the start of the task execution loop, reducing reliance on the pre-run `mcp sync` command.

4. **Tool routing via `mcp_list_tools`/`mcp_call`**: The LLM is instructed by the tool schemas to use `mcp_list_tools` with `server_name` to discover tools for a specific MCP server, and `mcp_call` with `server_name` and `tool_name` to invoke those tools. Dynamic injection of discovered MCP tools into LLM's tool definitions was removed to prevent the LLM from calling them as native tools.

5. **Tool invocation ID logging**: All tool outcome logs now include the tool invocation ID (`tool_invocation_id`) for proper tracking.

6. **MCP and OAuth configuration persistence**: MCP server configurations and OAuth applications are now persisted in `config.yaml` under `system.mcp.servers` and `system.oauth.apps` sections, and are recreated on server startup via the bootstrap process.

---

## Implemented Features: OAuth & Transport Compatibility

The following features have been implemented to support OAuth authentication and multiple MCP transport types:

### 1. OAuth Authorization Flow & Token Refresh ✅ IMPLEMENTED

**Implementation:**
Norman's `norman mcp add` command and `pkg/mcp/client.go` now support OAuth authentication with two distinct flows based on the configuration:

- **Client Credentials Flow (Server-to-Server OAuth):** When `--oauth-client-id`, `--oauth-client-secret`, and `--oauth-issuer` are provided, the system uses the Client Credentials flow via `oauthex.ClientCredentials` and `clientcredentials.Config`. This flow automatically fetches and refreshes tokens without user interaction, making it suitable for headless services like `norman-server`.

- **Authorization Code Flow (CLI Interactive OAuth):** When `--oauth-client-id` is provided but `--oauth-client-secret` is not, the system uses the Authorization Code Flow with a browser + local redirect server for CLI interactive OAuth. The CLI automatically finds an available local port (using `net.Listen("tcp", "127.0.0.1:0")`) and constructs the redirect URL dynamically as `http://127.0.0.1:<port>/callback`, without requiring the user to provide `--oauth-redirect-url`. The CLI opens the browser to the authorization URL, and the local server receives the OAuth redirect callback to exchange the code for an access token (and refresh token if `--oauth-request-refresh` is provided).

**go-mcp v1.9.1 Capabilities Used:**
- `StreamableClientTransport.OAuthHandler` field and the `auth.OAuthHandler` interface
- `TokenSource(context.Context) (oauth2.TokenSource, error)` - returns token source for outgoing requests
- `Authorize(context.Context, *http.Request, *http.Response) error` - called on 401/403 to perform OAuth flow
- `auth.AuthorizationCodeHandler` - implementation using authorization code flow with:
  - `RequestRefreshToken bool` - for refresh token support
  - `AuthorizationCodeFetcher` - for interactive authorization flow
  - `PreregisteredClient` - for client credentials

**API & CLI Updates:**
- Updated `api-spec.yaml` to include OAuth fields in the `addMCPServer` endpoint request schema: `oauth_client_id`, `oauth_client_secret`, `oauth_issuer`, `oauth_redirect_url`, `oauth_request_refresh`.
- Updated `auth_type` enum to include `oauth`.
- Added CLI flags to `cmd/norman/mcp.go`: `--oauth-client-id`, `--oauth-client-secret`, `--oauth-issuer`, `--oauth-redirect-url`, `--oauth-request-refresh`.

---

### 2. MCP Transport Compatibility (SSE vs stdio vs HTTP/Streaming) ✅ IMPLEMENTED

**Implementation:**
Norman's MCP client (`pkg/mcp/client.go`) now supports multiple transport types:

- **Transport Types:** `sse`, `streamable`, `stdio`, `command`
- **Transport Selection:** The `Connect()` method in `pkg/mcp/client.go` selects the appropriate transport based on the `transportType` field:
  - For `sse`: uses `mcp.SSEClientTransport`
  - For `streamable`: uses `mcp.StreamableClientTransport` (supports OAuth via `OAuthHandler`)
  - For `stdio`/`command`: uses `mcp.StdioTransport` or `mcp.CommandTransport`

**go-mcp v1.9.1 Capabilities Used:**
- `SSEClientTransport` - for SSE transport (2024-11-05 spec)
- `StreamableClientTransport` - for HTTP streaming transport (2025-03-26 spec) - **supports OAuth via `OAuthHandler`**
- `StdioTransport` / `CommandTransport` - for stdio/command-based transports

**API & CLI Updates:**
- Updated `api-spec.yaml` to include `transport_type` and `command` fields in the `addMCPServer` endpoint request schema.
- Added `--transport-type` flag to the `norman mcp add` command (values: `sse`, `streamable`, `stdio`, `command`, default: `sse`).
- Added `--command` flag to the `norman mcp add` command to specify the MCP server command for `stdio`/`command` transports.

---

## Identified Gaps: MCP OAuth Client Credentials Guidelines

After reviewing the MCP OAuth Client Credentials documentation (https://modelcontextprotocol.io/extensions/auth/oauth-client-credentials), the following gaps were identified in the current implementation:

### 1. JWT Bearer Assertions Support (RFC 7523) ✅ IMPLEMENTED

**Current State:** The implementation now supports both the Client Secrets flow and JWT Bearer Assertions (RFC 7523) for OAuth Client Credentials. Clients can authenticate using a JWT signed with a private key instead of or alongside client secrets.

**Implementation:**
- Added `private_key` and `private_key_id` fields to the `OAuthApp` schema and `OAuthAppRequest`/`OAuthAppDetail` in `api-spec.yaml`.
- Added `PrivateKey` and `PrivateKeyID` fields to the `OAuthConfig` struct in `pkg/mcp/client.go`.
- Implemented JWT assertion generation logic using `github.com/golang-jwt/jwt/v5` to sign the JWT with RSA/ECDSA private keys.
- Updated `createClientCredentialsOAuthHandler` in `pkg/mcp/client.go` to use JWT Bearer Assertions via `EndpointParams` with `client_assertion_type=urn:ietf:params:oauth:client-assertion-type:jwt-bearer` and `client_assertion`.
- Added `--private-key` and `--private-key-id` CLI flags to the `norman oauth add` command.
- Support the `private_key_jwt` client authentication method as specified in the OAuth 2.0 Token Endpoint Authentication specification (RFC 7523).

---

### 2. Scopes Support ✅ IMPLEMENTED

**Current State:** The CLI and API now support `--oauth-scopes` to pass required scopes to the token request. OAuth providers often require specific scopes to be requested during the token exchange (e.g., `read`, `write`, or specific resource scopes).

**Implementation:**
- Added `--oauth-scopes` CLI flag to the `norman mcp add` command (comma-separated list of scopes).
- Added `OAuthScopes` field to the `AddMCPServerRequest` struct in `cmd/norman-server/mcp.go`.
- Updated `api-spec.yaml` to include the `oauth_scopes` field in the `addMCPServer` endpoint request schema.
- Updated `pkg/mcp/client.go` to parse and pass the scopes to the `clientcredentials.Config` during token request for the Client Credentials flow.

---

### 3. Capability Declaration (OAuth Client Credentials Extension) ✅ VERIFIED

**Current State:** The implementation supports OAuth Client Credentials flow and Authorization Code flow for MCP clients. The go-mcp v1.9.1 SDK and MCP OAuth Client Credentials guidelines have been reviewed to verify capability declaration and per-request `_meta` parameters.

**Verification Results:**
- **Client Capabilities:** According to the MCP OAuth Client Credentials spec, **clients do not need to declare support** for the OAuth Client Credentials extension in their client capabilities during the `initialize` request. The `ClientCapabilities` structure in the go-mcp SDK's `InitializeRequest` does not include an `OAuthClientCredentials` field, which is by design.
- **Server Capabilities:** MCP **servers** that support the OAuth Client Credentials extension MUST declare the `io.modelcontextprotocol/oauth-client-credentials` capability in their `capabilities` object in the `InitializeResult`. Norman (as the MCP client) will receive this capability declaration from the external MCP server during the `initialize` handshake.
- **go-mcp SDK OAuthHandler Handling:** The go-mcp v1.9.1 `StreamableClientTransport.OAuthHandler` and `auth.OAuthHandler` implementations handle OAuth authentication correctly at the HTTP transport layer:
  - `TokenSource(context.Context)` provides the `oauth2.TokenSource` that adds the `Authorization: Bearer <token>` header to outgoing HTTP requests.
  - `Authorize(context.Context, *http.Request, *http.Response)` is called on `401/403` responses to perform token refresh or interactive OAuth flows, and then retry the request.
- **Per-Request `_meta` Parameters:** Per-request `_meta.mcp_oauthClientCredentials` parameters are **optional** and only needed if the MCP server supports multiple OAuth client credentials and explicitly requires the client to specify the `clientId` in the request. In typical scenarios, the `Authorization` header with the access token is sufficient, as the server can extract or verify the `client_id` from the token itself or via token introspection. The go-mcp SDK handles authentication via the `Authorization` header by default, and no explicit `_meta` extension logic is required in the client initialization for standard OAuth Client Credentials flows.

---

### 4. OAuth App Management ✅ IMPLEMENTED

**Current State:** OAuth application details are now managed centrally at the Norman server level, stored separately from MCP server details. MCP servers reference these OAuth apps by name (`oauth_app_name`) instead of having inline OAuth fields.

**Implementation:**
- Added OAuth App management API endpoints:
  - `GET /api/oauth/apps` - List all OAuth applications
  - `POST /api/oauth/apps` - Add a new OAuth application
  - `GET /api/oauth/apps/{name}` - Get details of a specific OAuth application
  - `DELETE /api/oauth/apps/{name}` - Remove an OAuth application
- Added schemas: `OAuthApp`, `OAuthAppRequest`, `OAuthAppDetail` in `api-spec.yaml`
- Added `OAuthAppRegistry` in `cmd/norman-server/oauth.go` to manage OAuth apps in memory
- Updated `AddMCPServerRequest` to use `oauth_app_name` instead of inline OAuth fields (`oauth_client_id`, `oauth_client_secret`, `oauth_issuer`, etc.)
- Added CLI commands for managing OAuth apps:
  - `norman oauth list` - List all OAuth apps
  - `norman oauth add <name> --client-id <client_id> --issuer <issuer_url> [--client-secret <client_secret>] [--redirect-url <redirect_url>] [--request-refresh] [--scopes <scopes>] [--private-key <private_key_pem>] [--private-key-id <key_id>]` - Add an OAuth app (supports both Client Secrets and JWT Bearer Assertions flows)
  - `norman oauth get <name>` - Get OAuth app details
  - `norman oauth remove <name>` - Remove an OAuth app

---

## Implemented Gaps: MCP Tool Discovery & Progressive Disclosure

### Gap 4: Incomplete MCP Tool Discovery & Progressive Disclosure (Wasted Server Cycles) ✅ IMPLEMENTED

**Current State & Resolution:** 
The progressive disclosure implementation has been fully implemented to eliminate wasted server cycles and trial-and-error tool calls:

1. **Pre-discovery at startup/session start**: The system now proactively discovers and caches all available MCP tools from all configured MCP servers at startup. In `cmd/norman-server/bootstrap.go`, after `mcpClient.Connect(connCtx)` for non-OAuth and OAuth-configured MCP clients, the system calls `ListTools(ctx)` with a 10-second timeout to pre-discover and cache tools:
   ```go
   // Pre-discover and cache tools from the MCP server to avoid wasted server cycles
   toolsCtx, toolsCancel := context.WithTimeout(context.Background(), 10*time.Second)
   if tools, err := mcpClient.ListTools(toolsCtx); err != nil {
       logging.Warn(context.Background(), "warning: failed to pre-discover tools for server %s: %v", mcpServer.Name, err)
   } else {
       logging.Info(context.Background(), "pre-discovered %d tools for server %s", len(tools), mcpServer.Name)
   }
   toolsCancel()
   ```

2. **Progressive disclosure in system prompt**: Instead of clogging the prompt with all tool descriptions, the system now provides a high-level list of available MCP servers with progressive disclosure. The `GetServersSummary()` method in `pkg/mcp/registry.go` generates a markdown-formatted summary:
   ```
   ## Available MCP Servers
   
   ### MCP Server: `youtube-transcript`: Youtube Transcript (4 tools)
   ```
   The `WithMCPServersSummary()` method in `pkg/agent/loop.go` appends this summary to the system prompt, providing the LLM with a complete list of available MCP servers and their tool counts without overwhelming the prompt.

3. **Rethought `server_name`/`endpoint` parameter requirements**: The LLM is now instructed by the `mcp_list_tools` and `mcp_call` tool schemas to:
   - Use `mcp_list_tools` with `server_name` to discover the tools for a specific MCP server
   - Use `mcp_call` with `server_name` and `tool_name` to invoke those tools
   
   The dynamic injection of discovered MCP tools into the LLM's tool definitions was **removed** to prevent the LLM from calling MCP tools as native tools. The LLM must now use the progressive disclosure summary and the `mcp_list_tools`/`mcp_call` routing tools to discover and invoke MCP tools.

4. **Tool invocation ID logging**: All tool outcome logs now include the tool invocation ID (`tool_invocation_id`) for proper tracking:
   ```
   time=2026-12-30T09:50:10.524-05:00 level=INFO msg="tool executed successfully" tool_invocation_id=<id> request_id=070cbe6e session_id=a51a9263 tool_name=mcp_call
   ```

**Status:** ✅ IMPLEMENTED - Pre-discovery at startup, progressive disclosure in system prompt, and rethought tool routing parameters have been implemented to eliminate wasted server cycles and trial-and-error tool calls.

---

## Implemented Gaps: MCP and OAuth Configuration Persistence

### Gap 5: MCP and OAuth Settings Not Persisted (Lost on Server Restart) ✅ IMPLEMENTED

**Current State & Resolution:** 
- Dynamically added MCP servers (via the `POST /api/mcp/servers` API endpoint) are now persisted in the `config.yaml` file under the `system.mcp.servers` section. The `RemoveMCPServer` handler in `cmd/norman-server/mcp.go` updates the `config.yaml` file atomically:
  ```go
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
  ```

- OAuth applications are managed centrally at the Norman server level via the `OAuthAppRegistry` and are persisted in the `config.yaml` file under the `system.oauth.apps` section. MCP servers reference these OAuth apps by name (`oauth_app_name`) instead of having inline OAuth fields.

- During bootstrap (`cmd/norman-server/bootstrap.go`), Norman iterates over the `system.mcp.servers` configuration from `config.yaml`, creates `mcp.Client` instances, connects them, and adds them to the registry. It also initializes the `OAuthAppRegistry` with persisted OAuth applications.

**Status:** ✅ IMPLEMENTED - MCP server configurations and OAuth applications are now persisted in `config.yaml` and recreated on server startup via the bootstrap process.

---

## Principles Alignment

- **Simplicity**: The registry pattern is a simple, scalable solution that avoids monolithic changes. It routes tool calls to the correct MCP client based on a key.
- **Modularity**: The registry is isolated in `pkg/mcp/registry.go`, and the agent loop uses it via a clean interface (`MCPRegistry()`).
- **No Hacky Solutions**: The multi-endpoint parameter was previously ignored; this implementation properly addresses it with a clear key-resolution strategy.
- **Scalability**: The registry pattern scales gracefully as more skills with MCP endpoints are added, without requiring changes to the agent loop's core logic.
