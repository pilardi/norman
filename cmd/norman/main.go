// Package main implements the Norman CLI client using urfave/cli/v3.
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"golang.org/x/term"

	"github.com/urfave/cli/v3"

	"github.com/norman/norman/cmd/norman/tui"
	"github.com/norman/norman/pkg/version"
)

var (
	selectedProvider string = ""
)

func main() {
	app := &cli.Command{
		EnableShellCompletion: true,
		Before: func(ctx context.Context, cmd *cli.Command) (context.Context, error) {
			if cmd.String("provider") != "" {
				selectedProvider = cmd.String("provider")
			}
			return ctx, nil
		},
		Name:  "norman",
		Usage: "Norman CLI — Session-centric chat agent",
		Description: `Norman CLI — Session-centric chat agent

Usage: norman [--log-level LEVEL] [--log-json] [-p|--provider NAME] <command> [args...]

Configuration is loaded from three sources (priority order):
- environment variables (NORMAN_HOST, NORMAN_PORT, NORMAN_SERVER_URL, NORMAN_BASE_DIR, NORMAN_LOGGING_LEVEL, NORMAN_LOGGING_JSON)
- .env files (~/.norman/.env, ././.env)
- config.yaml (~/.config/norman/config.yaml)

Use 'norman config --json' to inspect the effective configuration.`,
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:    "log-level",
				Aliases: []string{"l"},
				Usage:   "Set logging level: debug, info, warn, error (default: info)",
				Value:   "info",
			},
			&cli.BoolFlag{
				Name:  "log-json",
				Usage: "Enable JSON output format for logs",
				Value: false,
			},
			&cli.StringFlag{
				Name:    "provider",
				Aliases: []string{"p"},
				Usage:   "Select a configured LLM provider (overrides default)",
			},
		},
		Commands: []*cli.Command{
			// --- config subcommand ---
			{
				Name:  "config",
				Usage: "Show or edit current configuration",
				Description: `config — Show or edit configuration

Usage: norman config [--set key=value | --json]

Options:
  --set     Set a config value (e.g., --set server_port=9090)
            For providers use dot-path notation: --set providers.0.name=myprovider
            Use --set default_provider=<name> to set the default provider.
  --json    Output as machine-readable JSON

Config sources (priority): env vars > .env files (~/.norman/.env, ././.env) > config.yaml (~/.config/norman/config.yaml) > embedded defaults.
Secrets are stored as ${secret:...} placeholders and resolved by OpenShell.`,
				Flags: []cli.Flag{
					&cli.BoolFlag{
						Name:  "json",
						Usage: "Output configuration as JSON",
					},
					&cli.StringFlag{
						Name:  "set",
						Usage: "Set a config value (e.g., --set server_port=9090)",
					},
				},
				Action: func(ctx context.Context, cmd *cli.Command) error {
					if cmd.Bool("json") {
						return handleConfigJSON(ctx, cmd)
					}
					if setVal := cmd.String("set"); setVal != "" {
						err := handleConfigSet(ctx, []string{setVal})
						if err != nil {
							fmt.Fprintf(os.Stderr, "Error: %v\n", err)
							return err
						}
						return nil
					}
					return handleConfig(ctx, cmd)
				},
			},

			// --- version subcommand ---
			{
				Name:        "version",
				Aliases:     []string{"ver"},
				Usage:       "Show version and build date",
				Description: `Prints the build version (from git describe) and build timestamp.`,
				Action: func(ctx context.Context, cmd *cli.Command) error {
					fmt.Fprintf(os.Stdout, "%s\n", version.String("norman"))
					return nil
				},
			},
			// --- providers subcommand ---
			{
				Name:  "providers",
				Usage: "Manage LLM providers (add, list, get, update, delete, verify)",
				Description: `provider — Manage LLM providers (add, list, get, update, delete, verify)

Examples:
  norman providers add local --type ollama --endpoint http://localhost:11434 --model llama3
  norman providers add openai-default --type openai --endpoint https://api.openai.com/v1 --model gpt-4o --temp 0.7 --max-tokens 8192
  norman providers list
  norman providers get local
  norman providers update local --temp 0.5
  norman providers delete old-provider
  norman providers set-default local
  norman providers list-models local
  norman providers verify local`,
				Commands: []*cli.Command{
					{
						Name:  "add",
						Usage: "Add a new LLM provider",
						Action: func(ctx context.Context, cmd *cli.Command) error {
							if cmd.Args().Len() < 1 {
								fmt.Fprintf(os.Stderr, "Error: usage: norman providers add <name> [--type <type>] [--endpoint <url>] [--model <model>] [--temp <float>] [--max-tokens <int>] [--api-key <key>] [--extra key=val]\n")
								return fmt.Errorf("usage: norman providers add <name> [--type <type>] [--endpoint <url>] [--model <model>] [--temp <float>] [--max-tokens <int>] [--api-key <key>] [--extra key=val]")
							}
							err := handleProvidersAdd(ctx, cmd)
							if err != nil {
								fmt.Fprintf(os.Stderr, "Error: %v\n", err)
								return err
							}
							return nil
						},
						Flags: []cli.Flag{
							&cli.StringFlag{Name: "type", Usage: "Provider type (openai, anthropic, ollama, gemini, llamacpp)"},
							&cli.StringFlag{Name: "endpoint", Usage: "API endpoint URL"},
							&cli.StringFlag{Name: "model", Usage: "Model name"},
							&cli.Float64Flag{Name: "temp", Usage: "Temperature (0.0–2.0)"},
							&cli.IntFlag{Name: "max-tokens", Usage: "Maximum tokens per request"},
							&cli.StringFlag{Name: "api-key", Usage: "API key"},
						},
					},
					{
						Name:    "list",
						Aliases: []string{"ls"},
						Usage:   "List all configured providers with their settings",
						Action: func(ctx context.Context, cmd *cli.Command) error {
							err := handleProvidersList(ctx, cmd)
							if err != nil {
								fmt.Fprintf(os.Stderr, "Error: %v\n", err)
								return err
							}
							return nil
						},
					},
					{
						Name:  "get",
						Usage: "Show full details for a specific provider by name",
						Action: func(ctx context.Context, cmd *cli.Command) error {
							if cmd.Args().Len() < 1 {
								fmt.Fprintf(os.Stderr, "Error: usage: norman providers get <name>\n")
								return fmt.Errorf("usage: norman providers get <name>")
							}
							err := handleProvidersGet(ctx, cmd)
							if err != nil {
								fmt.Fprintf(os.Stderr, "Error: %v\n", err)
								return err
							}
							return nil
						},
					},
					{
						Name:  "update",
						Usage: "Update an existing provider's fields (partial update)",
						Action: func(ctx context.Context, cmd *cli.Command) error {
							if !cmd.IsSet("type") && !cmd.IsSet("endpoint") && !cmd.IsSet("model") &&
								!cmd.IsSet("temp") && !cmd.IsSet("max-tokens") && !cmd.IsSet("api-key") {
								name := cmd.Args().First()
								if err := handleProvidersUpdateInteractive(ctx, name); err != nil {
									fmt.Fprintf(os.Stderr, "Error: %v\n", err)
									return err
								}
								return nil
							}
							if cmd.Args().Len() < 1 {
								fmt.Fprintf(os.Stderr, "Error: usage: norman providers update <name> [--type <type>] [--endpoint <url>] [--model <model>] [--temp <float>] [--max-tokens <int>] [--api-key <key>] [--extra key=val]\n")
								return fmt.Errorf("usage: norman providers update <name> [--type <type>] [--endpoint <url>] [--model <model>] [--temp <float>] [--max-tokens <int>] [--api-key <key>] [--extra key=val]")
							}
							err := handleProvidersUpdate(ctx, cmd)
							if err != nil {
								fmt.Fprintf(os.Stderr, "Error: %v\n", err)
								return err
							}
							return nil
						},
						Flags: []cli.Flag{
							&cli.StringFlag{Name: "type", Usage: "Provider type"},
							&cli.StringFlag{Name: "endpoint", Usage: "API endpoint URL"},
							&cli.StringFlag{Name: "model", Usage: "Model name"},
							&cli.Float64Flag{Name: "temp", Usage: "Temperature (0.0–2.0)"},
							&cli.IntFlag{Name: "max-tokens", Usage: "Maximum tokens per request"},
							&cli.StringFlag{Name: "api-key", Usage: "API key"},
						},
					},
					{
						Name:    "delete",
						Aliases: []string{"del"},
						Usage:   "Remove a provider. Fails if it's the last remaining one",
						Action: func(ctx context.Context, cmd *cli.Command) error {
							if cmd.Args().Len() < 1 {
								fmt.Fprintf(os.Stderr, "Error: usage: norman providers delete <name>\n")
								return fmt.Errorf("usage: norman providers delete <name>")
							}
							err := handleProvidersDelete(ctx, cmd)
							if err != nil {
								fmt.Fprintf(os.Stderr, "Error: %v\n", err)
								return err
							}
							return nil
						},
					},
					{
						Name:    "set-default",
						Aliases: []string{"sd"},
						Usage:   "Set the default provider for sessions and CLI operations",
						Action: func(ctx context.Context, cmd *cli.Command) error {
							if cmd.Args().Len() < 1 {
								fmt.Fprintf(os.Stderr, "Error: usage: norman providers set-default <name>\n")
								return fmt.Errorf("usage: norman providers set-default <name>")
							}
							err := handleProvidersSetDefault(ctx, cmd)
							if err != nil {
								fmt.Fprintf(os.Stderr, "Error: %v\n", err)
								return err
							}
							return nil
						},
					},
					{
						Name:    "list-models",
						Aliases: []string{"lm"},
						Usage:   "List available models for a configured provider by querying its API endpoint",
						Action: func(ctx context.Context, cmd *cli.Command) error {
							if cmd.Args().Len() < 1 {
								fmt.Fprintf(os.Stderr, "Error: usage: norman providers list-models <name>\n")
								return fmt.Errorf("usage: norman providers list-models <name>")
							}
							err := handleProvidersListModels(ctx, cmd)
							if err != nil {
								fmt.Fprintf(os.Stderr, "Error: %v\n", err)
								return err
							}
							return nil
						},
					},
					{
						Name:    "verify",
						Aliases: []string{"test"},
						Usage:   "Verify a provider's connectivity and run a quick completion test",
						Description: `providers verify — Test a provider's API connectivity and run a minimal completion

Tests both model listing and a quick chat completion against the provider's endpoint.
Reports connectivity status, model count, and completion result with token usage.

Examples:
  norman providers verify local-llamacpp
  norman providers verify unsloth`,
						Action: func(ctx context.Context, cmd *cli.Command) error {
							if cmd.Args().Len() < 1 {
								fmt.Fprintf(os.Stderr, "Error: usage: norman providers verify <name>\n")
								return fmt.Errorf("usage: norman providers verify <name>")
							}
							err := handleProvidersVerify(ctx, cmd)
							if err != nil {
								fmt.Fprintf(os.Stderr, "Error: %v\n", err)
								return err
							}
							return nil
						},
					},
				},
			},
			// --- sessions subcommand ---
			{
				Name:  "sessions",
				Usage: "Manage chat sessions",
				Action: func(ctx context.Context, cmd *cli.Command) error {
					cli.HelpPrinter(os.Stdout, cli.SubcommandHelpTemplate, cmd)
					return nil
				},
				Commands: []*cli.Command{
					{
						Name:    "list",
						Aliases: []string{"ls"},
						Usage:   "List active chat sessions, optionally filtered by workspace name",
						Description: `Without a workspace argument, lists all sessions across all workspaces.
Pass a workspace name (e.g., 'norman sessions ls test-ws') to show only sessions for that workspace.`,
						Action: func(ctx context.Context, cmd *cli.Command) error {
							err := handleSessionList(cmd.Args().Slice())
							if err != nil {
								fmt.Fprintf(os.Stderr, "Error: %v\n", err)
							}
							return err
						},
					},
					{
						Name:  "archive",
						Usage: "Archive a session's transcript via POST /api/sessions/{id}",
						Action: func(ctx context.Context, cmd *cli.Command) error {
							if cmd.Args().Len() < 1 {
								fmt.Fprintf(os.Stderr, "Error: usage: norman sessions archive <session_id>\n")
								return fmt.Errorf("usage: norman sessions archive <session_id>")
							}
							err := handleSessionArchive(cmd.Args().First())
							if err != nil {
								fmt.Fprintf(os.Stderr, "Error: archive failed: %v\n", err)
								return fmt.Errorf("archive failed: %v", err)
							}
							return nil
						},
					},
					{
						Name:  "show",
						Usage: "Show session details including status, token usage, etc.",
						Action: func(ctx context.Context, cmd *cli.Command) error {
							if cmd.Args().Len() < 1 {
								fmt.Fprintf(os.Stderr, "Error: usage: norman sessions show <session_id>\n")
								return fmt.Errorf("usage: norman sessions show <session_id>")
							}
							err := handleSessionShow(ctx, cmd.Args().First())
							if err != nil {
								fmt.Fprintf(os.Stderr, "Error: %v\n", err)
								return fmt.Errorf("show failed: %v", err)
							}
							return nil
						},
					},
					{
						Name:  "compress",
						Usage: "Compress a session's conversation history via POST /api/sessions/{id}/compress",
						Description: `sessions compress — Compress a session's conversation history

Usage: norman sessions compress <session_id_or_alias> [--aggressive]

Options:
  --aggressive    Use aggressive compression mode

Examples:
  norman sessions compress ab953ff5
  norman sessions compress ab953ff5 --aggressive`,
						Action: func(ctx context.Context, cmd *cli.Command) error {
							if cmd.Args().Len() < 1 {
								fmt.Fprintf(os.Stderr, "Error: usage: norman sessions compress <session_id_or_alias> [--aggressive]\n")
								return fmt.Errorf("usage: norman sessions compress <session_id_or_alias> [--aggressive]")
							}
							sessionID := cmd.Args().First()
							aggressive := cmd.Bool("aggressive")
							err := handleSessionCompress(sessionID, aggressive)
							if err != nil {
								fmt.Fprintf(os.Stderr, "Error: compress failed: %v\n", err)
								return fmt.Errorf("compress failed: %v", err)
							}
							return nil
						},
						Flags: []cli.Flag{
							&cli.BoolFlag{
								Name:  "aggressive",
								Usage: "Use aggressive compression mode",
							},
						},
					},
					{
						Name:    "open",
						Aliases: []string{"chat"},
						Usage:   "Open an interactive chat session (TUI or REPL)",
						Description: `sessions open — Interactive chat mode

Usage: norman sessions open <workspace_name> [<session_id>]

When run in a terminal, launches the full TUI interface with structured rendering,
keyboard navigation, and real-time event visualization. Falls back to the
traditional REPL chat if stdout is not a TTY.

Slash-commands (prefix with /):
  /help             Show this help
  /tasks            List emergent scheduled tasks for current session
  /close            Close the current session (save transcript)
  /new              Start a new chat session
  /history [N]      Show last N messages of current session
  /sessions list    List all active sessions
  /sessions show <id>  Show session details
  /switch <id>      Switch to another session by ID
  /archive <id>     Archive a session's transcript by session ID
  /compress [--aggressive]  Compress the session's conversation history

Examples:
  norman sessions open my-project
  norman sessions open my-project abc12345`,
						Flags: []cli.Flag{
							&cli.StringFlag{
								Name:  "mode",
								Usage: "Interface mode: auto (default), tui, or repl",
								Value: "auto",
							},
						},
						Action: func(ctx context.Context, cmd *cli.Command) error {
							args := cmd.Args().Slice()
							if len(args) == 0 {
								fmt.Fprintln(os.Stderr, "Usage: norman sessions open <workspace_name> [<session_id>]")
								return fmt.Errorf("usage: norman sessions open <workspace_name> [<session_id>]")
							}

							workspaceName := args[0]
							sessionID := ""
							if len(args) > 1 {
								var found bool
								var err error
								sessionID, found, err = resolveSessionID(args[1])
								if err != nil {
									fmt.Fprintf(os.Stderr, "Error resolving session '%s': %v\n", args[1], err)
									os.Exit(1)
								}
								if !found {
									fmt.Fprintf(os.Stderr, "Error: session '%s' not found. Run 'norman sessions list' to see available sessions.\n", args[1])
									os.Exit(1)
								}
							}

							// Resolve mode: auto-detect TTY unless overridden by --mode flag.
							mode := cmd.String("mode")
							if mode == "" || mode == "auto" {
								if term.IsTerminal(int(os.Stdout.Fd())) {
									// Check terminal size for TUI
									width, height, err := term.GetSize(int(os.Stdout.Fd()))
									if err != nil || width < 80 || height < 24 {
										fmt.Fprintf(os.Stderr, "Warning: Terminal size %dx%d is too small for TUI. Fallback to REPL mode.\n", width, height)
										handleChat(context.Background(), args)
										return nil
									}
									tui.Main(workspaceName, sessionID, selectedProvider)
									return nil
								}
								handleChat(context.Background(), args)
								return nil
							}

							switch strings.ToLower(mode) {
							case "tui":
								// Check terminal size for TUI
								width, height, err := term.GetSize(int(os.Stdout.Fd()))
								if err != nil || width < 80 || height < 24 {
									fmt.Fprintf(os.Stderr, "Error: TUI requires a terminal size of at least 80x24. Current size: %dx%d\n", width, height)
									fmt.Fprintf(os.Stderr, "Please resize your terminal or use the REPL mode with --mode=repl\n")
									os.Exit(1)
								}
								tui.Main(workspaceName, sessionID, selectedProvider)
								return nil
							case "repl":
								handleChat(context.Background(), args)
								return nil
							default:
								fmt.Fprintf(os.Stderr, "Error: invalid mode '%s'. Allowed: auto, tui, repl\n", mode)
								return fmt.Errorf("invalid mode: %s", mode)
							}
						},
					},
					{
						Name:  "history",
						Usage: "Show conversation history for a session",
						Description: `sessions history — Show the last N messages of a session

Usage: norman sessions history <session_id_or_alias> [N] [--json]

Options:
  --json    Output as machine-readable JSON instead of human-readable format

Examples:
  norman sessions history ab953ff5          # Last 10 messages (default)
  norman sessions history ab953ff5 20      # Last 20 messages
  norman sessions history my-session --json  # Raw JSON output`,
						Flags: []cli.Flag{
							&cli.BoolFlag{
								Name:    "json",
								Aliases: []string{"j"},
								Usage:   "Output as machine-readable JSON instead of human-readable format",
							},
						},
						Action: func(ctx context.Context, cmd *cli.Command) error {
							args := cmd.Args().Slice()
							if len(args) == 0 {
								fmt.Fprintf(os.Stderr, "Error: usage: norman sessions history <session_id_or_alias> [N] [--json]\n")
								return fmt.Errorf("usage: norman sessions history <session_id_or_alias> [N] [--json]")
							}

							var sessionID string
							n := 10
							for _, arg := range args {
								if sessionID == "" && !strings.HasPrefix(arg, "-") {
									sessionID = arg
								} else if !strings.HasPrefix(arg, "-") {
									if parsedN, err := strconv.Atoi(arg); err == nil {
										n = parsedN
									}
								}
							}

							if sessionID == "" {
								fmt.Fprintf(os.Stderr, "Error: session ID or alias is required\n")
								return fmt.Errorf("usage: norman sessions history <session_id_or_alias> [N] [--json]")
							}

							var extraArgs []string
							extraArgs = append(extraArgs, fmt.Sprintf("%d", n))
							if cmd.Bool("json") {
								extraArgs = append(extraArgs, "--json")
							}
							showHistory(sessionID, extraArgs)
							return nil
						},
					},
				},
			},
			// --- skills subcommand ---
			{
				Name:  "skills",
				Usage: "Manage installed skills",
				Action: func(ctx context.Context, cmd *cli.Command) error {
					cli.HelpPrinter(os.Stdout, cli.SubcommandHelpTemplate, cmd)
					return nil
				},
				Commands: []*cli.Command{
					{
						Name:    "list",
						Aliases: []string{"ls"},
						Usage:   "Show installed skills with provenance",
						Action:  listSkills,
					},
					{
						Name:  "install",
						Usage: "Install a skill from a local path or git repo URL",
						Action: func(ctx context.Context, cmd *cli.Command) error {
							if cmd.Args().Len() < 1 {
								fmt.Fprintf(os.Stderr, "Error: usage: norman skills install <path|repo>\n")
								return fmt.Errorf("usage: norman skills install <path|repo>")
							}
							err := installSkill(ctx, cmd.Args().First())
							if err != nil {
								fmt.Fprintf(os.Stderr, "Error: install failed: %v\n", err)
								return fmt.Errorf("install failed: %v", err)
							}
							return nil
						},
					},
					{
						Name:    "remote",
						Aliases: []string{"rmt"},
						Usage:   "Install a skill from a git repository URL",
						Action: func(ctx context.Context, cmd *cli.Command) error {
							if cmd.Args().Len() < 1 {
								fmt.Fprintf(os.Stderr, "Error: usage: norman skills remote <git-url> [version]\n")
								return fmt.Errorf("usage: norman skills remote <git-url> [version]")
							}
							err := installRemote(ctx, cmd.Args().First())
							if err != nil {
								fmt.Fprintf(os.Stderr, "Error: remote install failed: %v\n", err)
								return fmt.Errorf("remote install failed: %v", err)
							}
							return nil
						},
					},
					{
						Name:  "remove",
						Usage: "Remove an installed skill by name",
						Action: func(ctx context.Context, cmd *cli.Command) error {
							if cmd.Args().Len() < 1 {
								fmt.Fprintf(os.Stderr, "Error: usage: norman skills remove <name>\n")
								return fmt.Errorf("usage: norman skills remove <name>")
							}
							err := removeSkill(ctx, cmd.Args().First())
							if err != nil {
								fmt.Fprintf(os.Stderr, "Error: remove failed: %v\n", err)
								return fmt.Errorf("remove failed: %v", err)
							}
							return nil
						},
					},
				},
			},
			// --- oauth subcommand ---
			{
				Name:  "oauth",
				Usage: "Manage OAuth applications",
				Description: `oauth — Manage OAuth applications

Usage: norman oauth <subcommand> [args...]

Commands:
  list    List OAuth applications
  add     Add a new OAuth application
  get     Get details of a specific OAuth application
  remove  Remove an OAuth application`,
				Commands: []*cli.Command{
					{
						Name:    "list",
						Aliases: []string{"ls"},
						Usage:   "List OAuth applications",
						Action:  listOAuthApps,
					},
					{
						Name:  "add",
						Usage: "Add a new OAuth application",
						Description: `Add a new OAuth application.

Usage: norman oauth add <name> --client-id <id> --issuer <url>

Examples:
  norman oauth add my-oauth-app --client-id my-client-id --issuer https://accounts.google.com
  norman oauth add my-oauth-app --client-id my-client-id --client-secret my-secret --issuer https://accounts.google.com --redirect-url http://127.0.0.1:8080/callback --scopes read,write
  norman oauth add my-oauth-app-jwt --client-id my-client-id --issuer https://accounts.google.com --private-key "$(cat key.pem)" --private-key-id my-key-id`,
						Flags: []cli.Flag{
							&cli.StringFlag{
								Name:     "name",
								Usage:    "OAuth app name/identifier (unique)",
								Required: true,
							},
							&cli.StringFlag{
								Name:     "client-id",
								Usage:    "OAuth client ID",
								Required: true,
							},
							&cli.StringFlag{
								Name:  "client-secret",
								Usage: "OAuth client secret",
							},
							&cli.StringFlag{
								Name:     "issuer",
								Usage:    "OAuth issuer URL",
								Required: true,
							},
							&cli.StringFlag{
								Name:  "redirect-url",
								Usage: "OAuth redirect URL (for auth code flow)",
							},
							&cli.BoolFlag{
								Name:  "request-refresh",
								Usage: "Request refresh token",
							},
							&cli.StringFlag{
								Name:  "scopes",
								Usage: "Comma-separated list of OAuth scopes",
							},
							&cli.StringFlag{
								Name:  "private-key",
								Usage: "Private key for JWT Bearer Assertions (RFC 7523)",
							},
							&cli.StringFlag{
								Name:  "private-key-id",
								Usage: "Optional key ID for JWT header",
							},
						},
						Action: func(ctx context.Context, cmd *cli.Command) error {
							err := addOAuthApp(ctx, cmd)
							if err != nil {
								fmt.Fprintf(os.Stderr, "Error: %v\n", err)
								return err
							}
							return nil
						},
					},
					{
						Name:    "get",
						Aliases: []string{"show"},
						Usage:   "Get details of a specific OAuth application",
						Description: `Get details of a specific OAuth application.

Usage: norman oauth get <name>

Examples:
  norman oauth get my-oauth-app`,
						Action: func(ctx context.Context, cmd *cli.Command) error {
							err := getOAuthApp(ctx, cmd)
							if err != nil {
								fmt.Fprintf(os.Stderr, "Error: %v\n", err)
								return err
							}
							return nil
						},
					},
					{
						Name:  "remove",
						Usage: "Remove an OAuth application",
						Description: `Remove an OAuth application.

Usage: norman oauth remove <name>

Examples:
  norman oauth remove my-oauth-app`,
						Action: func(ctx context.Context, cmd *cli.Command) error {
							err := removeOAuthApp(ctx, cmd)
							if err != nil {
								fmt.Fprintf(os.Stderr, "Error: %v\n", err)
								return err
							}
							return nil
						},
					},
				},
			},
			// --- mcp subcommand ---
			{
				Name:  "mcp",
				Usage: "Manage MCP servers and skills",
				Description: `mcp — Manage MCP servers and skills

Usage: norman mcp <subcommand> [args...]

Commands:
  list    List registered MCP servers
  get     Get details of a specific MCP server
  add     Add a new MCP server
  remove  Remove an MCP server
  sync    Sync MCP skills to the skills registry
  verify  Verify MCP server connectivity`,
				Commands: []*cli.Command{
					{
						Name:    "list",
						Aliases: []string{"ls"},
						Usage:   "List registered MCP servers",
						Action:  listMCPServers,
					},
					{
						Name:    "get",
						Aliases: []string{"show"},
						Usage:   "Get details of a specific MCP server",
						Description: `Get details of a specific MCP server including tools and schemas.

Usage: norman mcp get <name>

Examples:
  norman mcp get my-mcp`,
						Action: func(ctx context.Context, cmd *cli.Command) error {
							err := getMCPServerDetails(ctx, cmd)
							if err != nil {
								fmt.Fprintf(os.Stderr, "Error: %v\n", err)
								return err
							}
							return nil
						},
					},
					{
						Name:  "add",
						Usage: "Add a new MCP server",
						Description: `Add a new MCP server dynamically.

Usage: norman mcp add <name> --endpoint <url>

Examples:
  norman mcp add my-mcp --endpoint http://localhost:8080/sse
  norman mcp add my-mcp --endpoint http://localhost:8080/sse --auth-type bearer --bearer-token <token>
  norman mcp add my-mcp --endpoint http://localhost:8080/sse --auth-type api_key --api-key-header X-API-Key --api-key-value <key>
  norman mcp add my-mcp --endpoint http://localhost:8080/sse --auth-type tls_client_cert --tls-cert <cert_pem> --tls-key <key_pem>`,
						Flags: []cli.Flag{
							&cli.StringFlag{
								Name:     "endpoint",
								Usage:    "MCP server endpoint URL",
								Required: true,
							},
							&cli.StringFlag{
								Name:    "transport-type",
								Usage:   "MCP transport type: sse, streamable, stdio, command",
								Value:   "sse",
								Aliases: []string{"transport"},
							},
							&cli.StringFlag{
								Name:    "command",
								Usage:   "Command to execute for stdio/command transports",
								Aliases: []string{"cmd"},
							},
							&cli.StringFlag{
								Name:    "auth-type",
								Usage:   "Authentication type: none, bearer, api_key, tls_client_cert, oauth",
								Value:   "none",
								Aliases: []string{"auth"},
							},
							&cli.StringFlag{
								Name:    "api-key-header",
								Usage:   "Header name for API key (default: X-API-Key)",
								Aliases: []string{"api-key-h"},
							},
							&cli.StringFlag{
								Name:    "api-key-value",
								Usage:   "API key value",
								Aliases: []string{"api-key"},
							},
							&cli.StringFlag{
								Name:    "bearer-token",
								Usage:   "Bearer token for authentication",
								Aliases: []string{"token"},
							},
							&cli.StringFlag{
								Name:    "tls-cert",
								Usage:   "TLS client certificate content (PEM format)",
								Aliases: []string{"cert"},
							},
							&cli.StringFlag{
								Name:    "tls-key",
								Usage:   "TLS client private key content (PEM format)",
								Aliases: []string{"key"},
							},
							&cli.StringFlag{
								Name:    "oauth-app-name",
								Usage:   "Name of the OAuth application to use for this MCP server",
								Aliases: []string{"oauth-app"},
							},
						},
						Action: func(ctx context.Context, cmd *cli.Command) error {
							err := addMCPServer(ctx, cmd)
							if err != nil {
								fmt.Fprintf(os.Stderr, "Error: %v\n", err)
								return err
							}
							return nil
						},
					},
					{
						Name:  "remove",
						Usage: "Remove an MCP server",
						Description: `Remove an MCP server from the registry.

Usage: norman mcp remove <name>

Examples:
  norman mcp remove my-mcp`,
						Action: func(ctx context.Context, cmd *cli.Command) error {
							err := removeMCPServer(ctx, cmd)
							if err != nil {
								fmt.Fprintf(os.Stderr, "Error: %v\n", err)
								return err
							}
							return nil
						},
					},
					{
						Name:  "sync",
						Usage: "Sync MCP skills to the skills registry",
						Description: `Sync skills from all registered MCP servers to the skills registry.

Usage: norman mcp sync

Examples:
  norman mcp sync`,
						Action: func(ctx context.Context, cmd *cli.Command) error {
							err := syncMCPSkills(ctx, cmd)
							if err != nil {
								fmt.Fprintf(os.Stderr, "Error: %v\n", err)
								return err
							}
							return nil
						},
					},
					{
						Name:    "verify",
						Aliases: []string{"test"},
						Usage:   "Verify MCP server connectivity",
						Description: `Verify connectivity to an MCP server by name or endpoint.

Usage: norman mcp verify <name_or_endpoint>

Examples:
  norman mcp verify my-mcp
  norman mcp verify http://localhost:8080/sse`,
						Action: func(ctx context.Context, cmd *cli.Command) error {
							err := verifyMCPServer(ctx, cmd)
							if err != nil {
								fmt.Fprintf(os.Stderr, "Error: %v\n", err)
								return err
							}
							return nil
						},
					},
				},
			},
			// --- workspaces subcommand ---
			{
				Name:  "workspaces",
				Usage: "Manage workspaces",
				Description: `workspaces — Manage workspaces

Usage: norman workspaces <subcommand> [args...]`,
				Commands: []*cli.Command{
					{
						Name:  "create",
						Usage: "Create a new workspace directory",
						Description: `Creates a new workspace directory and registers it with the agent server.
The workspace name must be alphanumeric (underscores and hyphens allowed).
Purpose can be provided inline (--purpose "text"), from a file (-f <path>), or piped via stdin.
Tags can be set with --tags "tag1,tag2" or repeated: --tags tag1 --tags tag2.`,
						Flags: []cli.Flag{
							&cli.StringFlag{
								Name:  "purpose",
								Usage: "Inline purpose description (short text)",
							},
							&cli.StringFlag{
								Name:    "file",
								Aliases: []string{"f"},
								Usage:   "Read purpose from a local text/markdown file",
							},
							&cli.StringSliceFlag{
								Name:  "tags",
								Usage: "Domain tags for skill activation matching (e.g., grpc,migration)",
							},
						},
						Action: func(ctx context.Context, cmd *cli.Command) error {
							purpose := ""

							// Priority: --purpose > -f > stdin pipe.
							if p := cmd.String("purpose"); p != "" {
								purpose = p
							} else if f := cmd.String("file"); f != "" {
								data, err := os.ReadFile(f)
								if err != nil {
									return fmt.Errorf("failed to read purpose file %q: %v", f, err)
								}
								purpose = strings.TrimSpace(string(data))
							} else if !term.IsTerminal(int(os.Stdin.Fd())) {
								data, err := io.ReadAll(os.Stdin)
								if err != nil {
									return fmt.Errorf("failed to read stdin: %v", err)
								}
								purpose = strings.TrimSpace(string(data))
							}

							var tags []string
							if t := cmd.StringSlice("tags"); len(t) > 0 {
								tags = t
							}

							err := handleWorkspacesCreate(ctx, cmd.Args().Slice(), purpose, tags)
							if err != nil {
								fmt.Fprintf(os.Stderr, "Error: %v\n", err)
							}
							return err
						},
					},
					{
						Name:        "list",
						Aliases:     []string{"ls"},
						Usage:       "List available workspaces and their sessions",
						Description: `Queries the agent server for workspace information.`,
						Action:      handleWorkspacesList,
					},
					{
						Name:  "stop",
						Usage: "Stop a workspace (write snapshot + free sandbox)",
						Action: func(ctx context.Context, cmd *cli.Command) error {
							err := handleWorkspaceStop(ctx, cmd.Args().Slice())
							if err != nil {
								fmt.Fprintf(os.Stderr, "Error: %v\n", err)
							}
							return err
						},
						Flags: []cli.Flag{
							&cli.StringFlag{
								Name:  "reason",
								Usage: "Reason for stopping",
							},
						},
					},
					{
						Name:  "restore",
						Usage: "Restore a stopped workspace to active (replay snapshot)",
						Action: func(ctx context.Context, cmd *cli.Command) error {
							err := handleWorkspaceRestore(ctx, cmd.Args().Slice())
							if err != nil {
								fmt.Fprintf(os.Stderr, "Error: %v\n", err)
							}
							return err
						},
						Flags: []cli.Flag{
							&cli.BoolFlag{
								Name:  "no-recreate",
								Usage: "Do not recreate sandbox on restore (default: true)",
							},
						},
					},
					{
						Name:  "purge",
						Usage: "Permanently delete a workspace (requires --confirm)",
						Action: func(ctx context.Context, cmd *cli.Command) error {
							err := handleWorkspacePurge(ctx, cmd.Args().Slice(), cmd.Bool("confirm"))
							if err != nil {
								fmt.Fprintf(os.Stderr, "Error: %v\n", err)
							}
							return err
						},
						Flags: []cli.Flag{
							&cli.BoolFlag{
								Name:  "confirm",
								Usage: "Confirm the destructive operation",
							},
						},
					},
					{
						Name:  "show",
						Usage: "Show workspace details",
						Description: `Shows details of a workspace including ID, status, purpose, scope, tags, and timestamps.

Usage: norman workspaces show <name>

Examples:
  norman workspaces show my-project`,
						Action: func(ctx context.Context, cmd *cli.Command) error {
							err := handleWorkspaceShow(ctx, cmd.Args().Slice())
							if err != nil {
								fmt.Fprintf(os.Stderr, "Error: %v\n", err)
							}
							return err
						},
					},
					{
						Name:  "update",
						Usage: "Update a workspace's purpose or tags",
						Description: `Partially updates a workspace. Only provided fields are changed;
omitted fields retain their current values.
Purpose can be provided inline (--purpose "text"), from a file (-f <path>), or piped via stdin.`,
						Flags: []cli.Flag{
							&cli.StringFlag{
								Name:  "purpose",
								Usage: "Inline purpose description (replaces existing)",
							},
							&cli.StringFlag{
								Name:    "file",
								Aliases: []string{"f"},
								Usage:   "Read purpose from a local text/markdown file",
							},
							&cli.StringSliceFlag{
								Name:  "tags",
								Usage: "Domain tags for skill activation matching (replaces existing)",
							},
						},
						Action: func(ctx context.Context, cmd *cli.Command) error {
							var purpose string

							// Priority: --purpose > -f > stdin pipe.
							if p := cmd.String("purpose"); p != "" {
								purpose = p
							} else if f := cmd.String("file"); f != "" {
								data, err := os.ReadFile(f)
								if err != nil {
									return fmt.Errorf("failed to read purpose file %q: %v", f, err)
								}
								purpose = strings.TrimSpace(string(data))
							} else if !term.IsTerminal(int(os.Stdin.Fd())) {
								data, err := io.ReadAll(os.Stdin)
								if err != nil {
									return fmt.Errorf("failed to read stdin: %v", err)
								}
								purpose = strings.TrimSpace(string(data))
							}

							var tags []string
							if t := cmd.StringSlice("tags"); len(t) > 0 {
								tags = t
							}
							err := handleWorkspaceUpdate(ctx, cmd.Args().Slice(), purpose, tags)
							if err != nil {
								fmt.Fprintf(os.Stderr, "Error: %v\n", err)
							}
							return err
						},
					},
				},
			},
			{
				Name:  "files",
				Usage: "Manage workspace files (list/upload/download)",
				Description: `files — Manage workspace files

Usage: norman files <subcommand> [args...]

Workspace-scoped, path-based file references. Upload pulls a sandbox file into
server-side storage; download serves server-side bytes back to the client.`,
				Commands: []*cli.Command{
					{
						Name:    "list",
						Aliases: []string{"ls"},
						Usage:   "List files stored for a workspace",
						Action: func(ctx context.Context, cmd *cli.Command) error {
							err := handleFilesList(ctx, cmd.Args().Slice())
							if err != nil {
								fmt.Fprintf(os.Stderr, "Error: %v\n", err)
							}
							return err
						},
					},
					{
						Name:  "upload",
						Usage: "Upload a file to the workspace store (client bytes via io.Reader → workspace store path)",
						Flags: []cli.Flag{
							&cli.StringFlag{
								Name:     "workspace-path",
								Usage:    "Target workspace store path where the file should be stored",
								Required: true,
							},
							&cli.StringFlag{
								Name:     "in",
								Usage:    "Source file to upload, or '-' for stdin",
								Required: true,
							},
						},
						Action: func(ctx context.Context, cmd *cli.Command) error {
							workspacePath := cmd.String("workspace-path")
							inSource := cmd.String("in")
							err := handleFilesUpload(ctx, cmd.Args().Slice(), workspacePath, inSource)
							if err != nil {
								fmt.Fprintf(os.Stderr, "Error: %v\n", err)
							}
							return err
						},
					},
					{
						Name:  "download",
						Usage: "Download a workspace file to a file (--dest) or stdout (--out)",
						Flags: []cli.Flag{
							&cli.StringFlag{
								Name:  "dest",
								Usage: "Local destination file",
							},
							&cli.BoolFlag{
								Name:  "out",
								Usage: "Print to stdout",
							},
						},
						Action: func(ctx context.Context, cmd *cli.Command) error {
							dest := cmd.String("dest")
							out := cmd.Bool("out")

							if dest != "" && out {
								err := fmt.Errorf("cannot specify both --dest and --out")
								fmt.Fprintf(os.Stderr, "Error: %v\n", err)
								return err
							}
							if dest == "" && !out {
								err := fmt.Errorf("must specify either --dest <file> or --out")
								fmt.Fprintf(os.Stderr, "Error: %v\n", err)
								return err
							}

							err := handleFilesDownload(ctx, cmd.Args().Slice(), dest, out)
							if err != nil {
								fmt.Fprintf(os.Stderr, "Error: %v\n", err)
							}
							return err
						},
					},
				},
			},
		},
	}

	if err := app.Run(context.Background(), os.Args); err != nil {
		os.Exit(1)
	}
}
