// Main application - Composition Root with full feature integration
package app

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/benoitpetit/mira/internal/adapters/extraction"
	"github.com/benoitpetit/mira/internal/adapters/logging"
	"github.com/benoitpetit/mira/internal/adapters/metrics"
	"github.com/benoitpetit/mira/internal/adapters/storage"
	"github.com/benoitpetit/mira/internal/adapters/vector"
	webhookadapter "github.com/benoitpetit/mira/internal/adapters/webhook"
	"github.com/benoitpetit/mira/internal/agentmemory"
	"github.com/benoitpetit/mira/internal/config"
	"github.com/benoitpetit/mira/internal/domain/entities"
	"github.com/benoitpetit/mira/internal/domain/valueobjects"
	mcpserver "github.com/benoitpetit/mira/internal/interfaces/mcp"
	restserver "github.com/benoitpetit/mira/internal/interfaces/rest"
	"github.com/benoitpetit/mira/internal/ownerlock"
	"github.com/benoitpetit/mira/internal/security"
	"github.com/benoitpetit/mira/internal/sharing"
	"github.com/benoitpetit/mira/internal/usecases/interactors"
	"github.com/benoitpetit/mira/internal/usecases/ports"
	"github.com/google/uuid"
	mcptypes "github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// Application holds all dependencies
type Application struct {
	config                 *config.Config
	ownerLock              *ownerlock.OwnerLock
	mcpAuthToken           string
	restAuthToken          string
	metricsAuthToken       string
	repository             ports.Repository
	sessionInjectionStore  ports.SessionInjectionStore
	embedder               ports.Embedder
	embedderLoadErr        error
	embeddingCompatibility *embeddingCompatibilityState
	extractor              ports.Extractor //nolint:staticcheck // consolidation still requires the composite legacy interface
	vectorStore            ports.VectorStore
	overlapCache           ports.OverlapCache
	hnswIndex              *vector.HNSWStore
	storeMemory            *interactors.StoreMemory
	recallMemory           *interactors.RecallMemory
	loadMemory             *interactors.LoadMemory
	getTimeline            *interactors.GetTimeline
	getStatus              *interactors.GetStatus
	getCausalChain         *interactors.GetCausalChain
	archiveMemories        *interactors.ArchiveMemories
	clearMemory            *interactors.ClearMemory
	deleteMemory           *interactors.DeleteMemory
	searchSemantic         *interactors.SearchSemantic
	updateMemory           *interactors.UpdateMemory
	consolidateMemories    *interactors.ConsolidateMemories
	compressMemories       *interactors.CompressMemories
	renderer               *interactors.DefaultFingerprintRenderer
	controller             *mcpserver.Controller
	webhookManager         ports.WebhookManager
	metricsCollector       ports.MetricsCollector
	agentMemoryApp         *agentmemory.Runtime
	agentMemoryCtrl        *agentmemory.Controller
	sharingRouter          *sharing.Router
	restServer             *http.Server
	metricsServer          *http.Server
	startTime              time.Time
	closeOnce              sync.Once
	backgroundOnce         sync.Once
	operationMu            sync.RWMutex
	closeDone              chan struct{}
	closeErr               error
	buildCancel            context.CancelFunc // cancels HNSW build goroutine
	buildWG                sync.WaitGroup
}

// NewApplication creates and wires all dependencies.
// Each sub-system is initialized by a dedicated private method so that this
// function reads as a clear, ordered sequence of concerns.
func NewApplication(cfg *config.Config) (app *Application, err error) {
	if cfg == nil {
		return nil, fmt.Errorf("configuration must not be nil")
	}
	application := &Application{
		config:                 cfg,
		startTime:              time.Now(),
		embeddingCompatibility: &embeddingCompatibilityState{},
	}
	if err := application.initHTTPAuth(); err != nil {
		return nil, err
	}
	lock, err := ownerlock.AcquireOwnerLock(cfg.Storage.Path)
	if err != nil {
		return nil, fmt.Errorf("acquire data directory owner lock: %w", err)
	}
	application.ownerLock = lock

	app = application
	defer func() {
		if err != nil {
			_ = application.Close()
		}
	}()

	dbPath := cfg.Storage.Path + "/mira.db"
	modelsDir := cfg.Storage.Path + "/models"

	if err := app.initStorage(dbPath); err != nil {
		return nil, err
	}
	app.initMetrics()
	app.initEmbedder(modelsDir)
	if err := app.initExtractor(); err != nil {
		return nil, err
	}
	app.initVectorStore()
	app.initWebhooks()
	app.initUseCases()
	// Agent memory is initialized after use cases so the shared MIRA memory
	// provider is available to the identity continuity engine.
	if err := app.initAgentMemory(); err != nil {
		return nil, err
	}
	app.initRestAPI()

	return app, nil
}

// ── Private init helpers ─────────────────────────────────────────────────────

// initHTTPAuth resolves transport credentials without putting generated secrets in config output.
func (a *Application) initHTTPAuth() error {
	if err := a.config.ValidateHTTPBindings(); err != nil {
		return err
	}
	a.mcpAuthToken, a.restAuthToken, a.metricsAuthToken = a.config.MCP.AuthToken, a.config.API.AuthToken, a.config.Metrics.AuthToken
	needToken := ((a.config.MCP.Transport == config.TransportHTTP || a.config.MCP.Transport == config.TransportSSE) && a.config.MCP.AuthToken == "") || (a.config.API.Enabled && a.config.API.AuthToken == "" && len(a.config.API.WingTokens) == 0) || (a.config.Metrics.Enabled && a.config.Metrics.PrometheusAddr != "" && a.config.Metrics.AuthToken == "")
	if needToken {
		token, tokenErr := config.EnsureLocalAuthToken(a.config.Storage.Path)
		if tokenErr != nil {
			return tokenErr
		}
		if a.mcpAuthToken == "" {
			a.mcpAuthToken = token
		}
		if a.restAuthToken == "" && len(a.config.API.WingTokens) == 0 {
			a.restAuthToken = token
		}
		if a.metricsAuthToken == "" {
			a.metricsAuthToken = token
		}
	}
	return nil
}

