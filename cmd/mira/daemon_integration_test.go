package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/benoitpetit/mira/internal/agentbridge"
	"github.com/benoitpetit/mira/internal/agentinstall"
	"github.com/benoitpetit/mira/internal/app"
	"github.com/benoitpetit/mira/internal/config"
	"github.com/benoitpetit/mira/internal/daemon"
	"github.com/benoitpetit/mira/internal/usecases/interactors"
	"github.com/google/uuid"
	mcpclient "github.com/mark3labs/mcp-go/client"
	mcptypes "github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

const (
	daemonProxyHelperEnv = "MIRA_DAEMON_PROXY_HELPER"
	daemonAddressEnv     = "MIRA_DAEMON_PROXY_ADDRESS"
	daemonTokenEnv       = "MIRA_DAEMON_PROXY_TOKEN"
)

// TestDaemonStdioProxyHelper is executed as a separate MCP stdio process by
// the daemon integration tests. It uses the same stdio-to-daemon proxy as MIRA.
func TestDaemonStdioProxyHelper(t *testing.T) {
	if os.Getenv(daemonProxyHelperEnv) != "1" {
		return
	}
	client := daemon.NewClient(os.Getenv(daemonAddressEnv), os.Getenv(daemonTokenEnv), time.Minute)
	if err := server.ServeStdio(daemon.NewStdioProxy(client, "mira-test-proxy", "test")); err != nil {
		fmt.Fprintln(os.Stderr, "MIRA stdio proxy failed:", err)
		os.Exit(2)
	}
	os.Exit(0)
}

type daemonIntegrationFixture struct {
	application *app.Application
	config      *config.Config
	client      *daemon.Client
	address     string
	token       string
	wing        string
}

func TestDaemonMCPClientsShareCommittedMemoriesAndHookRecall(t *testing.T) {
	for _, backend := range daemonIntegrationBackends() {
		t.Run(backend, func(t *testing.T) {
			fixture := newDaemonIntegrationFixture(t, backend)
			clientA := newDaemonStdioClient(t, fixture)
			clientB := newDaemonStdioClient(t, fixture)

			const sentinel = "MIRA_SHARED_DAEMON_SENTINEL_ORBITAL_7391"
			recallQuery := "What is the test deployment marker " + sentinel + "?"
			stored := callMCPTool(t, clientA, "mira_store", map[string]interface{}{
				"content": "The test deployment marker is " + sentinel,
				"wing":    fixture.wing,
				"type":    "fact",
				"kind":    "knowledge",
			})
			id := storedMemoryID(t, stored)

			loaded := callMCPTool(t, clientB, "mira_load", map[string]interface{}{"id": id.String()})
			if !strings.Contains(loaded, sentinel) {
				t.Fatalf("second MCP stdio client did not see committed memory: %s", loaded)
			}

			manifest := agentinstall.DefaultManifest("codex", t.TempDir())
			manifest.Wing = fixture.wing
			manifest.Capture.UserPrompts = false
			manifest.Soul.Enabled = false
			manifest.Recall.BudgetTokens = 2048
			manifestPath := filepath.Join(t.TempDir(), "agent.yaml")
			if err := agentinstall.SaveManifest(manifestPath, manifest); err != nil {
				t.Fatal(err)
			}
			hookResult, err := fixture.client.AgentEvent(context.Background(), agentbridge.Event{
				Client: "codex", EventName: agentbridge.EventPromptSubmit, Role: agentbridge.RoleUser,
				Content: recallQuery, Wing: fixture.wing,
				SessionID: "mira-daemon-integration-session", ManifestPath: manifestPath,
			})
			if err != nil {
				t.Fatalf("hook recall: %v", err)
			}
			if !strings.Contains(hookResult.Context, sentinel) {
				t.Fatalf("hook did not recall memory committed by MCP: %#v", hookResult)
			}
		})
	}
}

