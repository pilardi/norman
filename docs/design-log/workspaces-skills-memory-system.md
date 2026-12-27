---
title: "Workspaces, Skills & Memory System"
type: assessment
status: implemented
date: 2026-12-07
author: Pablo (via goose)
related: [config-embedding-proposal.md, graphify-skill-install-assessment.md, memory-proposal.md, mcp-multiple-clients-skills-discovery.md, workspace-definition-assessment.md, workspace-interaction-principles.md, workspace-lifecycle-proposal.md, workspace-skill-install-plan.md]
---

# Workspaces, Skills & Memory System

## Overview
This document consolidates the design logs related to workspaces, skills, and the memory system, including workspace identity, lifecycle management, skill installation patterns, and memory architecture decisions.

## Main Architectural Points (Workspaces & Agent Loop Interaction)
- **Workspace Identity & Definition:** A workspace is a namespace/container for sessions and tasks, defined by a `WorkspaceDefinition` struct containing `name`, `purpose`, `scope`, and `tags`. This definition is injected into the agent's system prompt (`buildSystemPrompt()`) to anchor the agent's reasoning, prevent cross-workspace contamination, and inform skill activation.
- **Single Dependency Principle:** The agent loop must depend on exactly **one** abstraction: the `env.Workspace` interface. It must not hold multiple OpenShell references (e.g., `openShell`, `openShellClient`, `workspaceManager`) or import OpenShell SDK types (`*v1.Sandbox`) directly.
- **Non-Creating `Get()` vs. Explicit `Create()`:** The `GetSession()` method must return a `NotFound` error if the workspace does not exist. Tasks cannot auto-create workspaces; the `Create()` method is the sole canonical path for new workspace creation. 
- **Sandbox Encapsulation:** Raw SDK types (`*v1.Sandbox`) and OpenShell internals are encapsulated inside `pkg/env/`. The `Session` API no longer exposes raw sandbox objects or SDK-specific status methods; instead, it uses a simplified `SessionStatus` enum (`Ready`, `Running`, `Stopped`, `Error`).
- **Lifecycle Management on Workspace:** Lifecycle operations like `Delete()` belong on the `Workspace` interface, not the `Session`, because session management is an internal concern of the workspace.

## Workspace Lifecycle Concerns
- **Simplified 3-State Model:** The lifecycle was simplified from four states to three: 
  - **`active`:** Sandbox is running, data is preserved (live), and it can receive messages.
  - **`stopped`:** Sandbox is freed (resources released), but data is preserved via a snapshot. It is read-only and cannot receive messages.
  - **`purge`:** Permanent deletion of the snapshot, sandbox, and metadata.
- **State Transitions:** 
  - **Stop:** Writes a wiki/sessions snapshot and stops the sandbox.
  - **Restore:** Reads the snapshot back and starts the sandbox (returns to `active`).
  - **Purge:** Permanently deletes all traces (API changed from `DELETE` to `POST /api/workspaces/{name}/purge` to accommodate JSON body expectations).
- **Auto-Stop & Idle Detection:** Workspaces automatically stop after 7 days of inactivity (configurable via `system.workspace_idle_timeout`). However, workspaces with `pinned: true` in their frontmatter are exempt from auto-stopping.

## Skill Installation Patterns
- **Identified Gaps (Graphify Assessment):** The initial skills architecture only scanned existing directories for `SKILL.md` files. It lacked: (1) a Git-clone/repo installation step, (2) provenance/version tracking (`source_url`, `version`), (3) dependency installation for non-CLI tools (e.g., Python/pip dependencies), and (4) update/uninstall semantics.
- **Two Install Paths:** 
  - **Upload-based (Thin-client):** via `POST /api/skills/upload`, where clients send file contents (e.g., `SKILL.md` + references) over HTTP.
  - **Git-clone (Power-user/Automation):** via `POST /api/skills/install`, which clones a repo (e.g., GitHub), validates the `SKILL.md`, and optionally runs platform-specific install commands (e.g., `graphify install --platform agents`).
- **Per-Workspace Sandbox Installation:** To prevent host-level accumulation (~150MB+ per Python-based skill), skill code now lives exclusively inside the sandbox filesystem at `/workspace/<ws-id>/skills/<name>/`. 
- **Activation Flow Change:** The new flow is `DeployToSandbox(name, session)` → `InstallDependencies(entry, session)` → inject tools. `DeployToSandbox` checks if the skill exists in the sandbox and clones/runs the platform install if it does not. 
- **Global Registry:** A global registry file (`~/.norman/skills_registry.json`) tracks metadata (`source_url`, `version`) and the list of workspaces where a skill is installed, enabling per-workspace version independence (e.g., Workspace A uses Graphify v0.9.92, Workspace B uses v0.10.0).

## Memory Architecture Decisions
- **Default Axis Structure (Zero-Config):** The memory system ships with a default, zero-config flat wiki layout categorized by `type:` frontmatter (`entity`, `task`, `trend`, `source`). Directories are created lazily (only when an entry of that type is first written), and an `index.md` is auto-generated from frontmatter types.
- **Session Bootstrap (Bounded Context Injection):** To replace expensive full workspace scans during cold starts, the system injects a curated **Session bootstrap** section (capped at ≤ 8 KiB UTF-8 bytes). This includes mandatory identity and applied time, high-share recent entries (today's/yesterday's), and a navigation map pointer to `index.md`.
- **Per-Workspace `axes.json` (Opt-in, Later Phase):** While the default structure works without config, users can later add a workspace-local `memory/axes.json` to customize layout per type, retrieval priority (e.g., `entity` at 90, `task` at 60), and promotion paths. 
- **Workspace Scoping in Memory:** To prevent cross-workspace contamination, wiki entries now carry a `workspace:` frontmatter field, and the session bootstrap prioritizes memory entries that match the current workspace's purpose, scope, and tags.
