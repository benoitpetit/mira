// RecallMemory use case
package interactors

import (
	"container/list"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/benoitpetit/mira/internal/domain/entities"
	"github.com/benoitpetit/mira/internal/domain/valueobjects"
	"github.com/benoitpetit/mira/internal/usecases/ports"
	"github.com/benoitpetit/mira/internal/util"
	"github.com/google/uuid"
	"golang.org/x/sync/errgroup"
)

// ErrInvalidRecallBudget is returned when a caller supplies a budget outside
// the supported inclusive range [0, MaxRecallBudget].
var ErrInvalidRecallBudget = errors.New("invalid recall budget")

const userIdentityBudgetShare = 0.20
const minEffectiveRecallBudget = 32
const thresholdMethodIQR = "iqr"

// RecallMemoryInput contains the input for recalling memories
type RecallMemoryInput struct {
	Query                string
	Budget               int
	Wing                 *string
	Room                 *string
	Kind                 *valueobjects.MemoryKind
	FallbackWings        []string
	SessionID            *string
	ExcludeMemoryIDs     []uuid.UUID
	IncludeLowConfidence bool
	// MinScore is an optional absolute relevance floor. Zero preserves the
	// historical behavior (only the existing dynamic/pruning guard applies).
	MinScore float64
	// MinChars is an optional minimum rendered-size floor. Zero preserves the
	// historical behavior and disables the length guard.
	MinChars int
	// At selects the temporal view for historical recall. Nil preserves current-time behavior.
	At *time.Time
	// TracePools opts into a local-only diagnostic trace of the ordered pool
	// UUIDs. It is false for every normal caller and changes no scoring,
	// filtering, budget or ranking decision.
	TracePools bool
}

// RecallPoolDiagnostics records the ordered verbatim UUIDs observed at each
// pool stage of one recall. It exists to distinguish "evidence never entered
// the pool" from "evidence entered the pool but was not selected". It is a
// debugging instrument, not a public benchmark result.
type RecallPoolDiagnostics struct {
	DenseIDs    []string `json:"dense_ids"`
	LexicalIDs  []string `json:"lexical_ids"`
	FusedIDs    []string `json:"fused_ids"`
	ScoredIDs   []string `json:"scored_ids"`
	PrunedIDs   []string `json:"pruned_ids"`
	SelectedIDs []string `json:"selected_ids"`
	// FallbackUsed reports that a broad or fallback-wing search rebuilt the
	// pruned list. In that case PrunedIDs is the final allocator input, not the
	// intermediate state captured just after the confidence filter.
	FallbackUsed bool `json:"fallback_used"`
}

// RecallMemoryOutput contains the output of recalling memories
type RecallMemoryOutput struct {
	Memories []*valueobjects.SelectedMemory `json:"memories"`
	// TotalTokens is retained for wire compatibility; its unit is estimated_tokens.
	TotalTokens int     `json:"total_tokens"`
	BudgetUnit  string  `json:"budget_unit"`
	BudgetUsed  float64 `json:"budget_used"`
	// PoolDiagnostics is nil unless RecallMemoryInput.TracePools was set.
	PoolDiagnostics *RecallPoolDiagnostics `json:"pool_diagnostics,omitempty"`
}

// recallPoolIDs snapshots verbatim UUIDs in their current order. Verbatim IDs
// are the stable identity used by fixture harnesses to map results back to
// dataset IDs. Nil entries are skipped; nothing is reordered or deduplicated.
func recallPoolIDs(candidates []*entities.Candidate) []string {
	ids := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		if candidate == nil || candidate.Verbatim == nil {
			continue
		}
		ids = append(ids, candidate.Verbatim.ID.String())
	}
	return ids
}

func recallSelectedPoolIDs(selected []*valueobjects.SelectedMemory) []string {
	ids := make([]string, 0, len(selected))
	for _, memory := range selected {
		if memory == nil {
			continue
		}
		ids = append(ids, memory.VerbatimID.String())
	}
	return ids
}

// embeddingCache is an LRU cache to avoid re-computations (thread-safe)
type embeddingCache struct {
	mu      sync.RWMutex
	cache   map[string]*list.Element // key -> list element
	order   *list.List               // doubly-linked list for O(1) LRU tracking
	maxSize int
}

// cacheElement wraps a key and its associated value for LRU tracking.
type cacheElement struct {
	key    string
	vector []float32
}

// newEmbeddingCache creates a new embedding cache.
// If maxSize is <= 0 it defaults to 128.
func newEmbeddingCache(maxSize int) *embeddingCache {
	if maxSize <= 0 {
		maxSize = 128
	}
	return &embeddingCache{
		cache:   make(map[string]*list.Element),
		order:   list.New(),
		maxSize: maxSize,
	}
}

// get retrieves a value from cache (thread-safe).
// A successful get promotes the key to most-recently-used so it is the first
// candidate for LRU eviction (front of list).
func (c *embeddingCache) get(key string) ([]float32, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	element, ok := c.cache[key]
	if ok {
		// Promote to MRU: move element to front of list
		c.order.MoveToFront(element)
		ce := element.Value.(*cacheElement)
		return ce.vector, true
	}
	return nil, false
}

// set stores a value in cache (thread-safe)
func (c *embeddingCache) set(key string, vec []float32) {
	c.mu.Lock()
	defer c.mu.Unlock()

	// Check if key already exists
	if element, exists := c.cache[key]; exists {
		// Key exists: move to the front (MRU) and update the value.
		// The front of the list is the eviction-safe side used by get.
		c.order.MoveToFront(element)
		ce := element.Value.(*cacheElement)
		ce.vector = vec
		return
	}

	// Key doesn't exist: check capacity and evict LRU if needed
	if c.order.Len() >= c.maxSize {
		// Evict least recently used (back of list, since we PushFront new items)
		oldest := c.order.Back()
		if oldest != nil {
			ce := oldest.Value.(*cacheElement)
			delete(c.cache, ce.key)
			c.order.Remove(oldest)
		}
	}

	// Add new key-value pair to front (new MRU)
	ce := &cacheElement{key: key, vector: vec}
	element := c.order.PushFront(ce)
	c.cache[key] = element
}

// RecallMemory implements the context budget allocation use case
type RecallMemory struct {
	vectorStore      ports.VectorStore
	overlapCache     ports.OverlapCache
	causalGraph      ports.CausalGraph
	embedder         ports.Embedder
	renderer         ports.FingerprintRenderer
	tagRepo          ports.TagRepository
	reranker         ports.Reranker
	cache            *embeddingCache
	metricsCollector ports.MetricsCollector
	logger           ports.Logger

	// Configuration
	defaultBudget                 int
	maxCandidates                 int
	earlyPruningThreshold         float64
	sessionWindowSeconds          int
	sessionBoostBeta              float64
	sessionBoostMax               float64
	causalPenaltyAlpha            float64
	diversityBoostAlpha           float64
	densitySigmoidK               float64
	densitySigmoidMu              float64
	thresholdMethod               string
	thresholdFloor                float64
	thresholdCeiling              float64
	enableFTS5                    bool
	fts5Limit                     int
	rrfK                          int
	queryExpansionEnabled         bool
	queryExpansionNumVariants     int
	searchTimeClusteringEnabled   bool
	searchTimeClusteringThreshold float64
	rerankerEnabled               bool
	rerankerTopK                  int
	sessionMemoryBoost            float64
	decayRates                    map[string]float64
	beliefCalibration             func(uuid.UUID) float64
	benchmarkAblation             string
	sessionCacheTTLSeconds        int
	sessionCacheStore             ports.SessionCacheStore

	// Session cache for multi-turn memory injection
	sessionCache   map[string]sessionCacheEntry
	sessionCacheMu sync.RWMutex
}

// sessionCacheEntry stores cached session memory IDs with a timestamp for TTL eviction.
type sessionCacheEntry struct {
	ids     []uuid.UUID
	expires time.Time
}

// RecallMemoryConfig configures the recall interactor
type RecallMemoryConfig struct {
	DefaultBudget                 int
	MaxCandidates                 int
	EarlyPruningThreshold         float64
	SessionWindowSeconds          int
	SessionBoostBeta              float64
	SessionBoostMax               float64
	CausalPenaltyAlpha            float64
	DiversityBoostAlpha           float64
	DensitySigmoidK               float64
	DensitySigmoidMu              float64
	EmbeddingCacheSize            int
	ThresholdMethod               string
	ThresholdFloor                float64
	ThresholdCeiling              float64
	EnableFTS5                    bool
	FTS5Limit                     int
	RRFK                          int
	QueryExpansionEnabled         bool
	QueryExpansionNumVariants     int
	SearchTimeClusteringEnabled   bool
	SearchTimeClusteringThreshold float64
	RerankerEnabled               bool
	RerankerTopK                  int
	SessionMemoryBoost            float64
	SessionCacheTTLSeconds        int
	SessionCacheStore             ports.SessionCacheStore
	TagRepo                       ports.TagRepository
	Reranker                      ports.Reranker
	DecayRates                    map[string]float64
	BeliefCalibration             func(uuid.UUID) float64
	BenchmarkAblation             string
}

