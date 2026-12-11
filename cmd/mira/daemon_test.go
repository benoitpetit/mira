package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/benoitpetit/mira/internal/agentbridge"
	"github.com/benoitpetit/mira/internal/config"
	"github.com/benoitpetit/mira/internal/daemon"
	"github.com/benoitpetit/mira/internal/sharing"
)

type daemonHandlerRoundTripper struct{ handler http.Handler }

func (t daemonHandlerRoundTripper) RoundTrip(request *http.Request) (*http.Response, error) {
	recorder := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		t.handler.ServeHTTP(recorder, request)
		close(done)
	}()
	select {
	case <-done:
		return recorder.Result(), nil
	case <-request.Context().Done():
		return nil, request.Context().Err()
	}
}

func TestDaemonLifecycleCommandsAvailable(t *testing.T) {
	command := newDaemonCmd()
	for _, name := range []string{"start", "status", "stop", "run"} {
		if command.Commands() == nil {
			t.Fatal("daemon command has no subcommands")
		}
		found := false
		for _, child := range command.Commands() {
			if child.Name() == name {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("daemon subcommand %q is missing", name)
		}
	}
}

func TestSharedDaemonConfigIsCreatedAtUserPath(t *testing.T) {
	root := t.TempDir()
	paths := sharing.Paths{
		ConfigPath: filepath.Join(root, "mira", "shared.yaml"),
		DataDir:    filepath.Join(root, "mira", "shared-data"),
	}
	cfg, err := sharedDaemonConfig(paths)
	if err != nil {
		t.Fatalf("sharedDaemonConfig: %v", err)
	}
	if cfg.Storage.Path != paths.DataDir {
		t.Fatalf("shared storage path = %q, want %q", cfg.Storage.Path, paths.DataDir)
	}
	if _, err := os.Stat(paths.ConfigPath); err != nil {
		t.Fatalf("shared config was not created: %v", err)
	}
	saved, err := config.Load(paths.ConfigPath)
	if err != nil {
		t.Fatalf("load shared config: %v", err)
	}
	if saved.Storage.Path != paths.DataDir {
		t.Fatalf("saved storage path = %q, want %q", saved.Storage.Path, paths.DataDir)
	}
}

func TestDefaultStdioUsesDaemonUnlessStandalone(t *testing.T) {
	for _, tc := range []struct {
		transport  string
		standalone bool
		want       bool
	}{
		{transport: "stdio", want: true},
		{transport: "stdio", standalone: true, want: false},
		{transport: "http", want: false},
		{transport: "sse", want: false},
	} {
		if got := shouldUseDaemonProxy(tc.transport, tc.standalone); got != tc.want {
			t.Errorf("shouldUseDaemonProxy(%q, %t) = %t, want %t", tc.transport, tc.standalone, got, tc.want)
		}
	}
}

func TestHookUsesDaemonWithoutLoadingApplication(t *testing.T) {
	address := "127.0.0.1:3210"
	want := agentbridge.Event{Client: "codex", EventName: agentbridge.EventPromptSubmit, Role: agentbridge.RoleUser, Content: "decision", ManifestPath: "agent.yaml"}
	handler := daemon.NewHandler(nil, address, "secret", func(_ context.Context, got agentbridge.Event) (agentbridge.Result, error) {
		if got != want {
			t.Errorf("event = %#v, want %#v", got, want)
		}
		return agentbridge.Result{Continue: true, Context: "memory"}, nil
	}, nil)
	client := daemon.NewClientWithHTTPClient(address, "secret", &http.Client{Timeout: time.Second, Transport: daemonHandlerRoundTripper{handler}})
	result := forwardAgentEvent(context.Background(), client, want)
	if result.Context != "memory" || !result.Continue {
		t.Fatalf("hook result = %#v", result)
	}
}

func TestHookDaemonTimeoutFailsOpen(t *testing.T) {
	address := "127.0.0.1:3210"
	handler := daemon.NewHandler(nil, address, "secret", func(ctx context.Context, _ agentbridge.Event) (agentbridge.Result, error) {
		<-ctx.Done()
		return agentbridge.Result{}, ctx.Err()
	}, nil)
	client := daemon.NewClientWithHTTPClient(address, "secret", &http.Client{Timeout: 20 * time.Millisecond, Transport: daemonHandlerRoundTripper{handler}})
	result := forwardAgentEvent(context.Background(), client, agentbridge.Event{Client: "codex", EventName: agentbridge.EventPromptSubmit, Role: agentbridge.RoleUser, Content: "decision"})
	if !result.Continue || result.Context != "" {
		t.Fatalf("timeout did not fail open: %#v", result)
	}
}
