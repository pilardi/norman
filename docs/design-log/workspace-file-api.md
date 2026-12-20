---
title: "Workspace File API & Artifact Export"
type: assessment
status: implemented
date: 2026-12-19
author: Pablo (via goose)
related: [workspaces-skills-memory-system.md, llm-api-tooling-integration.md]
---

# Workspace File API & Artifact Export

## TL;DR — Decisions for the Implementer

- **Path-based file reference, no ID.** Files are workspace-scoped; the path is the direct reference. No server-side ID record, no metadata record, no dedup arbitration. Simpler agent workflow.
- **OpenShell stays.** norman's runtime is not containerized today (runs on host), but the sandbox backend is containerized (OpenShell podman/docker). A future Docker distribution would containerize the runtime. microsandbox (microVMs) doesn't fit this containerized environment — discarded.
- **Transfer mechanism: SSH-proxy/tar fallback.** OpenShell SDK `FileInterface` (Upload/Download) exists but is capability-gated (`ErrTransportNotAvailable`) — SSH file-transfer transport unimplemented. SSH-proxy/tar-over-SSH fallback verified working (CLI `sandbox download`/`upload`, bytes intact both directions).
- **API contract: file upload/download from workspace store.** Workspace-scoped, path-based. Upload: sandbox path → workspace store path. Download: workspace store path → client bytes. Artifact export links built on top of download endpoint.
- **Workspace store storage only.** All file operations (upload, download, metadata, list) go directly to/from the workspace store (sandbox) via SDK or SSH-proxy/tar fallback. Never stored on the server file system.
- **Agent tool returns path + metadata only.** `publish_file`/`fetch_file` dispatch to server endpoints, `ToolResult` returns path + size, never bytes into LLM context.

## Background

norman generates artifacts in sandbox (images, zip files) but has no way to export them as links to the user. The original use case: user asks norman to generate a file, norman creates it in sandbox, but norman can't share a link. We need a file upload/download API from workspace, and artifact export links built on top.

Initial proposal considered OpenShell SDK `FileInterface` (capability-gated) + SSH-proxy/tar fallback. Also considered microsandbox (microVMs) as alternative runtime — but norman's containerized environment doesn't fit. Path-based reference chosen over file ID (simpler, no arbitration).

## Problem

- norman generates files in sandbox but has no export mechanism.
- OpenShell SDK `FileInterface` is capability-gated (`ErrTransportNotAvailable`) — no SSH file-transfer transport.
- File ID approach would require arbitration between agent sandbox path and server-side ID, adding complexity to agent workflow.
- Path-based reference is simpler: workspace-scoped, no ID, no metadata, no dedup.

## Prior Art / Adjacent Mechanisms

- **OpenShell SDK `FileInterface`** (`openshell/v1/file.go`, `file_client.go`) — Upload/Download primitives exist but capability-gated. `defaultSSHTransport.available()` returns false. SSH-proxy/tar fallback needed.
- **SSH-proxy/tar fallback** (verified via CLI `sandbox download`/`upload`) — SSH session (`CreateSshSession` RPC → token + gateway host/port) + `ssh` with `ProxyCommand=openshell ssh-proxy` (token-mode relay) + tar-over-SSH streaming. Bytes intact both directions.
- **norman's exec** (`cat`/`printf` via `RunCommand`) — shell-wrapped file I/O, slow for binaries.
- **Workspace lifecycle** (`pkg/env/workspace.go`) — 3-state model (active/stopped/purge), auto-stop after 7 idle days. Server-side file storage survives workspace lifecycle, purged with workspace.
- **Agent tool dispatch** (`pkg/agent/tools.go`) — `dispatchToolCall` serializes results into `ToolResult`. Tool must return metadata only (path, size), never bytes into LLM context.

## Questions & Answers

**Q: Why path-based instead of file ID?**
A: Files are already workspace-scoped. Path is the direct reference — no ID generation, no arbitration between sandbox path and server ID, simpler agent workflow. Dedup not an issue (same path = same file). Path changes don't break workspace-scoped references.

**Q: Why discard microsandbox?**
A: norman's environment is containerized (OpenShell containers, host runtime). microsandbox uses microVMs (hardware isolation via KVM/libkrunfw) — doesn't fit containerized environment. CGO/FFI build complexity, runtime installation overhead, beta risk. Containers sufficient for norman's needs; microVMs overkill.

**Q: Transfer mechanism — SDK FileInterface or SSH-proxy/tar?**
A: SDK `FileInterface` capability-gated (`ErrTransportNotAvailable`). SSH-proxy/tar fallback verified working today. Use SSH-proxy/tar as working path, SDK `FileInterface` when transport becomes available.

**Q: Where are files stored?**
A: Files are stored exclusively in the workspace store (sandbox), never on the server file system. Upload pushes to the workspace store, download pulls from the workspace store, metadata and list operations query the workspace store.

## Design

### API endpoints (workspace-scoped, path-based, workspace store operations)