// DefaultRecallMemoryConfig returns default configuration
func DefaultRecallMemoryConfig() RecallMemoryConfig {
	return RecallMemoryConfig{
		DefaultBudget:                 4000,
		MaxCandidates:                 200,
		EarlyPruningThreshold:         0.6,
		SessionWindowSeconds:          7200,
		SessionBoostBeta:              0.2,
		SessionBoostMax:               1.2,
		CausalPenaltyAlpha:            0.15,
		DiversityBoostAlpha:           0.1,
		DensitySigmoidK:               2.0,
		DensitySigmoidMu:              0.3,
		EmbeddingCacheSize:            1000,
		ThresholdMethod:               thresholdMethodIQR,
		ThresholdFloor:                0.15,
		ThresholdCeiling:              0.75,
		EnableFTS5:                    true,
		FTS5Limit:                     200,
		RRFK:                          60,
		QueryExpansionEnabled:         true,
		QueryExpansionNumVariants:     3,
		SearchTimeClusteringEnabled:   true,
		SearchTimeClusteringThreshold: 0.88,
		RerankerEnabled:               false,
		RerankerTopK:                  30,
		SessionMemoryBoost:            1.3,
		SessionCacheTTLSeconds:        1800,
		DecayRates: map[string]float64{
			"decision":     0.001,
			"fact":         0.005,
			"preference":   0.01,
			"session_note": 0.1,
			"debug_log":    0.5,
		},
	}
}

// NewRecallMemory creates a new recall interactor
func NewRecallMemory(
	vectorStore ports.VectorStore,
	overlapCache ports.OverlapCache,
	causalGraph ports.CausalGraph,
	embedder ports.Embedder,
	renderer ports.FingerprintRenderer,
	config RecallMemoryConfig,
	metricsCollector ports.MetricsCollector,
	logger ports.Logger,
) *RecallMemory {
	cacheSize := config.EmbeddingCacheSize
	if cacheSize <= 0 {
		cacheSize = 1000
	}
	rerankerTopK := config.RerankerTopK
	if rerankerTopK <= 0 {
		// Keep direct constructor callers safe even when Config.Validate was skipped.
		rerankerTopK = DefaultRecallMemoryConfig().RerankerTopK
	}
	reranker := config.Reranker
	if config.RerankerEnabled && reranker == nil {
		// Initialize the shared, stateless default before the interactor is published.
		reranker = NewHeuristicReranker()
	}

	decayRates := config.DecayRates
	if decayRates == nil {
		decayRates = DefaultRecallMemoryConfig().DecayRates
	}

	return &RecallMemory{
		vectorStore:                   vectorStore,
		overlapCache:                  overlapCache,
		causalGraph:                   causalGraph,
		embedder:                      embedder,
		renderer:                      renderer,
		cache:                         newEmbeddingCache(cacheSize),
		metricsCollector:              metricsCollector,
		logger:                        logger,
		defaultBudget:                 config.DefaultBudget,
		maxCandidates:                 config.MaxCandidates,
		earlyPruningThreshold:         config.EarlyPruningThreshold,
		sessionWindowSeconds:          config.SessionWindowSeconds,
		sessionBoostBeta:              config.SessionBoostBeta,
		sessionBoostMax:               config.SessionBoostMax,
		causalPenaltyAlpha:            config.CausalPenaltyAlpha,
		diversityBoostAlpha:           config.DiversityBoostAlpha,
		densitySigmoidK:               config.DensitySigmoidK,
		densitySigmoidMu:              config.DensitySigmoidMu,
		thresholdMethod:               config.ThresholdMethod,
		thresholdFloor:                config.ThresholdFloor,
		thresholdCeiling:              config.ThresholdCeiling,
		enableFTS5:                    config.EnableFTS5,
		fts5Limit:                     config.FTS5Limit,
		rrfK:                          config.RRFK,
		queryExpansionEnabled:         config.QueryExpansionEnabled,
		queryExpansionNumVariants:     config.QueryExpansionNumVariants,
		searchTimeClusteringEnabled:   config.SearchTimeClusteringEnabled,
		searchTimeClusteringThreshold: config.SearchTimeClusteringThreshold,
		rerankerEnabled:               config.RerankerEnabled,
		rerankerTopK:                  rerankerTopK,
		sessionMemoryBoost:            config.SessionMemoryBoost,
		sessionCacheTTLSeconds:        config.SessionCacheTTLSeconds,
		sessionCacheStore:             config.SessionCacheStore,
		tagRepo:                       config.TagRepo,
		reranker:                      reranker,
		decayRates:                    decayRates,
		beliefCalibration:             config.BeliefCalibration,
		benchmarkAblation:             config.BenchmarkAblation,
		sessionCache:                  make(map[string]sessionCacheEntry),
	}
}

