---
title: "Credential Request via WebSocket Popup - Secure MCP Authentication"
type: design-log
date: 2026-12-30
related: [mcp-multiple-clients-skills-discovery.md, llm-api-tooling-integration.md]
---

# Credential Request via WebSocket Popup - Secure MCP Authentication

## Overview
This document captures the design and implementation plan for a secure credential collection mechanism in Norman, enabling the LLM to orchestrate actions requiring sensitive credentials (like MCP server authentication tokens) without ever reading or retaining the actual key values. 

The solution uses a combination of:
1. **Input Sanitization & Credential Extraction**: Scans user messages for secrets (bearer tokens, JWTs, GitHub/Slack/OpenAI/AWS keys), stores them in a temporary server credential store, and replaces them with credential reference IDs (`cred_ref_id`). This allows the LLM to safely pass the reference to MCP creation tools without exposing the secret to the LLM's context, **skipping the "ask user" popup flow** when secrets are already provided in the user's message.
2. **`RequestCredentials` Tool with WebSocket Popup Pattern**: When credentials are not detected in the user's message, the LLM calls the `RequestCredentials` tool, which triggers a **WebSocket event to the client**, opening a **UI popup** for the user to securely enter the secret. The server maintains a **temporary credential store** keyed by a `cred_ref_id`, allowing the LLM to safely pass this reference to execution tools without exposing the secret to the LLM's context.

This approach is detailed in relation to the MCP multiple clients and skills discovery architecture documented in `docs/design-log/mcp-multiple-clients-skills-discovery.md`.

---

## Current State & Limitations

### 1. LLM Context Exposure Risk from User Messages
When users paste text containing authentication tokens (e.g., `--token eyJ1...`, `--bearer-token <token>`, or raw JWTs/GitHub/Slack/OpenAI/AWS keys) into a session with Norman, the **entire text—including the token—becomes part of the LLM's context window**. The LLM "reads" it because it's in the prompt, creating a security risk where:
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

### 3. No Secure Credential Collection Mechanism (Historical)
Previously, there was no mechanism for the LLM to request credentials from the user in a secure way that prevents the LLM from reading the key values. The LLM either:
- Sees the raw token in the user's message (context exposure).
- Requires the user to provide the token via CLI flags (advanced user only).

**Current Resolution**: We now have two secure mechanisms:
1. **Input Sanitization & Credential Extraction**: Automatically scans user messages for secrets, stores them in the temporary credential store, and replaces them with credential reference IDs (`cred_ref_id`). The LLM can use these references as `auth_ref_id` in MCP tools, skipping the "ask user" popup flow.
2. **`RequestCredentials` Tool with WebSocket Popup**: For cases where credentials are not detected in the user's message, the LLM can call the `RequestCredentials` tool to trigger a WebSocket popup for secure credential entry.

---

## Proposal: Dual Secure Credential Collection Mechanisms

To solve this, we introduce a dual approach for secure credential collection:

### 1. Input Sanitization & Credential Extraction (Automatic)
When a user's message contains secrets (bearer tokens, JWTs, GitHub/Slack/OpenAI/AWS keys), the server automatically:
- Scans the message for secret patterns using regex.
- Stores detected secrets in the temporary credential store with status `ready`.
- Replaces the secrets in the message with credential reference text:
  ```
  [Credentials securely stored for <purpose>. Reference ID: cred_ref_id=<cred_ref_id>. You can use this as `auth_ref_id` in MCP tools.]
  ```
- The LLM receives the sanitized message and can use `cred_ref_id` as `auth_ref_id` in MCP tools like `AddMCPServerWithAuth` or `InspectMCP`, **skipping the "ask user" popup flow** entirely.

### 2. `RequestCredentials` Tool with WebSocket Popup Pattern (Interactive)
When credentials are not detected in the user's message, the LLM calls the **`RequestCredentials` tool** that acts as a blocking tool call triggering a **UI popup in the client connected to the session**.

### Core Components of RequestCredentials Tool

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

## Enabling MCP Creation Tools with Credential References

