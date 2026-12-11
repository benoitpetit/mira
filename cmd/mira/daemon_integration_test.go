package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/benoitpetit/mira/internal/agentbridge"
	"github.com/benoitpetit/mira/internal/agentinstall"
	"github.com/benoitpetit/mira/internal/app"
	"github.com/benoitpetit/mira/internal/config"
	"github.com/benoitpetit/mira/internal/daemon"
	"github.com/benoitpetit/mira/internal/sharing"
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

func TestProjectSharingPolicyKeepsProjectDataPrivate(t *testing.T) {
	sharedCfg := config.Default()
	sharedCfg.Storage.Path = t.TempDir()
	sharedCfg.Embeddings.UseSimpleEmbedder = true
	sharedCfg.Metrics.Enabled = false
	sharedApp, sharedClient := newSharingTestApplication(t, sharedCfg)
	defer sharedApp.Close()

	newProject := func(preferences, soul bool) (*app.Application, *daemon.Client) {
		cfg := config.Default()
		cfg.Storage.Path = t.TempDir()
		cfg.Embeddings.UseSimpleEmbedder = true
		cfg.Metrics.Enabled = false
		cfg.Sharing = config.SharingConfig{Preferences: preferences, Soul: soul}
		projectApp, client := newSharingTestApplication(t, cfg)
		projectApp.SetSharingClient(sharing.NewClient(sharedClient))
		t.Cleanup(func() { _ = projectApp.Close() })
		return projectApp, client
	}
	projectA, clientA := newProject(true, true)
	_, clientB := newProject(true, true)
	_, optedOut := newProject(false, false)

	const sharedPreference = "MIRA_SHARED_PREFERENCE_PAPAYA_612"
	if _, err := clientA.CallTool(context.Background(), "mira_store", map[string]interface{}{
		"content": "The user prefers " + sharedPreference,
		"wing":    "general", "kind": "user", "type": "preference",
	}); err != nil {
		t.Fatalf("store shared preference: %v", err)
	}
	const hookPreference = "MIRA_HOOK_SHARED_PREFERENCE_SAFFRON_515"
	if err := agentbridge.NewMiraBackend(projectA).Capture(context.Background(), agentbridge.CaptureInput{
		Role: agentbridge.RoleUser, Content: "I prefer " + hookPreference,
		Wing: "project-a", CaptureMode: agentbridge.CaptureModeFull, CaptureType: "preference",
	}); err != nil {
		t.Fatalf("capture shared hook preference: %v", err)
	}
	const privateProjectMemory = "MIRA_PRIVATE_PROJECT_MEMORY_COPPER_714"
	if _, err := clientA.CallTool(context.Background(), "mira_store", map[string]interface{}{
		"content": "Project-only marker " + privateProjectMemory,
		"wing":    "project-a", "kind": "project", "type": "fact",
	}); err != nil {
		t.Fatalf("store project memory: %v", err)
	}
	recalled, err := clientB.CallTool(context.Background(), "mira_recall", map[string]interface{}{
		"query": "user preferences project marker",
		"wing":  "project-b", "budget": 1000,
	})
	if err != nil {
		t.Fatalf("opted-in recall: %v", err)
	}
	if text := sharing.Text(recalled); !strings.Contains(text, sharedPreference) || !strings.Contains(text, hookPreference) || strings.Contains(text, privateProjectMemory) {
		t.Fatalf("recall crossed project boundary or missed shared preference: %s", text)
	}

	optedOutRecall, err := optedOut.CallTool(context.Background(), "mira_recall", map[string]interface{}{
		"query": "user preferences", "wing": "general", "kind": "user",
	})
	if err != nil {
		t.Fatalf("opted-out recall: %v", err)
	}
	if text := sharing.Text(optedOutRecall); strings.Contains(text, sharedPreference) {
		t.Fatalf("opted-out project read shared preference: %s", text)
	}
	if _, err := optedOut.CallTool(context.Background(), "mira_store", map[string]interface{}{
		"content": "The user prefers MIRA_PRIVATE_USER_SETTING_GARNET_811",
		"wing":    "general", "kind": "user", "type": "preference",
	}); err != nil {
		t.Fatalf("opted-out local store: %v", err)
	}
	recalled, err = clientB.CallTool(context.Background(), "mira_recall", map[string]interface{}{
		"query": "user preference", "wing": "project-b", "budget": 1000,
	})
	if err != nil {
		t.Fatalf("recall after opted-out write: %v", err)
	}
	if text := sharing.Text(recalled); strings.Contains(text, "MIRA_PRIVATE_USER_SETTING_GARNET_811") {
		t.Fatalf("opted-out project wrote into shared store: %s", text)
	}

	const soulMarker = "MIRA_SHARED_SOUL_MARKER_INDIGO_912"
	if _, err := clientA.CallTool(context.Background(), "soul_capture", map[string]interface{}{
		"agent_id": "project-a", "conversation": "My style preference is " + soulMarker,
	}); err != nil {
		t.Fatalf("capture shared Soul: %v", err)
	}
	sharedSoul, err := clientB.CallTool(context.Background(), "soul_recall", map[string]interface{}{
		"agent_id": "project-b", "context": "identity", "budget": 1000,
	})
	if err != nil {
		t.Fatalf("recall shared Soul: %v", err)
	}
	if text := sharing.Text(sharedSoul); !strings.Contains(text, "Agent identity") {
		t.Fatalf("second opted-in project did not recall the shared Soul: %s", text)
	}

	sharedSoulStatus, err := sharedClient.CallTool(context.Background(), "soul_status", map[string]interface{}{"agent_id": sharing.SharedSoulIdentity})
	if err != nil {
		t.Fatalf("read shared Soul status: %v", err)
	}
	statusBeforePrivateCapture := sharing.Text(sharedSoulStatus)
	const privateSoulMarker = "MIRA_PRIVATE_SOUL_MARKER_AMBER_013"
	if _, err := optedOut.CallTool(context.Background(), "soul_capture", map[string]interface{}{
		"agent_id": "private-agent", "conversation": "My style preference is " + privateSoulMarker,
	}); err != nil {
		t.Fatalf("capture private Soul: %v", err)
	}
	sharedSoul, err = clientB.CallTool(context.Background(), "soul_recall", map[string]interface{}{
		"agent_id": "project-b", "context": "identity " + privateSoulMarker, "budget": 1000,
	})
	if err != nil {
		t.Fatalf("recall shared Soul after private capture: %v", err)
	}
	sharedSoulStatus, err = sharedClient.CallTool(context.Background(), "soul_status", map[string]interface{}{"agent_id": sharing.SharedSoulIdentity})
	if err != nil {
		t.Fatalf("read shared Soul status after private capture: %v", err)
	}
	if statusAfter := sharing.Text(sharedSoulStatus); statusAfter != statusBeforePrivateCapture {
		t.Fatalf("private Soul capture changed shared identity: before=%s after=%s", statusBeforePrivateCapture, statusAfter)
	}
	if text := sharing.Text(sharedSoul); !strings.Contains(text, "Agent identity") {
		t.Fatalf("private Soul capture broke shared Soul recall: %s", text)
	}
}

