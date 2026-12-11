package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/benoitpetit/mira/internal/agentbridge"
	"github.com/benoitpetit/mira/internal/agentinstall"
	"github.com/benoitpetit/mira/internal/app"
	"github.com/benoitpetit/mira/internal/config"
	"github.com/benoitpetit/mira/internal/daemon"
	"github.com/benoitpetit/mira/internal/ownerlock"
	"github.com/benoitpetit/mira/internal/sharing"
	"github.com/benoitpetit/mira/internal/usecases/interactors"
	"github.com/mark3labs/mcp-go/server"
	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"
)

const daemonHookTimeout = 750 * time.Millisecond

func shouldUseDaemonProxy(transport string, standalone bool) bool {
	return transport == config.TransportStdio && !standalone
}

func newDaemonCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "daemon", Short: "Manage the project-local MIRA daemon",
		Long: `Starts, inspects and stops the project-local daemon that owns the database,
embedding model and live vector index for all MCP clients and hooks.`,
		Example: `  mira daemon start
  mira daemon status
  mira daemon stop`}
	cmd.AddCommand(&cobra.Command{
		Use:     "start",
		Short:   "Start the project-local MIRA daemon",
		Example: `  mira daemon start`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return startOrEnsureDaemon(cmd)
		},
	})
	cmd.AddCommand(&cobra.Command{
		Use:     "ensure",
		Short:   "Start the project-local MIRA daemon if it is not running",
		Example: `  mira daemon ensure`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return startOrEnsureDaemon(cmd)
		},
	})
	cmd.AddCommand(&cobra.Command{
		Use:     commandStatus,
		Short:   "Show whether the project-local MIRA daemon is running",
		Example: `  mira daemon status`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := loadConfig()
			if err != nil {
				return err
			}
			applyStoragePath(cfg)
			if err := normalizeStoragePath(cfg); err != nil {
				return err
			}
			state, err := daemon.ReadState(daemon.StatePath(cfg.Storage.Path))
			if err != nil {
				if os.IsNotExist(err) {
					fmt.Fprintln(cmd.OutOrStdout(), "MIRA daemon is stopped.")
					return nil
				}
				return err
			}
			token, err := daemonToken(cfg, false)
			if err != nil {
				return err
			}
			client := daemon.NewClient(state.Address, token, time.Second)
			if err := client.Status(cmd.Context()); err != nil {
				return fmt.Errorf("MIRA daemon state exists but it is not responding: %w", err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "MIRA daemon running at %s (pid %d)\n", state.Address, state.PID)
			return nil
		},
	})
	cmd.AddCommand(&cobra.Command{
		Use:     "stop",
		Short:   "Stop the project-local MIRA daemon",
		Example: `  mira daemon stop`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := loadConfig()
			if err != nil {
				return err
			}
			applyStoragePath(cfg)
			if err := normalizeStoragePath(cfg); err != nil {
				return err
			}
			statePath := daemon.StatePath(cfg.Storage.Path)
			state, err := daemon.ReadState(statePath)
			if err != nil {
				if os.IsNotExist(err) {
					fmt.Fprintln(cmd.OutOrStdout(), "MIRA daemon is already stopped.")
					return nil
				}
				return err
			}
			token, err := daemonToken(cfg, false)
			if err != nil {
				return err
			}
			client := daemon.NewClient(state.Address, token, 2*time.Second)
			if err := client.Shutdown(cmd.Context()); err != nil {
				return err
			}
			deadline := time.NewTimer(10 * time.Second)
			defer deadline.Stop()
			ticker := time.NewTicker(50 * time.Millisecond)
			defer ticker.Stop()
			for {
				if _, err := daemon.ReadState(statePath); os.IsNotExist(err) {
					fmt.Fprintln(cmd.OutOrStdout(), "MIRA daemon stopped.")
					return nil
				}
				select {
				case <-cmd.Context().Done():
					return cmd.Context().Err()
				case <-deadline.C:
					return errors.New("timed out waiting for MIRA daemon to stop")
				case <-ticker.C:
				}
			}
		},
	})
	cmd.AddCommand(&cobra.Command{Use: "run", Hidden: true, RunE: runDaemonProcess})
	return cmd
}

