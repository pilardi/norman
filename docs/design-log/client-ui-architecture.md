---
title: "Client & UI Architecture"
type: assessment
status: implemented
date: 2026-11-09
author: Pablo (via goose)
related: [bubbletea-tui-client-assessment.md, clean-client-plan.md, cli-library-assessment.md, roger-client-design.md, server-richoutput-rendering-hints.md]
---

# Client & UI Architecture

## Related Documents

This document consolidates the following design log documents for future reference:
- `bubbletea-tui-client-assessment.md` — Bubbletea TUI Client Assessment for Norman Session Experience
- `clean-client-plan.md` — Clean Client Plan — feat/clean-client
- `cli-library-assessment.md` — CLI Library Assessment — Replacing Manual Flag Parsing
- `roger-client-design.md` — Roger Client Design
- `server-richoutput-rendering-hints.md` — Client-Side Markdown and Code Block Rendering for TUI Client

---

## TL;DR

| Decision | Rationale |
|----------|-----------|
| **Adopt `charmbracelet/bubbletea` as the TUI framework** | Proven Elm-architecture pattern, excellent keyboard/mouse support, mature ecosystem (lipgloss, bubbles, bubbles-style). Low barrier to entry for Go devs. |
| **Target: a *rich client* (`norman-tui`) that runs alongside the existing CLI** | No breaking changes; the current `cmd/norman` REPL remains the fallback. The TUI is an opt-in enhancement layer. |
| **Primary value proposition**: structured rendering of `RichOutput` (charts, diagrams, Markdown tables) + real-time event visualization from granular WebSocket events | Directly leverages Phase 4's `rich_output` schema and `?scope=events` WebSocket subscription — the infrastructure is already in place. |
| **Migrated from manual flag parsing to `urfave/v3` CLI library** | Replaced all manual flag parsing loops with typed urfave flags; added `context.Context` parameter to all Action functions; consolidated help text; shell completion built-in. |
| **Roger is a lightweight self-contained binary** — direct HTTP POST, zero LLM budget consumed | Auto-detection: reads `~/.config/norman/context.json` + `$NORMAN_SERVER_URL` env var at sandbox creation; structured output: JSON on stdout (machine-parseable), human-readable summary on stderr. |
| **TUI handles markdown and code block rendering on the client side** | The TUI client uses `renderMarkdownString()` and `renderMarkdownText()` with an `inCodeBlock` state machine to properly render markdown content, including applying a dark background style to code blocks using `lipgloss.NewStyle().Background(lipgloss.Color("#1e1e2e"))`. |

---

## 1. CLI Library Migration (urfave/v3)

### Prior Art / Adjacent Mechanisms

| Existing Item | Solves/Constrains This Problem? |
|---------------|--------------------------------|
| Manual flag parsing in `cmd/norman/main.go` (~2,428 lines before migration) | Constrains: scattered CLI code across 8 files; unified via urfave/v3 reduces duplication |
| `cmd/roger/main.go` (~325 lines) | Solves: single-file CLI already compact; migration further simplifies to ~310 lines |
| `cmd/norman-server/main.go` (~102 lines) | Solves: minimal flags; bootstrap logic consolidated into shared library |
| `urfave/v3` (`github.com/urfave/cli/v3`) | Solves: standard Go CLI library with subcommand routing, global flags, help text generation |

### Migration Summary — norman client

**Library chosen:** `urfave/cli/v3` (v3.2.x)

**Changes applied:**
- Replaced all manual flag parsing loops with typed urfave flags (`BoolFlag`, `StringFlag`, `Float64Flag`, `IntFlag`)
- Added `context.Context` parameter to all Action functions
- Replaced scattered `fmt.Println("...")` help text with consolidated `sessionHelpText`/`skillsHelpText` constants
- Fixed Context→Command API migration (v2 `*cli.Context` → v3 `*cli.Command`)
- Added package-level `verbose` and `selectedProvider` vars for cross-file access
- Added `serverURL()` helper in http.go, restored `logRequest()`, `listEmergentTasks()`
- Added `shortID()` helper in sessions.go
- All lint checks pass (golangci-lint v2): **0 issues**