func TestProcessQueryJSONAndMCPStdioKeepDiagnosticsOffStdout(t *testing.T) {
	binName := "mira"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	bin := filepath.Join(t.TempDir(), binName)
	build := exec.Command("go", "build", "-tags", "fts5", "-o", bin, ".")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build CLI: %v\n%s", err, output)
	}

	cfg := config.Default()
	cfg.Storage.Path = filepath.Join(t.TempDir(), "data")
	cfg.Embeddings.UseSimpleEmbedder = true
	cfg.Metrics.Enabled = false
	configPath := filepath.Join(t.TempDir(), "config.yaml")
	if err := cfg.Save(configPath); err != nil {
		t.Fatal(err)
	}
	userDataPath := filepath.Join(t.TempDir(), "must-not-be-used")
	t.Setenv("MIRA_DATA_PATH", userDataPath)
	t.Setenv("MIRA_STORAGE_TYPE", "postgres")
	t.Setenv("MIRA_POSTGRES_URL", "postgres://example@localhost/mira")
	t.Setenv("MIRA_REQUIRE_POSTGRES", "1")
	t.Setenv("MIRA_SQLITE_KEY", "test-key-placeholder")
	childEnv := processEnvWithoutStorageOverrides(os.Environ())

	queryCtx, cancelQuery := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancelQuery()
	query := exec.CommandContext(queryCtx, bin, "--config", configPath, "query", "-q", "process JSON protocol diagnostic test", "--json")
	query.Env = childEnv
	var diagnostics bytes.Buffer
	query.Stderr = &diagnostics
	queryOut, err := query.Output()
	if err != nil {
		t.Fatalf("query process: %v; stderr: %s", err, diagnostics.String())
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

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	mcp := exec.CommandContext(ctx, bin, "--config", configPath, "server", "--standalone")
	mcp.Env = childEnv
	var mcpDiagnostics bytes.Buffer
	mcp.Stderr = &mcpDiagnostics
	var stdin io.WriteCloser
	started, waited := false, false
	t.Cleanup(func() {
		cancel()
		if !started || waited {
			return
		}
		if stdin != nil {
			_ = stdin.Close()
		}
		_ = mcp.Process.Kill()
		_ = mcp.Wait()
		waited = true
	})
	stdin, err = mcp.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := mcp.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := mcp.Start(); err != nil {
		t.Fatalf("start MCP stdio process: %v", err)
	}
	started = true
	reader := bufio.NewReader(stdout)
	readRPC := func(wantID int) map[string]any {
		t.Helper()
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("read JSON-RPC response %d: %v", wantID, err)
		}
		var message map[string]any
		if err := json.Unmarshal([]byte(line), &message); err != nil {
			t.Fatalf("stdout line must be JSON-RPC, got %q: %v", line, err)
		}
		if message["jsonrpc"] != "2.0" {
			t.Fatalf("stdout line is not JSON-RPC 2.0: %s", line)
		}
		if message["id"] != float64(wantID) {
			t.Fatalf("JSON-RPC response id = %v, want %d: %s", message["id"], wantID, line)
		}
		return message
	}
	writeRPC := func(message string) {
		t.Helper()
		if _, err := io.WriteString(stdin, message+"\n"); err != nil {
			t.Fatalf("write MCP request: %v", err)
		}
	}
	writeRPC(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"process-test","version":"1"}}}`)
	readRPC(1)
	writeRPC(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	writeRPC(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"mira_recall","arguments":{"query":"process protocol diagnostic test","wing":"process-test"}}}`)
	readRPC(2)
	if err := stdin.Close(); err != nil {
		t.Fatal(err)
	}
	trailing, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("read remaining MCP stdout: %v", err)
	}
	if len(bytes.TrimSpace(trailing)) != 0 {
		t.Fatalf("unexpected extra MCP stdout lines after the two responses: %q", trailing)
	}
	waitErr := mcp.Wait()
	waited = true
	if waitErr != nil {
		t.Fatalf("MCP stdio process: %v; stderr: %s", waitErr, mcpDiagnostics.String())
	}
	if !strings.Contains(mcpDiagnostics.String(), `"msg":"Recall completed"`) {
		t.Fatalf("mira_recall diagnostic should remain observable on stderr: %s", mcpDiagnostics.String())
	}
	if _, err := os.Stat(userDataPath); !os.IsNotExist(err) {
		t.Fatalf("subprocess touched user override data path %q (stat err: %v)", userDataPath, err)
	}
}