// Execute performs context budget allocation
func (uc *RecallMemory) Execute(ctx context.Context, input RecallMemoryInput) (*RecallMemoryOutput, error) {
	start := time.Now()
	if input.Budget < 0 || input.Budget > valueobjects.MaxRecallBudget {
		return nil, fmt.Errorf("%w: must be between 0 and %d", ErrInvalidRecallBudget, valueobjects.MaxRecallBudget)
	}
	if uc.defaultBudget <= 0 || uc.defaultBudget > valueobjects.MaxRecallBudget {
		return nil, fmt.Errorf("%w: configured default must be between 1 and %d", ErrInvalidRecallBudget, valueobjects.MaxRecallBudget)
	}

	uc.cleanupSessionCache()
	if uc.sessionCacheStore != nil {
		if err := uc.sessionCacheStore.PurgeExpired(ctx, time.Now()); err != nil && uc.logger != nil {
			uc.logger.Warn("failed to purge persistent session cache", "error", err)
		}
	}

	budget := input.Budget
	if budget == 0 {
		budget = uc.defaultBudget
	}
	asOf := time.Now()
	if input.At != nil {
		asOf = input.At.UTC()
	}
	intent := ClassifyQueryIntent(input.Query)

	// Dynamic semantic budget adjustment based on query complexity
	queryTokens := len(strings.Fields(input.Query))
	if queryTokens < 5 {
		budget = int(float64(budget) * 0.8)
	}
	if budget < minEffectiveRecallBudget {
		budget = minEffectiveRecallBudget
	}

	// 1. Get query embedding with cache
	queryVec, err := uc.getQueryEmbedding(ctx, input.Query)
	if err != nil {
		return nil, fmt.Errorf("embedding failed: %w", err)
	}

	// 2. Vector search (dense) and lexical search in parallel
	var denseCandidates, lexicalCandidates, generalCandidates []*entities.Candidate
	g, gctx := errgroup.WithContext(ctx)

	g.Go(func() error {
		var err error
		denseCandidates, err = uc.vectorStore.Search(gctx, queryVec, uc.maxCandidates, input.Wing, input.Room)
		if err != nil {
			return fmt.Errorf("vector search failed: %w", err)
		}
		return nil
	})

	if uc.enableFTS5 {
		g.Go(func() error {
			lexicalCandidates, err = uc.vectorStore.SearchLexical(gctx, input.Query, uc.fts5Limit, input.Wing, input.Room)
			if err != nil {
				if uc.logger != nil {
					uc.logger.Warn("FTS5 lexical search failed, continuing without lexical candidates", "error", err)
				}
				lexicalCandidates = nil
			}
			return nil // Don't propagate lexical errors
		})
	}
	if input.Kind == nil {
		g.Go(func() error {
			generalWing := "general"
			var searchErr error
			generalCandidates, searchErr = uc.vectorStore.Search(gctx, queryVec, uc.maxCandidates, &generalWing, input.Room)
			if searchErr != nil {
				if uc.logger != nil {
					uc.logger.Warn("user preference vector search failed", "error", searchErr)
				}
				generalCandidates = nil
				return nil
			}
			if uc.enableFTS5 {
				lexical, searchErr := uc.vectorStore.SearchLexical(gctx, input.Query, uc.fts5Limit, &generalWing, input.Room)
				if searchErr != nil {
					if uc.logger != nil {
						uc.logger.Warn("user preference lexical search failed", "error", searchErr)
					}
				} else if len(lexical) > 0 {
					generalCandidates = reciprocalRankFusion(generalCandidates, lexical, uc.rrfK)
				} else {
					for _, candidate := range generalCandidates {
						if candidate != nil {
							addRetrievalSource(candidate, "dense")
						}
					}
				}
			} else {
				for _, candidate := range generalCandidates {
					if candidate != nil {
						addRetrievalSource(candidate, "dense")
					}
				}
			}
			generalCandidates = filterUserIdentityCandidates(generalCandidates)
			return nil
		})
	}

	if err := g.Wait(); err != nil {
		return nil, err
	}

	// Diagnostic snapshots are taken only after the parallel searches joined,
	// never inside the goroutines, and never when tracing is disabled.
	var diagnostics *RecallPoolDiagnostics
	if input.TracePools {
		diagnostics = &RecallPoolDiagnostics{
			DenseIDs:   recallPoolIDs(denseCandidates),
			LexicalIDs: recallPoolIDs(lexicalCandidates),
		}
	}

	// 2b. RRF fusion
	candidates := denseCandidates
	if uc.enableFTS5 && len(lexicalCandidates) > 0 {
		candidates = reciprocalRankFusion(denseCandidates, lexicalCandidates, uc.rrfK)
	} else {
		for _, candidate := range denseCandidates {
			addRetrievalSource(candidate, "dense")
		}
	}
	if hydrator, ok := uc.vectorStore.(ports.CausalCandidateHydrator); ok {
		causalCandidates, causalErr := expandCausalCandidates(ctx, uc.causalGraph, hydrator, candidates, intent)
		if causalErr != nil {
			if uc.logger != nil {
				uc.logger.Warn("causal recall expansion failed; continuing with direct results", "error", causalErr)
			}
		} else {
			for _, candidate := range causalCandidates {
				addRetrievalSource(candidate, "causal")
			}
			candidates = append(candidates, causalCandidates...)
		}
	}
	if diagnostics != nil {
		diagnostics.FusedIDs = recallPoolIDs(candidates)
	}
	candidates = excludeCandidates(candidates, input.ExcludeMemoryIDs)
	// Historical or scheduled facts are kept in storage, but never consume the
	// current context budget outside their declared validity interval.
	candidates = filterCandidatesValidAt(candidates, asOf)
	candidates = filterCandidatesByKind(candidates, input.Kind)

	// Score and apply semantic filtering before clustering. Representatives must
	// be selected using the actual query score, not an unscored density proxy.
	tagBoostIDs := uc.getTagBoostIDs(ctx, input.Query)
	applyNeedMatch(candidates, intent)
	scored := uc.scoreCandidatesAt(candidates, queryVec, tagBoostIDs, asOf)
	if uc.searchTimeClusteringEnabled {
		scored = selectClusterRepresentatives(clusterCandidates(scored, uc.searchTimeClusteringThreshold))
	}
	if diagnostics != nil {
		diagnostics.ScoredIDs = recallPoolIDs(scored)
	}
	pruned := uc.pruneCandidatesWithOptions(scored, input.IncludeLowConfidence)
	// Snapshot the state at the confidence filter. If a fallback rebuilds the
	// list, it is replaced below by the final input given to the allocator.
	var prunedAtFilter []string
	if diagnostics != nil {
		prunedAtFilter = recallPoolIDs(pruned)
	}
	fallbackUsed := false

	// 4b. Broad fallback search for cross-language or sparse queries
	if len(pruned) < 3 {
		broadCandidates, err := uc.vectorStore.Search(ctx, queryVec, uc.maxCandidates*3, input.Wing, input.Room)
		if err == nil {
			fallbackUsed = true
			for _, candidate := range broadCandidates {
				addRetrievalSource(candidate, "dense")
			}
			broadCandidates = excludeCandidates(broadCandidates, input.ExcludeMemoryIDs)
			broadCandidates = filterCandidatesValidAt(broadCandidates, asOf)
			broadCandidates = filterCandidatesByKind(broadCandidates, input.Kind)
			applyNeedMatch(broadCandidates, intent)
			broadCandidates = uc.scoreCandidatesAt(broadCandidates, queryVec, tagBoostIDs, asOf)
			if uc.searchTimeClusteringEnabled {
				broadCandidates = selectClusterRepresentatives(clusterCandidates(broadCandidates, uc.searchTimeClusteringThreshold))
			}
			broadPruned := uc.pruneCandidatesWithOptions(broadCandidates, input.IncludeLowConfidence)
			seen := make(map[uuid.UUID]bool)
			for _, c := range pruned {
				seen[c.ID()] = true
			}
			for _, c := range broadPruned {
				if !seen[c.ID()] {
					pruned = append(pruned, c)
					seen[c.ID()] = true
				}
			}
		}
	}

	// 4c. Fallback wings if primary wing yielded nothing useful
	if len(pruned) == 0 && len(input.FallbackWings) > 0 {
		seen := make(map[uuid.UUID]bool)
		for _, c := range pruned {
			seen[c.ID()] = true
		}
		for _, fw := range input.FallbackWings {
			if len(pruned) > 0 {
				break
			}
			fbWing := fw
			fbCandidates, err := uc.vectorStore.Search(ctx, queryVec, uc.maxCandidates, &fbWing, input.Room)
			if err != nil {
				continue
			}
			fallbackUsed = true
			for _, candidate := range fbCandidates {
				addRetrievalSource(candidate, "dense")
			}
			fbCandidates = excludeCandidates(fbCandidates, input.ExcludeMemoryIDs)
			fbCandidates = filterCandidatesValidAt(fbCandidates, asOf)
			fbCandidates = filterCandidatesByKind(fbCandidates, input.Kind)
			applyNeedMatch(fbCandidates, intent)
			fbCandidates = uc.scoreCandidatesAt(fbCandidates, queryVec, tagBoostIDs, asOf)
			if uc.searchTimeClusteringEnabled {
				fbCandidates = selectClusterRepresentatives(clusterCandidates(fbCandidates, uc.searchTimeClusteringThreshold))
			}
			fbPruned := uc.pruneCandidatesWithOptions(fbCandidates, input.IncludeLowConfidence)
			for _, c := range fbPruned {
				if !seen[c.ID()] {
					pruned = append(pruned, c)
					seen[c.ID()] = true
				}
			}
		}
	}

	// 5. Heuristic reranking on top-k candidates
	if uc.rerankerEnabled && len(pruned) > 0 {
		pruned = uc.applyReranker(ctx, input.Query, pruned)
	}

	// Reserve one fifth of the effective budget for user preferences and
	// identity facts in the shared general wing. The rest of selection still
	// uses the same marginal scoring and can reclaim unused reserved budget.
	var preferenceSelected []*valueobjects.SelectedMemory
	var preferenceSeeds []*entities.Candidate
	if len(generalCandidates) > 0 {
		generalCandidates = excludeCandidates(generalCandidates, input.ExcludeMemoryIDs)
		generalCandidates = filterCandidatesValidAt(generalCandidates, asOf)
		applyNeedMatch(generalCandidates, intent)
		generalCandidates = uc.scoreCandidatesAt(generalCandidates, queryVec, tagBoostIDs, asOf)
		preferenceCandidates := uc.pruneCandidatesWithOptions(generalCandidates, input.IncludeLowConfidence)
		if uc.rerankerEnabled && len(preferenceCandidates) > 0 {
			preferenceCandidates = uc.applyReranker(ctx, input.Query, preferenceCandidates)
		}
		preferenceBudget := int(math.Ceil(float64(budget) * userIdentityBudgetShare))
		preferenceSelected = uc.selectGreedy(ctx, preferenceCandidates, preferenceBudget, input.SessionID)
		selectedPreferenceIDs := make([]uuid.UUID, 0, len(preferenceSelected))
		for _, selected := range preferenceSelected {
			selectedPreferenceIDs = append(selectedPreferenceIDs, selected.CandidateID)
		}
		for _, candidate := range preferenceCandidates {
			for _, id := range selectedPreferenceIDs {
				if candidate.ID() == id {
					preferenceSeeds = append(preferenceSeeds, candidate)
					break
				}
			}
		}
		pruned = excludeCandidates(pruned, selectedPreferenceIDs)
	}

	// Diagnostic-only view of the allocator input. On the normal path this is
	// the state right after pruning; on a fallback path the list was rebuilt,
	// so use its final state rather than a misleading intermediate snapshot.
	if diagnostics != nil {
		if fallbackUsed {
			diagnostics.PrunedIDs = recallPoolIDs(pruned)
		} else {
			diagnostics.PrunedIDs = prunedAtFilter
		}
	}

	// 6. Greedy selection starts with the reserved memories so cross-wing overlap,
	// causal links, and the single hard budget still apply across the full result.
	causalCandidatesForScoring := append(append([]*entities.Candidate(nil), pruned...), generalCandidates...)
	causalRelations, relationErr := uc.readCausalRelations(ctx, causalCandidatesForScoring)
	if relationErr != nil && uc.logger != nil {
		uc.logger.Warn("batch causal relation read failed; continuing without causal scoring", "error", relationErr)
	}
	relevanceSelected, relevanceCandidates := uc.relevanceSeeds(pruned, budget)
	seeds := append(append([]*valueobjects.SelectedMemory(nil), relevanceSelected...), preferenceSelected...)
	seedCandidates := append(append([]*entities.Candidate(nil), relevanceCandidates...), preferenceSeeds...)
	selected := uc.selectGreedyWithSeedForIntent(ctx, pruned, budget, input.SessionID, seeds, seedCandidates, causalRelations, intent)
	uc.rescoreSelectedSeeds(selected, seeds, pruned)
	// The allocator inserts by marginal score per token. Callers consume the
	// result as a ranked list, so expose the final relevance order instead of
	// the allocation order.
	sortSelectedMemoriesByScore(selected)

	selected = filterSelectedMemories(selected, input.MinScore, input.MinChars)

	totalTokens := 0
	for _, s := range selected {
		totalTokens += s.TokenCost
	}

	budgetUsed := float64(0)
	if budget > 0 {
		budgetUsed = float64(totalTokens) / float64(budget) * 100
	}

	// Record metrics if collector is available
	if uc.metricsCollector != nil {
		uc.metricsCollector.RecordRecall(time.Since(start))
		uc.metricsCollector.RecordRecallResult(len(selected), budgetUsed)
	}

	if uc.logger != nil {
		var topScore, topRelevance, topDensity, topConfidence float64
		hasTop := false
		for _, candidate := range scored {
			if candidate == nil {
				continue
			}
			if !hasTop || candidate.Score > topScore {
				hasTop = true
				topScore = candidate.Score
				topRelevance = candidate.Relevance
				topDensity = candidate.Density
				topConfidence = candidate.ExtractionConfidence
			}
		}
		uc.logger.Info("Recall completed",
			"query_tokens", queryTokens,
			"budget", budget,
			"dense_candidates", len(denseCandidates),
			"lexical_candidates", len(lexicalCandidates),
			"scored_candidates", len(scored),
			"top_score", topScore,
			"top_relevance", topRelevance,
			"top_density", topDensity,
			"top_extraction_confidence", topConfidence,
			"candidates", len(pruned),
			"selected", len(selected),
			"total_tokens", totalTokens,
			"duration_ms", time.Since(start).Milliseconds(),
		)
	}

	// Update session cache for multi-turn memory injection
	if input.SessionID != nil && *input.SessionID != "" {
		uc.sessionCacheMu.Lock()
		if uc.sessionCache == nil {
			uc.sessionCache = make(map[string]sessionCacheEntry)
		}
		entry := uc.sessionCache[*input.SessionID]
		existing := entry.ids
		for _, sel := range selected {
			found := false
			for _, id := range existing {
				if id == sel.CandidateID {
					found = true
					break
				}
			}
			if !found {
				existing = append(existing, sel.CandidateID)
			}
		}
		if len(existing) > 20 {
			existing = existing[len(existing)-20:]
		}
		expires := uc.sessionCacheExpiry()
		uc.sessionCache[*input.SessionID] = sessionCacheEntry{ids: existing, expires: expires}
		uc.sessionCacheMu.Unlock()
		if uc.sessionCacheStore != nil {
			if err := uc.sessionCacheStore.Save(ctx, *input.SessionID, existing, expires); err != nil && uc.logger != nil {
				uc.logger.Warn("failed to persist session cache", "error", err, "session_id", *input.SessionID)
			}
		}
	}

	output := &RecallMemoryOutput{
		Memories:    selected,
		TotalTokens: totalTokens,
		BudgetUnit:  "estimated_tokens",
		BudgetUsed:  budgetUsed,
	}
	if diagnostics != nil {
		diagnostics.SelectedIDs = recallSelectedPoolIDs(selected)
		diagnostics.FallbackUsed = fallbackUsed
		output.PoolDiagnostics = diagnostics
	}
	return output, nil
}

