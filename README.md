<img width="1573" height="562" alt="norman" src="https://github.com/user-attachments/assets/0122bb6b-e5d6-4069-90f3-d92bf0fdc40d" />

[![CI](https://github.com/pilardi/norman/actions/workflows/go.yml/badge.svg)](https://github.com/pilardi/norman/actions/workflows/go.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)
[![Go](https://img.shields.io/badge/go-1.25-blue.svg)](https://go.dev/)

## The poor man's agent

A chat-first agent built entirely with local AI tools — **goose**, **Berd**, **Unsloth**, **llamacpp**, and **Qwen3.8**. No cloud dependencies required. No grand claims about what it can do. It is a work in progress, and it will probably never be "complete."

### Architecture at a glance

Norman runs as a **client–server** pair:

| Component | Role |
|---|---|
| `norman-server` | Long-lived HTTP + WebSocket daemon (Echo). Manages sessions, skills, memory, scheduler. Lives inside an OpenShell sandbox. |
| `norman` | CLI client. Sends messages to the server and displays responses. Supports interactive REPL chat with slash-commands (`/help`, `/close`, `/new`, `/switch`, `/history`, `/sessions list`, `/sessions show`). Also supports a TUI client with keyboard shortcuts. |

You start the server, then use the CLI (or any HTTP/WebSocket client) to talk to it. Planned future distribution: a Docker image and a web interface (the CLI is the primary interface today). For now you run the binaries directly from `dist/`.

### How to use it

**1. Start the server:**
```bash
./dist/norman-server -p llamacpp   # select provider (llamacpp, openai, etc.)
# or with debug logging:
./dist/norman-server --log-level debug -p default
```

The server reads config from `~/.norman/config.yaml` and uses the OpenShell gateway for agent isolation. By default it listens on `127.0.0.1:8080`.

**2. Talk to it via CLI:**
```bash
# Start an interactive REPL chat session in a workspace
./dist/norman sessions open my-project

# Or pipe a one-off message and exit (press Ctrl-D when done)
echo "What files changed this week?" | ./dist/norman sessions open my-project
```

**3. Slash-commands inside the REPL:**
| Command | Effect |
|---|---|
| `/help` | Show help |
| `/tasks` | List emergent scheduled tasks |
| `/close` | Close session (save transcript) |
| `/new` | Start a new session |
| `/history [N]` | Show last N messages with per-turn token usage |
| `/sessions list` | List all active sessions |
| `/sessions show <id>` | Show session information including token budget |
| `/switch <id>` | Switch to another session |
| `/archive <id>` | Archive a session's transcript |
| `/compress [--aggressive]` | Compress the session's conversation history |

**Real-time events:** While in the REPL, you'll also see server push events streamed live — task progress updates (`[ws] task_progress step=N`), budget compression notifications (`[ws] session_compressed budget threshold: 75%`), and system notifications.

**4. TUI Client (Terminal User Interface):**
For a richer terminal experience, you can use the TUI client which provides a visual interface with chat and event panels:
```bash
# Start the TUI client for a workspace
./dist/norman tui open my-project
```

**TUI Keyboard shortcuts:**
| Shortcut | Effect |
|---|---|
| `Tab` | Cycle focus: chat box → session history → event panel |
| `Up/Down` or `j/k` | Navigate session history viewport (when session history is focused) |
| `Enter` | Send message (when chat box focused), or open preview modal for selected message (when session history focused) |
| `Ctrl+L` | Clear chat |
| `Ctrl+H or /` | Open help overlay (shows full command list) |
| `Ctrl+S` | Open sessions switcher |
| `Ctrl+N` | Create new session |
| `Ctrl+Z` | Compress session |
| `Esc` | Exit preview modal or specific states; never exits from the main view |

Commands are also displayed in the textarea placeholder for immediate visibility.

**5. Manage sessions via CLI:**
```bash
# List active sessions
./dist/norman sessions list

# Show session details
./dist/norman sessions show <id>

# Show conversation history for a session
./dist/norman sessions history <id>

# Archive a session's transcript
./dist/norman sessions archive <id>

# Compress a session's conversation history
./dist/norman sessions compress <id> [--aggressive]
```

**6. Manage providers, workspaces and skills:**
```bash
# LLM provider configuration (type, endpoint, model, API key)
./dist/norman providers add myprovider --type openai --endpoint https://api.openai.com/v1 --model gpt-4o
./dist/norman providers list
./dist/norman providers get myprovider
./dist/norman providers update myprovider --type anthropic
./dist/norman providers delete myprovider

# Workspaces and skills
./dist/norman workspaces create api-migration
./dist/norman workspaces list
./dist/norman skills list
./dist/norman skills install ./path/to/skill-folder
```

**7. Manage files with the `files` command:**

The `files` command allows you to list, upload, and download files to and from a workspace's storage:

```bash
# List files stored for a workspace
./dist/norman files list <workspace>

# Upload a file to a workspace
# --workspace-path specifies the path in the workspace storage
# --in specifies the source file to upload (use '-' to read from stdin)
./dist/norman files upload <workspace> --workspace-path <workspace-path> --in <source-file>

# Download a file from a workspace
# --dest specifies the local file path to save the downloaded file
# --out prints the file content to stdout
./dist/norman files download <workspace> <workspace-path> --dest <local-file-path>
# or to stdout:
./dist/norman files download <workspace> <workspace-path> --out
```

**8. Manage MCP servers and skills:**
```bash
# List registered MCP servers
./dist/norman mcp list

# Add a new MCP server
./dist/norman mcp add <name> --endpoint <url>

# Add a new MCP server with transport type (optional)
# Transport types: sse, streamable, stdio, command (default: sse)
./dist/norman mcp add <name> --endpoint <url> --transport-type sse

# Add a stdio/command MCP server with a command
./dist/norman mcp add <name> --endpoint <url> --transport-type stdio --command "<command>"

# Add a new MCP server with authentication
# Bearer token auth:
./dist/norman mcp add my-mcp --endpoint http://localhost:8080/sse --auth-type bearer --bearer-token <token>

# API key auth:
./dist/norman mcp add my-mcp --endpoint http://localhost:8080/sse --auth-type api_key --api-key-header X-API-Key --api-key-value <key>

# TLS client cert auth:
./dist/norman mcp add my-mcp --endpoint http://localhost:8080/sse --auth-type tls_client_cert --tls-cert <cert_pem> --tls-key <key_pem>

# OAuth auth (server-to-server with client credentials, using OAuth app):
./dist/norman mcp add my-mcp --endpoint http://localhost:8080/sse --auth-type oauth --oauth-app-name <oauth_app_name>

# OAuth auth (server-to-server with client credentials, inline):
./dist/norman mcp add my-mcp --endpoint http://localhost:8080/sse --auth-type oauth --oauth-client-id <client_id> --oauth-client-secret <client_secret> --oauth-issuer <issuer_url> --oauth-scopes "read,write"

# OAuth auth (server-to-server with JWT Bearer Assertions, using OAuth app):
./dist/norman mcp add my-mcp --endpoint http://localhost:8080/sse --auth-type oauth --oauth-app-name <oauth_app_name_with_private_key>

# OAuth auth (CLI interactive with authorization code flow):
./dist/norman mcp add my-mcp --endpoint http://localhost:8080/sse --auth-type oauth --oauth-client-id <client_id> --oauth-issuer <issuer_url> --oauth-request-refresh --oauth-scopes "read,write"

# Remove an MCP server
./dist/norman mcp remove <name>

# Sync MCP skills to the skills registry
./dist/norman mcp sync

# Get details of a specific MCP server including tools and schemas
./dist/norman mcp get <name>

# Verify MCP server connectivity (by name or endpoint)
./dist/norman mcp verify <name_or_endpoint>
# or using the test alias:
./dist/norman mcp test <name_or_endpoint>

# Manage OAuth applications centrally at the server level
# List OAuth apps
./dist/norman oauth list

# Add an OAuth app (Client Credentials flow with Client Secrets)
./dist/norman oauth add <name> --client-id <client_id> --issuer <issuer_url> [--client-secret <client_secret>] [--redirect-url <redirect_url>] [--request-refresh] [--scopes <scopes>]

# Add an OAuth app (JWT Bearer Assertions flow with Private Key)
./dist/norman oauth add <name> --client-id <client_id> --issuer <issuer_url> --private-key <private_key_pem> [--private-key-id <key_id>] [--redirect-url <redirect_url>] [--request-refresh] [--scopes <scopes>]

# Get an OAuth app details
./dist/norman oauth get <name>

# Remove an OAuth app
./dist/norman oauth remove <name>
```

**9. Dynamic MCP server management via the LLM:**

Instead of using the CLI to add MCP servers, you can simply ask Norman to discover and add MCP servers for you. Norman supports dynamic MCP server management through the following tools:

- **`mcp_inspect`**: Inspect an MCP server endpoint to understand its type, authentication requirements, and available tools. Use this before creating an MCP server to understand what it provides.
- **`mcp_add_server`**: Dynamically register a new MCP server endpoint. You can optionally provide credentials for MCP servers that require authentication.
- **`mcp_request_credentials`**: If an MCP server requires authentication, Norman will automatically use this tool to securely request credentials from you via a WebSocket popup in the TUI or Web UI. The LLM never sees the raw secret—only a credential reference ID (`auth_ref_id`) that is used securely by the server.

**Example workflow:**
1. Ask Norman: *"I have an MCP server running at http://localhost:3001/sse that provides file search capabilities. Can you inspect it and add it?"*
2. Norman will use `mcp_inspect` to understand the server's capabilities and authentication requirements.
3. If authentication is required, Norman will prompt you via a secure WebSocket popup to enter the credentials.
4. Norman will then use `mcp_add_server` to register the MCP server and make its tools available for your tasks.

This approach ensures that sensitive credentials are never exposed to the LLM's context window, maintaining security while providing a seamless, interactive experience.

**10. API reference docs:**
The server exposes a live Scalar-powered API reference at `http://localhost:8080/docs`. You can also generate a static HTML file with `make generate-docs`.

**CLI flags (global):**
All commands share global flags available on every subcommand:
- `--log-level LEVEL, -l LEVEL` — set logging level: debug, info, warn, error (default: info)
- `--log-json` — enable JSON output format for logs
- `-p, --provider NAME` — select a configured LLM provider (overrides default)

### What matters most: agent isolation

The agent lives entirely inside an OpenShell environment (`.norman/`). The host OS never sees it directly. Each workspace has its own session state, memory store, and skill set. This is the design constraint everything else follows — the server and client are just thin interfaces over that isolated runtime.

### Configuration & Connectivity

Norman supports three layers of configuration (priority: env vars > `.env` files > `config.yaml` > embedded defaults):

| Layer | Location | Purpose |
|-------|----------|---------|
| **Env vars** | Shell or `.env` files | Runtime overrides (`NORMAN_HOST`, `NORMAN_PORT`, `OPENSHELL_GATEWAY_ADDRESS`, etc.) |
| **`.env` files** | `./.env` (cwd) or `$HOME/.norman/.env` | Per-workspace or global key-value defaults |
| **`config.yaml`** | `~/.norman/config.yaml` | Full system config: LLM providers, workspace paths, skill discovery, gateway address |

**Key env vars for connectivity:**
- `NORMAN_HOST` / `NORMAN_PORT` — server bind address and port (defaults: `127.0.0.1:8080`)
- `NORMAN_SERVER_URL` — external-facing URL; overrides auto-derived `http://host:port`
- `OPENSHELL_GATEWAY_ADDRESS` — explicit OpenShell gateway endpoint (overrides metadata.json discovery)

**Logging env vars:**
- `NORMAN_LOGGING_LEVEL` — Logging level: debug, info, warn, error (default: info)
- `NORMAN_LOGGING_JSON` — Enable JSON output format for logs (default: false)

**Data directory:**
- `NORMAN_BASE_DIR` — base directory for all Norman data (default: `~/.norman`). All subdirectories (`store/`, `raw_sources/`, `memory/`, `.env`, `config.yaml`) are rooted here.

The server auto-discovers the OpenShell gateway from `~/.config/openshell/gateways/openshell/metadata.json` when no explicit address is set.

### Build & test

```bash
make generate   # regenerate types/handlers from api-spec.yaml
make build      # compile to dist/
make test       # run all tests with coverage
make test-race  # run with race detector
```

Generated code lives in `pkg/protocol/` and `internal/api/`; it is not committed to the repo. The source of truth for the API contract is `api-spec.yaml`.

### Status

**Alpha.** The API spec drives code generation. The server (`norman-server`) runs as a long-lived process; the CLI (`norman`) is the primary client. `roger` is a companion agent for background tasks.

Nothing here is production-ready. Nothing is claimed to be either. If you want to understand the design decisions, start with `requirements.md` and `AGENTS.md`.

---

*Built locally. Evolving locally.*

### Acknowledgments

Norman wouldn't exist without the tools that made it:

| Tool | Why it matters |
|---|---|
| [**goose**](https://goose-docs.ai/) | The agent framework used to design, build, and iterate on Norman itself |
| [**OpenShell**](https://docs.nvidia.com/openshell) | Provides the sandboxed runtime that gives Norman its isolation guarantees |
| [**Unsloth Studio**](https://unsloth.ai/docs/new/studio) | Local fine-tuning and inference tooling used during development |
| [**llama.cpp**](https://github.com/ggml-org/llama.cpp) | The local LLM inference engine powering the agent's reasoning |
| [**Berd**](https://github.com/block/berd/) | The desktop app environment where sessions, agents, and skills are managed |
| [**Qwen3.8**](https://qwen.ai/blog?id=qwen3.8) | The model used for local inference in this project |

No single one of these would be enough on its own. Together they make a poor man's agent possible without leaving your machine.
