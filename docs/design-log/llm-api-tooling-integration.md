---
title: "LLM Integration, API & Tooling"
type: assessment
status: implemented
date: 2026-10-25
author: Pablo (via goose)
related: [codex-structured-output-pattern.md, llm-integration-plan.md, llm-tool-access-assessment.md, openshell-interaction.md, provider-config-design.md, provider-config-drift-assessment.md, send-message-request-controls-and-progressive-disclosure.md]
---

# LLM Integration, API & Tooling

## Related Documents

This document consolidates the following design log documents for future reference:
- `codex-structured-output-pattern.md` — Codex Structured Output Pattern for Norman Tasks
- `llm-integration-plan.md` — LLM Integration Plan
- `llm-tool-access-assessment.md` — LLM Tool Access Assessment
- `mcp-multiple-clients-skills-discovery.md` — MCP Multiple Clients Skills Discovery
- `openshell-interaction.md` — OpenShell Interaction Design
- `provider-config-design.md` — Provider Config Design
- `provider-config-drift-assessment.md` — Provider Configuration Drift Assessment
- `send-message-request-controls-and-progressive-disclosure.md` — SendMessageRequest Controls and Skill Progressive Disclosure Analysis

---

## TL;DR

- LLM abstraction uses provider-agnostic interfaces (`LLM`, `Embedder`) with compatibility adapter (`ClientAdapter`)
- Zero breaking changes during transition — legacy `Caller` interface preserved
- Provider implementations: OpenAI (✅), Ollama (🟡 Planned), Anthropic Claude (🟡 Planned), Google Gemini (🟡 Planned)
- `CompletionRequest` is universal shape; `ProviderMetadata` describes capabilities
- Generic typed tools (`bash`, `read_file`, `write_file`) and bidirectional user tools (`ask_user`, `notify`) always available
- Four CRUD endpoints under `/api/providers` for provider management
- `SendMessageRequest` API now supports `tool_choice`, `tools`, `exclude_tools`, `skills`, `exclude_skills` fields for explicit skill and tool control
- System prompt control is intentionally excluded from `SendMessageRequest` by design to prevent user manipulation of agent behavior.

---

## 1. LLM Integration & Abstraction

### Proposed Interfaces (Implemented)

```go
// LLM provides text completion with optional tool-calling support.
type LLM interface {
    Complete(ctx context.Context, req CompletionRequest) (*CompletionResponse, error)
    Stream(ctx context.Context, req CompletionRequest) (StreamReader, error)
    ProviderInfo() ProviderMetadata
}

// Embedder provides vector embedding for text content.
type Embedder interface {
    EmbedText(ctx context.Context, text string) ([]float32, error)
    BatchEmbedText(ctx context.Context, texts []string) ([][]float32, error)
}

// CompletionRequest is the universal request shape for all providers.
type CompletionRequest struct {
    Messages  []Message
    Tools     []Tool
    Model     string        // Provider-specific model identifier
    Temperature float64
    MaxTokens   int
    StopSequences []string
    PresencePenalty  float32
    FrequencyPenalty float32
}
```

---

## 2. LLM Tool Access Assessment

### Current Tool Exposure Model

| Capability | Status | Impact |
|-----------|--------|--------|
| **Read file** (`cat`, `head`, etc.) | ✅ Implemented: `read_file(path)` with typed string arg | P0 done |
| **Write file** (`echo >`, `tee`) | ✅ Implemented: `write_file(path, content)` with two typed args | P0 done |
| **Execute command** (typed) | ✅ Implemented: `bash(command)` with typed string arg | P0 done |
| **Permission request / ask user** | ✅ Implemented: `ask_user(question)` blocks via `AskUserBlocking()` | P2 done |
| **Send notification to user** | ✅ Implemented: `notify(title, body)` pushes via WebSocket/bell/Slack | P1 done |
| **List directory / glob** | ✅ Implemented: `list_dir(path)` and `find_files(pattern)` with typed string args | P1 done |
| **MCP tools discoverable at runtime** | ✅ Implemented: `mcp_list_tools()` and `mcp_call(name, arguments)` exposed as always-available tools | P1 done |

---

## 3. OpenShell Interaction Model

### The Invisible Boundary

OpenShell is **not visible** to the agent or the tools it invokes. From the agent's perspective:
- It sees a normal filesystem, process table, and network stack.
- No special APIs, no `openshell` binary, no daemon processes are directly callable.
- Isolation is enforced at the kernel level (seccomp, Landlock, cgroups) — the agent cannot detect whether it is in a sandbox or on bare metal.

### The Client (Norman) — Outside the Boundary

Norman is the **server-side orchestrator** that manages the sandbox lifecycle:
- Sandbox creation: `POST /api/workspaces` → compute driver provisions workload + supervisor
- Context injection: Writes `~/.config/norman/context.json` (workspace_id, workspace_name) into new sandboxes
- Session lifecycle: `POST /api/sessions` → creates session, caches under UUID key

---

## 4. Provider Configuration Design & Drift

### Problem Statement

Norman's LLM provider configuration is split across **two layers** that have drifted apart:

| Layer | What it owns | Example fields |
|-------|-------------|----------------|
| **System-level defaults** (`SystemConfig`) | Global server settings + LLM runtime knobs | `default_model`, `temperature`, `max_tokens` |
| **Provider config** (`ProviderConfig`) | Provider identity + endpoint + type-specific extras | `name`, `type`, `endpoint`, `model`, `Extra` |

### API Endpoints (new)

Add four CRUD endpoints under `/api/providers`:

| Method | Path | Description |
|--------|------|-------------|
| `GET`  | `/api/providers` | List all configured providers |
| `POST` | `/api/providers` | Add a new provider (validates type/model/api_key) |
| `PUT`  | `/api/providers/{name}` | Update an existing provider's fields |
| `DELETE` | `/api/providers/{name}` | Remove a provider (fails if it's the last one or selected by CLI flag) |

---

## 5. SendMessageRequest Controls and Skill Progressive Disclosure

### API Gaps and Control Opportunities

The `SendMessageRequest` API schema now supports:
- `tool_choice`: enum `[none, auto, required]` for controlling LLM tool usage behavior
- `tools`: explicit list of tool names to enable
- `exclude_tools`: list of tool names to exclude from available tools
- `skills`: explicit list of skill names to activate
- `exclude_skills`: list of skill names to exclude from activation

Explicit override fields for `model`, `temperature`, `max_tokens`, `stop_sequences`, `presence_penalty`, `frequency_penalty`, and `max_turns` should be added to `SendMessageRequest`.

System prompt control is intentionally excluded from `SendMessageRequest` by design to prevent user manipulation of agent behavior.