// filterSelectedMemories applies the optional absolute score and rendered-size
// floors without changing the ranking or budget allocation. Zero values disable
// the corresponding guard and preserve the historical behavior.
func filterSelectedMemories(selected []*valueobjects.SelectedMemory, minScore float64, minChars int) []*valueobjects.SelectedMemory {
	filtered := make([]*valueobjects.SelectedMemory, 0, len(selected))
	for _, memory := range selected {
		if memory == nil {
			continue
		}
		if minScore > 0 && memory.Confidence < minScore {
			continue
		}
		if minChars > 0 && utf8.RuneCountInString(memory.Rendered) < minChars {
			continue
		}
		filtered = append(filtered, memory)
	}
	return filtered
}

// relevanceSlotBudgetShare is the part of the budget reserved for the
// highest-scoring candidates whose verbatim rendering fits that share. The
// greedy packer otherwise favors short memories; longer ones stay in the
// general pool and can still use the full budget.
const relevanceSlotBudgetShare = 0.15

// rescoreSelectedSeeds recomputes the confidence of pre-selected seeds against
// the complete result. The greedy loop scores only its remaining candidates;
// without this pass a seed would keep its base score while every other memory
// carries a score adjusted for overlap, session and diversity.
func (uc *RecallMemory) rescoreSelectedSeeds(selected []*valueobjects.SelectedMemory, seeds []*valueobjects.SelectedMemory, candidates []*entities.Candidate) {
	seedIDs := make(map[uuid.UUID]bool, len(seeds))
	for _, seed := range seeds {
		if seed != nil {
			seedIDs[seed.CandidateID] = true
		}
	}
	if len(seedIDs) == 0 {
		return
	}
	byID := make(map[uuid.UUID]*entities.Candidate, len(candidates))
	for _, candidate := range candidates {
		if candidate != nil && candidate.Memory != nil {
			byID[candidate.ID()] = candidate
		}
	}
	coveredSubjects := make(map[string]bool)
	for _, memory := range selected {
		if candidate := byID[memory.CandidateID]; candidate != nil && candidate.Memory != nil {
			for _, subject := range candidate.Memory.Subjects {
				coveredSubjects[strings.ToLower(subject)] = true
			}
		}
	}
	for _, memory := range selected {
		if !seedIDs[memory.CandidateID] {
			continue
		}
		candidate := byID[memory.CandidateID]
		if candidate == nil {
			continue
		}
		maxOverlap := 0.0
		sessionBoost := 1.0
		for _, other := range selected {
			if other.CandidateID == memory.CandidateID {
				continue
			}
			otherCandidate := byID[other.CandidateID]
			if otherCandidate == nil {
				continue
			}
			if overlap := util.CosineSimilarity(candidate.Embedding, otherCandidate.Embedding); overlap > maxOverlap {
				maxOverlap = overlap
			}
			if otherCandidate.Verbatim != nil && candidate.Verbatim != nil &&
				math.Abs(candidate.Verbatim.CreatedAt.Sub(otherCandidate.Verbatim.CreatedAt).Seconds()) < float64(uc.sessionWindowSeconds) {
				sessionBoost = math.Min(1.0+uc.sessionBoostBeta, uc.sessionBoostMax)
			}
		}
		candidate.MaxOverlap = maxOverlap
		candidate.CausalPenalty = 1
		candidate.SessionBoost = sessionBoost
		diversityBoost := 1.0
		if candidate.Memory != nil && len(candidate.Memory.Subjects) > 0 {
			newSubjects := 0
			for _, subject := range candidate.Memory.Subjects {
				if !coveredSubjects[strings.ToLower(subject)] {
					newSubjects++
				}
			}
			diversityBoost += uc.diversityBoostAlpha * float64(newSubjects) / float64(len(candidate.Memory.Subjects))
		}
		memory.Confidence = recallCandidateScore(candidate, uc.benchmarkAblation, uc.sessionMemoryBoost, false, diversityBoost)
	}
}

// relevanceSeeds picks the highest-scoring candidates that fit a reserved
// share of the budget. They are handed to the allocator as pre-selected seeds
// so a long, highly relevant memory cannot be crowded out by short ones.
func (uc *RecallMemory) relevanceSeeds(candidates []*entities.Candidate, budget int) ([]*valueobjects.SelectedMemory, []*entities.Candidate) {
	reserve := int(math.Ceil(float64(budget) * relevanceSlotBudgetShare))
	if reserve <= 0 || len(candidates) == 0 {
		return nil, nil
	}
	ranked := append([]*entities.Candidate(nil), candidates...)
	sort.SliceStable(ranked, func(i, j int) bool {
		if ranked[i].Score == ranked[j].Score {
			return ranked[i].ID().String() < ranked[j].ID().String()
		}
		return ranked[i].Score > ranked[j].Score
	})

	var selected []*valueobjects.SelectedMemory
	var seedCandidates []*entities.Candidate
	remaining := reserve
	for _, candidate := range ranked {
		if candidate == nil || candidate.Memory == nil || candidate.Verbatim == nil {
			continue
		}
		mode, rendered, cost, fits := uc.fitRenderedMode(candidate, valueobjects.ModeVerbatim, remaining)
		if !fits || cost <= 0 || mode != valueobjects.ModeVerbatim {
			// A seed locked into a shorter rendering could never be upgraded
			// back to verbatim once removed from the greedy pool.
			continue
		}
		selected = append(selected, valueobjects.NewSelectedMemory(candidate.ID(), candidate.Verbatim.ID, mode, cost, rendered, candidate.Score).WithSources(candidate.RetrievalSources))
		seedCandidates = append(seedCandidates, candidate)
		remaining -= cost
		if remaining <= 0 {
			break
		}
	}
	return selected, seedCandidates
}

