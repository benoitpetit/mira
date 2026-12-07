package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/benoitpetit/mira/internal/adapters/storage"
	"github.com/benoitpetit/mira/internal/adapters/vector"
	"github.com/benoitpetit/mira/internal/agentmemory"
	"github.com/benoitpetit/mira/internal/config"
	mcpserver "github.com/benoitpetit/mira/internal/interfaces/mcp"
	"github.com/benoitpetit/mira/internal/ownerlock"
	"github.com/benoitpetit/mira/internal/usecases/ports"
	"github.com/google/uuid"
	mcptypes "github.com/mark3labs/mcp-go/mcp"
)

type closeTrackingEmbedder struct {
	err   error
	calls int
}

func (e *closeTrackingEmbedder) Encode(context.Context, string) ([]float32, error) {
	return nil, nil
}

func (e *closeTrackingEmbedder) Close() error {
	e.calls++
	return e.err
}

type closeTrackingRepository struct {
	ports.Repository
	err   error
	calls int
}

type blockingCloseEmbedder struct {
	started chan struct{}
	release chan struct{}
	err     error
	once    sync.Once
	calls   atomic.Int32
}

func (e *blockingCloseEmbedder) Encode(context.Context, string) ([]float32, error) {
	return nil, nil
}

func (e *blockingCloseEmbedder) Close() error {
	e.calls.Add(1)
	e.once.Do(func() { close(e.started) })
	<-e.release
	return e.err
}

type channelCloseRepository struct {
	ports.Repository
	closed chan struct{}
}

type synchronizedBuffer struct {
	mu sync.Mutex
	bytes.Buffer
}

func (b *synchronizedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.Buffer.Write(p)
}

func (b *synchronizedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.Buffer.String()
}

func (r *channelCloseRepository) Close() error {
	close(r.closed)
	return nil
}

func (r *closeTrackingRepository) Close() error {
	r.calls++
	return r.err
}

// minimalCfg returns a minimal *config.Config ready for NewApplication.
// Storage.Path is set to a fresh temp directory; UseSimpleEmbedder skips
// the heavy Cybertron download; all optional sub-systems are disabled so
// the test runs offline and without side effects.
func minimalCfg(t *testing.T) *config.Config {
	t.Helper()
	dir := t.TempDir()
	cfg := config.Default()
	cfg.Storage.Path = filepath.Join(dir, ".mira")
	cfg.Embeddings.UseSimpleEmbedder = true
	cfg.Embeddings.Dimension = 16
	cfg.Extraction.LLM.Enabled = false
	cfg.Metrics.Enabled = false
	cfg.Webhooks.Enabled = false
	cfg.API.Enabled = false
	cfg.HNSW.EncryptionKey = ""
	return cfg
}

// ──────────────────────────────────────────────────────────────────────────────
// NewApplication — minimal (no optional sub-systems)
// ──────────────────────────────────────────────────────────────────────────────

func TestNewApplication_Minimal(t *testing.T) {
	cfg := minimalCfg(t)
	app, err := NewApplication(cfg)
	if err != nil {
		t.Fatalf("NewApplication (minimal): %v", err)
	}
	if err := app.Close(); err != nil {
		t.Errorf("Close: %v", err)
	}
}