func TestProcessQueryJSONAndMCPStdioKeepDiagnosticsOffStdout(t *testing.T) {
	if os.Getenv("MIRA_POSTGRES_URL") != "" {
		t.Skip("uses isolated SQLite config")
	}
	root, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(t.TempDir(), "mira")
	build := exec.Command("go", "build", "-tags", "fts5", "-o", bin, ".")
	build.Env = append(os.Environ(), "CC=clang")
	build.Dir = root
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build CLI: %v\n%s", err, output)
	}

	cfg := config.Default()
	cfg.Storage.Path = filepath.Join(t.TempDir(), "data")
	cfg.Embeddings.UseSimpleEmbedder = true
	configPath := filepath.Join(t.TempDir(), "config.yaml")
	if err := cfg.Save(configPath); err != nil {
		t.Fatal(err)
	}

	query := exec.Command(bin, "--config", configPath, "query", "-q", "process JSON protocol diagnostic test", "--json")
	var diagnostics bytes.Buffer
	query.Stderr = &diagnostics
	queryOut, err := query.Output()
	if err != nil {
		t.Fatalf("query process: %v", err)
	}
	var object map[string]any
	if err := json.Unmarshal(queryOut, &object); err != nil {
		t.Fatalf("query stdout must be exactly one JSON object: %v\n%s", err, queryOut)
	}
	if len(object) == 0 {
		t.Fatalf("query returned empty JSON object: %s", queryOut)
	}
	if !strings.Contains(diagnostics.String(), "RecallMemory") {
		t.Fatalf("recall diagnostics should remain observable on stderr: %s", diagnostics.String())
	}

	client, err := mcpclient.NewStdioMCPClient(bin, "--config", configPath, "server", "--standalone")
	if err != nil {
		t.Fatalf("start MCP stdio process: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := client.Initialize(ctx, mcptypes.ClientCapabilities{}, mcptypes.Implementation{Name: "process-test", Version: "1"}, "2024-11-05"); err != nil {
		_ = client.Close()
		t.Fatalf("MCP initialize must receive only JSON-RPC on stdout: %v", err)
	}
	if _, err := client.CallTool(ctx, "mira_recall", map[string]interface{}{"query": "process protocol diagnostic test", "wing": "process-test"}); err != nil {
		_ = client.Close()
		t.Fatalf("mira_recall must receive only JSON-RPC on stdout: %v", err)
	}
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestDaemonConcurrentClientsShareOneRuntime(t *testing.T) {
	for _, backend := range daemonIntegrationBackends() {
		t.Run(backend, func(t *testing.T) {
			fixture := newDaemonIntegrationFixture(t, backend)
			secondOwnerConfig := *fixture.config
			if second, err := app.NewApplication(&secondOwnerConfig); err == nil {
				_ = second.Close()
				t.Fatal("a second runtime acquired the same data directory")
			}

			clientA := newDaemonStdioClient(t, fixture)
			clientB := newDaemonStdioClient(t, fixture)
			start := make(chan struct{})
			type storeResult struct {
				clientIndex int
				text        string
				err         error
			}
			results := make(chan storeResult, 2)
			for i, client := range []*mcpclient.StdioMCPClient{clientA, clientB} {
				go func(i int, client *mcpclient.StdioMCPClient) {
					<-start
					text, err := callMCPToolResult(context.Background(), client, "mira_store", map[string]interface{}{
						"content": fmt.Sprintf("Concurrent MIRA daemon memory from client %d marker %d", i, time.Now().UnixNano()),
						"wing":    fixture.wing,
						"type":    "fact",
						"kind":    "knowledge",
					})
					if err == nil && !strings.Contains(text, "Stored:") {
						err = fmt.Errorf("store result did not confirm persistence: %s", text)
					}
					results <- storeResult{clientIndex: i, text: text, err: err}
				}(i, client)
			}
			close(start)
			stored := make([]storeResult, 0, 2)
			for i := 0; i < 2; i++ {
				result := <-results
				if result.err != nil {
					t.Fatalf("concurrent MCP store: %v", result.err)
				}
				stored = append(stored, result)
			}
			if len(stored) != 2 {
				t.Fatalf("stored results = %d, want two", len(stored))
			}
			var idFromA, idFromB uuid.UUID
			for _, result := range stored {
				if result.clientIndex == 0 {
					idFromA = storedMemoryID(t, result.text)
				} else {
					idFromB = storedMemoryID(t, result.text)
				}
			}
			loadedByA := callMCPTool(t, clientA, "mira_load", map[string]interface{}{"id": idFromB.String()})
			loadedByB := callMCPTool(t, clientB, "mira_load", map[string]interface{}{"id": idFromA.String()})
			if !strings.Contains(loadedByA, "Concurrent MIRA daemon memory") || !strings.Contains(loadedByB, "Concurrent MIRA daemon memory") {
				t.Fatalf("clients did not observe both concurrent commits: A=%s B=%s", loadedByA, loadedByB)
			}
		})
	}
}

func TestDaemonClientsObserveUpdateAndDelete(t *testing.T) {
	for _, backend := range daemonIntegrationBackends() {
		t.Run(backend, func(t *testing.T) {
			fixture := newDaemonIntegrationFixture(t, backend)
			clientA := newDaemonStdioClient(t, fixture)
			clientB := newDaemonStdioClient(t, fixture)
			stored := callMCPTool(t, clientA, "mira_store", map[string]interface{}{
				"content": "Initial daemon value is MIRA_UPDATE_SENTINEL_101",
				"wing":    fixture.wing,
				"type":    "fact",
				"kind":    "knowledge",
			})
			id := storedMemoryID(t, stored)
			initial := callMCPTool(t, clientA, "mira_load", map[string]interface{}{"id": id.String()})
			stableID := loadedMemoryID(t, initial)

			callMCPTool(t, clientB, "mira_update", map[string]interface{}{
				"id": id.String(), "content": "Updated daemon value is MIRA_UPDATE_SENTINEL_202",
			})
			updated := callMCPTool(t, clientA, "mira_load", map[string]interface{}{"id": stableID.String()})
			if !strings.Contains(updated, "MIRA_UPDATE_SENTINEL_202") || strings.Contains(updated, "MIRA_UPDATE_SENTINEL_101") {
				t.Fatalf("first MCP client did not observe update: %s", updated)
			}

			if err := fixture.client.Operation(context.Background(), "delete", interactors.DeleteMemoryInput{ID: stableID}, nil); err != nil {
				t.Fatalf("delete shared memory: %v", err)
			}
			if _, err := clientB.CallTool(context.Background(), "mira_load", map[string]interface{}{"id": id.String()}); err == nil {
				t.Fatal("second MCP client still loaded a deleted memory")
			}
		})
	}
}

func daemonIntegrationBackends() []string {
	backends := []string{"sqlite"}
	if os.Getenv("MIRA_POSTGRES_URL") != "" || os.Getenv("MIRA_REQUIRE_POSTGRES") == "1" {
		backends = append(backends, "postgres")
	}
	return backends
}

func newDaemonIntegrationFixture(t *testing.T, backend string) daemonIntegrationFixture {
	t.Helper()
	dataPath := t.TempDir()
	wing := "mira-test-" + uuid.NewString()
	cfg := config.Default()
	cfg.Storage.Path = dataPath
	cfg.Embeddings.UseSimpleEmbedder = true
	if backend == "postgres" {
		if os.Getenv("MIRA_POSTGRES_URL") == "" {
			t.Fatal("MIRA_REQUIRE_POSTGRES=1 but MIRA_POSTGRES_URL is empty")
		}
		cfg.Storage.Type = "postgres"
		cfg.Storage.Postgres.URL = os.Getenv("MIRA_POSTGRES_URL")
	}
	application, err := app.NewApplication(cfg)
	if err != nil {
		if backend == "sqlite" && strings.Contains(err.Error(), "requires cgo to work") && os.Getenv("MIRA_REQUIRE_SQLITE") != "1" {
			t.Skip("daemon integration requires SQLite CGO; CI sets MIRA_REQUIRE_SQLITE=1")
		}
		t.Fatalf("initialize %s daemon application: %v", backend, err)
	}

	const token = "mira-daemon-integration-token"
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		_ = application.Close()
		t.Fatal(err)
	}
	address := listener.Addr().String()
	backendAdapter := agentbridge.NewMiraBackend(application)
	capture := func(ctx context.Context, input agentbridge.CaptureInput) error {
		release := application.BeginOperation()
		defer release()
		return backendAdapter.Capture(ctx, input)
	}
	handler := daemon.NewHandlerWithServices(application.NewMCPServer(), address, token, daemonAgentEventHandler(application), nil, capture, daemonOperationHandler(application))
	httpServer := &http.Server{Handler: handler, ReadHeaderTimeout: 5 * time.Second}
	serveDone := make(chan error, 1)
	go func() { serveDone <- httpServer.Serve(listener) }()
	t.Cleanup(func() {
		_ = httpServer.Close()
		<-serveDone
		if backend == "postgres" {
			release := application.BeginOperation()
			if _, err := application.ClearMemoryUC().Execute(context.Background(), interactors.ClearMemoryInput{Mode: "room", Wing: wing}); err != nil {
				t.Errorf("clean up PostgreSQL daemon memories: %v", err)
			}
			release()
		}
		_ = application.Close()
	})
	client := daemon.NewClient(address, token, 30*time.Second)
	if err := client.Status(context.Background()); err != nil {
		t.Fatalf("daemon status: %v", err)
	}
	return daemonIntegrationFixture{
		application: application,
		config:      cfg,
		client:      client,
		address:     address,
		token:       token,
		wing:        wing,
	}
}