// sortSelectedMemoriesByScore ranks the selected set by the final candidate
// score. The allocator's gain-per-token order is an optimal packing order, not
// a relevance ranking, and would otherwise leak into the public API result.
func sortSelectedMemoriesByScore(selected []*valueobjects.SelectedMemory) {
	sort.SliceStable(selected, func(i, j int) bool {
		if selected[i].Confidence == selected[j].Confidence {
			return selected[i].CandidateID.String() < selected[j].CandidateID.String()
		}
		return selected[i].Confidence > selected[j].Confidence
	})
}

func excludeCandidates(candidates []*entities.Candidate, excluded []uuid.UUID) []*entities.Candidate {
	if len(excluded) == 0 {
		return candidates
	}
	ids := make(map[uuid.UUID]struct{}, len(excluded))
	for _, id := range excluded {
		ids[id] = struct{}{}
	}
	filtered := make([]*entities.Candidate, 0, len(candidates))
	for _, candidate := range candidates {
		if candidate == nil || candidate.Memory == nil {
			continue
		}
		if _, skip := ids[candidate.ID()]; !skip {
			filtered = append(filtered, candidate)
		}
	}
	return filtered
}

func filterUserIdentityCandidates(candidates []*entities.Candidate) []*entities.Candidate {
	filtered := make([]*entities.Candidate, 0, len(candidates))
	for _, candidate := range candidates {
		if candidate == nil || candidate.Verbatim == nil {
			continue
		}
		if candidate.Verbatim.Kind == valueobjects.KindUser || candidate.Verbatim.Kind == valueobjects.KindIdentity {
			filtered = append(filtered, candidate)
		}
	}
	return filtered
}

func filterCandidatesValidAt(candidates []*entities.Candidate, at time.Time) []*entities.Candidate {
	var valid []*entities.Candidate
	for _, candidate := range candidates {
		if candidate != nil && candidate.Memory != nil && candidate.Verbatim != nil && candidate.Verbatim.IsValidAt(at) {
			valid = append(valid, candidate)
		}
	}
	return valid
}

func filterCandidatesByKind(candidates []*entities.Candidate, kind *valueobjects.MemoryKind) []*entities.Candidate {
	if kind == nil {
		return candidates
	}
	var filtered []*entities.Candidate
	for _, candidate := range candidates {
		if candidate != nil && candidate.Memory != nil && candidate.Verbatim != nil && candidate.Verbatim.Kind == *kind {
			filtered = append(filtered, candidate)
		}
	}
	return filtered
}

func (uc *RecallMemory) getQueryEmbedding(ctx context.Context, query string) ([]float32, error) {
	// Check cache
	if vec, ok := uc.cache.get(query); ok {
		return vec, nil
	}

	var vec []float32
	var err error

	if uc.queryExpansionEnabled && uc.queryExpansionNumVariants > 0 {
		variants := expandQueryWithIntent(query, uc.queryExpansionNumVariants, ClassifyQueryIntent(query))
		if len(variants) == 1 {
			vec, err = ports.EncodeQuery(ctx, uc.embedder, variants[0])
		} else {
			// Keep the caller's wording dominant: the original query carries the
			// question intent (when/where/who) that keyword variants can drop.
			weights := make([]float64, len(variants))
			weights[0] = 0.6
			otherWeight := 0.4 / float64(len(variants)-1)
			for i := 1; i < len(variants); i++ {
				weights[i] = otherWeight
			}
			dim := -1
			var sum []float64
			weightSum := 0.0
			for i, v := range variants {
				ev, eErr := ports.EncodeQuery(ctx, uc.embedder, v)
				if eErr != nil {
					continue
				}
				if dim == -1 {
					dim = len(ev)
					sum = make([]float64, dim)
				}
				if len(ev) != dim {
					continue
				}
				weightSum += weights[i]
				for j := range ev {
					sum[j] += weights[i] * float64(ev[j])
				}
			}
			if sum != nil && weightSum > 0 {
				vec = make([]float32, dim)
				for i := range sum {
					vec[i] = float32(sum[i] / weightSum)
				}
			}
		}
	} else {
		vec, err = ports.EncodeQuery(ctx, uc.embedder, query)
	}

	if err != nil {
		return nil, err
	}
	if vec == nil {
		return nil, fmt.Errorf("failed to generate query embedding")
	}

	uc.cache.set(query, vec)
	return vec, nil
}

func (uc *RecallMemory) getTagBoostIDs(ctx context.Context, query string) map[uuid.UUID]bool {
	if uc.tagRepo == nil {
		return nil
	}
	clean := punctuationRe.ReplaceAllString(query, " ")
	words := strings.Fields(clean)
	var tags []string
	for _, w := range words {
		lw := strings.ToLower(w)
		if len(lw) >= 4 && !stopWords[lw] {
			tags = append(tags, lw)
		}
	}
	if len(tags) == 0 {
		return nil
	}
	ids, err := uc.tagRepo.GetVerbatimsByTags(ctx, tags, uc.maxCandidates*2)
	if err != nil {
		return nil
	}
	set := make(map[uuid.UUID]bool, len(ids))
	for _, id := range ids {
		set[id] = true
	}
	return set
}

func (uc *RecallMemory) scoreCandidates(candidates []*entities.Candidate, queryVec []float32, tagBoostIDs map[uuid.UUID]bool) []*entities.Candidate {
	return uc.scoreCandidatesAt(candidates, queryVec, tagBoostIDs, time.Now())
}

func (uc *RecallMemory) scoreCandidatesAt(candidates []*entities.Candidate, queryVec []float32, tagBoostIDs map[uuid.UUID]bool, at time.Time) []*entities.Candidate {
	now := at
	for _, c := range candidates {
		c.LifecycleFactor = 1
		if c.Verbatim != nil {
			switch c.Verbatim.LifecycleState {
			case entities.LifecycleContested:
				c.LifecycleFactor = 0.65
			case "", entities.LifecycleActive:
				c.LifecycleFactor = 1
			default:
				c.LifecycleFactor = 0
			}
		}
		c.BeliefCalibration = 1
		if uc.beliefCalibration != nil && c.Verbatim != nil {
			c.BeliefCalibration = clampBeliefCalibration(uc.beliefCalibration(c.Verbatim.ID))
		}
		// Legacy fingerprints have no quality metadata; preserve their score
		// while newer extractions opt into calibrated confidence.
		c.ExtractionConfidence = 1
		if c.Memory != nil {
			if raw, ok := c.Memory.Data.Custom["extraction_confidence"].(float64); ok {
				c.ExtractionConfidence = clampRecallScore(raw)
			}
			if raw, ok := c.Memory.Data.Custom["extraction_confidence"].(json.Number); ok {
				if value, err := raw.Float64(); err == nil {
					c.ExtractionConfidence = clampRecallScore(value)
				}
			}
		}
		c.ValidationFreshness = 1
		if c.Memory != nil && c.Memory.Data.ValidatedBy != "" {
			ageDays := now.Sub(c.Verbatim.CreatedAt).Hours() / 24
			if ageDays > 0 {
				c.ValidationFreshness = clampRecallScore(math.Exp(-ageDays / 90))
			}
		}
		// ρ: semantic relevance [0,1]
		c.Relevance = util.CosineSimilarity(c.Embedding, queryVec)
		// Normalize from [-1,1] to [0,1] only if needed
		// If vectors are pre-normalized (L2), similarity is already in [0,1]
		if c.Relevance < 0 {
			c.Relevance = (1 + c.Relevance) / 2 // [-1,0) → [0,0.5)
		}

		// Tag boost (small additive boost for lexical alignment)
		if tagBoostIDs != nil && c.Verbatim != nil && tagBoostIDs[c.Verbatim.ID] {
			c.Relevance += 0.05
			if c.Relevance > 1.0 {
				c.Relevance = 1.0
			}
		}

		// δ_sig: density with sigmoid. A known FactCount of zero and an
		// unknown or indeterminable density (no extracted facts, or no token
		// count to normalise the ratio by) are treated the same: neither is
		// evidence that the memory is denser or sparser than average, so both
		// get the model's neutral value — the sigmoid evaluated at its
		// midpoint μ, i.e. 0.5 — instead of 1.0, which ranked fact-free
		// memories above nearly every real density (with the default K=2,
		// μ=0.3, real conversational densities stay below ~0.73).
		c.Density = uc.densityAt(uc.densitySigmoidMu)
		if c.Verbatim.TokenCount > 0 && c.Memory.FactCount > 0 {
			rawDensity := float64(c.Memory.FactCount) / math.Sqrt(float64(c.Verbatim.TokenCount))
			c.Density = uc.densityAt(rawDensity)
		}

		// η: recency
		ageDays := now.Sub(c.Verbatim.CreatedAt).Hours() / 24
		if ageDays < 0 {
			ageDays = 0
		}
		lambda := uc.decayRates[string(c.Memory.Type)]
		if lambda <= 0 {
			lambda = c.Memory.Type.DecayRate()
		}
		c.Recency = math.Exp(-lambda * ageDays)
		c.Recency = clampRecallScore(c.Recency)

		// Initial score (without overlap/causal/session)
		c.Score = recallCandidateBaseScore(c, uc.benchmarkAblation)
	}

	return candidates
}