func startOrEnsureDaemon(cmd *cobra.Command) error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	applyStoragePath(cfg)
	state, _, err := ensureDaemon(cmd.Context(), cfg)
	if err != nil {
		return err
	}
	fmt.Fprintf(cmd.OutOrStdout(), "MIRA daemon running at %s (pid %d)\n", state.Address, state.PID)
	return nil
}

const daemonHookEnsureTimeout = 10 * time.Second

// ensureDaemonForHook keeps the hidden event command self-healing. It uses a
// bounded wait so a cold start cannot hang a Hermes hook indefinitely; if the
// daemon is not ready in time, the caller emits an empty hook result and a
// warning, and the next event retries.
func ensureDaemonForHook(ctx context.Context, cfg *config.Config) (daemon.State, string, error) {
	ctx, cancel := context.WithTimeout(ctx, daemonHookEnsureTimeout)
	defer cancel()
	return ensureDaemon(ctx, cfg)
}

func daemonToken(cfg *config.Config, create bool) (string, error) {
	if cfg.MCP.AuthToken != "" {
		return cfg.MCP.AuthToken, nil
	}
	if !create {
		return config.ReadLocalAuthToken(cfg.Storage.Path)
	}
	return config.EnsureLocalAuthToken(cfg.Storage.Path)
}

func normalizeStoragePath(cfg *config.Config) error {
	path, err := filepath.Abs(cfg.Storage.Path)
	if err != nil {
		return fmt.Errorf("resolve MIRA data directory: %w", err)
	}
	cfg.Storage.Path = path
	return nil
}

func activeDaemonClient(ctx context.Context, cfg *config.Config) (*daemon.Client, bool, error) {
	if err := normalizeStoragePath(cfg); err != nil {
		return nil, false, err
	}
	storagePath := cfg.Storage.Path
	statePath := daemon.StatePath(storagePath)
	state, stateErr := daemon.ReadState(statePath)
	if stateErr != nil {
		if os.IsNotExist(stateErr) {
			return nil, false, nil
		}
		lock, lockErr := ownerlock.AcquireOwnerLock(storagePath)
		if lockErr != nil {
			return nil, true, fmt.Errorf("MIRA data directory is owned but daemon state is invalid: %w", stateErr)
		}
		_ = lock.Close()
		_ = os.Remove(statePath)
		return nil, false, nil
	}
	token, err := daemonToken(cfg, false)
	if err != nil {
		return nil, true, err
	}
	client := daemon.NewClient(state.Address, token, 30*time.Minute)
	statusCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	err = client.Status(statusCtx)
	cancel()
	if err == nil {
		return client, true, nil
	}
	lock, lockErr := ownerlock.AcquireOwnerLock(storagePath)
	if lockErr != nil {
		return nil, true, fmt.Errorf("MIRA daemon is running but its local endpoint is unavailable: %w", err)
	}
	_ = lock.Close()
	_ = os.Remove(statePath)
	return nil, false, nil
}

func runDaemonOperation(ctx context.Context, cfg *config.Config, name string, input, output any) (bool, error) {
	client, running, err := activeDaemonClient(ctx, cfg)
	if err != nil || !running {
		return running, err
	}
	if err := client.Operation(ctx, name, input, output); err != nil {
		return true, err
	}
	return true, nil
}

func ensureDaemon(ctx context.Context, cfg *config.Config) (daemon.State, string, error) {
	storagePath, err := filepath.Abs(cfg.Storage.Path)
	if err != nil {
		return daemon.State{}, "", fmt.Errorf("resolve MIRA data directory: %w", err)
	}
	cfg.Storage.Path = storagePath
	if err := os.MkdirAll(storagePath, 0o700); err != nil {
		return daemon.State{}, "", fmt.Errorf("create MIRA data directory: %w", err)
	}
	token, err := daemonToken(cfg, true)
	if err != nil {
		return daemon.State{}, "", fmt.Errorf("prepare local daemon authentication: %w", err)
	}
	statePath := daemon.StatePath(storagePath)
	if state, stateErr := daemon.ReadState(statePath); stateErr == nil {
		client := daemon.NewClient(state.Address, token, time.Second)
		if client.Status(ctx) == nil {
			return state, token, nil
		}
	}

	// The OS lock is authoritative across processes and prevents launching a
	// second index owner if a stale state file remains after a crash.
	lock, lockErr := ownerlock.AcquireOwnerLock(storagePath)
	if lockErr != nil {
		if state, err := waitForDaemon(ctx, statePath, token, 120*time.Second); err == nil {
			return state, token, nil
		}
		return daemon.State{}, "", fmt.Errorf("MIRA data directory is currently owned but its daemon is not responsive: %w", lockErr)
	}
	_ = lock.Close()
	if err := os.Remove(statePath); err != nil && !os.IsNotExist(err) {
		return daemon.State{}, "", fmt.Errorf("remove stale daemon state: %w", err)
	}

	configPath, err := writeDaemonConfig(storagePath, cfg)
	if err != nil {
		return daemon.State{}, "", err
	}
	defer os.Remove(configPath)
	exited, err := startDaemonChild(configPath, storagePath)
	if err != nil {
		return daemon.State{}, "", err
	}
	state, err := waitForStartedDaemon(ctx, statePath, token, 120*time.Second, storagePath, exited)
	if err != nil {
		return daemon.State{}, "", err
	}
	return state, token, nil
}