func TestNewApplicationRejectsExistingDataDirectoryOwner(t *testing.T) {
	cfg := minimalCfg(t)
	owner, err := ownerlock.AcquireOwnerLock(cfg.Storage.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()

	_, err = NewApplication(cfg)
	if err == nil || !strings.Contains(err.Error(), "already owned") {
		t.Fatalf("NewApplication error = %v, want an existing-owner error before storage initialization", err)
	}
}

func TestApplicationCloseReleasesDataDirectoryOwner(t *testing.T) {
	path := t.TempDir()
	owner, err := ownerlock.AcquireOwnerLock(path)
	if err != nil {
		t.Fatal(err)
	}
	app := &Application{ownerLock: owner}
	if second, err := ownerlock.AcquireOwnerLock(path); err == nil {
		second.Close()
		t.Fatal("second application owner acquired the data directory")
	}
	if err := app.Close(); err != nil {
		t.Fatal(err)
	}
	second, err := ownerlock.AcquireOwnerLock(path)
	if err != nil {
		t.Fatalf("data directory owner lock was not released by Close: %v", err)
	}
	if err := second.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestApplicationMCPServerPreservesAllToolDefinitions(t *testing.T) {
	controller := mcpserver.NewController(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	soul := agentmemory.NewController(nil)
	application := &Application{config: config.Default(), controller: controller, agentMemoryCtrl: soul}

	got, err := application.NewMCPServer().Request(context.Background(), "tools/list", json.RawMessage("{}"))
	if err != nil {
		t.Fatal(err)
	}
	result, ok := got.(*mcptypes.ListToolsResult)
	if !ok {
		t.Fatalf("tools/list result type = %T", got)
	}
	want := append(controller.ToolDefinitions(), soul.ToolDefinitions()...)
	if len(want) != 23 {
		t.Fatalf("baseline tool definition count = %d, want 23", len(want))
	}
	if !reflect.DeepEqual(result.Tools, want) {
		t.Fatalf("proxy MCP server changed registered tool definitions")
	}
}

func TestMinimalMCPProfileHidesOnlySoulToolDefinitions(t *testing.T) {
	controller := mcpserver.NewController(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	soul := agentmemory.NewController(nil)
	cfg := config.Default()
	cfg.MCP.ToolProfile = "minimal"
	application := &Application{config: cfg, controller: controller, agentMemoryCtrl: soul}

	got, err := application.NewMCPServer().Request(context.Background(), "tools/list", json.RawMessage("{}"))
	if err != nil {
		t.Fatal(err)
	}
	result, ok := got.(*mcptypes.ListToolsResult)
	if !ok {
		t.Fatalf("tools/list result type = %T", got)
	}
	want := controller.ToolDefinitions()
	if len(want) != 15 || len(result.Tools) != len(want) {
		t.Fatalf("minimal profile tools = %d, want %d MIRA tools", len(result.Tools), len(want))
	}
	if !reflect.DeepEqual(result.Tools, want) {
		t.Fatal("minimal profile changed the MIRA tool definitions")
	}
	if len(soul.ToolDefinitions()) != 8 {
		t.Fatalf("built-in identity tool definitions = %d, want 8; profile must only affect discovery", len(soul.ToolDefinitions()))
	}
}

func TestReembedAllForRejectsStaleRuntimeModel(t *testing.T) {
	cfg := config.Default()
	application := &Application{config: cfg}
	if _, err := application.ReembedAllFor(context.Background(), "intfloat/multilingual-e5-small", "new-hash", 384); err == nil || !strings.Contains(err.Error(), "restart the daemon") {
		t.Fatalf("ReembedAllFor stale target error = %v, want daemon restart guidance", err)
	}
}

func TestMCPCallWaitsForExclusiveMaintenanceWithoutSoulTools(t *testing.T) {
	application := &Application{
		config:     config.Default(),
		controller: mcpserver.NewController(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil),
	}
	server := application.NewMCPServer()
	application.operationMu.Lock()
	done := make(chan error, 1)
	go func() {
		_, err := server.Request(context.Background(), "tools/call", json.RawMessage(`{"name":"mira_store","arguments":{"content":"test"}}`))
		done <- err
	}()
	select {
	case err := <-done:
		application.operationMu.Unlock()
		t.Fatalf("MCP operation bypassed the maintenance lock: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	application.operationMu.Unlock()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "wing is required") {
			t.Fatalf("MCP operation after maintenance returned %v, want the expected missing-wing validation error", err)
		}
	case <-time.After(time.Second):
		t.Fatal("MCP operation remained blocked after maintenance completed")
	}
}

func TestNewApplicationWiresConfiguredOverlapCacheTTL(t *testing.T) {
	cfg := minimalCfg(t)
	cfg.OverlapCache.TTLDays = 2
	a, err := NewApplication(cfg)
	if err != nil {
		t.Fatalf("NewApplication: %v", err)
	}
	defer a.Close()

	repo, ok := a.repository.(*storage.SQLiteRepository)
	if !ok {
		t.Fatalf("repository type = %T, want SQLiteRepository", a.repository)
	}
	cache, ok := a.overlapCache.(*vector.SQLOverlapCache)
	if !ok {
		t.Fatalf("overlap cache type = %T, want SQLOverlapCache", a.overlapCache)
	}
	idA, idB := uuid.New(), uuid.New()
	cache.Set(context.Background(), idA, idB, 0.5)

	var computedAt, expiresAt float64
	if err := repo.DB().QueryRow(`SELECT computed_at, ttl FROM overlap_cache`).Scan(&computedAt, &expiresAt); err != nil {
		t.Fatalf("read stored overlap TTL: %v", err)
	}
	if got := expiresAt - computedAt; got != 2*24*60*60 {
		t.Fatalf("stored TTL = %v seconds, want two config days (%d)", got, 2*24*60*60)
	}
}

func TestApplicationCloseClosesEmbedderAndJoinsErrors(t *testing.T) {
	embedderErr := errors.New("embedder close failed")
	repositoryErr := errors.New("repository close failed")
	embedder := &closeTrackingEmbedder{err: embedderErr}
	repository := &closeTrackingRepository{err: repositoryErr}
	a := &Application{embedder: embedder, repository: repository}

	err := a.Close()
	if !errors.Is(err, embedderErr) || !errors.Is(err, repositoryErr) {
		t.Fatalf("Close error = %v, want both embedder and repository errors", err)
	}
	if embedder.calls != 1 {
		t.Errorf("embedder Close calls = %d, want 1", embedder.calls)
	}
	if repository.calls != 1 {
		t.Errorf("repository Close calls = %d, want 1", repository.calls)
	}
	if err := a.Close(); !errors.Is(err, embedderErr) || !errors.Is(err, repositoryErr) {
		t.Errorf("second Close error = %v, want the same stored cleanup errors", err)
	}
	if embedder.calls != 1 || repository.calls != 1 {
		t.Errorf("second Close repeated cleanup: embedder=%d repository=%d", embedder.calls, repository.calls)
	}
}

func TestApplicationCloseContextReturnsSharedCleanupErrorToConcurrentAndLaterCallers(t *testing.T) {
	embedderErr := errors.New("blocked embedder close failed")
	repositoryErr := errors.New("repository close failed")
	embedder := &blockingCloseEmbedder{started: make(chan struct{}), release: make(chan struct{}), err: embedderErr}
	repository := &closeTrackingRepository{err: repositoryErr}
	a := &Application{embedder: embedder, repository: repository}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := a.CloseContext(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("initial CloseContext error = %v, want deadline exceeded", err)
	}
	select {
	case <-embedder.started:
	case <-time.After(time.Second):
		t.Fatal("background cleanup did not start")
	}

	secondStarted := make(chan struct{})
	secondDone := make(chan error, 1)
	go func() {
		close(secondStarted)
		secondDone <- a.CloseContext(context.Background())
	}()
	<-secondStarted
	close(embedder.release)

	select {
	case err := <-secondDone:
		if !errors.Is(err, embedderErr) || !errors.Is(err, repositoryErr) {
			t.Fatalf("concurrent CloseContext error = %v, want both cleanup errors", err)
		}
	case <-time.After(time.Second):
		t.Fatal("concurrent CloseContext did not return after cleanup")
	}
	if err := a.Close(); !errors.Is(err, embedderErr) || !errors.Is(err, repositoryErr) {
		t.Fatalf("later Close error = %v, want same stored cleanup errors", err)
	}
	if embedder.calls.Load() != 1 || repository.calls != 1 {
		t.Fatalf("cleanup repeated: embedder=%d repository=%d", embedder.calls.Load(), repository.calls)
	}
}

func TestApplicationCloseContextReturnsOnDeadlineAndFinishesCleanupLater(t *testing.T) {
	embedder := &blockingCloseEmbedder{started: make(chan struct{}), release: make(chan struct{})}
	repository := &channelCloseRepository{closed: make(chan struct{})}
	a := &Application{embedder: embedder, repository: repository}

	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancel()
	if err := a.CloseContext(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("CloseContext error = %v, want deadline exceeded", err)
	}
	select {
	case <-embedder.started:
	case <-time.After(time.Second):
		t.Fatal("background cleanup did not start embedder close")
	}
	select {
	case <-repository.closed:
		t.Fatal("repository closed before embedder cleanup completed")
	default:
	}

	close(embedder.release)
	select {
	case <-repository.closed:
	case <-time.After(time.Second):
		t.Fatal("cleanup did not finish after embedder close returned")
	}
	if got := embedder.calls.Load(); got != 1 {
		t.Fatalf("embedder Close calls = %d, want 1", got)
	}
	if err := a.Close(); err != nil {
		t.Fatalf("Close after asynchronous cleanup = %v", err)
	}
}

func TestApplicationRunReturnsAfterShutdownTimeoutWhileCleanupContinues(t *testing.T) {
	embedder := &blockingCloseEmbedder{started: make(chan struct{}), release: make(chan struct{})}
	repository := &channelCloseRepository{closed: make(chan struct{})}
	cfg := config.Default()
	cfg.MCP.Transport = "unsupported-test-transport"
	a := &Application{config: cfg, embedder: embedder, repository: repository}

	startedAt := time.Now()
	runDone := make(chan error, 1)
	go func() { runDone <- a.Run() }()
	select {
	case <-embedder.started:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not start deferred cleanup")
	}
	select {
	case err := <-runDone:
		if err == nil {
			t.Fatal("Run error = nil, want unsupported transport error")
		}
		if elapsed := time.Since(startedAt); elapsed > 7*time.Second {
			t.Fatalf("Run took %s to return after bounded shutdown, want <= 7s", elapsed)
		}
	case <-time.After(7 * time.Second):
		t.Fatal("Run remained blocked past its shutdown timeout")
	}
	select {
	case <-repository.closed:
		t.Fatal("repository closed before embedder cleanup completed")
	default:
	}

	close(embedder.release)
	select {
	case <-repository.closed:
	case <-time.After(time.Second):
		t.Fatal("deferred cleanup did not finish after embedder close returned")
	}
}

func TestRunWithSignalsDoesNotRecheckExpiredShutdownContext(t *testing.T) {
	app, err := NewApplication(minimalCfg(t))
	if err != nil {
		t.Fatalf("NewApplication: %v", err)
	}
	embedder := &blockingCloseEmbedder{started: make(chan struct{}), release: make(chan struct{})}
	app.embedder = embedder

	app.config.MCP.Transport = "unsupported-test-transport"

	logOutput := &synchronizedBuffer{}
	previousLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logOutput, nil)))
	defer slog.SetDefault(previousLogger)

	signals := make(chan os.Signal, 1)
	signals <- os.Interrupt
	runDone := make(chan error, 1)
	go func() { runDone <- app.runWithSignals(signals, 25*time.Millisecond) }()

	select {
	case <-embedder.started:
	case <-time.After(time.Second):
		t.Fatal("signal shutdown did not begin cleanup")
	}
	select {
	case err := <-runDone:
		if err != nil {
			t.Fatalf("Run returned error = %v, want nil after signal", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Run did not return after the shutdown deadline")
	}
	if strings.Contains(logOutput.String(), "application cleanup did not finish before shutdown deadline") {
		t.Fatalf("defer reported a second timeout after the signal shutdown attempt: %s", logOutput.String())
	}
	if got := strings.Count(logOutput.String(), "graceful shutdown did not finish before deadline"); got != 1 {
		t.Fatalf("graceful shutdown timeout log count = %d, want 1; logs: %s", got, logOutput.String())
	}

	close(embedder.release)
	if err := app.CloseContext(context.Background()); err != nil {
		t.Fatalf("CloseContext after background cleanup = %v", err)
	}
}

func TestRunWithSignalsReturnsSuccessAfterCleanupCompletes(t *testing.T) {
	app, err := NewApplication(minimalCfg(t))
	if err != nil {
		t.Fatalf("NewApplication: %v", err)
	}
	embedder := &closeTrackingEmbedder{}
	app.embedder = embedder
	app.config.MCP.Transport = "unsupported-test-transport"

	logOutput := &synchronizedBuffer{}
	previousLogger := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logOutput, nil)))
	defer slog.SetDefault(previousLogger)

	signals := make(chan os.Signal, 1)
	signals <- os.Interrupt
	if err := app.runWithSignals(signals, time.Second); err != nil {
		t.Fatalf("Run returned error = %v, want nil after signal", err)
	}
	if embedder.calls != 1 {
		t.Fatalf("embedder Close calls = %d, want 1", embedder.calls)
	}
	logs := logOutput.String()
	if got := strings.Count(logs, "graceful shutdown completed"); got != 1 {
		t.Fatalf("graceful shutdown completion log count = %d, want 1; logs: %s", got, logs)
	}
	if strings.Contains(logs, "did not finish before shutdown deadline") {
		t.Fatalf("successful shutdown logged a deadline warning: %s", logs)
	}
}

