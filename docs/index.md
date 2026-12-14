---
title: "Norman Documentation"
type: source
status: draft
date: 2026-12-13
author: Norman agent (session assessment)
tags: [docs, landing]
workspace: norman
---

# Norman Documentation

Welcome to the Norman documentation. This site is automatically generated from markdown files and the OpenAPI spec.

## API Reference

- [Full API Reference](api-reference.html) — Interactive Scalar-powered reference for all endpoints.

## Design Log Methodology

All design documents follow the [Design-Log Methodology](design-log/README.md), which standardizes structure to: **TL;DR → Background → Problem → Prior Art → Q&A → Design → Implementation Plan → Examples → Trade-offs**.

## Design Documents

### 🏗️ Assessments & Proposals

| Document | Status | Description |
|----------|--------|-------------|
| [Agent Core, Tasks & Sessions](design-log/agent-core-tasks-sessions.md) | `implemented` | Agent core, tasks, and sessions design (state management, session history, task management, cleanup procedures) |
| [Client & UI Architecture](design-log/client-ui-architecture.md) | `implemented` | Client UI architecture, Bubbletea TUI client, clean client plan, Roger client design, server rich output rendering hints |
| [LLM Integration, API & Tooling](design-log/llm-api-tooling-integration.md) | `implemented` | LLM integration, API, and tooling (structured output pattern, LLM tool access, OpenShell interaction, provider config) |
| [Project Strategy, Principles & Docs Infrastructure](design-log/project-strategy-principles-docs-infrastructure.md) | `implemented` | Project strategy, project principles, and documentation infrastructure patterns |
| [Workspaces, Skills & Memory System](design-log/workspaces-skills-memory-system.md) | `implemented` | Workspaces, skills, and memory system design (workspace identity, lifecycle management, skill installation, memory architecture) |
| [Rich Output Content Types and Alternative Renderers](design-log/rich-output-content-types-renderers.md) | `implemented` | Content types and alternative renderers for rich output (Markdown, JSON, HTML, Tables, Charts/Diagrams) |
| [TUI Rich Text Rendering with Glamour](design-log/tui-rich-text-rendering-glamour.md) | `implemented` | TUI rich text rendering with glamour, replacing regex-based markdown renderer |

### 📝 Migrations & Implementation Notes

| Document | Status | Description |
|----------|--------|-------------|
| [Migration to `log/slog` for Structured Logging](design-log/logging-slog-migration.md) | `implemented` | Migration from legacy `log` package to Go's `log/slog` for structured logging |