**Code reduction:** ~858 lines removed across 8 files (~35% reduction)

### Migration Summary — roger

**Changes applied:**
- Replaced manual `switch command` dispatch with urfave `Commands` tree (`notify`, `ping`, `status`, `log`)
- Added typed flags: `--title` (required), `--body`, `--severity`, `--task-id`, `--lines`
- Eliminated ~30 lines of manual flag parsing boilerplate
- All lint checks pass (golangci-lint v2): **0 issues**

**Code reduction:** ~15 lines removed (~5% reduction; file was already concise)

---

## 2. Clean Client Plan — Protocol Client Migration

### Current State Assessment

#### ✅ Already Clean (using `newProtocolClient()` + generated code)

| File | Status |
|------|--------|
| `cmd/norman/config.go` | ✓ Uses `client.GetConfig()` / `client.PutConfig()` with typed requests |
| `cmd/norman/providers.go` | ✓ Uses `client.CreateProvider()`, `client.ListProviders()`, `client.GetProvider()`, `client.UpdateProvider()`, `client.DeleteProvider()`, `client.QueryProviderModels()`, `client.ListProviderModels()` |

#### ❌ Still Using Direct HTTP Calls (need fixing)

| File | Issue | Lines / Details |
|------|-------|-----------------|
| `chat.go` | Raw `http.NewRequestWithContext` + `http.Client.Do()` for session creation & message sending | ~198–200, 251–253, 306–313 |
| `sessions.go` | Raw POST for archive; `httpGet()` for session list | ~95–100, 125–130 (archive), `handleSessionList`, `listSessions` |
| `workspaces.go` | Uses `httpPost()`, `httpPostJSON()`, `httpDelete()` helpers — all direct HTTP | All 5 functions (`Create`, `List`, `Stop`, `Restore`, `Purge`) |
| `skills.go` | Uses `httpGet()`, `httpPost()`, `httpDelete()` helpers — all direct HTTP | `listSkills`, `installSkill`, `installRemote`, `removeSkill` |

### Implementation Plan (5 Phases)

**Phase 1 — Sessions (`sessions.go`)**
- Replace `httpGet("/api/sessions")` → `client.ListSessions(ctx)`
- Replace raw POST to `/api/sessions/{id}` (archive) → `client.ArchiveSession(ctx, ArchiveSessionRequest{...})`

**Phase 2 — Chat (`chat.go`)**
- Replace raw POST to `/api/sessions` (session creation) → `client.CreateSession(ctx, SessionCreateRequest{...})`
- Replace raw POST to `/api/sessions/{id}/messages` → `client.SendMessage(ctx, id, SendMessageRequest{...})`
- Replace `httpGet("/api/tasks")` in `listEmergentTasks` → `client.ListTasks(ctx, params)`
- Replace `httpGet("/api/sessions/{id}/history")` → `client.SessionHistory(ctx, id, &SessionHistoryParams{Limit: n})`

**Phase 3 — Workspaces (`workspaces.go`)**
- Replace `httpPost("/api/workspaces", ...)` → `client.CreateWorkspace(ctx, body)`
- Replace `httpGet("/api/workspaces")` → `client.ListWorkspaces(ctx, params)`
- Replace `httpPostJSON("/api/workspaces/{name}/stop", ...)` → `client.StopWorkspace(ctx, name, body)`

---

## 3. Roger Client Design

### Decisions for the Implementer (TL;DR)

- `roger` is a lightweight self-contained binary — direct HTTP POST, zero LLM budget consumed
- Auto-detection: reads `~/.config/norman/context.json` + `$NORMAN_SERVER_URL` env var at sandbox creation
- Structured output: JSON on stdout (machine-parseable), human-readable summary on stderr
- Auth encapsulated — no mTLS paths in context file; API auth handled separately
- Session has single immutable identifier: Norman API session UUID (`sessionId`)

### Architecture

