---
title: "Credential Request via WebSocket Popup - Secure MCP Authentication"
type: design-log
date: 2026-12-30
related: [mcp-multiple-clients-skills-discovery.md, llm-api-tooling-integration.md]
---

# Credential Request via WebSocket Popup - Secure MCP Authentication

## Overview
This document captures the design and implementation plan for a secure credential collection mechanism in Norman, enabling the LLM to orchestrate actions requiring sensitive credentials (like MCP server authentication tokens) without ever reading or retaining the actual key values. 

The solution uses a **`RequestCredentials` tool** that triggers a **WebSocket event to the client**, opening a **UI popup** for the user to securely enter the secret. The server maintains a **temporary credential store** keyed by a `cred_ref_id`, allowing the LLM to safely pass this reference to execution tools without exposing the secret to the LLM's context.

This approach is detailed in relation to the MCP multiple clients and skills discovery architecture documented in `docs/design-log/mcp-multiple-clients-skills-discovery.md`.

---

## Current State & Limitations

### 1. LLM Context Exposure Risk
When users paste text containing authentication tokens (e.g., `--token eyJ1...` or `--bearer-token <token>`) into a session with Norman, the **entire text—including the token—becomes part of the LLM's context window**. The LLM "reads" it because it's in the prompt, creating a security risk where:
- The LLM could include the token in its responses to the user.
- The LLM could use the token in tool calls (e.g., calling an `AddMCPServer` tool with the token in the arguments).
- The token could be logged in the session transcript or memory store.

### 2. CLI-Based Credential Input is for Advanced Users
The current MCP authentication flow requires users to provide credentials via CLI flags:
```bash
./dist/norman mcp add my-mcp --endpoint http://localhost:8080/sse --auth-type bearer --bearer-token <token>
```

This approach:
- Exposes secrets to shell history and process lists.
- Requires advanced CLI knowledge from the user.
- Does not provide a seamless, interactive flow for all users.

### 3. No Secure Credential Collection Mechanism
There is currently no mechanism for the LLM to request credentials from the user in a secure way that prevents the LLM from reading the key values. The LLM either:
- Sees the raw token in the user's message (context exposure).
- Requires the user to provide the token via CLI flags (advanced user only).

---

## Proposal: `RequestCredentials` with WebSocket Popup Pattern

To solve this, we introduce a **`RequestCredentials` tool** that acts as a **synchronous blocking tool call** (or a tool that waits for a WebSocket response) triggering a **UI popup in the client connected to the session**.

### Core Components

1. **`RequestCredentials(purpose: string, auth_type: string)` Tool**
   - The LLM calls this tool when it identifies that an MCP server (or any tool) requires authentication, but it should not handle the raw secret.
   - The server generates a `cred_ref_id` (e.g., `cred_9a8b7c6d5e`) and stores a "pending" request in a temporary server store.
   - The server sends a **WebSocket event** to the client connected to the current session.
   - The server's `RequestCredentials` tool handler **blocks** (waits) for the client's response via the WebSocket, or **times out** after a set period (e.g., 5–10 minutes).

2. **WebSocket Event & Client Popup**
   - The server emits a `credential_request` WebSocket event to the client session.
   - The client receives this event and opens a modal/popup in the UI with a masked input field for the secret.
   - The user submits the secret via the popup, and the client sends a `credential_response` WebSocket event back to the server.

3. **Server Temporary Store & Tool Resolution**
   - The server maintains a secure, short-lived temporary store (in-memory or encrypted short-term storage) keyed by `cred_ref_id`.
   - Once the secret is received, the server marks the entry as `ready` and unblocks the `RequestCredentials` tool.
   - The `RequestCredentials` tool returns `{"cred_ref_id": "...", "status": "ready"}` to the LLM (never the secret).
   - The LLM then calls execution tools (e.g., `AddMCPServerWithAuth`) with the `auth_ref_id` parameter.
   - The server resolves the `auth_ref_id`, performs the action, and cleans up the temporary store.

---

## WebSocket Event & Client Popup Interaction

### Server -> Client WebSocket Event

When the `RequestCredentials` tool is called, the server emits a WebSocket event to the client session:

```json
{
  "type": "credential_request",
  "cred_ref_id": "cred_9a8b7c6d5e",
  "purpose": "treg MCP server auth",
  "auth_type": "bearer",
  "timeout_seconds": 300
}
```

