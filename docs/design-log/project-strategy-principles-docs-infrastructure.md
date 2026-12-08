---
title: "Project Strategy, Principles & Docs Infrastructure"
type: assessment
status: implemented
date: 2026-12-07
author: Pablo (via goose)
related: [github-pages-setup-proposal.md, mvp-plan.md, Principles.md]
---

# Project Strategy, Principles & Docs Infrastructure

## Overview
This document consolidates the design logs related to project strategy, project principles, and documentation infrastructure, including main architectural points, project strategy decisions, and documentation infrastructure patterns.

## Project Principles
The project follows a strict set of software engineering and design principles:

*   **Simplicity & Modularity:** "Less is more." Write modular software that is highly cohesive and loosely coupled, avoiding monolithic files. Do not introduce extra complexity or alternative flows when not needed or requested.
*   **Reuse Over Reimplementation:** Prefer standard libraries and existing tools (e.g., OpenShell, git, MCP, shell utilities) over writing custom code or boilerplate. 
*   **No Hacky Solutions:** Do not take shortcuts, silently ignore errors (errors must be logged), or hardcode paths/addresses that only make sense in a local environment. 
*   **Consistency & Truth:** Do not use multiple names for the same concept unless strictly necessary. The specs are the source of truth and should only be changed due to functional requirements or definition problems.
*   **Verification & Testing:** Nothing is considered done until verified it didn't break the system. Tests must adapt to the code, not the other way around.
*   **MVP Design Principle:** Minimize custom code. The primary interaction model is **interactive conversation**—tasks and scheduling are *emergent* from conversation, not manually triggered. 

## Project Strategy & Decisions
The **MVP Implementation Plan** outlines the following strategic decisions for the "Norman" chat agent:

*   **Client-Server Architecture:** The server is the only substantial Go implementation (~5–8k lines), while the CLI client (`cmd/norman/`) is a "thin HTTP client" that delegates operations to the Agent Server (`cmd/norman-server/`) via HTTP/WebSocket endpoints defined in `api-spec.yaml` (OpenAPI 3.1).
*   **Session & Workspace Management:** There is one active workspace per session. Session lifecycle is managed via `norman workspace create`, reusing sessions across tasks, and recovering if crashed (3× retry with exponential backoff).
*   **Config Resolution Strategy:** Configuration resolution follows a user overlay (`~/.norman/config.yaml`) → embedded defaults pattern. Secrets are not resolved at parse time but resolved at runtime via OpenShell's `get-secret`.
*   **Memory & Wiki Strategy:** The project uses a "flat markdown wiki" (no vector search at the MVP). Grep/glob + frontmatter metadata suffices for memory management. 
*   **Scope Boundaries:** In scope includes the CLI client → HTTP/WebSocket → Agent Server → OpenShell environment workflow, flat markdown wiki, cron scheduling via OpenShell, and Slack + terminal bell notifications. Deferred features include multi-workspace parallel environments, vector search, multi-agent coordination, and skill versioning.

## Main Architectural Points
The project's Go package layout and core architectural components are defined as follows:

*   **Package Layout:**
    *   `cmd/norman/`: Thin HTTP CLI client binary.
    *   `cmd/norman-server/`: Agent Server binary.
    *   `pkg/agent/`: Core agent loop (planning, context budgeting, memory management).
    *   `pkg/env/`: OpenShell session wrapper + tool dispatch layer.
    *   `pkg/skills/`: Skill discovery, manifest parsing, progressive activation.
    *   `pkg/mcp/`: MCP client integration.
    *   `pkg/memory/`: LTM wiki engine (flat markdown + frontmatter + git versioning).
    *   `pkg/config/`: YAML config parser with `${secret:...}` placeholder resolution.
    *   `pkg/notify/` & `pkg/scheduler/`: Notification routing (terminal bell, Slack webhook) and cron registration via OpenShell's cron API.
    *   `internal/api/` & `internal/protocol/`: HTTP/WebSocket server endpoints and thin client protocol (generated from `api-spec.yaml`).
*   **OpenShell Integration:** Uses the official OpenShell Go SDK v0.1.x for sandbox lifecycle management (`CreateSandbox`, `WaitReady`, etc.) and command execution. All file I/O goes through OpenShell's tools layer (`read`, `write`, `edit`).
*   **Context Budget & Compression Cycle:** Tracks token usage via the LLM API's `usage.token_count`. At 75% capacity, it performs GPT-style summarization (summarizing oldest turns and archiving to LTM). At 90%, it forces aggressive compression while selectively retaining the original request, active workspace config, current plan steps, and pinned entries.
*   **Skill Discovery & MCP Integration:** Skills declare MCP connections and are progressively activated. The system loads metadata only at startup and injects tools into the context on demand, deactivating unused skills to reclaim the token budget.

## Documentation Infrastructure Patterns
The documentation infrastructure is governed by the **GitHub Pages Setup Proposal** and the **Flat Markdown Wiki** pattern:

**GitHub Pages & CI/CD Infrastructure:**
*   **Problem Solved:** Previously, the `docs/` folder in the `master` branch served `.md` files as raw text and the `api-reference.html` (Scalar) might fail to render due to Jekyll interference or CDN script failures.
*   **Pattern 1: Disabling Jekyll:** Adding a `.nojekyll` file to the `docs/` folder prevents GitHub Pages from attempting Jekyll processing, ensuring static files are served as-is.
*   **Pattern 2: Custom CSS Injection into Scalar:** Modifying `pkg/docs/generator.go` and `cmd/docs-gen/main.go` to accept a custom CSS string via `CustomOptions.CustomCSS`. The custom palette uses: `--bg-color: #000000`, `--color-gold: #D4AF37`, `--color-red: #A52A2A`, `--color-silver: #E5E5E5`, and `--color-charcoal: #1C1C1C`.
*   **Pattern 3: Automated CI/CD Workflow:** A new GitHub Pages workflow (`.github/workflows/pages.yml`) triggers on every push to `master`. It runs `make generate-docs`, converts all `.md` files in `docs/` to `.html` (using a Go-based or CLI tool), and deploys the `docs/` folder via `peaceiris/actions-gh-pages`.
*   **Pattern 4: Interlinking:** Adding a link at the top of each `.md` file pointing to the API reference, and creating an `index.md` / `index.html` landing page that lists all docs with links.

**Memory Engine (LTM Wiki) Documentation Pattern:**
*   Flat markdown pages are stored in `.norman/memory/` with frontmatter specifying types (`type: entity|source|trend|task`).
*   The system auto-generates an `index.md` (page → type + tags mapping), an append-only `log.md`, and `schema.md` / `AGENTS.md` containing procedural rules.
*   The wiki is Git-tracked inside the environment, relying on grep/glob + frontmatter metadata for retrieval rather than vector search.