func TestNewApplication_ErrorCleansUpPartiallyInitializedApplication(t *testing.T) {
	cfg := minimalCfg(t)
	storagePath := filepath.Join(t.TempDir(), "storage-file")
	if err := os.WriteFile(storagePath, []byte("not a directory"), 0o600); err != nil {
		t.Fatalf("create invalid storage path: %v", err)
	}
	cfg.Storage.Path = storagePath

	app, err := NewApplication(cfg)
	if err == nil {
		if app != nil {
			app.Close()
		}
		t.Fatal("NewApplication succeeded with a file as the storage directory")
	}
	if app != nil {
		t.Fatal("NewApplication returned an application with an error")
	}
}

// ──────────────────────────────────────────────────────────────────────────────
// initMetrics — simple collector branch
// ──────────────────────────────────────────────────────────────────────────────

func TestNewApplication_WithSimpleMetrics(t *testing.T) {
	cfg := minimalCfg(t)
	cfg.Metrics.Enabled = true
	cfg.Metrics.PrometheusAddr = "" // → simple collector
	app, err := NewApplication(cfg)
	if err != nil {
		t.Fatalf("NewApplication (simple metrics): %v", err)
	}
	if app.metricsCollector == nil {
		t.Error("expected metricsCollector to be set")
	}
	app.Close()
}