// densityAt evaluates the density sigmoid at a facts-per-√tokens ratio.
// The neutral input of the model is the sigmoid midpoint μ: Density(μ) = 0.5.
func (uc *RecallMemory) densityAt(rawDensity float64) float64 {
	return 1.0 / (1.0 + math.Exp(-uc.densitySigmoidK*(rawDensity-uc.densitySigmoidMu)))
}

func causalRelationFactor(relation valueobjects.RelationType, alpha float64) float64 {
	alpha = clampRecallScore(alpha)
	switch relation {
	case valueobjects.RelBecause, valueobjects.RelResolves:
		return 1 + alpha
	case valueobjects.RelUpdates:
		return 1 + alpha*0.5
	case valueobjects.RelContradicts:
		return 1 // keep both memories so the conflict is explicit
	default:
		return 1 + alpha*0.25
	}
}

func recallCandidateBaseScore(candidate *entities.Candidate, ablation string) float64 {
	if candidate == nil {
		return 0
	}
	relevance := ablatedFactor(candidate.Relevance, "relevance", ablation)
	density := ablatedFactor(candidate.Density, "density", ablation)
	recency := ablatedFactor(candidate.Recency, "recency", ablation)
	extractionConfidence := candidate.ExtractionConfidence
	validationFreshness := candidate.ValidationFreshness
	if ablation == "quality" {
		extractionConfidence = 1
		validationFreshness = 1
	}
	// Soft-bound the heuristic extraction confidence (recall precision
	// analysis §3 K1/§5.2): the heuristic ∈ [0.35, 0.95] used to multiply
	// the score raw, so an entity-poor proof turn (0.35) was penalized
	// ~×2.7 against a rich one (0.95) on this factor alone — enough to
	// eject a relevant proof from the top-5 on a weak extraction alone.
	// Remapping to 0.5+0.5·confidence keeps the ordering signal but caps
	// the spread at ×2; a "quality" ablation still neutralizes the factor
	// (0.5+0.5·1 = 1). The other multiplicative factors are untouched.
	extractionConfidence = 0.5 + 0.5*extractionConfidence
	beliefCalibration := ablatedFactor(candidate.BeliefCalibration, "belief", ablation)
	needMatch := ablatedFactor(candidate.NeedMatchFactor, "need", ablation)
	if needMatch <= 0 {
		needMatch = 1
	}
	return clampRecallScore(relevance * density * recency * extractionConfidence * validationFreshness * candidate.LifecycleFactor * beliefCalibration * needMatch)
}

func recallCandidateScore(candidate *entities.Candidate, ablation string, sessionMemoryBoost float64, isSessionMemory bool, diversityBoost float64) float64 {
	if candidate == nil {
		return 0
	}
	score := recallCandidateBaseScore(candidate, ablation)
	overlapFactor := 1 - candidate.MaxOverlap
	if ablation == "overlap" {
		overlapFactor = 1
	}
	causalFactor := ablatedFactor(candidate.CausalPenalty, "causal", ablation)
	sessionFactor := ablatedFactor(candidate.SessionBoost, "session", ablation)
	if ablation == "session" {
		sessionMemoryBoost = 1
	}
	if isSessionMemory && sessionMemoryBoost > 0 {
		score *= sessionMemoryBoost
	}
	if ablation == "diversity" {
		diversityBoost = 1
	}
	return clampRecallScore(score * overlapFactor * causalFactor * sessionFactor * diversityBoost)
}

func ablatedFactor(value float64, factor, ablation string) float64 {
	if ablation == factor {
		return 1
	}
	return value
}

func clampRecallScore(value float64) float64 {
	return math.Max(0, math.Min(1, value))
}

func clampBeliefCalibration(value float64) float64 {
	if value < 0.75 {
		return 0.75
	}
	if value > 1.2 {
		return 1.2
	}
	return value
}

func percentile(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	if len(sorted) == 1 {
		return sorted[0]
	}
	idx := p / 100.0 * float64(len(sorted)-1)
	lower := int(math.Floor(idx))
	upper := int(math.Ceil(idx))
	if lower == upper {
		return sorted[lower]
	}
	weight := idx - float64(lower)
	return sorted[lower]*(1-weight) + sorted[upper]*weight
}

func adaptiveThresholdMeanStddev(scores []float64) float64 {
	if len(scores) < 3 {
		return 0.3
	}
	var sum float64
	for _, s := range scores {
		sum += s
	}
	mean := sum / float64(len(scores))

	var variance float64
	for _, s := range scores {
		diff := s - mean
		variance += diff * diff
	}
	stddev := math.Sqrt(variance / float64(len(scores)))

	return mean - stddev
}

func adaptiveThresholdIQR(scores []float64) float64 {
	if len(scores) < 3 {
		return 0.3
	}
	sorted := make([]float64, len(scores))
	copy(sorted, scores)
	sort.Float64s(sorted)

	// Use the first quartile as the threshold.
	// This is more aggressive than q1 - 1.5*iqr and better handles small datasets.
	q1 := percentile(sorted, 25)
	return q1
}

// iqrMinWidth is the minimum IQR width (Q3−Q1) for an extraction-confidence
// distribution to count as discriminative (recall precision analysis §3
// K2/§5.2): below it the quartile cut ejects ~25% of the pool by
// construction while the signal ranks nothing.
const iqrMinWidth = 0.10

// iqrSpread returns the interquartile range Q3−Q1 of the scores and whether
// the sample is large enough for a quartile-based cut to be meaningful.
func iqrSpread(scores []float64) (float64, bool) {
	if len(scores) < 3 {
		return 0, false // IQR undefined; the fixed 0.3 fallback still applies
	}
	sorted := make([]float64, len(scores))
	copy(sorted, scores)
	sort.Float64s(sorted)
	return percentile(sorted, 75) - percentile(sorted, 25), true
}

func adaptiveThresholdElbow(scores []float64) float64 {
	if len(scores) < 3 {
		return 0.3
	}
	sorted := make([]float64, len(scores))
	copy(sorted, scores)
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i] > sorted[j]
	})

	// Compute discrete derivatives
	derivatives := make([]float64, len(sorted)-1)
	for i := 0; i < len(sorted)-1; i++ {
		derivatives[i] = sorted[i] - sorted[i+1]
	}

	var dSum float64
	for _, d := range derivatives {
		dSum += d
	}
	dMean := dSum / float64(len(derivatives))

	var dVar float64
	for _, d := range derivatives {
		dVar += (d - dMean) * (d - dMean)
	}
	dStd := math.Sqrt(dVar / float64(len(derivatives)))

	cutoff := dMean + dStd
	for i, d := range derivatives {
		if d > cutoff {
			return sorted[i+1]
		}
	}
	return sorted[len(sorted)-1]
}

// adaptiveThreshold computes a dynamic threshold based on score distribution.
func (uc *RecallMemory) adaptiveThreshold(scores []float64) float64 {
	var threshold float64
	switch uc.thresholdMethod {
	case thresholdMethodIQR:
		threshold = adaptiveThresholdIQR(scores)
	case "elbow":
		threshold = adaptiveThresholdElbow(scores)
	default:
		threshold = adaptiveThresholdMeanStddev(scores)
	}

	if threshold < uc.thresholdFloor {
		threshold = uc.thresholdFloor
	}
	if threshold > uc.thresholdCeiling {
		threshold = uc.thresholdCeiling
	}
	return threshold
}

func (uc *RecallMemory) pruneCandidates(candidates []*entities.Candidate) []*entities.Candidate {
	return uc.pruneCandidatesWithOptions(candidates, false)
}

func (uc *RecallMemory) pruneCandidatesWithOptions(candidates []*entities.Candidate, includeLowConfidence bool) []*entities.Candidate {
	confidenceScores := make([]float64, 0, len(candidates))
	for _, candidate := range candidates {
		if candidate != nil && candidate.Memory != nil && candidate.Verbatim != nil {
			confidenceScores = append(confidenceScores, candidate.ExtractionConfidence)
		}
	}
	threshold := uc.adaptiveThreshold(confidenceScores)
	// A compressed extraction-confidence distribution carries no ranking
	// signal: cutting its first quartile would only discard candidates
	// indiscriminately, so leave the pool untouched in that case. The
	// override bypasses the floor/ceiling clamps, like includeLowConfidence.
	if uc.thresholdMethod == thresholdMethodIQR {
		if width, ok := iqrSpread(confidenceScores); ok && width < iqrMinWidth {
			threshold = 0
		}
	}
	if includeLowConfidence {
		threshold = 0
	}
	pruned := make([]*entities.Candidate, 0, len(candidates))
	for _, c := range candidates {
		if c == nil || c.Memory == nil || c.Verbatim == nil || c.Score <= 0 {
			continue
		}
		if includeLowConfidence || c.ExtractionConfidence >= threshold {
			pruned = append(pruned, c)
		}
	}
	return pruned
}

