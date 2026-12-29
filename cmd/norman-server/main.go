// Package main implements the Norman Agent Server — a single long-running process
// exposing HTTP API + WebSocket events via Echo.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/norman/norman/pkg/agent"
	"github.com/norman/norman/pkg/config"
	"github.com/norman/norman/pkg/docs"
	"github.com/norman/norman/pkg/env"
	"github.com/norman/norman/pkg/logging"
	"github.com/norman/norman/pkg/memory"
	"github.com/norman/norman/pkg/notify"
	"github.com/norman/norman/pkg/protocol"
	"github.com/norman/norman/pkg/scheduler"
	"github.com/norman/norman/pkg/skills"
	"github.com/urfave/cli/v3"

	"github.com/norman/norman/pkg/version"
)

// server holds all dependencies injected at startup.
type server struct {
	cfg              *config.Config
	store            *memory.Store
	rawSources       *memory.RawSources
	activator        *skills.Activator
	loop             *agent.Loop
	wsHub            *WSHub
	notifier         *notify.Notifier
	scheduler        *scheduler.Scheduler
	registry         *skills.Registry
	workspaceManager env.Workspace

	// workspaceRegistry tracks created workspaces (in-memory + persisted).
	mu                sync.Mutex
	taskCancellations sync.Map // taskID -> struct{}{} for cancellation signaling
	workspaces        map[string]*protocol.Workspace
	startTime         time.Time
	providerName      string // resolved active provider name

	// oauthAppRegistry manages OAuth applications
	oauthAppRegistry *OAuthAppRegistry
}

func main() {
	app := &cli.Command{
		Name: "norman-server",
		Description: `Norman Agent Server — single long-running process exposing HTTP API + WebSocket events via Echo

Configuration loaded from (priority order):
- environment variables (NORMAN_HOST, NORMAN_PORT, OPENSHELL_GATEWAY_ADDRESS, NORMAN_BASE_DIR)
- .env files (~/.norman/.env, ././.env)
- config.yaml (~/.config/norman/config.yaml)
- embedded defaults

OpenShell gateway auto-discovered from ~/.config/openshell/gateways/opensshell/metadata.json when address is empty.`,
		EnableShellCompletion: true,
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
				Usage:   "Select which configured provider to use (overrides default_provider)",
			},
		},
		Commands: []*cli.Command{
			{
				Name:        "version",
				Aliases:     []string{"ver"},
				Usage:       "Show version and build date",
				Description: `Prints the build version (from git describe) and build timestamp.`,
				Action: func(ctx context.Context, cmd *cli.Command) error {
					fmt.Fprintf(os.Stdout, "%s\n", version.String("norman-server"))
					return nil
				},
			},
		},
		Action: func(ctx context.Context, cmd *cli.Command) error {
			logLevel := ""
			if cmd.IsSet("log-level") {
				logLevel = cmd.String("log-level")
			}
			logJSON := cmd.Bool("log-json")
			selectedProvider := cmd.String("provider")
			if err := runServer(logLevel, logJSON, selectedProvider); err != nil {
				return err
			}
			return nil
		},
	}

	if err := app.Run(context.Background(), os.Args); err != nil {
		os.Exit(1)
	}
}

// strPtr returns a pointer to the given string.
func strPtr(s string) *string { return &s }

// intPtr returns a pointer to the given int.
func intPtr(i int) *int { return &i }

func runServer(logLevel string, logJSON bool, selectedProvider string) error {
	fmt.Fprintf(os.Stderr, "%s - server starting...\n", version.String("norman-server"))

	startTime := time.Now()
	srv := bootstrap(logLevel, logJSON, selectedProvider)

	// Print startup diagnostics if verbose mode is enabled.
	printStartupInfo(srv, startTime)

	host := srv.cfg.System.Host
	port := srv.cfg.System.ServerPort

	// Register routes on Echo router.
	e := echo.New()
	registerRoutes(e, srv)

	// API reference documentation (Scalar-powered).
	e.GET("/docs", docs.Handler("api-spec.yaml", "Norman API Reference", false, ":root{--bg-color:#000000;--color-gold:#D4AF37;--color-red:#A52A2A;--color-silver:#E5E5E5;--color-charcoal:#1C1C1C}"))

	logging.Info(context.Background(), "Norman Agent Server starting on server", slog.String("host", host), slog.Int("port", port))

	// Start HTTP listener in a goroutine so we can react to binding errors immediately.
	errCh := make(chan error, 1)
	go func() {
		if err := e.Start(fmt.Sprintf("%s:%d", host, port)); err != nil && err != http.ErrServerClosed {
			errCh <- err
		}
	}()

	// Start scheduler background goroutine.
	schedCtx, schedCancel := context.WithCancel(context.Background())
	srv.scheduler.Start(schedCtx)

	// Parse session idle timeout from config.
	if srv.cfg.System.SessionIdleTimeout == "never" {
		logging.Info(context.Background(), "idle cleanup: session idle timeout is disabled (sessions will not expire due to inactivity)")
	} else {
		idleTimeout, err := time.ParseDuration(srv.cfg.System.SessionIdleTimeout)
		if err != nil {
			logging.Error(context.Background(), "idle cleanup: invalid session_idle_timeout '%s': %v", srv.cfg.System.SessionIdleTimeout, err)
			os.Exit(1)
		}
		if idleTimeout <= 0 {
			logging.Error(context.Background(), "idle cleanup: session_idle_timeout must be greater than 0")
			os.Exit(1)
		}

		// Start idle timeout auto-cleanup goroutine.
		go srv.idleCleanupLoop(idleTimeout)
	}

	// Graceful shutdown.
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	select {
	case err := <-errCh:
		logging.Error(context.Background(), "http server error: %v", err)
		schedCancel()
		_ = e.Close()
		return err
	case <-sigCh:
		logging.Info(context.Background(), "shutting down...")
		schedCancel()
		_ = e.Close()
		return nil
	}
}

// GetVersion returns the server build version and timestamp.
func (s *server) GetVersion(c echo.Context) error {
	return c.JSON(http.StatusOK, protocol.ServerVersion{
		Version:   version.Version,
		BuildDate: version.Date,
	})
}