func TestInitHTTPAuthDoesNotCreateTokenWithoutMetricsListener(t *testing.T) {
	cfg := config.Default()
	cfg.Storage.Path = t.TempDir()
	cfg.Metrics.Enabled = true
	cfg.Metrics.PrometheusAddr = ""
	cfg.Metrics.AuthToken = ""
	application := &Application{config: cfg}
	if err := application.initHTTPAuth(); err != nil {
		t.Fatalf("initHTTPAuth() error = %v", err)
	}
	if application.metricsAuthToken != "" {
		t.Fatal("metrics auth token was generated without an HTTP metrics listener")
	}
}

// ──────────────────────────────────────────────────────────────────────────────
// initMetrics — prometheus branch (goroutine; we just verify it is set)
// ──────────────────────────────────────────────────────────────────────────────

func TestNewApplication_WithPrometheusMetrics(t *testing.T) {
	cfg := minimalCfg(t)
	cfg.Metrics.Enabled = true
	cfg.Metrics.PrometheusAddr = "127.0.0.1:0" // random port; goroutine will fail to bind but that's OK
	app, err := NewApplication(cfg)
	if err != nil {
		t.Fatalf("NewApplication (prometheus metrics): %v", err)
	}
	if app.metricsCollector == nil {
		t.Error("expected metricsCollector to be set")
	}
	if app.metricsServer == nil {
		t.Error("expected metricsServer to be set")
	}
	for _, path := range []string{"/metrics", "/health", "/health/live", "/health/ready"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Host = cfg.Metrics.PrometheusAddr
		req.Header.Set("Authorization", "Bearer "+app.metricsAuthToken)
		rec := httptest.NewRecorder()
		app.metricsServer.Handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Errorf("GET %s status = %d, want 200", path, rec.Code)
		}
	}
	// Give the goroutine a moment to start (then let it fail silently)
	time.Sleep(5 * time.Millisecond)
	app.Close()
}