func sharedDaemonConfig(paths sharing.Paths) (*config.Config, error) {
	if paths.ConfigPath == "" || paths.DataDir == "" {
		return nil, errors.New("shared MIRA config and data paths are required")
	}
	cfg, err := config.LoadOrDefault(paths.ConfigPath)
	if err != nil {
		return nil, fmt.Errorf("load shared MIRA configuration: %w", err)
	}
	cfg.Storage.Path = paths.DataDir
	cfg.Sharing = config.SharingConfig{}
	if _, err := os.Stat(paths.ConfigPath); os.IsNotExist(err) {
		if err := os.MkdirAll(filepath.Dir(paths.ConfigPath), 0o700); err != nil {
			return nil, fmt.Errorf("create shared MIRA config directory: %w", err)
		}
		if err := cfg.Save(paths.ConfigPath); err != nil {
			return nil, fmt.Errorf("save shared MIRA configuration: %w", err)
		}
	} else if err != nil {
		return nil, fmt.Errorf("inspect shared MIRA configuration: %w", err)
	}
	return cfg, nil
}

func ensureSharedDaemon(ctx context.Context) (*sharing.Client, error) {
	paths, err := sharing.ResolvePaths()
	if err != nil {
		return nil, err
	}
	cfg, err := sharedDaemonConfig(paths)
	if err != nil {
		return nil, err
	}
	state, token, err := ensureDaemon(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("ensure shared MIRA daemon: %w", err)
	}
	return sharing.NewClient(daemon.NewClient(state.Address, token, 3*time.Second)), nil
}

func configureSharedForApplication(ctx context.Context, cfg *config.Config, application *app.Application) error {
	if cfg == nil || application == nil || (!cfg.Sharing.Preferences && !cfg.Sharing.Soul) {
		return nil
	}
	client, err := ensureSharedDaemon(ctx)
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: shared MIRA store unavailable; project-local memory remains active: %v\n", err)
		return nil
	}
	application.SetSharingClient(client)
	return nil
}

func waitForStartedDaemon(ctx context.Context, statePath, token string, timeout time.Duration, storagePath string, exited <-chan error) (daemon.State, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	ticker := time.NewTicker(75 * time.Millisecond)
	defer ticker.Stop()
	for {
		if state, err := daemon.ReadState(statePath); err == nil {
			client := daemon.NewClient(state.Address, token, 350*time.Millisecond)
			if client.Status(ctx) == nil {
				return state, nil
			}
		}
		select {
		case err := <-exited:
			exited = nil
			lock, lockErr := ownerlock.AcquireOwnerLock(storagePath)
			if lockErr == nil {
				_ = lock.Close()
				return daemon.State{}, fmt.Errorf("MIRA daemon exited before becoming ready: %v", err)
			}
		case <-ctx.Done():
			return daemon.State{}, fmt.Errorf("MIRA daemon did not become ready: %w", ctx.Err())
		case <-ticker.C:
		}
	}
}

func waitForDaemon(ctx context.Context, statePath, token string, timeout time.Duration) (daemon.State, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	ticker := time.NewTicker(75 * time.Millisecond)
	defer ticker.Stop()
	for {
		if state, err := daemon.ReadState(statePath); err == nil {
			client := daemon.NewClient(state.Address, token, 350*time.Millisecond)
			if client.Status(ctx) == nil {
				return state, nil
			}
		}
		select {
		case <-ctx.Done():
			return daemon.State{}, fmt.Errorf("MIRA daemon did not become ready: %w", ctx.Err())
		case <-ticker.C:
		}
	}
}