// initStorage creates the data directory and opens the repository based on config type.
func (a *Application) initStorage(dbPath string) error {
	if a.config.Storage.Type == config.StoragePostgres {
		return a.initPostgresStorage()
	}

	if err := os.MkdirAll(a.config.Storage.Path, 0o755); err != nil {
		return fmt.Errorf("failed to create data directory: %w", err)
	}
	if err := ensureGitignore(a.config.Storage.Path); err != nil {
		slog.Info("could not ensure .gitignore", "error", err)
	}

	repo, err := storage.NewSQLiteRepository(dbPath, storage.SQLiteOptions{
		SessionNoteArchiveDays: int(a.config.ArchiveThresholds["session_note"]),
		DebugLogArchiveDays:    int(a.config.ArchiveThresholds["debug_log"]),
		EncryptionKey:          a.config.Storage.SQLite.EncryptionKey,
	})
	if err != nil {
		return fmt.Errorf("failed to initialize repository: %w", err)
	}
	a.repository = repo

	stats, err := repo.GetStats(context.Background())
	if err == nil {
		slog.Info("database connected",
			"type", "sqlite",
			"verbatims", stats.VerbatimCount,
			"fingerprints", stats.FingerprintCount,
			"embeddings", stats.EmbeddingCount)
	}
	return nil
}

// initPostgresStorage initializes a PostgreSQL repository.
func (a *Application) initPostgresStorage() error {
	opts := storage.PostgreSQLOptions{
		URL:                    a.config.Storage.Postgres.URL,
		MaxConns:               a.config.Storage.Postgres.MaxConns,
		MinConns:               a.config.Storage.Postgres.MinConns,
		MaxIdleTime:            time.Duration(a.config.Storage.Postgres.MaxIdleTime) * time.Second,
		MaxConnTime:            time.Duration(a.config.Storage.Postgres.MaxConnTime) * time.Second,
		SessionNoteArchiveDays: int(a.config.ArchiveThresholds["session_note"]),
		DebugLogArchiveDays:    int(a.config.ArchiveThresholds["debug_log"]),
	}

	repo, err := storage.NewPostgreSQLRepository(opts)
	if err != nil {
		return fmt.Errorf("failed to initialize postgres repository: %w", err)
	}
	a.repository = repo

	stats, err := repo.GetStats(context.Background())
	if err == nil {
		slog.Info("database connected",
			"type", "postgres",
			"verbatims", stats.VerbatimCount,
			"fingerprints", stats.FingerprintCount,
			"embeddings", stats.EmbeddingCount)
	}
	return nil
}

// initAgentMemory wires the built-in agent memory continuity subsystem on the
// same database and dialect as the rest of MIRA.
func (a *Application) initAgentMemory() error {
	cfg := a.config

	memoryCfg := agentmemory.Config{
		MinTraitConfidence:      cfg.AgentMemory.Extraction.MinTraitConfidence,
		MinObservationsForTrait: cfg.AgentMemory.Extraction.MinObservationsForTrait,
		DefaultBudgetTokens:     cfg.AgentMemory.Recall.DefaultBudgetTokens,
		MaxBudgetTokens:         cfg.Allocator.DefaultBudget,
		DriftThreshold:          cfg.AgentMemory.DriftDetection.Threshold,
		DriftWindowSize:         cfg.AgentMemory.DriftDetection.WindowSize,
		AutoCheckAfterCapture:   cfg.AgentMemory.DriftDetection.AutoCheckAfterCapture,
		AutoReinforce:           cfg.AgentMemory.ModelSwap.AutoReinforce,
		EvolutionEnabled:        cfg.AgentMemory.Evolution.Enabled,
		MaxHistoryVersions:      cfg.AgentMemory.Evolution.MaxHistoryVersions,
		MaxMilestoneVersions:    cfg.AgentMemory.Evolution.MaxMilestoneVersions,
		EnrichWithMiraMemories:  cfg.AgentMemory.Memory.EnrichWithMiraMemories,
		MaxMiraMemories:         cfg.AgentMemory.Memory.MaxMiraMemories,
	}
	recall := func(ctx context.Context, query string, budget int) ([]agentmemory.MemoryReference, error) {
		out, err := a.recallMemory.Execute(ctx, interactors.RecallMemoryInput{Query: query, Budget: budget})
		if err != nil {
			return nil, err
		}
		memories := make([]agentmemory.MemoryReference, 0, len(out.Memories))
		for _, selected := range out.Memories {
			memories = append(memories, agentmemory.MemoryReference{MemoryID: selected.VerbatimID, Content: selected.Rendered, Relevance: selected.Confidence, Timestamp: selected.SelectedAt})
		}
		return memories, nil
	}
	store := func(ctx context.Context, content, wing string, room *string, memoryType *valueobjects.MemoryType) (uuid.UUID, error) {
		kind := valueobjects.KindIdentity
		out, err := a.storeMemory.Execute(ctx, interactors.StoreMemoryInput{Content: content, Wing: wing, Room: room, Type: memoryType, Kind: &kind})
		if err != nil {
			return uuid.Nil, err
		}
		return uuid.Parse(out.FingerprintID)
	}
	provider := agentmemory.NewMiraProviderWithDialect(a.repository.DB(), recall, store, cfg.Storage.Type)
	memoryApp, err := agentmemory.NewRuntimeWithDialect(a.repository.DB(), memoryCfg, provider, cfg.Storage.Type)
	if err != nil {
		return fmt.Errorf("failed to initialize built-in agent memory: %w", err)
	}
	a.agentMemoryApp = memoryApp
	a.agentMemoryCtrl = agentmemory.NewController(memoryApp)
	slog.Info("agent memory continuity initialized", "tools", len(a.agentMemoryCtrl.ToolDefinitions()))
	return nil
}