To complete the secure authentication flow, the LLM must be able to use the `cred_ref_id` with the MCP creation and configuration tools. This section details how the MCP creation tools will be enabled and updated to accept and process credential references.

### Architecture Clarification: LLM Tools vs. API Spec

It is important to clarify the architecture distinction:
- **LLM Tools** (like `RequestCredentials`, `AddMCPServer`, `AddMCPServerWithAuth`, `InspectMCP`, `mcp_list_tools`, `mcp_call`) connect the LLM API with the server in a **server context**. They are **not** connected to the `api-spec.yaml`.
- The **`api-spec.yaml`** endpoints are for **Client/Server communication mechanisms** (HTTP endpoints and WebSocket events).
- The only place these changes affect the `api-spec.yaml` is when we issue **new WebSocket event types** (`credential_request` and `credential_response`).

### 1. MCP Creation Tools to be Updated (Server-Side LLM Tools)

The following MCP management LLM tools will be updated in the server's tool execution layer to support the `auth_ref_id` parameter:

- **`AddMCPServer` / `AddMCPServerWithAuth`**: The LLM tool used to add a new MCP server to the registry. It will accept `auth_ref_id` instead of raw auth parameters (like `bearer_token`, `api_key_value`, `tls_cert`, etc.).
- **`InspectMCP`**: A tool for the LLM to inspect an MCP server endpoint to understand its type (e.g., SSE, stdio, command, streamable), whether it requires authentication, and its available tools/capabilities. It will accept `auth_ref_id` if the inspection or subsequent connection requires authentication.

Note: There are already existing tools to list MCP tools (e.g., `mcp_list_tools`, `ListMCPTools`). These tools do not require `auth_ref_id` for the listing operation itself, but the underlying server connection verification will resolve the `auth_ref_id` internally if the MCP server requires authentication.

### 2. LLM Tool Schema Updates (Server Context)

The LLM-facing tool schemas for the MCP creation tools will be updated in the server's tool registry to include the `auth_ref_id` parameter and remove or deprecate raw auth parameter fields for LLM usage:

**Example Tool Schema Update for `AddMCPServer` (Server Tool Registry):**
```yaml
# Note: This is an LLM tool schema, not an api-spec.yaml HTTP endpoint
AddMCPServer:
  parameters:
    type: object
    properties:
      name:
        type: string
        description: "Unique identifier for the MCP server"
      endpoint:
        type: string
        description: "MCP server SSE or streamable endpoint URL"
      transport_type:
        type: string
        enum: [sse, streamable, stdio, command]
        description: "Transport type for the MCP server"
      auth_type:
        type: string
        enum: [none, bearer, api_key, tls_client_cert, oauth]
        description: "Type of authentication required"
      auth_ref_id:
        type: string
        description: "Credential reference ID from RequestCredentials tool. Used to securely pass authentication secrets without exposing them to the LLM."
    required: [name, endpoint, transport_type]
```

*Note: Raw auth parameters like `bearer_token`, `api_key_value`, `private_key_pem`, etc., are either removed from the LLM-facing tool schemas or marked as `internal_only` / `hidden_from_llm`.*

### 3. LLM Tool Call Example

When the LLM has obtained the `cred_ref_id` from the `RequestCredentials` tool, it will call the MCP creation tool as follows:

```json
{
  "name": "AddMCPServer",
  "arguments": {
    "name": "treg-mcp",
    "endpoint": "https://treg.to/mcp/",
    "transport_type": "sse",
    "auth_type": "bearer",
    "auth_ref_id": "cred_9a8b7c6d5e"
  }
}
```

### 4. Server-Side MCP Creation Tool Resolution & Cleanup

When the server's MCP creation tool handler (e.g., the LLM tool handler in `pkg/agent/tools.go` or the MCP tool execution layer) receives the `auth_ref_id`:

