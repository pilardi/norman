---
title: "Multiple MCP Clients & Skills Discovery from MCP Endpoints"
type: assessment
status: proposed
date: 2026-12-26
author: Pablo (via goose)
related: [workspaces-skills-memory-system.md, llm-api-tooling-integration.md]
---

# Multiple MCP Clients & Skills Discovery from MCP Endpoints

## Overview
This document proposes a solution to support multiple MCP (Model Context Protocol) clients in Norman, enabling skills with different MCP endpoints to expose their tools concurrently. It also evaluates the feasibility of pulling skills directly from an MCP endpoint, based on the MCP Skills extension specification.

---

## Current State & Limitations

### 1. Single MCP Client in Agent Loop
Currently, the agent loop (`pkg/agent/loop.go`) has a single `mcpClient *mcp.Client` field, injected via the `WithMCPClient(c *mcp.Client)` method. The `mcp_list_tools` and `mcp_call` tools are only exposed to the LLM if `l.mcpClient != nil`.

### 2. MCP Endpoints in Skill Manifests Are Not Wired
Skills can declare `mcp_endpoint` and `mcp_capabilities` in their manifests (see `pkg/skills/discover.go`'s `Entry.MCPEndpoint` and `Entry.MCPCapabilities`). However, the bootstrap process (`cmd/norman-server/bootstrap.go`) does not create or connect `mcp.Client` instances from these skill configurations. The `mcpClient` field in the loop remains `nil` by default.

### 3. Multi-Endpoint Parameter Is Unused
The `mcp_list_tools` tool schema includes an `endpoint` parameter for "multi-endpoint scenarios", but the handler code explicitly ignores it:
```go
// Optional endpoint override (for multi-endpoint scenarios).
// Currently unused in the MVP; kept for schema completeness.
_ = args["endpoint"] // endpoint override (unused in MVP)
```

### 4. No MCP Server Configuration in Config
The configuration structure (`pkg/config/config.go` and `config_defaults.yaml`) has a `SkillsConfig` with `builtin_skills` and `discovery_paths`, but there is no configuration section for standalone MCP servers or an `mcp_servers` array.

---

## Proposal: MCP Client Registry Pattern

To scale gracefully with multiple skills—each potentially having its own MCP endpoint—we should replace the single `mcpClient` in the agent loop with an **MCP Client Registry**. This registry will manage multiple `mcp.Client` instances, keyed by a unique identifier (e.g., skill name or endpoint URI).

### 1. Create an MCP Client Registry (`pkg/mcp/registry.go`)

This registry will handle the lifecycle and routing of multiple MCP clients:

```go
// pkg/mcp/registry.go
package mcp

import (
	"sync"
)

// Registry manages multiple MCP clients, keyed by a unique identifier (e.g., skill name or endpoint).
type Registry struct {
	mu      sync.RWMutex
	clients map[string]*Client
}

func NewRegistry() *Registry {
	return &Registry{
		clients: make(map[string]*Client),
	}
}

// AddClient adds or updates an MCP client for a given key.
func (r *Registry) AddClient(key string, client *Client) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.clients[key] = client
}

// RemoveClient removes an MCP client.
func (r *Registry) RemoveClient(key string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.clients, key)
}

// GetClient returns the MCP client for a given key.
func (r *Registry) GetClient(key string) *Client {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.clients[key]
}

// Keys returns all registered client keys.
func (r *Registry) Keys() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	keys := make([]string, 0, len(r.clients))
	for k := range r.clients {
		keys = append(keys, k)
	}
	return keys
}
```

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
```go
// handleMCPListTools lists available tools from the connected MCP server.
func (l *Loop) handleMCPListTools(ctx context.Context, sessionId string, argsRaw string) (string, int, error) {
	var args map[string]interface{}
	if err := json.Unmarshal([]byte(argsRaw), &args); err != nil {
		return formatToolResult("error", "", fmt.Errorf("parse mcp_list_tools args: %w", err).Error()), 1, fmt.Errorf("parse mcp_list_tools args: %w", err)
	}

	// Determine which MCP server to query
	var key string
	if endpoint, ok := args["endpoint"].(string); ok && endpoint != "" {
		key = endpoint
	} else if serverName, ok := args["server_name"].(string); ok && serverName != "" {
		key = serverName
	} else {
		// Fallback: if no key provided, and we have exactly one client, use it.
		if l.mcpRegistry != nil {
			clients := l.mcpRegistry.Keys()
			if len(clients) == 1 {
				key = clients[0]
			} else if len(clients) > 1 {
				return formatToolResult("error", "", "mcp_list_tools: Multiple MCP servers configured. Please specify 'server_name' or 'endpoint'."), 1, fmt.Errorf("multiple MCP servers configured")
			}
		}
	}

	if l.mcpRegistry == nil {
		return formatToolResult("error", "", "mcp_list_tools: No MCP clients configured"), 1, fmt.Errorf("mcp_list_tools: No MCP clients configured")
	}

	client := l.mcpRegistry.GetClient(key)
	if client == nil {
		return formatToolResult("error", "", fmt.Errorf("mcp_list_tools: MCP client not found for key %s", key).Error()), 1, fmt.Errorf("mcp_list_tools: MCP client not found for key %s", key)
	}

	tools, err := client.ListTools(ctx)
	if err != nil {
		return formatToolResult("error", "", fmt.Errorf("mcp_list_tools: %w", err).Error()), 1, err
	}

	// Format as JSON for structured return.
	result, _ := json.Marshal(tools)
	return formatToolResult("success", string(result), ""), 0, nil
}
```

**Update `handleMCPCall`:**
Apply the same `key` resolution logic at the top of `handleMCPCall`, then retrieve the client via `l.mcpRegistry.GetClient(key)` and call `client.CallTool(ctx, name, toolArgs)`.

### 4. Wire MCP Clients from Skills in Bootstrap/Activation

In the bootstrap process or skill activation lifecycle, when a skill is discovered or activated and has an `MCPEndpoint` (from `pkg/skills/discover.go`'s `Entry.MCPEndpoint`):

1. Create an `mcp.Client`: `client := mcp.NewClient(impl, skill.MCPEndpoint)`
2. Connect it: `client.Connect(ctx)`
3. Add it to the registry: `loop.MCPRegistry().AddClient(skill.Name, client)` (or use `skill.MCPEndpoint` as the key).

This ensures that each skill with its own MCP endpoint gets its own client, and the system scales gracefully as more skills with MCP endpoints are added.

---

## Evaluation: Pulling Skills Directly from an MCP Endpoint

Reference: `https://modelcontextprotocol.io/extensions/skills/overview`

In the MCP ecosystem, "Skills" are an emerging standard for packaging and discovering capabilities (tools, resources, prompts) as first-class entities. An MCP server that supports the **Skills extension** typically exposes:

- A `skills/list` (or namespaced `mcp/skills/list`) method to return available skills with metadata (name, version, description, tools, resources, prompts).
- A `skills/get` (or `mcp/skills/get`) method to retrieve the detailed definition of a specific skill.

### Can Norman pull skills directly from an MCP endpoint?

Conceptually, **yes**—if the MCP endpoint supports the MCP Skills extension. To make this work, Norman would need to:

1. **Verify MCP SDK Support**: Check if the `github.com/modelcontextprotocol/go-sdk/mcp` SDK supports `ListSkills`/`GetSkill` methods on the `ClientSession`, or if skills are exposed via a namespaced tool (e.g., a tool named `mcp_skills_list`). Currently, `pkg/mcp/client.go` only implements `ListTools`, `CallTool`, `ListResources`, `ReadResource`, `ListPrompts`, and `GetPrompt`. If the SDK doesn't have a native `ListSkills` method, you would need to send a custom MCP request or treat skills as a specific namespace of tools/resources.

2. **Create a Skills Fetcher**: Update the `mcp.Client` or create a `SkillsClient` that calls the MCP server's skills listing API, parses the returned skill metadata (tools, resources, prompts), and maps them to Norman's internal `skills.Entry` structure.

3. **Integrate into the Skill Registry**: Once fetched, the remote skill definitions could be treated as "remote skills" in Norman's skill registry, allowing the agent to discover and invoke their tools/resources just like local skills.

### Current State

As of the current Norman architecture and the MCP Go SDK, skill discovery from a remote MCP endpoint is **not yet implemented**. The immediate and most practical step is to implement the **MCP Client Registry** (Part 1) so that skills with `MCPEndpoint` configurations can expose their tools via `mcp_list_tools` and `mcp_call` with the `server_name` or `endpoint` parameter. Once that is in place, extending the `mcp.Client` to support the `skills/list` API (if the MCP server provides it) would be the natural next step to enable pulling skills directly from MCP endpoints.

---

## Implementation Phases

### Phase 1: MCP Client Registry
- [ ] Create `pkg/mcp/registry.go` with `Registry`, `AddClient`, `RemoveClient`, `GetClient`, `Keys` methods.
- [ ] Update `Loop` struct in `pkg/agent/loop.go` to replace `mcpClient *mcp.Client` with `mcpRegistry *mcp.Registry`.
- [ ] Add `MCPRegistry()` method to `Loop` for lazy initialization.

### Phase 2: Update MCP Tool Handlers
- [ ] Update `InputSchema` for `mcp_list_tools` and `mcp_call` to include `server_name` and `endpoint` parameters.
- [ ] Update `handleMCPListTools` in `pkg/agent/tools.go` to resolve the MCP client key and route to the correct client in the registry.
- [ ] Update `handleMCPCall` in `pkg/agent/tools.go` with the same key resolution logic.

### Phase 3: Wire MCP Clients from Skills
- [ ] Update the bootstrap or skill activation process to create `mcp.Client` instances for skills with `MCPEndpoint` configurations.
- [ ] Connect the clients and add them to the registry via `loop.MCPRegistry().AddClient(skill.Name, client)`.

### Phase 4: MCP Skills Extension Support (Future)
- [ ] Verify MCP SDK support for `ListSkills`/`GetSkill` or namespaced skill tools.
- [ ] Create a `SkillsClient` or update `mcp.Client` to fetch remote skill definitions.
- [ ] Integrate remote skills into Norman's skill registry.

---

## Principles Alignment

- **Simplicity**: The registry pattern is a simple, scalable solution that avoids monolithic changes. It routes tool calls to the correct MCP client based on a key.
- **Modularity**: The registry is isolated in `pkg/mcp/registry.go`, and the agent loop uses it via a clean interface (`MCPRegistry()`).
- **No Hacky Solutions**: The multi-endpoint parameter was previously ignored; this proposal properly implements it with a clear key-resolution strategy.
- **Scalability**: The registry pattern scales gracefully as more skills with MCP endpoints are added, without requiring changes to the agent loop's core logic.