// initMetrics starts the configured metrics back-end (Prometheus or simple).
func (a *Application) initMetrics() {
	if !a.config.Metrics.Enabled {
		return
	}
	if a.config.Metrics.PrometheusAddr != "" {
		promCollector := metrics.NewPrometheusCollector()
		a.metricsCollector = promCollector
		healthChecker := NewHealthChecker(a, a.config.MCP.Version)
		mux := http.NewServeMux()
		mux.Handle("/metrics", promCollector.Handler())
		mux.Handle("/health", healthChecker.Handler())
		mux.Handle("/health/live", healthChecker.LivenessHandler())
		mux.Handle("/health/ready", healthChecker.ReadinessHandler())
		a.metricsServer = &http.Server{
			Addr: a.config.Metrics.PrometheusAddr,
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if err := security.ValidateAuthenticatedRequest(r, a.config.Metrics.PrometheusAddr, a.metricsAuthToken); err != nil {
					if err == security.ErrInvalidHost {
						http.Error(w, "forbidden", http.StatusForbidden)
					} else {
						http.Error(w, "unauthorized", http.StatusUnauthorized)
					}
					return
				}
				mux.ServeHTTP(w, r)
			}),
			ReadTimeout:  10 * time.Second,
			WriteTimeout: 10 * time.Second,
		}
		slog.Info("prometheus collector enabled")
		go func() {
			slog.Info("starting observability server", "addr", a.config.Metrics.PrometheusAddr)
			if err := a.metricsServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				slog.Error("prometheus server error", "error", err)
			}
		}()
	} else {
		a.metricsCollector = metrics.NewSimpleMetricsCollector()
		slog.Info("simple metrics collector enabled")
	}
}

// initEmbedder loads the Cybertron model or falls back to the simple embedder.
func (a *Application) initEmbedder(modelsDir string) {
	cfg := a.config
	if cfg.Embeddings.UseSimpleEmbedder {
		slog.Info("using simple embedder")
		a.embedder = extraction.NewSimpleEmbedder(cfg.Embeddings.Dimension)
		return
	}
	if cfg.Embeddings.Provider == config.EmbeddingProviderOpenAICompatible {
		remoteEmbedder, err := extraction.NewOpenAICompatibleEmbedder(extraction.OpenAICompatibleEmbedderOptions{
			Endpoint:      cfg.Embeddings.Endpoint,
			ModelName:     cfg.Embeddings.CurrentModel,
			Dimension:     cfg.Embeddings.Dimension,
			APIKeyEnv:     cfg.Embeddings.APIKeyEnv,
			Timeout:       time.Duration(cfg.Embeddings.TimeoutSeconds) * time.Second,
			PassagePrefix: cfg.Embeddings.PassagePrefix,
			QueryPrefix:   cfg.Embeddings.QueryPrefix,
		})
		if err != nil {
			a.embedderLoadErr = err
			slog.Warn("failed to configure openai-compatible embedding provider", "error", err)
			a.embedder = extraction.NewSimpleEmbedder(cfg.Embeddings.Dimension)
			return
		}
		a.embedder = remoteEmbedder
		slog.Info("embedding provider initialized", "provider", cfg.Embeddings.Provider, "model", cfg.Embeddings.CurrentModel)
		return
	}

	cybertronEmbedder, err := extraction.NewCybertronEmbedder(extraction.CybertronEmbedderOptions{
		ModelName: cfg.Embeddings.CurrentModel,
		ModelsDir: modelsDir,
		Dimension: cfg.Embeddings.Dimension,
	})
	if err != nil {
		a.embedderLoadErr = err
		slog.Warn("failed to load cybertron model, falling back to simple embedder", "error", err)
		a.embedder = extraction.NewSimpleEmbedder(cfg.Embeddings.Dimension)
	} else {
		a.embedder = cybertronEmbedder
	}
}

// initExtractor creates the fingerprint extractor.
// When cfg.Extraction.LLM.Enabled is true an OllamaExtractor is used (with NativeExtractor
// as fallback). Otherwise the NativeExtractor is used directly.
func (a *Application) initExtractor() error {
	cfg := a.config
	guardedEmbedder := compatibilityGuardedEmbedder{inner: a.embedder, state: a.embeddingCompatibility}
	nativeOpts := extraction.NativeExtractorOptions{
		ModelName:       cfg.Embeddings.CurrentModel,
		ModelHash:       cfg.Embeddings.ModelHash,
		MinEntityLength: cfg.Extraction.MinEntityLength,
		CausalLookback:  cfg.Extraction.CausalLookback,
		CausalMaxDays:   cfg.Extraction.CausalMaxDays,
	}

	if cfg.Extraction.LLM.Enabled {
		ollamaOpts := extraction.OllamaExtractorOptions{
			Endpoint:        cfg.Extraction.LLM.Endpoint,
			Model:           cfg.Extraction.LLM.Model,
			Timeout:         time.Duration(cfg.Extraction.LLM.TimeoutSeconds) * time.Second,
			FallbackOnError: cfg.Extraction.LLM.FallbackOnError,
			NativeOptions:   nativeOpts,
		}
		ext, err := extraction.NewOllamaExtractor(guardedEmbedder, ollamaOpts)
		if err != nil {
			return fmt.Errorf("failed to initialize ollama extractor: %w", err)
		}
		a.extractor = compatibilityGuardedExtractor{inner: ext, queryEmbedder: a.embedder, state: a.embeddingCompatibility}
		slog.Info("extractor initialized", "backend", "ollama", "model", cfg.Extraction.LLM.Model, "endpoint", cfg.Extraction.LLM.Endpoint)
		return nil
	}

	ext, err := extraction.NewNativeExtractor(guardedEmbedder, nativeOpts)
	if err != nil {
		return fmt.Errorf("failed to initialize extractor: %w", err)
	}
	a.extractor = compatibilityGuardedExtractor{inner: ext, queryEmbedder: a.embedder, state: a.embeddingCompatibility}
	slog.Info("extractor initialized", "backend", "native")
	return nil
}