func processEnvWithoutStorageOverrides(env []string) []string {
	storageOverrides := map[string]struct{}{
		strings.ToLower("MIRA_DATA_PATH"):        {},
		strings.ToLower("MIRA_STORAGE_TYPE"):     {},
		strings.ToLower("MIRA_POSTGRES_URL"):     {},
		strings.ToLower("MIRA_REQUIRE_POSTGRES"): {},
		strings.ToLower("MIRA_SQLITE_KEY"):       {},
	}
	filtered := make([]string, 0, len(env))
	for _, entry := range env {
		name, _, _ := strings.Cut(entry, "=")
		if _, overridden := storageOverrides[strings.ToLower(name)]; overridden {
			continue
		}
		filtered = append(filtered, entry)
	}
	return filtered
}

func TestProcessEnvWithoutStorageOverrides(t *testing.T) {
	for key, value := range map[string]string{
		"MIRA_DATA_PATH":        filepath.Join(t.TempDir(), "user-data"),
		"MIRA_STORAGE_TYPE":     "postgres",
		"MIRA_POSTGRES_URL":     "postgres://example@localhost/mira",
		"MIRA_REQUIRE_POSTGRES": "1",
		"MIRA_SQLITE_KEY":       "test-key-placeholder",
		"MIRA_REQUIRE_SQLITE":   "1",
	} {
		t.Setenv(key, value)
	}
	filtered := processEnvWithoutStorageOverrides(os.Environ())
	for _, entry := range filtered {
		if strings.HasPrefix(entry, "MIRA_DATA_PATH=") || strings.HasPrefix(entry, "MIRA_STORAGE_TYPE=") ||
			strings.HasPrefix(entry, "MIRA_POSTGRES_URL=") || strings.HasPrefix(entry, "MIRA_REQUIRE_POSTGRES=") ||
			strings.HasPrefix(entry, "MIRA_SQLITE_KEY=") {
			t.Fatalf("storage override leaked into subprocess environment: %s", entry)
		}
	}
	foundSQLiteRequirement := false
	for _, entry := range filtered {
		if entry == "MIRA_REQUIRE_SQLITE=1" {
			foundSQLiteRequirement = true
		}
	}
	if !foundSQLiteRequirement {
		t.Fatal("MIRA_REQUIRE_SQLITE should be preserved for SQLite test requirements")
	}
}