func (uc *RecallMemory) applyReranker(ctx context.Context, query string, candidates []*entities.Candidate) []*entities.Candidate {
	// Sort by current relevance to pick top-k
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].Relevance == candidates[j].Relevance {
			return candidates[i].ID().String() < candidates[j].ID().String()
		}
		return candidates[i].Relevance > candidates[j].Relevance
	})

	topK := uc.rerankerTopK
	if topK > len(candidates) {
		topK = len(candidates)
	}
	topCandidates := candidates[:topK]

	contents := make([]string, len(topCandidates))
	for i, c := range topCandidates {
		contents[i] = c.Verbatim.Content
	}

	scores, err := uc.reranker.Rerank(ctx, query, contents)
	if err != nil {
		return candidates
	}
	for _, score := range scores {
		if math.IsNaN(score) || math.IsInf(score, 0) {
			return candidates
		}
	}

	// Blend rerank score with semantic relevance
	for i, c := range topCandidates {
		if i < len(scores) {
			c.Relevance = clampRecallScore(0.7*c.Relevance + 0.3*clampRecallScore(scores[i]))
		}
	}

	// Re-sort by blended relevance
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].Relevance == candidates[j].Relevance {
			return candidates[i].ID().String() < candidates[j].ID().String()
		}
		return candidates[i].Relevance > candidates[j].Relevance
	})

	return candidates
}

func (uc *RecallMemory) selectGreedy(ctx context.Context, candidates []*entities.Candidate, budget int, sessionID *string) []*valueobjects.SelectedMemory {
	return uc.selectGreedyWithSeed(ctx, candidates, budget, sessionID, nil, nil)
}

func (uc *RecallMemory) selectGreedyWithSeed(ctx context.Context, candidates []*entities.Candidate, budget int, sessionID *string, seeds []*valueobjects.SelectedMemory, seedCandidates []*entities.Candidate, preloadedRelations ...map[string]valueobjects.RelationType) []*valueobjects.SelectedMemory {
	var relations map[string]valueobjects.RelationType
	if len(preloadedRelations) > 0 {
		relations = preloadedRelations[0]
	}
	return uc.selectGreedyWithSeedForIntent(ctx, candidates, budget, sessionID, seeds, seedCandidates, relations, QueryIntentLexical)
}

func (uc *RecallMemory) selectGreedyWithSeedForIntent(ctx context.Context, candidates []*entities.Candidate, budget int, sessionID *string, seeds []*valueobjects.SelectedMemory, seedCandidates []*entities.Candidate, preloadedRelations map[string]valueobjects.RelationType, intent QueryIntent) []*valueobjects.SelectedMemory {
	selected := append([]*valueobjects.SelectedMemory(nil), seeds...)
	selectedEmbeddings := make([][]float32, len(seeds))
	selectedTimes := make([]time.Time, len(seeds))
	selectedIDs := make(map[uuid.UUID]bool, len(seeds))
	coveredSubjects := make(map[string]bool)
	seedByID := make(map[uuid.UUID]*entities.Candidate, len(seedCandidates))
	for _, candidate := range seedCandidates {
		if candidate != nil {
			seedByID[candidate.ID()] = candidate
		}
	}
	tokensUsed := 0
	for i, memory := range selected {
		if memory == nil {
			continue
		}
		selectedIDs[memory.CandidateID] = true
		tokensUsed += memory.TokenCost
		if candidate := seedByID[memory.CandidateID]; candidate != nil {
			selectedEmbeddings[i] = candidate.Embedding
			if candidate.Verbatim != nil {
				selectedTimes[i] = candidate.Verbatim.CreatedAt
			}
			if candidate.Memory != nil {
				for _, subject := range candidate.Memory.Subjects {
					coveredSubjects[strings.ToLower(subject)] = true
				}
			}
		}
	}

	remaining := make([]*entities.Candidate, 0, len(candidates))
	seenIDs := make(map[uuid.UUID]struct{}, len(candidates))
	for _, candidate := range candidates {
		if candidate == nil || candidate.Memory == nil || candidate.Verbatim == nil || candidate.LifecycleFactor == 0 {
			continue
		}
		if _, exists := seenIDs[candidate.ID()]; exists {
			continue
		}
		if selectedIDs[candidate.ID()] {
			continue
		}
		seenIDs[candidate.ID()] = struct{}{}
		remaining = append(remaining, candidate)
	}
	if budget <= 0 {
		return nil
	}
	if len(remaining) == 0 {
		return selected
	}

	// Retrieve session memory IDs for multi-turn boost.
	var sessionMemoryIDs map[uuid.UUID]bool
	if sessionID != nil && *sessionID != "" {
		if uc.sessionCacheStore != nil {
			if ids, err := uc.sessionCacheStore.Load(ctx, *sessionID, time.Now()); err == nil {
				sessionMemoryIDs = make(map[uuid.UUID]bool, len(ids))
				for _, id := range ids {
					sessionMemoryIDs[id] = true
				}
			}
		}
		uc.sessionCacheMu.RLock()
		if entry, ok := uc.sessionCache[*sessionID]; ok && time.Now().Before(entry.expires) {
			if sessionMemoryIDs == nil {
				sessionMemoryIDs = make(map[uuid.UUID]bool, len(entry.ids))
			}
			for _, id := range entry.ids {
				sessionMemoryIDs[id] = true
			}
		}
		uc.sessionCacheMu.RUnlock()
	}

	// Load causal edges once when the adapter supports batching. An adapter error
	// is best-effort: it disables causal adjustments for this selection pass.
	var causalRelations map[string]valueobjects.RelationType
	_, hasBatchReader := uc.causalGraph.(ports.CausalRelationBatchReader)
	if preloadedRelations != nil {
		causalRelations = preloadedRelations
	} else {
		allCandidates := append(append([]*entities.Candidate(nil), remaining...), seedCandidates...)
		var err error
		causalRelations, err = uc.readCausalRelations(ctx, allCandidates)
		if err != nil && uc.logger != nil {
			uc.logger.Warn("batch causal relation read failed; continuing without causal scoring", "error", err)
		}
	}
	legacyRelationReader, hasLegacyReader := uc.causalGraph.(ports.CausalRelationReader)

	// A pair's overlap is immutable for a fixed set of embeddings. The greedy
	// loop revisits the same pairs on every pop, so memoize them for the life
	// of this recall to avoid one SQL round trip per visit.
	overlapMemo := make(map[string]float64)
	overlapFor := func(candidateID, selectedID uuid.UUID, candidateEmbedding, selectedEmbedding []float32) float64 {
		key := unorderedCandidatePair(candidateID, selectedID)
		if cached, ok := overlapMemo[key]; ok {
			return cached
		}
		var overlap float64
		if uc.overlapCache != nil {
			if cached, ok := uc.overlapCache.Get(ctx, candidateID, selectedID); ok {
				overlap = cached
			} else {
				overlap = util.CosineSimilarity(candidateEmbedding, selectedEmbedding)
				uc.overlapCache.Set(ctx, candidateID, selectedID, overlap)
			}
		} else {
			overlap = util.CosineSimilarity(candidateEmbedding, selectedEmbedding)
		}
		overlapMemo[key] = overlap
		return overlap
	}

	for len(remaining) > 0 && budget-tokensUsed > 0 {
		// Recompute every remaining candidate against the complete current
		// selection before choosing the next marginal result.
		for _, candidate := range remaining {
			maxOverlap := 0.0
			for i, selectedMemory := range selected {
				overlap := overlapFor(candidate.ID(), selectedMemory.CandidateID, candidate.Embedding, selectedEmbeddings[i])
				if overlap > maxOverlap {
					maxOverlap = overlap
				}
			}
			candidate.MaxOverlap = maxOverlap

			causalFactor := 1.0
			for _, selectedMemory := range selected {
				if hasBatchReader {
					candidateToSelected := causalRelations[directedCandidatePair(candidate.ID(), selectedMemory.CandidateID)]
					selectedToCandidate := causalRelations[directedCandidatePair(selectedMemory.CandidateID, candidate.ID())]
					if candidateToSelected == valueobjects.RelContradicts || selectedToCandidate == valueobjects.RelContradicts {
						causalFactor = math.Max(causalFactor, causalRelationFactor(valueobjects.RelContradicts, uc.causalPenaltyAlpha))
					} else if intent.Has(QueryIntentCause) && candidateToSelected != "" {
						causalFactor = math.Max(causalFactor, causalRelationFactor(candidateToSelected, uc.causalPenaltyAlpha))
					} else if (intent.Has(QueryIntentDecision) || intent.Has(QueryIntentObligation)) && selectedToCandidate != "" {
						causalFactor = math.Max(causalFactor, causalRelationFactor(selectedToCandidate, uc.causalPenaltyAlpha))
					} else {
						if candidateToSelected != "" {
							causalFactor = math.Max(causalFactor, causalRelationFactor(candidateToSelected, uc.causalPenaltyAlpha))
						}
						if selectedToCandidate != "" {
							causalFactor = math.Max(causalFactor, causalRelationFactor(selectedToCandidate, uc.causalPenaltyAlpha))
						}
					}
				} else if hasLegacyReader {
					causalFactor = math.Max(causalFactor, legacyCausalRelationFactor(
						ctx, legacyRelationReader, candidate.ID(), selectedMemory.CandidateID, intent, uc.causalPenaltyAlpha,
					))
				}
			}
			candidate.CausalPenalty = causalFactor

			sessionBoost := 1.0
			for _, selectedTime := range selectedTimes {
				if math.Abs(candidate.Verbatim.CreatedAt.Sub(selectedTime).Seconds()) < float64(uc.sessionWindowSeconds) {
					sessionBoost = math.Min(1.0+uc.sessionBoostBeta, uc.sessionBoostMax)
					break
				}
			}
			candidate.SessionBoost = sessionBoost

			diversityBoost := 1.0
			if candidate.Memory != nil && len(candidate.Memory.Subjects) > 0 {
				newSubjects := 0
				for _, subject := range candidate.Memory.Subjects {
					if !coveredSubjects[strings.ToLower(subject)] {
						newSubjects++
					}
				}
				diversityBoost += uc.diversityBoostAlpha * float64(newSubjects) / float64(len(candidate.Memory.Subjects))
			}

			sessionMemoryBoosted := sessionMemoryIDs != nil && sessionMemoryIDs[candidate.ID()]
			candidate.Score = recallCandidateScore(candidate, uc.benchmarkAblation, uc.sessionMemoryBoost, sessionMemoryBoosted, diversityBoost)
		}

		remainingBudget := budget - tokensUsed
		bestIndex := -1
		var mode valueobjects.RenderMode
		var rendered string
		var tokenCost int
		bestGainPerCost := -1.0
		bestConflictIndex := -1
		var conflictMode valueobjects.RenderMode
		var conflictRendered string
		var conflictCost int
		bestConflictGain := -1.0
		for i, candidate := range remaining {
			if selectedIDs[candidate.ID()] {
				continue
			}
			candidateMode, candidateRendered, candidateCost, fits := uc.fitRenderedMode(candidate, valueobjects.ModeVerbatim, remainingBudget)
			if !fits || candidateCost <= 0 {
				continue
			}
			gainPerCost := candidate.Score / float64(candidateCost)
			if gainPerCost > bestGainPerCost || (gainPerCost == bestGainPerCost && (bestIndex < 0 || candidate.ID().String() < remaining[bestIndex].ID().String())) {
				bestIndex = i
				bestGainPerCost = gainPerCost
				mode, rendered, tokenCost = candidateMode, candidateRendered, candidateCost
			}
			isConflictCompanion := false
			for _, selectedMemory := range selected {
				if causalRelations[directedCandidatePair(candidate.ID(), selectedMemory.CandidateID)] == valueobjects.RelContradicts ||
					causalRelations[directedCandidatePair(selectedMemory.CandidateID, candidate.ID())] == valueobjects.RelContradicts {
					isConflictCompanion = true
					break
				}
			}
			if isConflictCompanion && (gainPerCost > bestConflictGain ||
				(gainPerCost == bestConflictGain && (bestConflictIndex < 0 || candidate.ID().String() < remaining[bestConflictIndex].ID().String()))) {
				bestConflictIndex = i
				bestConflictGain = gainPerCost
				conflictMode, conflictRendered, conflictCost = candidateMode, candidateRendered, candidateCost
			}
		}
		if bestConflictIndex >= 0 {
			bestIndex = bestConflictIndex
			mode, rendered, tokenCost = conflictMode, conflictRendered, conflictCost
		}
		if bestIndex < 0 {
			break
		}
		candidate := remaining[bestIndex]
		remaining = append(remaining[:bestIndex], remaining[bestIndex+1:]...)

		selected = append(selected, valueobjects.NewSelectedMemory(candidate.ID(), candidate.Verbatim.ID, mode, tokenCost, rendered, candidate.Score).WithSources(candidate.RetrievalSources))
		selectedEmbeddings = append(selectedEmbeddings, candidate.Embedding)
		selectedIDs[candidate.ID()] = true
		selectedTimes = append(selectedTimes, candidate.Verbatim.CreatedAt)
		for _, subject := range candidate.Memory.Subjects {
			coveredSubjects[strings.ToLower(subject)] = true
		}
		tokensUsed += tokenCost
	}

	return selected
}