// initVectorStore registers the embedding model, then builds the HNSW index
// (or falls back to a portable brute-force vector store when HNSW is unavailable).
func (a *Application) initVectorStore() {
	cfg := a.config
	repo := a.repository
	ctx := context.Background()

	// Register model
	model := entities.NewEmbeddingModel(cfg.Embeddings.CurrentModel, cfg.Embeddings.Dimension)
	model.ModelHash = cfg.Embeddings.ModelHash
	model.WithMetadata("batch_size", cfg.Embeddings.BatchSize)
	if err := repo.RegisterModel(ctx, model); err != nil {
		slog.Warn("failed to register embedding model", "error", err)
	}

	// Validate model hash consistency
	registeredModels, _ := repo.GetAllModels(ctx)
	hasModelHash := false
	for _, mh := range registeredModels {
		if mh == cfg.Embeddings.ModelHash {
			hasModelHash = true
		}
	}
	if !hasModelHash && len(registeredModels) > 0 {
		slog.Warn("embedding model hash mismatch detected",
			"config_model_hash", cfg.Embeddings.ModelHash,
			"registered_models", registeredModels,
			"action", "run mira_reindex or clear memory to rebuild embeddings")
	}
	compatibility := a.refreshEmbeddingCompatibility(ctx)
	if !compatibility.Compatible {
		slog.Warn("semantic operations are blocked until persisted embeddings are compatible", "state", compatibility.State, "reason", compatibility.Message)
	}

	// Overlap cache (shared between HNSW and RecallMemory)
	a.overlapCache = vector.NewSQLOverlapCache(repo.DB(), cfg.Storage.Type, cfg.OverlapCache.TTLDays)

	// HNSW options
	hnswOpts := hnswOptionsFromConfig(cfg.HNSW)
	if cfg.HNSW.EfConstruction > 0 {
		slog.Warn("hnsw.EfConfiguration is set but ignored: the underlying coder/hnsw library v0.4.0 does not support this field. Set to 0 in config to suppress this warning.")
	}

	// Create a cancellable context for the HNSW build goroutine
	ctx, buildCancel := context.WithCancel(ctx)
	a.buildCancel = buildCancel

	indexPath := cfg.Storage.Path + "/vectors.bin"
	hnswIndex, err := vector.NewHNSWStore(repo, cfg.Embeddings.Dimension, indexPath, hnswOpts)
	if err != nil {
		slog.Warn("failed to initialize hnsw index, falling back to brute-force vector search", "error", err)
		a.vectorStore = vector.NewBruteForceVectorStore(repo)
		return
	}

	hnswIndex.SetModelHash(cfg.Embeddings.ModelHash)

	// AES-256-GCM encryption for vectors.bin (optional, opt-in via HNSW.EncryptionKey / MIRA_HNSW_KEY)
	if key := cfg.HNSW.EncryptionKey; key != "" {
		h := sha256.Sum256([]byte(key))
		hnswIndex.SetEncryptionKey(h[:])
	}

	if compatibility.Compatible {
		if err := hnswIndex.Load(); err != nil {
			slog.Warn("failed to load hnsw index, will build from scratch", "error", err)
			if strings.Contains(err.Error(), "mismatch") {
				slog.Info("stale HNSW index retained until a complete replacement is ready")
			}
		} else if hnswIndex.IsReady() {
			slog.Info("hnsw index loaded from disk", "vectors", hnswIndex.Stats())
		}
	} else {
		slog.Info("skipping HNSW load while embedding compatibility is unresolved")
	}

	if !hnswIndex.IsReady() && compatibility.Compatible {
		slog.Info("building hnsw index from authoritative repository", "storage", cfg.Storage.Type)
		a.buildWG.Add(1)
		go func() {
			defer a.buildWG.Done()
			if err := hnswIndex.BuildFromStore(ctx); err != nil {
				slog.Warn("failed to build hnsw index", "error", err)
			}
		}()
	} else if !hnswIndex.IsReady() {
		slog.Info("HNSW rebuild waits for embedding migration; repository search remains available")
	}

	a.hnswIndex = hnswIndex
	// Wrap with a portable fallback so recall works while the index is building.
	a.vectorStore = vector.NewFallbackVectorStore(hnswIndex, vector.NewBruteForceVectorStore(repo))
}

