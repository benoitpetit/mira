package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/benoitpetit/mira/internal/agentbridge"
	"github.com/benoitpetit/mira/internal/daemon"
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
	result, err := forwardAgentEvent(context.Background(), client, want)
	if err != nil {
		t.Fatal(err)
	}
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
	result, err := forwardAgentEvent(context.Background(), client, agentbridge.Event{Client: "codex", EventName: agentbridge.EventPromptSubmit, Role: agentbridge.RoleUser, Content: "decision"})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Continue || result.Context != "" {
		t.Fatalf("timeout did not fail open: %#v", result)
	}
}