func TestProcessEnvWithoutStorageOverridesIgnoresVariableNameCase(t *testing.T) {
	filtered := processEnvWithoutStorageOverrides([]string{
		"mira_data_path=/user/data",
		"mira_storage_type=postgres",
		"mira_postgres_url=postgres://example@localhost/mira",
		"mira_require_postgres=1",
		"mira_sqlite_key=test-key-placeholder",
		"MIRA_REQUIRE_SQLITE=1",
	})
	if len(filtered) != 1 || filtered[0] != "MIRA_REQUIRE_SQLITE=1" {
		t.Fatalf("filtered environment = %#v, want only preserved MIRA_REQUIRE_SQLITE", filtered)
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
		if err := <-serveDone; err != nil && !errors.Is(err, http.ErrServerClosed) {
			t.Errorf("daemon HTTP server: %v", err)
		}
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

func newSharingTestApplication(t *testing.T, cfg *config.Config) (*app.Application, *daemon.Client) {
	t.Helper()
	application, err := app.NewApplication(cfg)
	if err != nil {
		t.Fatalf("initialize sharing test application: %v", err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		_ = application.Close()
		t.Fatal(err)
	}
	address, token := listener.Addr().String(), "mira-sharing-integration-token"
	httpServer := &http.Server{
		Handler:           daemon.NewHandler(application.NewMCPServer(), address, token, nil, nil),
		ReadHeaderTimeout: 5 * time.Second,
	}
	serveDone := make(chan error, 1)
	go func() { serveDone <- httpServer.Serve(listener) }()
	t.Cleanup(func() {
		_ = httpServer.Close()
		if err := <-serveDone; err != nil && !errors.Is(err, http.ErrServerClosed) {
			t.Errorf("sharing test HTTP server: %v", err)
		}
	})
	return application, daemon.NewClient(address, token, 30*time.Second)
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