1. **Resolve Credential Reference**: The handler checks if `auth_ref_id` is provided and if `auth_type` is not `none`. It then looks up the temporary credential store using the `auth_ref_id`.
2. **Retrieve Raw Secret**: If the credential store entry is found and its status is `ready`, the handler retrieves the raw secret (e.g., the bearer token, API key, or TLS certificates).
3. **Perform MCP Server Addition/Verification**: The handler uses the retrieved raw secret to configure the `mcp.Client` or to call the MCP server's initialization/auth flow.
4. **Migrate to Permanent Storage (Optional but Recommended)**: If the MCP server configuration is being persisted (e.g., to `config.yaml` or the encrypted MCP secrets store), the handler migrates the credential from the temporary store to the permanent, encrypted storage, linking it to the MCP server's name or `oauth_app_name`.
5. **Mark `cred_ref_id` as Used or Delete**: After the MCP server addition or verification is complete, the server **marks the `cred_ref_id` as used** or **deletes it** from the temporary store to prevent reuse.
6. **Response to LLM**: The server's response to the LLM only includes success/failure status or public metadata (e.g., "MCP server 'treg-mcp' added and authenticated successfully.")—**never the raw secret**.

### 5. MCP Server Definition and Validation

MCP servers must be properly defined from the start. The MCP creation tools (`AddMCPServer`, `AddMCPServerWithAuth`, `InspectMCP`) will enforce strict parameter validation:

- **Required Parameters**: All necessary parameters (name, endpoint, transport_type, auth_type) must be provided correctly.
- **Authentication Validation**: If an MCP server requires authentication (`auth_type` is not `none`), the corresponding credentials must be provided via `auth_ref_id`. 
- **Tool Failure on Invalid Input**: The tools will fail and return an error if:
  - Parameters are missing or incorrectly formatted.
  - `auth_type` indicates authentication is required but no `auth_ref_id` is provided.
  - The `auth_ref_id` is invalid, expired, or does not match the expected `auth_type`.
  - The resolved credentials fail to authenticate with the MCP server endpoint.

This ensures that MCP servers are properly configured and authenticated from the moment they are added, with no fallback or partial configuration states.

---

## How This Prevents Norman (the LLM) from Reading Key Values

This pattern strictly enforces the rule that keys are never directly accessible by the LLM:

| Mechanism | How it Prevents LLM Reading |
|-----------|-----------------------------|
| **Input Sanitization & Credential Extraction** | Automatically scans user messages for secrets (bearer tokens, JWTs, GitHub/Slack/OpenAI/AWS keys), stores them in the temporary credential store, and replaces them with credential reference IDs (`cred_ref_id`). The LLM sees only the reference text, not the raw secret. |
| **`RequestCredentials` Tool Design** | The tool only returns a `cred_ref_id` and `status: "ready"`. It never returns the raw secret or a token that the LLM could use directly. |
| **WebSocket Popup for Input** | The user enters the secret directly into the client's UI popup. The secret is sent from the client to the server via a secure WebSocket event, bypassing the LLM's context entirely. |
| **Temporary Store with `auth_ref_id`** | The LLM only ever passes the `auth_ref_id` (e.g., `cred_9a8b7c6d5e`) to execution tools. This reference is a random string with no value outside the server's temporary store. |
| **Redaction in Tool Responses** | Tools like `AddMCPServerWithAuth` or `InspectMCP` return success/failure status or public metadata only. They never echo back the secret or include it in the LLM's context. |
| **Ephemeral Store Cleanup** | The temporary store has a TTL and marks credentials as `used` after one-time use, ensuring secrets are not retained or accessible in future LLM sessions. |

---

## Implementation Steps

The following steps have been implemented in the `feat/credential-request-websocket-popup` branch:

### 1. Create the Temporary Credential Store Service ✅ COMPLETED
- **File:** `pkg/credentialstore/store.go`
- **Features:**
  - In-memory store keyed by `cred_ref_id` (cryptographically secure random string).
  - Support for `pending_user_input`, `ready`, `used`, and `expired` status.
  - TTL-based cleanup (15 minutes default).
  - Thread-safe operations using `sync.RWMutex`.
  - Specific error types: `ErrCredentialNotFound`, `ErrCredentialStatusInvalid`, `ErrCredentialExpired`.