func writeDaemonConfig(storagePath string, cfg *config.Config) (string, error) {
	data, err := yaml.Marshal(cfg)
	if err != nil {
		return "", fmt.Errorf("encode daemon configuration: %w", err)
	}
	file, err := os.CreateTemp(storagePath, ".daemon-config-*.yaml")
	if err != nil {
		return "", fmt.Errorf("create daemon configuration: %w", err)
	}
	path := file.Name()
	if err := config.SecureLocalFile(file.Name()); err != nil {
		_ = file.Close()
		_ = os.Remove(path)
		return "", fmt.Errorf("secure daemon configuration: %w", err)
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		_ = os.Remove(path)
		return "", fmt.Errorf("write daemon configuration: %w", err)
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(path)
		return "", fmt.Errorf("close daemon configuration: %w", err)
	}
	return path, nil
}

func startDaemonChild(configPath, storagePath string) (<-chan error, error) {
	executable, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("locate MIRA executable: %w", err)
	}
	logPath := filepath.Join(storagePath, "daemon.log")
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open daemon log: %w", err)
	}
	defer logFile.Close()
	if err := config.SecureLocalFile(logPath); err != nil {
		return nil, fmt.Errorf("secure daemon log: %w", err)
	}
	child := exec.Command(executable, flagConfig, configPath, "--storage-path", storagePath, "daemon", "run")
	child.Stdout, child.Stderr = logFile, logFile
	setDaemonProcessAttrs(child)
	if err := child.Start(); err != nil {
		return nil, fmt.Errorf("start MIRA daemon: %w", err)
	}
	exited := make(chan error, 1)
	go func() { exited <- child.Wait() }()
	return exited, nil
}

func serveDaemonProxy(ctx context.Context, cfg *config.Config) error {
	state, token, err := ensureDaemon(ctx, cfg)
	if err != nil {
		return err
	}
	timeout := time.Duration(cfg.MCP.TimeoutSeconds) * time.Second
	client := daemon.NewClient(state.Address, token, timeout)
	return server.ServeStdio(daemon.NewStdioProxy(client, cfg.MCP.Name, cfg.MCP.Version))
}

func runDaemonProcess(cmd *cobra.Command, _ []string) error {
	cfg, err := loadConfig()
	if err != nil {
		return err
	}
	applyStoragePath(cfg)
	if !filepath.IsAbs(cfg.Storage.Path) {
		cfg.Storage.Path, err = filepath.Abs(cfg.Storage.Path)
		if err != nil {
			return err
		}
	}
	token, err := daemonToken(cfg, true)
	if err != nil {
		return fmt.Errorf("prepare local daemon authentication: %w", err)
	}
	application, err := app.NewApplication(cfg)
	if err != nil {
		return fmt.Errorf("initialize MIRA daemon: %w", err)
	}
	if err := configureSharedForApplication(cmd.Context(), cfg, application); err != nil {
		_ = application.Close()
		return err
	}
	defer application.Close()
	application.StartBackgroundServices()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return fmt.Errorf("listen for local MIRA daemon: %w", err)
	}
	defer listener.Close()
	ctx, cancel := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	backend := agentbridge.NewMiraBackend(application)
	handler := daemon.NewHandlerWithServices(application.NewMCPServer(), listener.Addr().String(), token, daemonAgentEventHandler(application), cancel, func(ctx context.Context, input agentbridge.CaptureInput) error {
		release := application.BeginOperation()
		defer release()
		return backend.Capture(ctx, input)
	}, daemonOperationHandler(application))
	httpServer := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second}
	statePath := daemon.StatePath(cfg.Storage.Path)
	if err := daemon.WriteState(statePath, daemon.State{Address: listener.Addr().String(), PID: os.Getpid()}); err != nil {
		return err
	}
	defer func() {
		if err := daemon.RemoveState(statePath, os.Getpid()); err != nil {
			fmt.Fprintf(os.Stderr, "warning: remove MIRA daemon state: %v\n", err)
		}
	}()
	serveErr := make(chan error, 1)
	go func() { serveErr <- httpServer.Serve(listener) }()
	select {
	case <-ctx.Done():
	case err := <-serveErr:
		if !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("MIRA daemon HTTP server: %w", err)
		}
	}
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutdownCancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		_ = httpServer.Close()
	}
	return application.CloseContext(shutdownCtx)
}