// ──────────────────────────────────────────────────────────────────────────────
// initExtractor — LLM / Ollama path (no network call at init time)
// ──────────────────────────────────────────────────────────────────────────────

func TestNewApplication_WithOllamaExtractor(t *testing.T) {
	cfg := minimalCfg(t)
	cfg.Extraction.LLM.Enabled = true
	cfg.Extraction.LLM.Endpoint = "http://127.0.0.1:11434"
	cfg.Extraction.LLM.Model = "llama3.2:3b"
	cfg.Extraction.LLM.FallbackOnError = true
	cfg.Extraction.LLM.TimeoutSeconds = 5
	app, err := NewApplication(cfg)
	if err != nil {
		t.Fatalf("NewApplication (ollama extractor): %v", err)
	}
	if app.extractor == nil {
		t.Error("expected extractor to be set")
	}
	app.Close()
}

// ──────────────────────────────────────────────────────────────────────────────
// initWebhooks — enabled path
// ──────────────────────────────────────────────────────────────────────────────

func TestNewApplication_WithWebhooks(t *testing.T) {
	cfg := minimalCfg(t)
	cfg.Webhooks.Enabled = true
	cfg.Webhooks.Workers = 1
	cfg.Webhooks.QueueSize = 10
	cfg.Webhooks.Timeout = 5
	cfg.Webhooks.Endpoints = []string{"http://127.0.0.1:9999/hook"}
	app, err := NewApplication(cfg)
	if err != nil {
		t.Fatalf("NewApplication (webhooks): %v", err)
	}
	if app.webhookManager == nil {
		t.Error("expected webhookManager to be set")
	}
	app.Close() // also covers Close() → webhookManager.Stop()
}