```
┌─────────────────────────────────────────────────────┐
│  OpenShell Sandbox                                    │
│                                                     │
│  ~/.config/norman/context.json  ← auto-injected     │
│    workspace_id, workspace_name                     │
│  roger                          ← CLI binary        │
│  (script) ──► roger notify ...                       │
│               ──► HTTP POST /api/notifications       │
└─────────────────────────────────────────────────────┘
                      │  (direct HTTP, no localhost!)
                      ▼
┌─────────────────────────────────────────────────────┐
│  Norman Server ({Host}:{ServerPort})                 │
│                                                     │
│  /api/notifications POST → WSHub.BroadcastEvent()   │
│  /api/workspaces/{id} GET → workspace metadata      │
│  /api/sessions/{id}/events GET → recent events      │
└─────────────────────────────────────────────────────┘
```

**Key design decisions:**

1. **Auto-detection, no `--workspace` flag** — reads `~/.config/norman/context.json` injected at sandbox creation. Contains `workspace_id`, `workspace_name`.
2. **General-purpose CLI** — not just a notify tool; covers multiple API interactions via subcommands (`notify`, `ping`, `status`, `log`).
3. **Structured output** — JSON on stdout (parseable by scripts), human-readable formatted text on stderr (visible to user).
4. **Auth encapsulated** — no mTLS paths in context file (removed; agents don't call OpenShell directly). No CLI flags for credentials.
5. **Outside the agent loop** — direct HTTP POST, zero LLM budget consumed per invocation.

---

## 4. Server-RichOutput Rendering Hints (Client-Side Markdown Rendering)

### TL;DR

| Decision | Rationale |
|----------|-----------|
| **TUI handles markdown and code block rendering on the client side** | The TUI client uses `renderMarkdownString()` and `renderMarkdownText()` with an `inCodeBlock` state machine to properly render markdown content, including applying a dark background style to code blocks using `lipgloss.NewStyle().Background(lipgloss.Color("#1e1e2e"))`. |
| **No server-generated `RichOutput` metadata sent via WebSocket** | The initial plan to have the server generate `RichOutput` with `render_hint` and `structured_data` and send it via WebSocket events was simplified. The client-side approach covers both streaming and history rendering without requiring server-side changes or WebSocket event schema modifications. |
| **State machine for multi-line code block detection** | The `renderMarkdownText()` function in `cmd/norman/tui/markdown_renderer.go` uses a state machine (`inCodeBlock`, `codeBlockContent`) to properly detect and style multi-line code blocks, preserving newlines and formatting. |

### State Machine for Code Block Detection

The `renderMarkdownText()` function uses a state machine to detect and handle multi-line code blocks:

```go
func renderMarkdownString(content string) string {
	var lines []string
	renderMarkdownText(content, &lines)
	return strings.Join(lines, "\n")
}

func renderMarkdownText(content string, lines *[]string) {
	linesSlice := strings.Split(content, "\n")
	inCodeBlock := false
	codeBlockContent := []string{}
	for _, line := range linesSlice {
		trimmedLine := strings.TrimSpace(line)
		if strings.HasPrefix(trimmedLine, "```") {
			if !inCodeBlock {
				inCodeBlock = true
				codeBlockContent = []string{}
			} else {
				inCodeBlock = false
				codeBlockStr := strings.Join(codeBlockContent, "\n")
				style := lipgloss.NewStyle().Background(lipgloss.Color("#1e1e2e"))
				renderedCode := "  " + codeBlockStr
				*lines = append(*lines, style.Render(renderedCode))
			}
			continue
		}
		if inCodeBlock {
			codeBlockContent = append(codeBlockContent, line)
			continue
		}
		// ... regular line processing ...
	}
}
```

### Key Features:
1. **`inCodeBlock` state**: Tracks whether the current line is inside a code block.
2. **`codeBlockContent` array**: Accumulates lines within a code block.
3. **Dark background styling**: Uses `lipgloss.NewStyle().Background(lipgloss.Color("#1e1e2e"))` to style code blocks.
4. **Preserves newlines and formatting**: The state machine properly handles multi-line content without trimming or losing formatting.