### Client-Side Popup (Web UI or TUI)

The client receives this event and opens a modal/popup in the UI:

- **Title:** "Authentication Required"
- **Message:** "Norman needs credentials to authenticate with: *treg MCP server auth* (Type: *bearer*)"
- **Input Field:** A masked text input field where the user can paste or type the secret (e.g., the bearer token). The input is masked (e.g., `******`) to prevent shoulder-surfing, and it is not echoed to any logs or the LLM.
- **Buttons:** 
  - `[Submit Credentials]` 
  - `[Cancel / Timeout]`

### Client -> Server Response

Once the user clicks `[Submit Credentials]`, the client sends the secret back to the server via a WebSocket event:

```json
{
  "type": "credential_response",
  "cred_ref_id": "cred_9a8b7c6d5e",
  "secret": "eyJ1aWQiOjIyMTAxNiwidHYiOjAsImF1ZCI6ImlkZW50aXR5Iiwib3JnIjoicGlsYXJkaS1zLXRlYW0iLCJrZyI6NDkxNTc1MTA1LCJzY3AiOiJ0ZWFtIn0.MKCOrdYp9_aPBvsoeL9vfXNHwAuAR2qQWSu2z1PBZK0"
}
```

---

## Server Temporary Store & Tool Resolution

### Temporary Credential Store

The server maintains a secure, short-lived temporary store (in-memory or encrypted short-term storage) keyed by `cred_ref_id`:

- **Key:** `cred_9a8b7c6d5e`
- **Value:** `{ purpose: "treg MCP server auth", auth_type: "bearer", secret: "...", status: "ready", created_at: timestamp, used: false }`
- **TTL:** 15 minutes (to ensure credentials are not stored indefinitely if the session is abandoned).

### Unblocking the `RequestCredentials` Tool

Once the server receives the `credential_response` and stores the secret in the temporary store, it marks the entry as `ready` and **unblocks the `RequestCredentials` tool handler**.

The `RequestCredentials` tool then returns to the LLM:
```json
{
  "cred_ref_id": "cred_9a8b7c6d5e",
  "status": "ready"
}
```
*(Note: The LLM does **not** receive the secret. It only receives the `cred_ref_id` and the `ready` status.)*

---

## LLM Safely Passing Credentials to Tools

Now that the credentials are securely stored and the `cred_ref_id` is ready, the LLM can safely pass this reference to tools that require authentication, such as `AddMCPServerWithAuth` or `VerifyMCPConnection`.

### Tool Signature Example

`AddMCPServerWithAuth(name: string, endpoint: string, transport_type: string, auth_type: string, auth_ref_id: string)`

### LLM Tool Call

```json
{
  "name": "AddMCPServerWithAuth",
  "arguments": {
    "name": "treg-mcp",
    "endpoint": "https://treg.to/mcp/",
    "transport_type": "sse",
    "auth_type": "bearer",
    "auth_ref_id": "cred_9a8b7c6d5e"
  }
}
```

### Server Resolution & Cleanup

1. The server's `AddMCPServerWithAuth` handler receives `auth_ref_id="cred_9a8b7c6d5e"`.
2. It looks up the temporary store, retrieves the raw secret, and performs the MCP server addition or verification.
3. After the action is complete, the server **marks the `cred_ref_id` as used** or **deletes it** from the temporary store to prevent reuse.
4. The server's response to the LLM only includes success/failure status or public metadata—**never the raw secret**.

---

## How This Prevents Norman (the LLM) from Reading Key Values

This pattern strictly enforces the rule that keys are never directly accessible by the LLM:

| Mechanism | How it Prevents LLM Reading |
|-----------|-----------------------------|
| **`RequestCredentials` Tool Design** | The tool only returns a `cred_ref_id` and `status: "ready"`. It never returns the raw secret or a token that the LLM could use directly. |
| **WebSocket Popup for Input** | The user enters the secret directly into the client's UI popup. The secret is sent from the client to the server via a secure WebSocket event, bypassing the LLM's context entirely. |
| **Temporary Store with `auth_ref_id`** | The LLM only ever passes the `auth_ref_id` (e.g., `cred_9a8b7c6d5e`) to execution tools. This reference is a random string with no value outside the server's temporary store. |
| **Redaction in Tool Responses** | Tools like `AddMCPServerWithAuth` or `VerifyMCPConnection` return success/failure status or public metadata only. They never echo back the secret or include it in the LLM's context. |
| **Ephemeral Store Cleanup** | The temporary store has a TTL and marks credentials as `used` after one-time use, ensuring secrets are not retained or accessible in future LLM sessions. |