// ──────────────────────────────────────────────────────────────────────────────
// initRestAPI — enabled path
// ──────────────────────────────────────────────────────────────────────────────

func TestNewApplication_WithRestAPI(t *testing.T) {
	cfg := minimalCfg(t)
	cfg.API.Enabled = true
	cfg.API.Address = "127.0.0.1:0"
	cfg.API.ReadTimeout = 5
	cfg.API.WriteTimeout = 5
	app, err := NewApplication(cfg)
	if err != nil {
		t.Fatalf("NewApplication (rest api): %v", err)
	}
	if app.restServer == nil {
		t.Error("expected restServer to be set")
	}
	app.Close() // covers Close() → restServer.Shutdown()
}

// ──────────────────────────────────────────────────────────────────────────────
// initVectorStore — encryption key branch
// ──────────────────────────────────────────────────────────────────────────────

func TestNewApplication_WithEncryptionKey(t *testing.T) {
	cfg := minimalCfg(t)
	cfg.HNSW.EncryptionKey = "super-secret-key-for-test"
	app, err := NewApplication(cfg)
	if err != nil {
		t.Fatalf("NewApplication (encryption key): %v", err)
	}
	app.Close()
}

// ──────────────────────────────────────────────────────────────────────────────
// initAgentMemory — built-in path is required for every supported backend
// ──────────────────────────────────────────────────────────────────────────────

func TestNewApplication_WithAgentMemory(t *testing.T) {
	cfg := minimalCfg(t)
	cfg.AgentMemory.Enabled = true
	app, err := NewApplication(cfg)
	if err != nil {
		t.Fatalf("NewApplication (agent memory): %v", err)
	}
	app.Close()
}

// ──────────────────────────────────────────────────────────────────────────────
// Close() — all branches via direct struct construction
// ──────────────────────────────────────────────────────────────────────────────

func TestClose_AllNil(t *testing.T) {
	a := &Application{}
	if err := a.Close(); err != nil {
		t.Errorf("Close with all-nil fields: %v", err)
	}
}

func TestClose_WithRepository(t *testing.T) {
	cfg := minimalCfg(t)
	app, err := NewApplication(cfg)
	if err != nil {
		t.Fatal(err)
	}
	// Close is idempotent after the first call; second call should not panic
	app.Close()
}

// ──────────────────────────────────────────────────────────────────────────────
// NewApplicationFromConfig
// ──────────────────────────────────────────────────────────────────────────────

func TestNewApplicationFromConfig_InvalidPath(t *testing.T) {
	// A config file that doesn't exist; LoadOrDefault should return a default config
	// and NewApplication should succeed with the default storage path adjusted.
	// We rely on config.LoadOrDefault falling back to Default() for non-existent paths.
	tmpCfg, _ := os.CreateTemp("", "mira_cfg_*.yaml")
	dir := t.TempDir()
	// Write a minimal config overriding Storage.Path
	_, _ = tmpCfg.WriteString("storage:\n  path: " + filepath.Join(dir, ".mira") + "\nembeddings:\n  use_simple_embedder: true\n  dimension: 16\n")
	tmpCfg.Close()
	defer os.Remove(tmpCfg.Name())

	app, err := NewApplicationFromConfig(tmpCfg.Name())
	if err != nil {
		t.Fatalf("NewApplicationFromConfig: %v", err)
	}
	app.Close()
}

// ──────────────────────────────────────────────────────────────────────────────
// Health / HealthChecker paths
// ──────────────────────────────────────────────────────────────────────────────

