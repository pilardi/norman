---
title: "Agent Core, Tasks & Sessions"
type: assessment
status: implemented
date: 2026-12-07
author: Pablo (via goose)
related: [implicit-state-machines.md, session-history-gaps.md, session-workflow-proposal.md, task-management-assessment.md, task-session-cleanup-plan.md]
---

# Agent Core, Tasks & Sessions

## Overview
This document consolidates the design logs related to the agent core, tasks, and sessions, including state management, session history, task management, and cleanup procedures.

## Key Concepts & Architectural Points (Sessions & Tasks)
- **Sessions as the Primary Unit of Interaction:** Sessions are identified by immutable UUIDs (not workspace names) and serve as the primary unit for interactive conversation. The workflow requires session creation (`POST /api/sessions`), mandatory WebSocket subscription (`GET /ws?session_id=<id>`) for real-time events (`TaskProgress`, `TaskComplete`, `TaskFailed`), and iterative prompt submission (`POST /api/tasks` with a `session_id` field for conversation continuity). 
- **Session Termination & Auto-Creation:** Sessions can be terminated explicitly (`DELETE /api/sessions/<id>`) or implicitly after an idle timeout (default 30 minutes). The CLI auto-creates a real session if `--session <id>` is omitted during `tasks send`.
- **Task Creation & Management:** Tasks are primarily emergent from conversation (via `Loop.SendMessage()` and `Loop.CreateTask()`), but can also be created manually via the API (`POST /api/tasks`). Scheduled tasks use a cron-based scheduler with a 10-second granularity tick loop.
- **Task Management as a Discoverable Skill:** Previously, task management was baked into the agent loop and not exposed to the LLM. It has now been implemented as a discoverable skill (`builtin/task_management/SKILL.md`) with LLM-visible tools: `list_tasks`, `cancel_task`, `schedule_task`, `defer_task`, and `task_log`.
- **OpenShell Wiring:** The scheduler uses OpenShell's cron API and accepts a `RunCommandFunc` adapter for sandbox execution. A previous gap where the fallback path returned "exec not yet connected to OpenShell" has been resolved.

## State Management Issues & Proposals (Implicit State Machines)
- **The Problem:** Norman had **7 implicit state machines** scattered across the application logic layer (agent loop, skills, budget, scheduler, wiki, notifications, memory store). They relied on ad-hoc patterns like booleans, slices, bitmasks, or filesystem layouts. This led to:
  - **No single source of truth:** "Official" API states (e.g., `protocol.TaskStatus`) and "real" application states could diverge.
  - **No graceful shutdown guarantee:** `MarkIdle()` was fire-and-forget.
  - **No transition guards or state history:** Skills could be "deactivated" without validation, and reasons for deactivation or staleness were not persisted.
  - **Inconsistent naming:** e.g., `TaskStatus` used `pending/running/completed/failed/cancelled/scheduled`, while scheduler tasks used `scheduled/running/completed/failed`.
- **The Proposal & Implementation:** All 7 state machines were formalized with Go enums, transition guards, and `Valid()` methods:
  1.  **Agent Loop Processing State:** `LoopIdle`, `LoopProcessing`
  2.  **Skill Activation State:** `SkillInactive`, `SkillActive`, `SkillDeactivated`
  3.  **Budget State:** `BudgetNormal`, `BudgetWarn`, `BudgetCritical`
  4.  **Scheduler Task State:** `Scheduled`, `Running`, `Completed`, `Failed`
  5.  **Wiki Entry State:** `EntryActive`, `EntryStale`, `EntryArchived`
  6.  **Notification Severity:** `NotifyInfo`, `NotifyWarn`, `NotifyError`
  7.  **Archive Status:** `ArchivePending`, `ArchiveComplete`, `ArchiveFailed`

## Task/Session Lifecycle Concerns (Cleanup, History, and Gaps)
- **Session History Gaps (Resolved):** The API spec included a `SessionTurn` schema and `/history` endpoint, but the implementation did not wire them together. Turns are now persisted per-session as JSONL files at `base/turns/{sessionID}.jsonl`. The `SendMessage` handler atomically persists both user and assistant turns to this file.
- **Orphaned Files & Unbounded Task Growth (The Gaps):** Previously, archiving or deleting a session left orphaned `.jsonl` turns files on disk. Furthermore, the agent loop's in-memory `tasks` map and the `base/tasks/` directory grew unbounded, with no cap on how many task `.json` files accumulated per session. 
- **Responsibility Boundaries (The Proposal):** To solve shared responsibility ambiguity, explicit boundaries were established:
  - **Agent Loop:** Owns the in-memory `tasks` map, task cap enforcement, and calls the store's `DeleteTask()` utility.
  - **Server Handler:** Owns session lifecycle events and `.jsonl` turns file removal on delete/archive.
  - **Store:** Owns file I/O primitives (`PersistTurn`, `LoadSessionTurns`, `DeleteTask`).
- **Task Cap Enforcement:** A per-session task limit is enforced via the `max_tasks_per_session` system config (default: 10). When the cap is exceeded during `CreateTask()`, the agent loop enforces an LRU eviction via `evictOldestTask()`, which deletes the oldest task's `.json` file and removes it from the in-memory map.
- **Cleanup Paths (Resolved):** 
  - **DeleteSession:** Removes the session JSON, the `.jsonl` turns file, and iterates over all stored tasks to call `store.DeleteTask()` for tasks with the matching `SessionId`.
  - **ArchiveSession:** Archives the session to a `.archive.json` file, removes the `.jsonl` turns file, and removes all associated task `.json` files.