func unorderedCandidatePair(first, second uuid.UUID) string {
	left, right := first.String(), second.String()
	if left > right {
		left, right = right, left
	}
	return left + ":" + right
}

func (uc *RecallMemory) calculateTokenCost(c *entities.Candidate, mode valueobjects.RenderMode) int {
	return EstimateBudgetCost(uc.render(c, mode))
}

// fitRenderedMode starts at the preferred representation and tries each shorter
// representation in order. It also accepts ModeCompressed as its starting point
// so callers remain safe if their preferred mode is selected independently.
func (uc *RecallMemory) fitRenderedMode(c *entities.Candidate, preferred valueobjects.RenderMode, budget int) (valueobjects.RenderMode, string, int, bool) {
	var modes []valueobjects.RenderMode
	switch preferred {
	case valueobjects.ModeVerbatim:
		modes = append(modes, valueobjects.ModeVerbatim)
		if c.Verbatim.HasSummary() {
			modes = append(modes, valueobjects.ModeCompressed)
		}
		modes = append(modes, valueobjects.ModeHeader, valueobjects.ModeFingerprint)
	case valueobjects.ModeCompressed:
		if c.Verbatim.HasSummary() {
			modes = append(modes, valueobjects.ModeCompressed)
		}
		modes = append(modes, valueobjects.ModeHeader, valueobjects.ModeFingerprint)
	case valueobjects.ModeFingerprint:
		modes = append(modes, valueobjects.ModeHeader, valueobjects.ModeFingerprint)
	case valueobjects.ModeHeader:
		modes = append(modes, valueobjects.ModeHeader)
	default:
		return 0, "", 0, false
	}

	for _, mode := range modes {
		rendered := uc.render(c, mode)
		cost := EstimateBudgetCost(rendered)
		if rendered != "" && cost <= budget {
			return mode, rendered, cost, true
		}
	}
	return 0, "", 0, false
}

func (uc *RecallMemory) render(c *entities.Candidate, mode valueobjects.RenderMode) string {
	var rendered string
	switch mode {
	case valueobjects.ModeHeader:
		rendered = uc.renderer.RenderHeader(c)
	case valueobjects.ModeFingerprint:
		rendered = uc.renderer.RenderFingerprint(c)
	case valueobjects.ModeCompressed:
		if c.Verbatim.Summary != nil {
			rendered = *c.Verbatim.Summary
		} else {
			rendered = c.Verbatim.Content // fallback if summary absent
		}
	case valueobjects.ModeVerbatim:
		rendered = c.Verbatim.Content
	default:
		return ""
	}
	if c.Verbatim != nil && c.Verbatim.LifecycleState == entities.LifecycleContested && c.CausalConflict {
		return "[CONTESTED CONFLICT] " + rendered
	}
	if c.Verbatim != nil && c.Verbatim.LifecycleState == entities.LifecycleContested {
		return "[CONTESTED] " + rendered
	}
	if c.CausalConflict {
		return "[ACTIVE CONFLICT] " + rendered
	}
	return rendered
}

// cleanupSessionCache removes expired session cache entries.
// It is called from Execute to prevent unbounded memory growth.
func (uc *RecallMemory) cleanupSessionCache() {
	if uc.sessionCacheTTLSeconds <= 0 {
		return
	}
	now := time.Now()
	uc.sessionCacheMu.Lock()
	for key, entry := range uc.sessionCache {
		if now.After(entry.expires) {
			delete(uc.sessionCache, key)
		}
	}
	uc.sessionCacheMu.Unlock()
}

func (uc *RecallMemory) sessionCacheExpiry() time.Time {
	if uc.sessionCacheTTLSeconds <= 0 {
		return time.Unix(1<<62, 0)
	}
	return time.Now().Add(time.Duration(uc.sessionCacheTTLSeconds) * time.Second)
}