func newDaemonStdioClient(t *testing.T, fixture daemonIntegrationFixture) *mcpclient.StdioMCPClient {
	t.Helper()
	t.Setenv(daemonProxyHelperEnv, "1")
	t.Setenv(daemonAddressEnv, fixture.address)
	t.Setenv(daemonTokenEnv, fixture.token)
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	client, err := mcpclient.NewStdioMCPClient(binary, "-test.run=^TestDaemonStdioProxyHelper$")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := client.Initialize(ctx, mcptypes.ClientCapabilities{}, mcptypes.Implementation{Name: "mira-integration-test", Version: "1"}, "2024-11-05"); err != nil {
		_ = client.Close()
		t.Fatalf("initialize MCP stdio client: %v", err)
	}
	t.Cleanup(func() {
		if err := client.Close(); err != nil {
			t.Errorf("close MCP stdio client: %v", err)
		}
	})
	return client
}

func callMCPTool(t *testing.T, client *mcpclient.StdioMCPClient, name string, args map[string]interface{}) string {
	t.Helper()
	text, err := callMCPToolResult(context.Background(), client, name, args)
	if err != nil {
		t.Fatal(err)
	}
	return text
}

func callMCPToolResult(ctx context.Context, client *mcpclient.StdioMCPClient, name string, args map[string]interface{}) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	result, err := client.CallTool(ctx, name, args)
	if err != nil {
		return "", err
	}
	if result.IsError {
		return "", errors.New("MCP tool returned isError")
	}
	data, err := json.Marshal(result.Content)
	if err != nil {
		return "", err
	}
	var content []struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(data, &content); err != nil {
		return "", err
	}
	parts := make([]string, 0, len(content))
	for _, item := range content {
		if item.Text != "" {
			parts = append(parts, item.Text)
		}
	}
	return strings.Join(parts, "\n"), nil
}

func storedMemoryID(t *testing.T, result string) uuid.UUID {
	t.Helper()
	line := strings.SplitN(result, "\n", 2)[0]
	line = strings.TrimPrefix(line, "Stored: ")
	id, err := uuid.Parse(strings.TrimSpace(line))
	if err != nil {
		t.Fatalf("parse stored memory ID from %q: %v", result, err)
	}
	return id
}

func loadedMemoryID(t *testing.T, result string) uuid.UUID {
	t.Helper()
	line := strings.SplitN(result, "\n", 2)[0]
	line = strings.TrimPrefix(line, "[ID: ")
	line, _, _ = strings.Cut(line, " |")
	id, err := uuid.Parse(strings.TrimSpace(line))
	if err != nil {
		t.Fatalf("parse stable memory ID from %q: %v", result, err)
	}
	return id
}