- `POST /api/workspaces/{name}/files/upload` — upload (sandbox path → workspace store path). Request: sandbox path + target workspace store path. Response: workspace store path + metadata (name, size).
- `GET /api/workspaces/{name}/files/{path}` — download (workspace store path → client bytes). Response: binary bytes.
- `GET /api/workspaces/{name}/files/{path}/metadata` — get file metadata (size, updated_at, created_at) from workspace store. Response: file metadata object.
- `GET /api/workspaces/{name}/files` — list files (workspace-scoped, path-based) from workspace store.

### Transfer layer in `pkg/env`

- Encapsulate SDK `Files()` with capability detection (`errors.Is(err, v1.ErrTransportNotAvailable)`) + SSH-proxy/tar fallback (verified via CLI `sandbox download`/`upload`).
- All file operations go directly to/from the workspace store (sandbox). Never store files on the server file system.
- Errors logged, no hardcoding.

### Server handler `cmd/norman-server/files.go`

- Upload: push bytes to workspace store (sandbox) via `PushFileToSandbox` or SDK `Files().Upload()`.
- Download: pull bytes from workspace store (sandbox) via `PullFileFromSandbox` or SDK `Files().Download()`.
- Metadata: retrieve metadata from workspace store (sandbox).
- List: list files from workspace store (sandbox).
- No server-side file storage operations; files are never written to the server's local file system.

### Agent tool `publish_file`/`fetch_file` in `pkg/agent/tools.go`

- Dispatch to server endpoints via exec/curl (same pattern as `roger`).
- `ToolResult` returns path + metadata (path, size), never bytes into LLM context.

### Client surface

- CLI `files list`/`get`/`upload`/`download` via generated protocol client, path-based reference.

### Artifact export links (build on top)

- Download endpoint pulls bytes directly from workspace store (sandbox).
- Link valid while workspace exists (active/stopped), purged with workspace.
- Files are stored in the workspace store, not the server file system.

## Implementation Plan

**Phase 1 — Spec changes (source of truth first)**
1. `requirements.md`: add artifact-publication section (workspace-scoped file upload/download, artifact links valid until purge).
2. `api-spec.yaml`: new `file` tag, endpoints: upload, download, list (workspace-scoped, path-based).
3. `make generate` + `make lint`/`build`.

**Phase 2 — Transfer layer in `pkg/env`**
4. Encapsulate SDK `Files()` + SSH-proxy/tar fallback.
5. Config-driven paths, workspace-scoped prefix.
6. Capability detection, errors logged.

**Phase 3 — Server handler**
7. `cmd/norman-server/files.go`: upload (push to workspace store), download (pull from workspace store), metadata (from workspace store), list (from workspace store). No server-side file storage or purge-cleanup for server files.
8. `routes.go` registers via `protocol.RegisterHandlers`.

**Phase 4 — Agent tool**
9. `publish_file`/`fetch_file` in `pkg/agent/tools.go` dispatch.
10. `ToolResult` returns path + size only.

**Phase 5 — Client surface**
11. CLI `files list`/`get`/`upload`/`download` via generated protocol client.

**Phase 6 — Verification**
12. Unit tests for handler/purge-cleanup: `TestFilesDirLayout`, `TestListWorkspaceFilesHandler`, `TestDownloadWorkspaceFileHandler`, `TestUploadWorkspaceFileValidation`, `TestPurgeFilesStorageCleanup`.
13. E2E with mock gateway: `TestE2EFileUploadDownloadByteForByteWithMock`, `TestE2EFilePushPullWithMock` using `FakeWorkspaceManager` to implement `env.Workspace` interface, ensuring stateless tests without real OpenShell gateway dependency.
14. `golangci-lint run ./...`, all tests pass, 0 lint issues.

## Current Status

All phases (1-6) are completed. The workspace-file-api implementation is fully verified with unit and mock E2E tests:
- All `go test ./...` pass.
- `golangci-lint run ./...` reports 0 issues.
- E2E verification uses `FakeWorkspaceManager` (in-memory mock implementing `env.Workspace`) for upload → download → byte-for-byte comparison, avoiding stateful/environment-bound tests with a real OpenShell gateway.

## Examples

✅ Good: path-based reference, workspace-scoped, no ID arbitration.
❌ Bad: file ID approach — arbitration between sandbox path and server ID, complexity to agent workflow.

✅ Good: SSH-proxy/tar fallback verified working today.
❌ Bad: SDK `FileInterface` alone — capability-gated, no transfer.

✅ Good: all file operations go directly to/from the workspace store (sandbox), never to the server file system.
❌ Bad: storing files on the server file system under `BaseDir/files/<workspace>/<path>` — violates the principle that the agent reads only the workspace store.

## Trade-offs

- **Sacrificed**: file ID metadata/dedup/stability — path-based reference is simpler, no arbitration.
- **Sacrificed**: microsandbox (microVMs) — doesn't fit containerized environment, discarded.
- **Gained**: path-based reference, workspace-scoped, simpler agent workflow.
- **Gained**: SSH-proxy/tar fallback verified working, config-driven paths.