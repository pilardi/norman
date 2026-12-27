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

### Gap 1: Tool Schemas vs. Tool Names (Incomplete Tool Definitions)

**Current State:** 
In the `SyncMCPSkills` server handler, the code extracts `toolNames` from `skill.Tools` (which is a `[]string`) and registers them via `s.registry.RegisterMCPSkill(skill.Name, mcpServerKey, skill.Description, toolNames)`.

The `mcp_call` tool's `arguments` parameter in `buildTools` is defined as a generic `object`:
```go
"arguments": map[string]interface{}{
    "type":        "object",
    "description": "Typed arguments to pass to the tool (schema depends on the target tool)",
},
```

**Gap:** 
Progressive disclosure requires the LLM to have **full tool schemas** (parameter descriptions, required fields, data types) to understand *how* to call a tool correctly. Currently:
1. Only tool *names* and the *skill's description* are stored in the skills registry for MCP skills.
2. The `mcp_call` tool's `arguments` parameter is a generic `object`, not enriched with specific tool schemas.
3. When the LLM uses `mcp_call`, it doesn't have the detailed parameter schemas for the target MCP tool, which may lead to invalid tool calls or failed executions.

**Future Fix:** 
Fetch full tool **schemas** (not just names) during skill discovery/sync. The MCP Go SDK's `ListTools()` returns `[]mcp.Tool` which includes `InputSchema` (if available). Update the `SyncMCPSkills` handler and skills registry to store and expose complete tool definitions including parameter descriptions, required fields, and data types. The `mcp_call` tool could then be enhanced with dynamic schema injection or the LLM could be instructed to first call `mcp_list_tools` to get the schema before calling `mcp_call`.

### Gap 2: Sync Timing vs. Dynamic Discovery (Batch vs. Progressive)

**Current State:** 
MCP skills can be synced to the skills registry via the `POST /api/mcp/skills/sync` endpoint (triggered manually or via automation). The `resolveSkills` method in `pkg/agent/tasks.go` uses `l.activator.Registry()` which includes MCP skills that were synced to the skills registry.

However, the primary mechanism for MCP tool discovery is through the `mcp_list_tools` and `mcp_call` tools, which are dynamically resolved at execution time via the `MCPRegistry`.

**Gap:** 
If the skills sync is relied upon for keyword matching and skill activation, a client submitting a task *before* the skills are synced, or if an MCP server's tools change after sync, the MCP skills won't be available for keyword matching or activation in the agent's `resolveSkills` phase. 

**Future Fix:** 
Ensure the skill/tool discovery is **dynamic at task execution time**. The `mcp_list_tools` and `mcp_call` tools already provide this capability for tool invocation, but the skill activation phase (`resolveSkills`) could be enhanced to dynamically query the `MCPRegistry` or call `mcpClient.ListTools(ctx)` to discover available tools and skills at the start of the task execution loop, rather than relying on a pre-run `mcp sync` command.

### Gap 3: Tool Schema Discovery Flow for the LLM

**Current State:** 
The LLM has access to `mcp_list_tools` and `mcp_call` tools. When the LLM wants to use an MCP tool, it must:
1. Call `mcp_list_tools` with `server_name` or `endpoint` to discover available tools and their schemas.
2. Call `mcp_call` with `server_name`, `name`, and `arguments` to invoke the tool.

**Gap:** 
The current `mcp_list_tools` handler returns the tools as a JSON array, but this output is formatted as a tool result string and not automatically added to the LLM's tool definitions for the next turn. The LLM must parse the `mcp_list_tools` response itself to understand the available tools and their schemas.

**Future Fix:** 
Consider enhancing the tool discovery flow so that after `mcp_list_tools` returns the available tools, the system could:
1. Parse the returned tools and their schemas.
2. Dynamically inject or update the LLM's tool definitions for the next turn with the discovered MCP tools.
3. This would require a more integrated approach where `mcp_list_tools` results are not just returned as text, but are used to update the `llm.Tool` definitions in the agent loop.

---

## Summary of Remaining Work

To fully support progressive disclosure for MCP tooling, the following gaps need to be addressed:

1. **Fetch full tool schemas during `ListTools()`**: The MCP Go SDK's `ListTools()` returns `[]mcp.Tool` which may include `InputSchema`. Update the `handleMCPListTools` and `SyncMCPSkills` handlers to extract and store full tool schemas (parameter descriptions, required fields, data types) rather than just tool names.

2. **Enhance `mcp_call` tool schema injection**: Either enrich the `mcp_call` tool's `arguments` parameter with dynamic schema injection based on the target tool's schema, or ensure the LLM is instructed to first call `mcp_list_tools` to get the schema before calling `mcp_call`.

3. **Dynamic skill discovery at task execution time**: Enhance the `resolveSkills` phase to dynamically query the `MCPRegistry` or call `mcpClient.ListTools(ctx)` to discover available tools and skills at the start of the task execution loop, reducing reliance on the pre-run `mcp sync` command.

4. **Tool schema discovery flow integration**: Consider enhancing the tool discovery flow so that `mcp_list_tools` results are used to dynamically update the LLM's tool definitions for the next turn, rather than just returning the tools as a text result.
