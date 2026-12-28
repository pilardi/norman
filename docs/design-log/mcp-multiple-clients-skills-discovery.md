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
Full tool schemas (not just names) are now fetched and used during tool discovery. The `ListAllTools()` method in `mcp.Registry` returns cached tools with their full parameter schemas (`Parameters` field as `map[string]any`). The `buildTools` function in `pkg/agent/loop.go` dynamically injects these discovered MCP tools with their schemas into the LLM's tool definitions for the next turn, ensuring the LLM has the detailed parameter schemas for target MCP tools.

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
The tool discovery flow has been enhanced so that after `mcp_list_tools` returns the available tools, the system parses the returned tools and their schemas and dynamically injects or updates the LLM's tool definitions for the next turn. After `mcp_list_tools` returns the available tools, they are cached in the MCP clients. The `ListAllTools()` method in `mcp.Registry` retrieves these cached tools, and `buildTools` converts their parameters to LLM tool schemas (`*api.Schema`) and adds them as `llm.Tool` definitions. A new `mapToAPISchema` function handles the conversion from `map[string]any` to `*api.Schema`.

---

## Summary of Implemented Work for Progressive Disclosure

The following gaps have been addressed to support progressive disclosure for MCP tooling:

1. **Full tool schemas during discovery**: The `ListAllTools()` method in `mcp.Registry` now returns cached tools with their full parameter schemas (`Parameters` field as `map[string]any`), ensuring the LLM has detailed parameter descriptions, required fields, and data types.

2. **Dynamic MCP tool schema injection into LLM definitions**: The `buildTools` function in `pkg/agent/loop.go` dynamically injects discovered MCP tools with their schemas into the LLM's tool definitions for the next turn, rather than just returning the tools as a text result from `mcp_list_tools`.

3. **Dynamic skill discovery at task execution time**: The `resolveSkills` phase in `pkg/agent/tasks.go` dynamically queries the `MCPRegistry.ListAllSkills(ctx)` to discover available tools and skills at the start of the task execution loop, reducing reliance on the pre-run `mcp sync` command.

4. **Tool schema discovery flow integration**: `mcp_list_tools` results are now used to dynamically update the LLM's tool definitions for the next turn via the `ListAllTools()` and `buildTools` integration, with the `mapToAPISchema` function converting MCP tool parameters to LLM tool schemas.

---

## Future Enhancements / Known Gaps

The following gaps have been identified for future consideration. Note that go-mcp SDK has been upgraded to v1.9.1, which provides built-in support for many of these features:

### Gap 4: OAuth Authorization Flow & Token Refresh

**Current State:**
Norman's `norman mcp add` command only accepts static authentication credentials:
- `--auth-type bearer --bearer-token <token>`
- `--auth-type api_key --api-key-header <header> --api-key-value <value>`
- `--auth-type tls_client_cert --tls-cert <cert> --tls-key <key>`

There is no support for OAuth authorization flows (e.g., device code flow or browser-based authorization code flow) and no automatic token refresh mechanism. If an OAuth access token expires, Norman has no way to refresh it and will fail with authentication errors.

**go-mcp v1.9.1 Capabilities:**
The go-mcp SDK v1.9.1 introduces `StreamableClientTransport.OAuthHandler` field and the `auth.OAuthHandler` interface:
- `TokenSource(context.Context) (oauth2.TokenSource, error)` - returns token source for outgoing requests
- `Authorize(context.Context, *http.Request, *http.Response) error` - called on 401/403 to perform OAuth flow
- `auth.AuthorizationCodeHandler` - implementation using authorization code flow with:
  - `RequestRefreshToken bool` - for refresh token support
  - `AuthorizationCodeFetcher` - for interactive authorization flow
  - `DynamicClientRegistrationConfig`, `PreregisteredClient`, `ClientIDMetadataDocumentConfig` - for client registration

**Implementation Plan:**
1. Update `pkg/mcp/client.go` to support `OAuthHandler` for `StreamableClientTransport`:
   - Add support for passing `auth.OAuthHandler` during transport creation
   - Create a factory function to create `auth.AuthorizationCodeHandler` with the necessary configuration

2. Update `cmd/norman-server/mcp.go` and `cmd/norman/mcp.go` to support OAuth authorization:
   - Add `--auth-type oauth` to the `norman mcp add` command
   - Add `norman mcp authorize <server-name>` command to initiate OAuth flow

3. Implement secure storage for OAuth tokens:
   - Store OAuth refresh tokens in the Norman credentials store or configuration

---

### Gap 5: MCP Transport Compatibility (SSE vs stdio vs HTTP/Streaming)

**Current State:**
Norman's MCP client (`pkg/mcp/client.go`) is currently hardcoded to use `mcp.SSEClientTransport`. The `norman mcp add <name> --endpoint <url>` command assumes the `<url>` is an SSE endpoint. It does not support `stdio` transport or HTTP streaming transport, which is commonly used for local CLI-based MCP servers (e.g., `treg mcp` or `npx @modelcontextprotocol/server-filesystem`).

**go-mcp v1.9.1 Capabilities:**
The go-mcp SDK v1.9.1 introduces multiple transport types:
- `SSEClientTransport` - for SSE transport (2024-11-05 spec)
- `StreamableClientTransport` - for HTTP streaming transport (2025-03-26 spec) - **supports OAuth via `OAuthHandler`**
- `StdioTransport` / `CommandTransport` - for stdio/command-based transports

**Implementation Plan:**
1. Update `pkg/mcp/client.go` to support multiple transport types:
   - Add `transportType` field to the `Client` struct (`sse`, `streamable`, `stdio`, `command`)
   - Update `Connect()` method to select the appropriate transport:
     - For `sse`: use `mcp.SSEClientTransport`
     - For `streamable`: use `mcp.StreamableClientTransport` (supports OAuth via `OAuthHandler`)
     - For `stdio`/`command`: use `mcp.StdioTransport` or `mcp.CommandTransport`

2. Update `cmd/norman-server/mcp.go` and `cmd/norman/mcp.go`:
   - Add `--transport-type` flag to the `norman mcp add` command (values: `sse`, `streamable`, `stdio`, `command`)
   - For `stdio`/`command` transports, add `--command` flag to specify the MCP server command

3. Implement process management for `stdio`/`command` transports:
   - Start the MCP server process, keep it alive for the duration of the session
   - Gracefully terminate it when the MCP server is removed or the server shuts down

---

## Principles Alignment

- **Simplicity**: The registry pattern is a simple, scalable solution that avoids monolithic changes. It routes tool calls to the correct MCP client based on a key.
- **Modularity**: The registry is isolated in `pkg/mcp/registry.go`, and the agent loop uses it via a clean interface (`MCPRegistry()`).
- **No Hacky Solutions**: The multi-endpoint parameter was previously ignored; this implementation properly addresses it with a clear key-resolution strategy.
- **Scalability**: The registry pattern scales gracefully as more skills with MCP endpoints are added, without requiring changes to the agent loop's core logic.