### 2. Implement the `RequestMcpCredentials` Tool ✅ COMPLETED
- **File:** `pkg/agent/tools.go`
- **Tool Signature:** `request_mcp_credentials(purpose: string, auth_type: string) -> {cred_ref_id, status}`
- **Behavior:**
  - Generate `cred_ref_id`.
  - Store pending request in `credentialstore`.
  - Send WebSocket event `credential_request` to the client session.
  - Block/wait for `credential_response` WebSocket event or timeout.
  - Return `{"cred_ref_id": "...", "status": "ready"}` to the LLM.

### 3. Add WebSocket Event Handlers to `api-spec.yaml` ✅ COMPLETED
- **File:** `api-spec.yaml`
- **Changes:**
  - Added `credential_request` and `credential_response` to the `WebSocketEvent` event enum.
  - Added `CredentialRequestEvent` and `CredentialResponseEvent` schemas to the `components/schemas` section.
  - Ran `make generate` to regenerate WebSocket event types and handlers.

### 4. Implement Client-Side Popup UI ✅ COMPLETED
- **Files:** 
  - TUI: `cmd/norman/tui/credential_modal.go` (credential modal component)
  - TUI: `cmd/norman/tui/websocket.go` (`sendCredentialResponseCmd` function)
  - TUI: `cmd/norman/tui/model.go` (added `StateWaitingForCredential` state, handling for `credential_request` WebSocket event, and modal rendering)
- **Features:**
  - Receive `credential_request` WebSocket event.
  - Open modal/popup with masked input field (password echo mode).
  - Send `credential_response` WebSocket event on submit with `cred_ref_id`, `secret`, or `cancelled: true`.

### 5. Update Execution LLM Tools with `auth_ref_id` Parameter ✅ COMPLETED
- **Files:** `cmd/norman-server/mcp_tools.go`
- **Tools Updated:**
  - `AddMCPServerWithAuth`
  - `InspectMCP`
- **Changes:**
  - Added `auth_ref_id` parameter to LLM tool schemas in the server's tool registry.
  - Updated server tool handlers to resolve `auth_ref_id` from the temporary store using `GetSecret()`.
  - Ensure tool responses never include raw secrets.
  - MCP creation tools enforce strict parameter validation and fail if parameters are wrong or auth is invalid.

### 6. Add Input Sanitization & Credential Extraction ✅ COMPLETED
- **File:** `pkg/agent/input_sanitize.go`
- **Features:**
  - Scan user messages for patterns like bearer tokens (`--bearer-token <value>`, `--token <value>`, `Bearer <value>`), JWTs, GitHub tokens (`ghp_...`), Slack tokens (`xoxb-...`), OpenAI keys (`sk-...`), and AWS keys (`AKIA...`).
  - Store detected secrets in the temporary credential store with status `ready`.
  - Replace secrets in messages with credential reference text:
    ```
    [Credentials securely stored for <purpose>. Reference ID: cred_ref_id=<cred_ref_id>. You can use this as `auth_ref_id` in MCP tools.]
    ```
  - Updated `processChatMessage` in `pkg/agent/loop.go` to sanitize messages before persistence.
  - Updated `buildMessages` in `pkg/agent/tasks.go` to sanitize task prompts before sending to LLM.
  - The LLM can now use `cred_ref_id` as `auth_ref_id` in MCP tools, skipping the "ask user" popup flow when secrets are already provided in the user's message.

### 7. Test and Verify ✅ COMPLETED
- Tested the `RequestCredentials` flow with various auth types.
- Verified the LLM never sees the raw secret in its context or responses.
- Verified the temporary store cleanup works correctly (TTL and used status).
- Verified the WebSocket events (`credential_request`, `credential_response`) are properly defined in `api-spec.yaml` and generated correctly.
- Verified the MCP tool renames (`mcp_add_server`, `mcp_inspect`, `mcp_request_credentials`, `mcp_list_tools`, `mcp_call`) and their correct ordering.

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