func daemonOperationHandler(application *app.Application) daemon.OperationHandler {
	return func(ctx context.Context, name string, payload json.RawMessage) (any, error) {
		if name == commandReindex {
			if err := application.RebuildVectorIndex(ctx); err != nil {
				return nil, err
			}
			return map[string]bool{"rebuilt": true}, nil
		}
		if name == commandReembed {
			var target struct {
				Model     string `json:"model"`
				ModelHash string `json:"model_hash"`
				Dimension int    `json:"dimension"`
			}
			if err := json.Unmarshal(payload, &target); err != nil {
				return nil, fmt.Errorf("decode reembed target: %w", err)
			}
			count, err := application.ReembedAllFor(ctx, target.Model, target.ModelHash, target.Dimension)
			if err != nil {
				return nil, err
			}
			return struct {
				Count int `json:"count"`
			}{Count: count}, nil
		}
		release := application.BeginOperation()
		defer release()
		switch name {
		case commandMigrate:
			return map[string]bool{"ready": true}, nil
		case "gc":
			var input struct {
				Apply bool `json:"apply"`
			}
			if err := json.Unmarshal(payload, &input); err != nil {
				return nil, fmt.Errorf("decode gc input: %w", err)
			}
			if input.Apply {
				return application.ArchiveMemoriesUC().Execute(ctx)
			}
			return application.ArchiveMemoriesUC().Preview(ctx)
		case commandStatus, commandDoctor:
			return application.GetStatus(ctx)
		case commandQuery:
			var input interactors.RecallMemoryInput
			if err := json.Unmarshal(payload, &input); err != nil {
				return nil, fmt.Errorf("decode query input: %w", err)
			}
			return application.RecallMemoryUC().Execute(ctx, input)
		case commandStore:
			var input interactors.StoreMemoryInput
			if err := json.Unmarshal(payload, &input); err != nil {
				return nil, fmt.Errorf("decode store input: %w", err)
			}
			return application.StoreMemoryUC().Execute(ctx, input)
		case "delete":
			var input interactors.DeleteMemoryInput
			if err := json.Unmarshal(payload, &input); err != nil {
				return nil, fmt.Errorf("decode delete input: %w", err)
			}
			if err := application.DeleteMemoryUC().Execute(ctx, input); err != nil {
				return nil, err
			}
			return map[string]bool{"deleted": true}, nil
		case "load":
			var input interactors.LoadMemoryInput
			if err := json.Unmarshal(payload, &input); err != nil {
				return nil, fmt.Errorf("decode load input: %w", err)
			}
			return application.LoadMemoryUC().Execute(ctx, input)
		case "timeline":
			var input interactors.GetTimelineInput
			if err := json.Unmarshal(payload, &input); err != nil {
				return nil, fmt.Errorf("decode timeline input: %w", err)
			}
			return application.GetTimelineUC().Execute(ctx, input)
		default:
			return nil, fmt.Errorf("unsupported daemon operation %q", name)
		}
	}
}

func daemonAgentEventHandler(application *app.Application) daemon.AgentEventHandler {
	var mu sync.Mutex
	bridges := make(map[string]*agentbridge.Bridge)
	return func(ctx context.Context, event agentbridge.Event) (agentbridge.Result, error) {
		path := filepath.Clean(event.ManifestPath)
		if path == "." || path == "" {
			return agentbridge.Result{}, errors.New("agent event manifest path is required")
		}
		mu.Lock()
		bridge := bridges[path]
		if bridge == nil {
			manifest, err := agentinstall.LoadManifest(path)
			if err != nil {
				mu.Unlock()
				return agentbridge.Result{}, fmt.Errorf("load agent manifest: %w", err)
			}
			bridge = agentbridge.New(agentbridge.NewMiraBackend(application), manifest)
			bridges[path] = bridge
		}
		mu.Unlock()
		release := application.BeginOperation()
		defer release()
		return bridge.Handle(ctx, event)
	}
}