---

## Implementation Steps

To implement this feature, the following steps should be taken in a new branch:

### 1. Create the Temporary Credential Store Service
- **File:** `pkg/server/credentialstore/store.go`
- **Features:**
  - In-memory store keyed by `cred_ref_id` (UUID or cryptographically secure random string).
  - Support for `pending_user_input` and `ready` status.
  - TTL-based cleanup (e.g., 15 minutes).
  - Thread-safe operations (mutex or sync.Map).

### 2. Implement the `RequestCredentials` Tool
- **File:** `pkg/agent/tools.go` or `internal/api/mcp_auth.go`
- **Tool Signature:** `RequestCredentials(purpose: string, auth_type: string) -> {cred_ref_id, status}`
- **Behavior:**
  - Generate `cred_ref_id`.
  - Store pending request in `credentialstore`.
  - Send WebSocket event `credential_request` to the client session.
  - Block/wait for `credential_response` WebSocket event or timeout.
  - Return `{"cred_ref_id": "...", "status": "ready"}` to the LLM.

### 3. Add WebSocket Event Handlers
- **File:** `internal/api/websocket.go` or `pkg/server/ws/handler.go`
- **Events:**
  - `credential_request`: Sent from server to client.
  - `credential_response`: Received from client to server.
- **Behavior:**
  - Handle `credential_response` and update the temporary store.
  - Unblock the `RequestCredentials` tool handler.

### 4. Implement Client-Side Popup UI
- **Files:** 
  - Web UI: `cmd/norman-web/ui/src/components/CredentialRequestPopup.tsx` (or similar)
  - TUI: `cmd/norman/tui/credential_popup.go` (or similar)
- **Features:**
  - Receive `credential_request` WebSocket event.
  - Open modal/popup with masked input field.
  - Send `credential_response` WebSocket event on submit.

### 5. Update Execution Tools with `auth_ref_id` Parameter
- **Files:** `api-spec.yaml`, `pkg/agent/tools.go`, `internal/api/mcp_auth.go`
- **Tools to Update:**
  - `AddMCPServerWithAuth`
  - `VerifyMCPConnection`
  - Any other tools requiring authentication
- **Changes:**
  - Add `auth_ref_id` parameter to tool schemas.
  - Update server handlers to resolve `auth_ref_id` from the temporary store.
  - Ensure tool responses never include raw secrets.

### 6. Add Input Sanitization (Optional but Recommended)
- **File:** `pkg/server/preprocess/sanitize.go`
- **Features:**
  - Scan user messages for patterns like `--token <value>`, JWTs, or `--bearer-token <value>`.
  - Replace with `<REDACTED_AUTH_TOKEN>` before sending to the LLM's context window.

### 7. Update API Spec and Generate Code
- **File:** `api-spec.yaml`
- **Changes:**
  - Add `RequestCredentials` tool endpoint/schema.
  - Add `auth_ref_id` parameter to relevant tool schemas.
  - Run `make generate` to regenerate protocol types and handlers.

### 8. Test and Verify
- Test the `RequestCredentials` flow with various auth types (bearer, api_key, tls_client_cert).
- Verify the LLM never sees the raw secret in its context or responses.
- Verify the temporary store cleanup works correctly (TTL and used status).

---

## Principles Alignment

- **Security First:** Secrets are never exposed to the LLM's context window or logged in transcripts.
- **User Accessibility:** The WebSocket popup approach works for all users, not just advanced CLI users.
- **Modularity:** The credential store and WebSocket handlers are isolated components that can be tested and maintained independently.
- **No Hacky Solutions:** The credential reference pattern is a clean, scalable solution that separates orchestration (LLM) from security (server/client infrastructure).
- **Simplicity:** The LLM only needs to call `RequestCredentials` and pass the `cred_ref_id` to execution tools, without needing to understand the underlying authentication mechanics.

---

## Related Documentation

- [MCP Multiple Clients & Skills Discovery - Progressive Disclosure](../design-log/mcp-multiple-clients-skills-discovery.md)
- [LLM API Tooling Integration](../design-log/llm-api-tooling-integration.md)