---
title: "MCP Progressive Disclosure Gaps"
type: design-log
date: 2026-12-27
related: [mcp-multiple-clients-skills-discovery.md, workspaces-skills-memory-system.md, llm-api-tooling-integration.md]
---

# MCP Progressive Disclosure Gaps

This document captures the gaps and current state in the MCP multiple-clients skills discovery implementation, detailing what has been implemented and what remains to be addressed for true progressive disclosure of MCP tools.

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
- `POST /api/mcp/servers` - Dynamically add a new MCP server endpoint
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

## Identified Gaps for True Progressive Disclosure

### Gap 1: Tool Schemas vs. Tool Names (Incomplete Tool Definitions) ✅ ADDRESSED

**Current State:** 
In the `SyncMCPSkills` server handler, the code extracts `toolNames` from `skill.Tools` (which is a `[]string`) and registers them via `s.registry.RegisterMCPSkill(skill.Name, mcpServerKey, skill.Description, toolNames)`.

The `mcp_call` tool's `arguments` parameter in `buildTools` is defined as a generic `object`:
```go
"arguments": map[string]interface{}{
    "type":        "object",
    "description": "Typed arguments to pass to the tool (schema depends on the target tool)",
},
```

**Resolution:** 
Full tool schemas (not just names) are now fetched and used during tool discovery. The `ListAllTools()` method in `mcp.Registry` returns cached tools with their full parameter schemas (`Parameters` field as `map[string]any`). The `buildTools` function in `pkg/agent/loop.go` dynamically injects these discovered MCP tools with their schemas into the LLM's tool definitions for the next turn, ensuring the LLM has the detailed parameter schemas for target MCP tools.

### Gap 2: Sync Timing vs. Dynamic Discovery (Batch vs. Progressive) ✅ IMPLEMENTED

**Current State:** 
MCP skills can be synced to the skills registry via the `POST /api/mcp/skills/sync` endpoint (triggered manually or via automation). The `resolveSkills` method in `pkg/agent/tasks.go` uses `l.activator.Registry()` which includes MCP skills that were synced to the skills registry.

However, the primary mechanism for MCP tool discovery is through the `mcp_list_tools` and `mcp_call` tools, which are dynamically resolved at execution time via the `MCPRegistry`.

**Resolution:** 
The skill/tool discovery is now **dynamic at task execution time**. The `resolveSkills` phase in `pkg/agent/tasks.go` has been enhanced to dynamically query the `MCPRegistry.ListAllSkills(ctx)` to discover available tools and skills at the start of the task execution loop, rather than relying on a pre-run `mcp sync` command. Temporary skill entries are created for discovered MCP skills to enable keyword matching and workspace-aware activation phases.

### Gap 3: Tool Schema Discovery Flow for the LLM ✅ IMPLEMENTED

**Current State:** 
The LLM has access to `mcp_list_tools` and `mcp_call` tools. When the LLM wants to use an MCP tool, it must:
1. Call `mcp_list_tools` with `server_name` or `endpoint` to discover available tools and their schemas.
2. Call `mcp_call` with `server_name`, `name`, and `arguments` to invoke the tool.

**Resolution:** 
The tool discovery flow has been enhanced so that after `mcp_list_tools` returns the available tools, the system parses the returned tools and their schemas and dynamically injects or updates the LLM's tool definitions for the next turn. After `mcp_list_tools` returns the available tools, they are cached in the MCP clients. The `ListAllTools()` method in `mcp.Registry` retrieves these cached tools, and `buildTools` converts their parameters to LLM tool schemas (`*api.Schema`) and adds them as `llm.Tool` definitions. A new `mapToAPISchema` function handles the conversion from `map[string]any` to `*api.Schema`.

---

## Summary of Implemented Work

The following gaps have been addressed to support progressive disclosure for MCP tooling:

1. **Full tool schemas during discovery**: The `ListAllTools()` method in `mcp.Registry` now returns cached tools with their full parameter schemas (`Parameters` field as `map[string]any`), ensuring the LLM has detailed parameter descriptions, required fields, and data types.

2. **Dynamic MCP tool schema injection into LLM definitions**: The `buildTools` function in `pkg/agent/loop.go` dynamically injects discovered MCP tools with their schemas into the LLM's tool definitions for the next turn, rather than just returning the tools as a text result from `mcp_list_tools`.

3. **Dynamic skill discovery at task execution time**: The `resolveSkills` phase in `pkg/agent/tasks.go` dynamically queries the `MCPRegistry.ListAllSkills(ctx)` to discover available tools and skills at the start of the task execution loop, reducing reliance on the pre-run `mcp sync` command.

4. **Tool schema discovery flow integration**: `mcp_list_tools` results are now used to dynamically update the LLM's tool definitions for the next turn via the `ListAllTools()` and `buildTools` integration, with the `mapToAPISchema` function converting MCP tool parameters to LLM tool schemas.