func (a *Application) refreshEmbeddingCompatibility(ctx context.Context) EmbeddingCompatibility {
	status := EmbeddingCompatibility{
		State:     embeddingStateUnknown,
		ModelHash: a.config.Embeddings.ModelHash,
		Dimension: a.config.Embeddings.Dimension,
	}
	var activeMemoryCount int
	err := a.repository.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM verbatim WHERE COALESCE(lifecycle_state, 'active') = 'active'`).Scan(&activeMemoryCount)
	if err != nil {
		status.Message = fmt.Sprintf("cannot count active memories: %v", err)
	} else if embeddings, listErr := a.repository.GetAllEmbeddings(ctx); listErr != nil {
		status.MemoryCount = activeMemoryCount
		status.Message = fmt.Sprintf("cannot inspect stored embeddings: %v", listErr)
	} else {
		status = inspectEmbeddingCompatibility(embeddings, activeMemoryCount, a.config.Embeddings.ModelHash, a.config.Embeddings.Dimension)
	}
	if a.embedderLoadErr != nil {
		status.State = embeddingStateModelUnavailable
		status.Compatible = false
		status.Message = fmt.Sprintf("configured embedding model failed to load: %v", a.embedderLoadErr)
	}
	a.embeddingCompatibility.set(status)
	return status
}

// EmbeddingCompatibility reports whether semantic operations can safely use the
// persisted vectors with the currently configured embedder.
func (a *Application) EmbeddingCompatibility() EmbeddingCompatibility {
	return a.embeddingCompatibility.get()
}

// GetStatus returns repository status with the runtime's embedding safety
// assessment attached for CLI and daemon diagnostics.
func (a *Application) GetStatus(ctx context.Context) (*interactors.GetStatusOutput, error) {
	return a.getStatus.Execute(ctx)
}

// initWebhooks starts the webhook manager and registers configured endpoints.
func (a *Application) initWebhooks() {
	cfg := a.config
	if !cfg.Webhooks.Enabled {
		return
	}
	slog.Info("initializing webhook manager")

	timeout := time.Duration(cfg.Webhooks.Timeout) * time.Second
	webhookMgr := webhookadapter.NewSimpleWebhookManagerWithDB(
		cfg.Webhooks.Workers,
		cfg.Webhooks.QueueSize,
		timeout,
		a.repository.DB(),
	)
	a.webhookManager = webhookMgr

	ctx := context.Background()
	for _, endpoint := range cfg.Webhooks.Endpoints {
		if endpoint != "" {
			a.webhookManager.Register(ctx, endpoint, []string{"*"}, "")
			slog.Info("registered webhook endpoint", "url", endpoint)
		}
	}
	slog.Info("webhooks enabled",
		"workers", cfg.Webhooks.Workers,
		"endpoints", len(cfg.Webhooks.Endpoints))
}

// initUseCases wires all interactors and the MCP controller.
func (a *Application) initUseCases() {
	cfg := a.config
	repo := a.repository
	a.sessionInjectionStore = vector.NewSQLSessionInjectionStore(repo.DB(), cfg.Storage.Type)

	a.renderer = interactors.NewDefaultFingerprintRenderer()

	logger := logging.NewSimpleLoggerWithPrefix("[StoreMemory]", false)
	a.storeMemory = interactors.NewStoreMemory(
		repo, a.extractor, a.extractor, a.vectorStore, a.metricsCollector, logger,
	).WithMaxContentLength(cfg.MCP.MaxContentLength)
	a.storeMemory.WithCompression(cfg.Compression.AutoCompress, cfg.Compression.MinTokens)

	recallLogger := logging.NewSimpleLoggerWithPrefix("[RecallMemory]", false)
	beliefCalibration := func(sourceID uuid.UUID) float64 {
		if beliefRepo, ok := repo.(ports.BeliefRepository); ok {
			return beliefRepo.CalibrationForSource(sourceID)
		}
		return 1
	}
	a.recallMemory = interactors.NewRecallMemory(
		a.vectorStore,
		a.overlapCache,
		repo,
		a.extractor,
		a.renderer,
		interactors.RecallMemoryConfig{
			DefaultBudget:                 cfg.Allocator.DefaultBudget,
			MaxCandidates:                 cfg.Allocator.MaxCandidates,
			EarlyPruningThreshold:         cfg.Allocator.EarlyPruningThreshold,
			SessionWindowSeconds:          cfg.Allocator.SessionWindowSeconds,
			SessionBoostBeta:              cfg.Allocator.SessionBoostBeta,
			SessionBoostMax:               cfg.Allocator.SessionBoostMax,
			SessionMemoryBoost:            cfg.Allocator.SessionMemoryBoost,
			SessionCacheTTLSeconds:        cfg.Allocator.SessionCacheTTLSeconds,
			SessionCacheStore:             vector.NewSQLSessionCache(repo.DB(), cfg.Storage.Type),
			CausalPenaltyAlpha:            cfg.Allocator.CausalPenaltyAlpha,
			DiversityBoostAlpha:           cfg.Allocator.DiversityBoostAlpha,
			DensitySigmoidK:               cfg.Allocator.DensitySigmoid.K,
			DensitySigmoidMu:              cfg.Allocator.DensitySigmoid.Mu,
			EmbeddingCacheSize:            cfg.Embeddings.CacheSize,
			ThresholdMethod:               cfg.Recall.AdaptiveThresholdMethod,
			ThresholdFloor:                cfg.Recall.AdaptiveThresholdFloor,
			ThresholdCeiling:              cfg.Recall.AdaptiveThresholdCeiling,
			EnableFTS5:                    cfg.Recall.EnableFTS5,
			FTS5Limit:                     cfg.Recall.FTS5Limit,
			RRFK:                          cfg.Recall.RRFK,
			QueryExpansionEnabled:         cfg.Recall.QueryExpansion.Enabled,
			QueryExpansionNumVariants:     cfg.Recall.QueryExpansion.NumVariants,
			SearchTimeClusteringEnabled:   cfg.Recall.SearchTimeClustering.Enabled,
			SearchTimeClusteringThreshold: cfg.Recall.SearchTimeClustering.SimilarityThreshold,
			RerankerEnabled:               cfg.Recall.Reranker.Enabled,
			RerankerTopK:                  cfg.Recall.Reranker.TopK,
			TagRepo:                       repo,
			DecayRates:                    cfg.DecayRates,
			BeliefCalibration:             beliefCalibration,
			BenchmarkAblation:             cfg.BenchmarkAblation,
		},
		a.metricsCollector,
		recallLogger,
	)

	a.loadMemory = interactors.NewLoadMemory(repo, repo)
	a.getTimeline = interactors.NewGetTimeline(repo)
	a.getStatus = interactors.NewGetStatus(repo, repo, a.startTime, config.CurrentVersion).
		WithEmbeddingCompatibilityProvider(func() *interactors.EmbeddingCompatibilitySummary {
			compatibility := a.EmbeddingCompatibility()
			return &interactors.EmbeddingCompatibilitySummary{
				State:          compatibility.State,
				Compatible:     compatibility.Compatible,
				ModelHash:      compatibility.ModelHash,
				Dimension:      compatibility.Dimension,
				MemoryCount:    compatibility.MemoryCount,
				EmbeddingCount: compatibility.EmbeddingCount,
				Message:        compatibility.Message,
			}
		})
	a.getCausalChain = interactors.NewGetCausalChain(repo)
	a.archiveMemories = interactors.NewArchiveMemories(repo, a.vectorStore)
	a.clearMemory = interactors.NewClearMemory(repo, a.vectorStore)
	a.deleteMemory = interactors.NewDeleteMemory(repo, a.vectorStore)
	guardedEmbedder := compatibilityGuardedEmbedder{inner: a.embedder, state: a.embeddingCompatibility}
	a.searchSemantic = interactors.NewSearchSemantic(a.vectorStore, guardedEmbedder)
	a.updateMemory = interactors.NewUpdateMemory(repo, a.extractor, a.vectorStore).
		WithCausalDetector(a.extractor).
		WithMaxContentLength(cfg.MCP.MaxContentLength)
	a.consolidateMemories = interactors.NewConsolidateMemories(repo, a.vectorStore, guardedEmbedder, a.extractor)
	a.compressMemories = interactors.NewCompressMemories(repo, repo)

	a.sharingRouter = sharing.NewRouter(sharing.PolicyFromConfig(cfg), nil).
		WithDefaultBudget(cfg.Allocator.DefaultBudget)
	a.controller = mcpserver.NewControllerWithLimits(
		a.storeMemory,
		a.recallMemory,
		a.loadMemory,
		a.getTimeline,
		a.getStatus,
		a.getCausalChain,
		a.archiveMemories,
		a.clearMemory,
		repo,
		a.compressMemories,
		a.updateMemory,
		a.searchSemantic,
		a.consolidateMemories,
		mcpserver.ValidationLimits{
			MaxContentLength: cfg.MCP.MaxContentLength,
			MaxWingLength:    cfg.MCP.MaxWingLength,
			MaxRoomLength:    cfg.MCP.MaxRoomLength,
			MaxQueryLength:   cfg.MCP.MaxQueryLength,
		},
	).WithRevokeConsolidation(interactors.NewRevokeConsolidation(repo, a.vectorStore)).
		WithSharingRouter(a.sharingRouter)
}

// initRestAPI builds the optional REST HTTP server if enabled in config.
// The server is stored on the Application; it is started in Run() and shut
// down gracefully in Close().
func (a *Application) initRestAPI() {
	if !a.config.API.Enabled {
		return
	}
	// Only enable DB-based policy auth when static auth tokens are configured.
	// Passing a non-nil PolicyRepository unconditionally would activate the auth
	// middleware even with no token configured, causing 401 on all requests.
	var policyRepo ports.PolicyRepository
	if a.config.API.AuthToken != "" || len(a.config.API.WingTokens) > 0 {
		policyRepo = a.repository
	}
	h := restserver.NewHandler(
		a.storeMemory,
		a.recallMemory,
		a.loadMemory,
		a.updateMemory,
		a.deleteMemory,
		a.searchSemantic,
		a.consolidateMemories,
		a.clearMemory,
		a.getTimeline,
		a.archiveMemories,
		a.getCausalChain,
		a.getStatus,
		a.repository,
		policyRepo,
	)
	h.SetMaxContentLength(a.config.MCP.MaxContentLength)
	h.SetOperationLock(a.BeginOperation)
	h.WithRevokeConsolidation(interactors.NewRevokeConsolidation(a.repository, a.vectorStore))
	readTimeout := time.Duration(a.config.API.ReadTimeout) * time.Second
	writeTimeout := time.Duration(a.config.API.WriteTimeout) * time.Second
	a.restServer = restserver.NewServer(h, a.config.API.Address, a.restAuthToken, a.config.API.WingTokens, readTimeout, writeTimeout)
	if a.agentMemoryApp != nil {
		h.SetAgentMemoryQuerier(a.agentMemoryApp)
	}
	slog.Info("rest api configured", "addr", a.config.API.Address)
}

// ── Lifecycle ────────────────────────────────────────────────────────────────

// Close cleans up resources once. It is safe to call multiple times; every
// completed call returns the stored result of that shared cleanup.
func (a *Application) Close() error {
	return a.CloseContext(context.Background())
}

// CloseContext starts cleanup once and bounds how long the caller waits.
// Cleanup continues in the background when ctx expires.
func (a *Application) CloseContext(ctx context.Context) error {
	a.closeOnce.Do(func() {
		a.closeDone = make(chan struct{})
		go func() {
			a.closeErr = a.closeResources()
			if a.closeErr != nil {
				slog.Warn("application cleanup completed with errors", "error", a.closeErr)
			}
			close(a.closeDone)
		}()
	})

	select {
	case <-a.closeDone:
		return a.closeErr
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (a *Application) closeResources() error {
	var closeErr error
	if a.metricsServer != nil {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := a.metricsServer.Shutdown(shutdownCtx); err != nil {
			slog.Warn("observability server shutdown error", "error", err)
		}
	}
	if a.restServer != nil {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := a.restServer.Shutdown(shutdownCtx); err != nil {
			slog.Warn("rest server shutdown error", "error", err)
		}
	}

	// Cancel the HNSW build goroutine if it's running
	if a.buildCancel != nil {
		a.buildCancel()
		a.buildCancel = nil
	}
	a.buildWG.Wait()

	if a.hnswIndex != nil {
		if a.hnswIndex.IsReady() {
			slog.Info("saving hnsw index to disk")
			if err := a.hnswIndex.Save(); err != nil {
				slog.Warn("failed to save hnsw index", "error", err)
			} else {
				slog.Info("hnsw index saved", "vectors", a.hnswIndex.Stats())
			}
		} else {
			slog.Info("leaving the last complete hnsw index untouched")
		}
	}

	if a.webhookManager != nil {
		a.webhookManager.Stop()
	}
	if embedder, ok := a.embedder.(ports.Closer); ok {
		if err := embedder.Close(); err != nil {
			closeErr = errors.Join(closeErr, fmt.Errorf("failed to close embedder: %w", err))
		}
	}

	// Agent memory shares the repository connection and has no independent
	// close operation. The repository remains the single owner of storage.

	if a.repository != nil {
		if err := a.repository.Close(); err != nil {
			closeErr = errors.Join(closeErr, fmt.Errorf("failed to close repository: %w", err))
		}
	}
	if a.ownerLock != nil {
		if err := a.ownerLock.Close(); err != nil {
			closeErr = errors.Join(closeErr, fmt.Errorf("failed to release data directory owner lock: %w", err))
		}
	}
	return closeErr
}

// RebuildVectorIndex rebuilds the derived HNSW index from the authoritative
// embedding rows in the repository. It is safe to call after a failed write,
// a checksum mismatch, or an interrupted background build.
func (a *Application) RebuildVectorIndex(ctx context.Context) error {
	a.operationMu.Lock()
	defer a.operationMu.Unlock()
	if a.hnswIndex == nil {
		return fmt.Errorf("hnsw index is not enabled")
	}
	if a.buildCancel != nil {
		a.buildCancel()
		a.buildCancel = nil
	}
	a.buildWG.Wait()
	return a.hnswIndex.Rebuild(ctx)
}

// ReembedAll computes and validates every replacement before an atomic database
// promotion. Interruptions during encoding leave the authoritative rows intact.
func (a *Application) ReembedAll(ctx context.Context) (int, error) {
	a.operationMu.Lock()
	defer a.operationMu.Unlock()
	if a.embedderLoadErr != nil {
		return 0, fmt.Errorf("target embedding model failed to load; refusing to label fallback vectors as the configured model: %w", a.embedderLoadErr)
	}
	if a.config.Embeddings.UseSimpleEmbedder {
		return 0, fmt.Errorf("reembedding requires the configured model embedder; simple embedder is enabled")
	}
	if a.buildCancel != nil {
		a.buildCancel()
		a.buildCancel = nil
	}
	a.buildWG.Wait()
	if err := ctx.Err(); err != nil {
		return 0, err
	}

	memories, err := readEmbeddingMigrationMemories(ctx, a.repository.DB(), a.config.Storage.Type == config.StoragePostgres)
	if err != nil {
		return 0, err
	}
	embeddings, err := encodeEmbeddingMigration(ctx, a.embedder, memories, a.config.Embeddings.ModelHash, a.config.Embeddings.Dimension)
	if err != nil {
		return 0, err
	}
	candidate, err := a.buildEmbeddingMigrationIndex(ctx, embeddings)
	if err != nil {
		return 0, err
	}

	tx, err := a.repository.Begin()
	if err != nil {
		return 0, fmt.Errorf("begin atomic embedding promotion: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // no-op after commit
	if err := promoteEmbeddingMigration(ctx, tx, a.config.Storage.Type == config.StoragePostgres, memories, embeddings); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit atomic embedding promotion: %w", err)
	}

	if candidate != nil {
		if err := a.hnswIndex.ReplaceFrom(candidate); err != nil {
			a.embeddingCompatibility.set(EmbeddingCompatibility{
				State:     embeddingStateIndexRebuildNeeded,
				ModelHash: a.config.Embeddings.ModelHash,
				Dimension: a.config.Embeddings.Dimension,
				Message:   "embedding rows were promoted but the verified HNSW replacement could not be persisted",
			})
			return len(embeddings), fmt.Errorf("embeddings promoted; failed to persist the verified replacement HNSW index: %w", err)
		}
	}
	compatibility := a.refreshEmbeddingCompatibility(ctx)
	if !compatibility.Compatible {
		return len(embeddings), fmt.Errorf("embedding rows were promoted but compatibility verification failed: %s", compatibility.Message)
	}
	return len(embeddings), nil
}

// ReembedAllFor refuses a client request when a resident runtime loaded a
// different model configuration. This prevents an old daemon from encoding
// with its startup model while the CLI expects vectors for a newly configured
// model.
func (a *Application) ReembedAllFor(ctx context.Context, model, modelHash string, dimension int) (int, error) {
	if a == nil || a.config == nil {
		return 0, fmt.Errorf("reembedding application is not configured")
	}
	configured := a.config.Embeddings
	if configured.CurrentModel != model || configured.ModelHash != modelHash || configured.Dimension != dimension {
		return 0, fmt.Errorf("running MIRA runtime uses embedding model %q (hash %s, dimension %d), requested %q (hash %s, dimension %d); restart the daemon with the target configuration and retry",
			configured.CurrentModel, configured.ModelHash, configured.Dimension, model, modelHash, dimension)
	}
	return a.ReembedAll(ctx)
}

// BeginOperation holds the shared runtime open while a normal memory operation
// runs. Reindex and reembed take the exclusive side of the same lock.
func (a *Application) BeginOperation() func() {
	a.operationMu.RLock()
	return a.operationMu.RUnlock
}

// Run starts the MCP server
func (a *Application) Run() error {
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigChan)
	return a.runWithSignals(sigChan, 5*time.Second)
}

// StartBackgroundServices starts the configured webhook and REST services once.
// It is shared by the direct server and the local daemon so both modes retain
// the same configured application features.
func (a *Application) StartBackgroundServices() {
	a.backgroundOnce.Do(func() {
		if a.webhookManager != nil {
			a.webhookManager.Start()
		}
		if a.restServer != nil {
			go func() {
				slog.Info("rest api listening", "addr", a.restServer.Addr)
				if err := a.restServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
					slog.Error("rest server error", "error", err)
				}
			}()
		}
	})
}

func (a *Application) runWithSignals(sigChan <-chan os.Signal, shutdownTimeout time.Duration) error {
	var shutdownCtx context.Context
	var shutdownCancel context.CancelFunc
	cleanupAttempted := false
	defer func() {
		if shutdownCancel != nil {
			defer shutdownCancel()
		}
		if cleanupAttempted {
			return
		}
		if shutdownCtx == nil {
			shutdownCtx, shutdownCancel = context.WithTimeout(context.Background(), shutdownTimeout)
		}
		if err := a.CloseContext(shutdownCtx); err != nil {
			slog.Warn("application cleanup did not finish before shutdown deadline", "error", err)
		}
	}()

	a.StartBackgroundServices()

	s := a.NewMCPServer()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	errChan := make(chan error, 1)
	var sseServer *mcpserver.SSEServer
	var httpHandler *mcpserver.MCPServerHandler
	if a.config.MCP.Transport == config.TransportSSE {
		sseServer = mcpserver.NewSSEServer(s, a.config.MCP.Address, a.mcpAuthToken)
	}
	if a.config.MCP.Transport == config.TransportHTTP {
		httpHandler = mcpserver.NewMCPServerHandlerWithAuth(s, a.mcpAuthToken)
	}
	go func() {
		slog.Info("mcp server ready",
			"name", a.config.MCP.Name,
			"version", a.config.MCP.Version,
			"transport", a.config.MCP.Transport,
			"budget", a.config.Allocator.DefaultBudget)

		switch a.config.MCP.Transport {
		case "stdio":
			errChan <- server.ServeStdio(s)
		case "sse":
			errChan <- sseServer.Start()
		case "http":
			errChan <- httpHandler.Start(a.config.MCP.Address)
		default:
			errChan <- fmt.Errorf("unsupported transport: %s (stdio, sse, or http supported)", a.config.MCP.Transport)
		}
	}()
	shutdownForSignal := func(sig os.Signal) error {
		slog.Info("received shutdown signal", "signal", sig)
		//nolint:gosec // G118: cancellation is registered by the deferred cleanup below after CloseContext completes.
		shutdownCtx, shutdownCancel = context.WithTimeout(context.Background(), shutdownTimeout)
		if sseServer != nil {
			if err := sseServer.Shutdown(shutdownCtx); err != nil {
				slog.Warn("sse server shutdown error", "error", err)
			}
		}
		if httpHandler != nil {
			if err := httpHandler.Shutdown(shutdownCtx); err != nil {
				slog.Warn("http server shutdown error", "error", err)
			}
		}
		cleanupAttempted = true
		if err := a.CloseContext(shutdownCtx); err != nil {
			slog.Warn("graceful shutdown did not finish before deadline", "error", err)
		} else {
			slog.Info("graceful shutdown completed")
		}
		cancel()
		return nil
	}

	// Prefer a signal already received while the transport was starting. Once
	// shutdown begins, don't run another select branch that can bypass it.
	select {
	case sig := <-sigChan:
		return shutdownForSignal(sig)
	default:
	}

	select {
	case sig := <-sigChan:
		return shutdownForSignal(sig)
	case err := <-errChan:
		return err
	case <-ctx.Done():
		return nil
	}
}

// NewMCPServer assembles MIRA's MCP server for the configured application.
// The same tool registry is used by direct transports and the local daemon.
func (a *Application) NewMCPServer() server.MCPServer {
	s := server.NewDefaultServer(a.config.MCP.Name, a.config.MCP.Version)
	name, version := a.config.MCP.Name, a.config.MCP.Version
	s.HandleInitialize(func(ctx context.Context, _ mcptypes.ClientCapabilities, _ mcptypes.Implementation, _ string) (*mcptypes.InitializeResult, error) {
		return &mcptypes.InitializeResult{
			ProtocolVersion: "2024-11-05",
			ServerInfo:      mcptypes.Implementation{Name: name, Version: version},
			Capabilities: mcptypes.ServerCapabilities{
				Tools: &struct {
					ListChanged bool `json:"listChanged"`
				}{ListChanged: false},
			},
		}, nil
	})
	if a.agentMemoryCtrl != nil {
		miraTools := a.controller.ToolDefinitions()
		agentMemoryTools := a.agentMemoryCtrl.ToolDefinitions()
		listedSoulTools := agentMemoryTools
		if a.config.MCP.ToolProfile == "minimal" {
			listedSoulTools = nil
		}
		allTools := make([]mcptypes.Tool, 0, len(miraTools)+len(listedSoulTools))
		allTools = append(allTools, miraTools...)
		allTools = append(allTools, listedSoulTools...)
		slog.Info("MCP tools registered", "mira", len(miraTools), "soul", len(listedSoulTools), "profile", a.config.MCP.ToolProfile, "total", len(allTools))
		s.HandleListTools(func(ctx context.Context, cursor *string) (*mcptypes.ListToolsResult, error) {
			return &mcptypes.ListToolsResult{Tools: allTools}, nil
		})
		s.HandleCallTool(func(ctx context.Context, name string, arguments map[string]interface{}) (*mcptypes.CallToolResult, error) {
			release := a.BeginOperation()
			defer release()
			if strings.HasPrefix(name, agentmemory.ToolPrefix) {
				if name == "soul_recall" {
					if result, err := a.sharingRouter.SoulRecall(ctx, arguments); err != nil || result != nil {
						return result, err
					}
				}
				if name == "soul_capture" {
					if result, err := a.sharingRouter.SoulCapture(ctx, arguments); err != nil || result != nil {
						return result, err
					}
				}
				return a.agentMemoryCtrl.Call(ctx, name, arguments)
			}
			return a.controller.Call(ctx, name, arguments)
		})
	} else {
		miraTools := a.controller.ToolDefinitions()
		s.HandleListTools(func(ctx context.Context, cursor *string) (*mcptypes.ListToolsResult, error) {
			return &mcptypes.ListToolsResult{Tools: miraTools}, nil
		})
		s.HandleCallTool(func(ctx context.Context, name string, arguments map[string]interface{}) (*mcptypes.CallToolResult, error) {
			release := a.BeginOperation()
			defer release()
			return a.controller.Call(ctx, name, arguments)
		})
		slog.Info("MCP tools registered", "mira", len(miraTools))
	}
	return s
}

// ── Constructor helpers ──────────────────────────────────────────────────────

// NewApplicationFromConfig loads config and creates a new application
func NewApplicationFromConfig(configPath string) (*Application, error) {
	cfg, err := config.LoadOrDefault(configPath)
	if err != nil {
		return nil, fmt.Errorf("failed to load config: %w", err)
	}
	return NewApplication(cfg)
}

// ── Library accessors (for external modules e.g. Miracloud SaaS) ─────────────

func (a *Application) StoreMemoryUC() *interactors.StoreMemory         { return a.storeMemory }
func (a *Application) RecallMemoryUC() *interactors.RecallMemory       { return a.recallMemory }
func (a *Application) LoadMemoryUC() *interactors.LoadMemory           { return a.loadMemory }
func (a *Application) GetTimelineUC() *interactors.GetTimeline         { return a.getTimeline }
func (a *Application) GetStatusUC() *interactors.GetStatus             { return a.getStatus }
func (a *Application) GetCausalChainUC() *interactors.GetCausalChain   { return a.getCausalChain }
func (a *Application) ArchiveMemoriesUC() *interactors.ArchiveMemories { return a.archiveMemories }
func (a *Application) ClearMemoryUC() *interactors.ClearMemory         { return a.clearMemory }
func (a *Application) DeleteMemoryUC() *interactors.DeleteMemory       { return a.deleteMemory }
func (a *Application) SearchSemanticUC() *interactors.SearchSemantic   { return a.searchSemantic }
func (a *Application) UpdateMemoryUC() *interactors.UpdateMemory       { return a.updateMemory }
func (a *Application) ConsolidateMemoriesUC() *interactors.ConsolidateMemories {
	return a.consolidateMemories
}
func (a *Application) CompressMemoriesUC() *interactors.CompressMemories {
	return a.compressMemories
}

// AgentMemoryApplication returns the embedded agent-memory engine.
func (a *Application) AgentMemoryApplication() *agentmemory.Runtime { return a.agentMemoryApp }
func (a *Application) SharingRouter() *sharing.Router               { return a.sharingRouter }
func (a *Application) SetSharingClient(client sharing.ToolCaller) {
	if a.sharingRouter != nil {
		a.sharingRouter.SetClient(client)
	}
}

func (a *Application) SessionInjectionStore() ports.SessionInjectionStore {
	return a.sessionInjectionStore
}

func (a *Application) SessionInjectionTTL() time.Duration {
	seconds := a.config.Allocator.SessionCacheTTLSeconds
	if seconds <= 0 {
		seconds = 1800
	}
	return time.Duration(seconds) * time.Second
}

// ── Internal helpers ─────────────────────────────────────────────────────────

// ensureGitignore adds .mira/ to .gitignore if a .gitignore exists in the project root.
func ensureGitignore(dataPath string) error {
	absPath, err := filepath.Abs(dataPath)
	if err != nil {
		return err
	}
	projectDir := filepath.Dir(absPath)
	gitignorePath := filepath.Join(projectDir, ".gitignore")

	if _, err := os.Stat(gitignorePath); os.IsNotExist(err) {
		return nil
	}

	content, err := os.ReadFile(gitignorePath)
	if err != nil {
		return err
	}

	s := string(content)
	if strings.Contains(s, ".mira") {
		return nil
	}

	f, err := os.OpenFile(gitignorePath, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()

	if !strings.HasSuffix(s, "\n") {
		if _, err := f.WriteString("\n"); err != nil {
			return err
		}
	}
	_, err = f.WriteString("# MIRA project data\n.mira/\n")
	return err
}