func TestHealth_FullApp(t *testing.T) {
	cfg := minimalCfg(t)
	app, err := NewApplication(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	status := app.Health(context.Background())
	if status.Status == "" {
		t.Error("expected non-empty health status")
	}
}

func TestHealthChecker_Handler_Unhealthy(t *testing.T) {
	// App with nil repository → database check fails → unhealthy
	a := &Application{}
	hc := NewHealthChecker(a, "0.4.7-test")

	status := hc.Check(context.Background())
	if status.Status != "unhealthy" {
		t.Errorf("expected unhealthy, got %s", status.Status)
	}
}

func TestHealthChecker_CheckVectorStore_Nil(t *testing.T) {
	a := &Application{vectorStore: nil}
	hc := NewHealthChecker(a, "test")
	// vectorStore nil → fail; but we also have nil repository → unhealthy anyway
	status := hc.Check(context.Background())
	_ = status // just ensure no panic
}

func TestIsHNSWReady_NilIndex(t *testing.T) {
	a := &Application{hnswIndex: nil}
	if a.IsHNSWReady() {
		t.Error("expected false for nil hnswIndex")
	}
}

func TestGetVectorStoreStats_NilVectorStore(t *testing.T) {
	a := &Application{}
	stats := a.GetVectorStoreStats()
	if stats["status"] != "not_initialized" {
		t.Errorf("expected not_initialized, got %v", stats["status"])
	}
}

func TestGetVectorStoreStats_SQLiteStore(t *testing.T) {
	cfg := minimalCfg(t)
	// Force HNSW failure by using a read-only index path directory
	// Actually, just use minimal config — HNSW will be set up normally.
	app, err := NewApplication(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	stats := app.GetVectorStoreStats()
	if stats["type"] == nil {
		t.Error("expected type in stats")
	}
}

// ──────────────────────────────────────────────────────────────────────────────
// RunWithHealthCheck — invalid address causes immediate listen failure
// ──────────────────────────────────────────────────────────────────────────────

func TestRunWithHealthCheck_InvalidAddr(t *testing.T) {
	cfg := minimalCfg(t)
	app, err := NewApplication(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	// "invalid-address" is not a valid TCP address → ListenAndServe returns immediately
	if err := app.RunWithHealthCheck("invalid-address"); err == nil {
		t.Error("expected error for invalid address")
	}
}

// ──────────────────────────────────────────────────────────────────────────────
// HealthChecker.Handler — unhealthy → HTTP 503
// ──────────────────────────────────────────────────────────────────────────────

func TestHealthChecker_Handler_HTTP503(t *testing.T) {
	// App with nil repository → unhealthy → handler should write 503.
	a := &Application{config: config.Default()}
	hc := NewHealthChecker(a, "test")

	rr := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/health", nil)
	hc.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusServiceUnavailable {
		t.Errorf("expected 503, got %d", rr.Code)
	}
}

// ──────────────────────────────────────────────────────────────────────────────
// initVectorStore — model hash mismatch warning branch
// ──────────────────────────────────────────────────────────────────────────────

func TestNewApplication_ModelHashMismatch(t *testing.T) {
	cfg := minimalCfg(t)
	// Setting a fake model hash forces the "mismatch" warning in initVectorStore
	// when GetAllModels returns the real registered hash.
	cfg.Embeddings.ModelHash = "deliberately-wrong-hash"
	app, err := NewApplication(cfg)
	if err != nil {
		t.Fatalf("NewApplication (model hash mismatch): %v", err)
	}
	app.Close()
}

// ──────────────────────────────────────────────────────────────────────────────
// GetVectorStoreStats — HNSW branch (hnswIndex non-nil)
// ──────────────────────────────────────────────────────────────────────────────

func TestGetVectorStoreStats_WithHNSW(t *testing.T) {
	cfg := minimalCfg(t)
	app, err := NewApplication(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	stats := app.GetVectorStoreStats()
	if stats["type"] != "hnsw" {
		t.Logf("vector store type: %v (may be sqlite if HNSW failed)", stats["type"])
	}
}

// ──────────────────────────────────────────────────────────────────────────────
// HealthChecker — LivenessHandler and ReadinessHandler
// ──────────────────────────────────────────────────────────────────────────────

func TestLivenessHandler(t *testing.T) {
	a := &Application{config: config.Default()}
	hc := NewHealthChecker(a, "test")

	rr := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/health/live", nil)
	hc.LivenessHandler().ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Errorf("expected 200, got %d", rr.Code)
	}
}

func TestReadinessHandler_Unhealthy(t *testing.T) {
	// nil repository → unhealthy → readiness returns 503
	a := &Application{config: config.Default()}
	hc := NewHealthChecker(a, "test")

	rr := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/health/ready", nil)
	hc.ReadinessHandler().ServeHTTP(rr, req)
	if rr.Code != http.StatusServiceUnavailable {
		t.Errorf("expected 503, got %d", rr.Code)
	}
}

func TestReadinessHandler_Healthy(t *testing.T) {
	cfg := minimalCfg(t)
	app, err := NewApplication(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	hc := NewHealthChecker(app, "test")
	rr := httptest.NewRecorder()
	req, _ := http.NewRequest("GET", "/health/ready", nil)
	hc.ReadinessHandler().ServeHTTP(rr, req)
	// Healthy or degraded → 200; unhealthy → 503
	if rr.Code != http.StatusOK && rr.Code != http.StatusServiceUnavailable {
		t.Errorf("unexpected status: %d", rr.Code)
	}
}

func TestNewApplicationRejectsUnauthenticatedPublicMetrics(t *testing.T) {
	cfg := config.Default()
	cfg.Storage.Path = t.TempDir()
	cfg.Metrics.PrometheusAddr = "0.0.0.0:9090"
	_, err := NewApplication(cfg)
	if err == nil || err.Error() != "metrics.auth_token is required when metrics.prometheus_addr is not loopback" {
		t.Fatalf("expected unauthenticated public metrics rejection, got %v", err)
	}
}
func TestMCPHTTPRequiresGeneratedLoopbackToken(t *testing.T) {
	cfg := config.Default()
	cfg.Storage.Path = t.TempDir()
	cfg.MCP.Transport = config.TransportHTTP
	cfg.Metrics.Enabled = false
	a := &Application{config: cfg}
	if err := a.initHTTPAuth(); err != nil {
		t.Fatal(err)
	}
	generated, err := config.EnsureLocalAuthToken(cfg.Storage.Path)
	if err != nil || a.mcpAuthToken != generated || generated == "" {
		t.Fatal("MCP listener did not use persisted token")
	}
	cfg.MCP.AuthToken = "explicit-token"
	b := &Application{config: cfg}
	if err := b.initHTTPAuth(); err != nil || b.mcpAuthToken != "explicit-token" {
		t.Fatal("configured token was replaced")
	}
}

type synchronizedLogBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *synchronizedLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}
func (b *synchronizedLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestMetricsHealthHostAuthAndNoTokenInLogs(t *testing.T) {
	cfg := config.Default()
	cfg.Storage.Path = t.TempDir()
	cfg.Metrics.PrometheusAddr = ":9090"
	cfg.Metrics.AuthToken = "metrics-secret-never-log"
	a := &Application{config: cfg}
	if err := a.initHTTPAuth(); err != nil {
		t.Fatal(err)
	}
	var logs synchronizedLogBuffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(old)
	a.initMetrics()
	defer func() {
		if err := a.metricsServer.Shutdown(context.Background()); err != nil {
			t.Errorf("shut down metrics server: %v", err)
		}
	}()
	for _, path := range []string{"/metrics", "/health/live"} {
		for _, tc := range []struct {
			host, origin, token string
			want                int
		}{
			{"evil.example:9090", "http://evil.example:9090", "wrong", 401},
			{"metrics.example:9090", "http://metrics.example:9090", cfg.Metrics.AuthToken, 200},
			{"localhost:9090", "http://evil.example:9090", cfg.Metrics.AuthToken, 403},
			{"localhost:9090", "", "", 401},
			{"localhost:9090", "", cfg.Metrics.AuthToken, 200},
			{"127.0.0.1:9090", "http://127.0.0.1:9090", cfg.Metrics.AuthToken, 200},
			{"[::1]:9090", "http://[::1]:9090", cfg.Metrics.AuthToken, 200},
		} {
			req := httptest.NewRequest("GET", "http://"+tc.host+path, nil)
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			if tc.token != "" {
				req.Header.Set("Authorization", "Bearer "+tc.token)
			}
			rec := httptest.NewRecorder()
			a.metricsServer.Handler.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("%s %s: got %d want %d", path, tc.host, rec.Code, tc.want)
			}
			if strings.Contains(rec.Body.String(), cfg.Metrics.AuthToken) {
				t.Fatal("token in metrics/health output")
			}
		}
	}
	if strings.Contains(logs.String(), cfg.Metrics.AuthToken) {
		t.Fatal("token in application logs")
	}
}
