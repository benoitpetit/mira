package interactors

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/benoitpetit/mira/internal/domain/entities"
	"github.com/benoitpetit/mira/internal/domain/valueobjects"
	"github.com/benoitpetit/mira/internal/usecases/ports"
	"github.com/benoitpetit/mira/internal/util"
	"github.com/google/uuid"
)

// Mock implementations
type mockRecallEmbedder struct {
	encodeFunc func(ctx context.Context, text string) ([]float32, error)
}

func (m *mockRecallEmbedder) Encode(ctx context.Context, text string) ([]float32, error) {
	if m.encodeFunc != nil {
		return m.encodeFunc(ctx, text)
	}
	vec := make([]float32, 384)
	for i := range vec {
		vec[i] = float32(len(text)) / 100.0
	}
	return vec, nil
}

type mockRecallOverlapCache struct {
	data map[string]float64
}

func (m *mockRecallOverlapCache) Get(ctx context.Context, idA, idB uuid.UUID) (float64, bool) {
	if m.data == nil {
		return 0.0, false
	}
	key := idA.String() + ":" + idB.String()
	val, ok := m.data[key]
	return val, ok
}

func (m *mockRecallOverlapCache) Set(ctx context.Context, idA, idB uuid.UUID, similarity float64) {
	if m.data == nil {
		m.data = make(map[string]float64)
	}
	key := idA.String() + ":" + idB.String()
	m.data[key] = similarity
}

type mockRecallCausalGraph struct {
	edges map[string]bool
}

func (m *mockRecallCausalGraph) HasEdge(ctx context.Context, fromID, toID uuid.UUID) bool {
	if m.edges == nil {
		return false
	}
	key := fromID.String() + ":" + toID.String()
	return m.edges[key]
}

func (m *mockRecallCausalGraph) GetParents(ctx context.Context, nodeID uuid.UUID, relations ...valueobjects.RelationType) ([]*entities.CausalNode, error) {
	return nil, nil
}

func (m *mockRecallCausalGraph) GetChildren(ctx context.Context, nodeID uuid.UUID, relations ...valueobjects.RelationType) ([]*entities.CausalNode, error) {
	return nil, nil
}

type mockRecallRelationGraph struct {
	mockRecallCausalGraph
	relation valueobjects.RelationType
}

func (m *mockRecallRelationGraph) RelationBetween(_ context.Context, fromID, toID uuid.UUID) (valueobjects.RelationType, bool) {
	return m.relation, m.HasEdge(context.Background(), fromID, toID)
}

type mockRecallBatchGraph struct {
	mockRecallCausalGraph
	edges []*entities.CausalEdge
	err   error
	calls int
}

func (m *mockRecallBatchGraph) GetRelationsBetween(_ context.Context, _ []uuid.UUID) ([]*entities.CausalEdge, error) {
	m.calls++
	return m.edges, m.err
}

type mockRecallVectorStore struct {
	candidates        []*entities.Candidate
	lexicalCandidates []*entities.Candidate
	searchFunc        func(ctx context.Context, vector []float32, limit int, wing, room *string) ([]*entities.Candidate, error)
	lexicalErr        error
}

func TestCausalRelationFactorUsesConfiguredAlpha(t *testing.T) {
	if got := causalRelationFactor(valueobjects.RelBecause, 0.2); got != 1.2 {
		t.Fatalf("because factor = %.2f, want 1.20", got)
	}
	if got := causalRelationFactor(valueobjects.RelUpdates, 0.2); got != 1.1 {
		t.Fatalf("updates factor = %.2f, want 1.10", got)
	}
	if got := causalRelationFactor(valueobjects.RelContradicts, 0.2); got != 1 {
		t.Fatalf("contradiction factor = %.2f, want 1.00", got)
	}
}

func TestPruneCandidatesReturnsEmptyBelowConfidenceFloor(t *testing.T) {
	uc := &RecallMemory{thresholdFloor: 0.15, thresholdCeiling: 1, thresholdMethod: "mean_stddev"}
	candidate := createTestCandidateWithScore("low-confidence", time.Now(), 0.9, 20)
	candidate.ExtractionConfidence = 0.1
	if got := uc.pruneCandidates([]*entities.Candidate{candidate}); len(got) != 0 {
		t.Fatalf("low confidence candidate was retained: %+v", got)
	}
	if got := uc.pruneCandidatesWithOptions([]*entities.Candidate{candidate}, true); len(got) != 1 {
		t.Fatalf("explicit low-confidence exploration returned %d candidates, want one", len(got))
	}
}

func TestPruneCandidatesDoesNotUseRelevanceForZeroScore(t *testing.T) {
	uc := &RecallMemory{}
	highRelevanceZeroScore := &entities.Candidate{
		Memory:    &entities.Fingerprint{ID: uuid.MustParse("11111111-1111-1111-1111-111111111111")},
		Relevance: .99,
		Score:     0,
	}
	compositeScoreAboveThreshold := &entities.Candidate{
		Memory:               &entities.Fingerprint{ID: uuid.MustParse("22222222-2222-2222-2222-222222222222")},
		Verbatim:             &entities.Verbatim{ID: uuid.MustParse("22222222-2222-2222-2222-222222222222")},
		Relevance:            .2,
		Score:                .8,
		ExtractionConfidence: 1,
	}

	got := uc.pruneCandidates([]*entities.Candidate{highRelevanceZeroScore, compositeScoreAboveThreshold})
	if len(got) != 1 || got[0] != compositeScoreAboveThreshold {
		t.Fatalf("zero-score result should be excluded, got %+v", got)
	}
}

// TestPruneCandidatesCompressedIQRDistributionIsNotPruned pins the
// non-discriminative guard on the adaptive IQR threshold (recall precision
// analysis §3 K2/§5.2): the IQR method cuts the first quartile, so ~25% of
// the pool is ejected by construction even when the extraction-confidence
// distribution is so compressed (IQR width below 0.10) that the signal
// cannot discriminate anything. A wide distribution keeps the existing
// quartile-cut behaviour.
func TestPruneCandidatesCompressedIQRDistributionIsNotPruned(t *testing.T) {
	uc := &RecallMemory{thresholdMethod: "iqr", thresholdFloor: 0.15, thresholdCeiling: 0.75}

	t.Run("compressed distribution keeps every candidate", func(t *testing.T) {
		var candidates []*entities.Candidate
		for i := 0; i < 20; i++ {
			c := createTestCandidateWithScore("compressed", time.Now(), 0.9, 50)
			c.ExtractionConfidence = 0.60 + 0.001*float64(i) // IQR width ≈ 0.014 < 0.10
			candidates = append(candidates, c)
		}
		if got := uc.pruneCandidates(candidates); len(got) != len(candidates) {
			t.Fatalf("compressed IQR distribution pruned %d of %d candidates, want none", len(candidates)-len(got), len(candidates))
		}
	})

	t.Run("wide distribution still prunes the bottom quartile", func(t *testing.T) {
		var candidates []*entities.Candidate
		for i := 0; i < 20; i++ {
			c := createTestCandidateWithScore("wide", time.Now(), 0.9, 50)
			c.ExtractionConfidence = 0.10 + 0.0447368421*float64(i) // IQR width ≈ 0.45 ≥ 0.10
			candidates = append(candidates, c)
		}
		// Q1 of this spread is 0.3125: the five lowest confidences fall below it.
		if got := uc.pruneCandidates(candidates); len(got) != 15 {
			t.Fatalf("wide IQR distribution kept %d of 20 candidates, want the 15 above Q1", len(got))
		}
	})
}

func TestSelectGreedyDoesNotPruneCausalBoostFromLazyScoring(t *testing.T) {
	config := DefaultRecallMemoryConfig()
	config.ThresholdFloor = 0.75
	config.ThresholdCeiling = 0.75
	config.SessionBoostBeta = 0
	config.SessionBoostMax = 1
	config.DiversityBoostAlpha = 0
	config.CausalPenaltyAlpha = 0.2
	first := createTestCandidateWithRelevance("first", time.Now(), 0.99)
	causal := createTestCandidateWithRelevance("causal", time.Now(), 0.7)
	for _, candidate := range []*entities.Candidate{first, causal} {
		candidate.Density = 1
		candidate.Recency = 1
		candidate.ExtractionConfidence = 1
		candidate.ValidationFreshness = 1
		candidate.LifecycleFactor = 1
		candidate.BeliefCalibration = 1
	}
	graph := &mockRecallRelationGraph{
		mockRecallCausalGraph: mockRecallCausalGraph{edges: map[string]bool{first.ID().String() + ":" + causal.ID().String(): true}},
		relation:              valueobjects.RelBecause,
	}
	uc := NewRecallMemory(&mockRecallVectorStore{}, &mockRecallOverlapCache{}, graph, &mockRecallEmbedder{}, &mockRecallRenderer{}, config, &mockRecallMetricsCollector{}, nil)

	selected := uc.selectGreedy(context.Background(), []*entities.Candidate{first, causal}, 1000, nil)
	if len(selected) != 2 {
		t.Fatalf("selected %d memories, want both", len(selected))
	}
	if causal.CausalPenalty != 1.2 {
		t.Fatalf("causal candidate factor = %v, want lazy causal boost 1.2", causal.CausalPenalty)
	}
}

func TestSelectGreedyBudgetsRenderedMemoryText(t *testing.T) {
	config := DefaultRecallMemoryConfig()
	config.ThresholdFloor = 0
	config.ThresholdCeiling = 1
	uc := NewRecallMemory(&mockRecallVectorStore{}, &mockRecallOverlapCache{}, &mockRecallCausalGraph{},
		&mockRecallEmbedder{}, &mockRecallRenderer{}, config, nil, nil)
	candidate := createTestCandidateWithScore("rendered-budget", time.Now(), 0.9, 99)
	candidate.Verbatim.Content = "Mira should count the visible rendered words."
	candidate.RetrievalSources = []string{"dense", "lexical"}
	candidate.Relevance = 0.9
	candidate.Density = 1
	candidate.Recency = 1
	candidate.ExtractionConfidence = 1
	candidate.ValidationFreshness = 1
	candidate.LifecycleFactor = 1
	candidate.BeliefCalibration = 1
	selected := uc.selectGreedy(context.Background(), []*entities.Candidate{candidate}, 1500, nil)
	if len(selected) != 1 {
		t.Fatalf("selected %d memories, want one", len(selected))
	}
	if selected[0].Rendered != candidate.Verbatim.Content {
		t.Fatalf("rendered = %q, want verbatim body", selected[0].Rendered)
	}
	if selected[0].TokenCost != EstimateBudgetCost(selected[0].Rendered) {
		t.Fatalf("token cost = %d, want estimated cost %d", selected[0].TokenCost, EstimateBudgetCost(selected[0].Rendered))
	}
	if len(selected[0].Sources) != 2 || selected[0].Sources[0] != "dense" || selected[0].Sources[1] != "lexical" {
		t.Fatalf("selected sources = %v, want [dense lexical]", selected[0].Sources)
	}
}

type oversizedFingerprintRenderer struct{}

func (oversizedFingerprintRenderer) RenderHeader(*entities.Candidate) string {
	return "short header"
}

func (oversizedFingerprintRenderer) RenderFingerprint(*entities.Candidate) string {
	return strings.Repeat("fingerprint ", 1600)
}

func TestSelectGreedyDowngradesOversizedCompressedRendering(t *testing.T) {
	longSummary := strings.TrimSpace(strings.Repeat("summary ", 1600))
	tests := []struct {
		name     string
		renderer ports.FingerprintRenderer
		wantMode valueobjects.RenderMode
		wantText string
	}{
		{name: "header fits before fingerprint", renderer: &mockRecallRenderer{}, wantMode: valueobjects.ModeHeader, wantText: "Header:"},
		{name: "fingerprint too large", renderer: oversizedFingerprintRenderer{}, wantMode: valueobjects.ModeHeader, wantText: "short header"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			config := DefaultRecallMemoryConfig()
			config.ThresholdFloor = 0
			config.ThresholdCeiling = 1
			uc := NewRecallMemory(&mockRecallVectorStore{}, &mockRecallOverlapCache{}, &mockRecallCausalGraph{},
				&mockRecallEmbedder{}, tt.renderer, config, nil, nil)
			candidate := createTestCandidateWithScore("compressed-budget", time.Now(), 0.9, 2000)
			candidate.Verbatim.Content = strings.TrimSpace(strings.Repeat("verbatim ", 2000))
			candidate.Verbatim.Summary = &longSummary
			candidate.Verbatim.SummaryTokenCount = 1 // deliberately stale; rendered text is authoritative
			candidate.Relevance = 0.9
			candidate.Density = 1
			candidate.Recency = 1
			candidate.ExtractionConfidence = 1
			candidate.ValidationFreshness = 1
			candidate.LifecycleFactor = 1
			candidate.BeliefCalibration = 1

			selected := uc.selectGreedy(context.Background(), []*entities.Candidate{candidate}, 1500, nil)
			if len(selected) != 1 {
				t.Fatalf("selected %d memories, want one", len(selected))
			}
			if selected[0].Mode != tt.wantMode {
				t.Fatalf("selected mode = %v, want %v", selected[0].Mode, tt.wantMode)
			}
			if !strings.HasPrefix(selected[0].Rendered, tt.wantText) {
				t.Fatalf("rendered payload starts %q, want %q", selected[0].Rendered[:min(40, len(selected[0].Rendered))], tt.wantText)
			}
			if selected[0].TokenCost != EstimateBudgetCost(selected[0].Rendered) || selected[0].TokenCost > 1500 {
				t.Fatalf("selected cost=%d for estimated cost=%d under budget 1500", selected[0].TokenCost, EstimateBudgetCost(selected[0].Rendered))
			}
		})
	}
}

func TestFitRenderedModeCanStartAtCompressed(t *testing.T) {
	longSummary := strings.TrimSpace(strings.Repeat("summary ", 1600))
	candidate := createTestCandidateWithScore("compressed-start", time.Now(), 0.9, 2000)
	candidate.Verbatim.Content = strings.TrimSpace(strings.Repeat("verbatim ", 2000))
	candidate.Verbatim.Summary = &longSummary
	candidate.Verbatim.SummaryTokenCount = 1
	uc := NewRecallMemory(&mockRecallVectorStore{}, &mockRecallOverlapCache{}, &mockRecallCausalGraph{},
		&mockRecallEmbedder{}, &mockRecallRenderer{}, DefaultRecallMemoryConfig(), nil, nil)

	mode, rendered, cost, ok := uc.fitRenderedMode(candidate, valueobjects.ModeCompressed, 1500)
	if !ok {
		t.Fatal("failed to select a smaller rendered mode")
	}
	if mode != valueobjects.ModeHeader {
		t.Fatalf("mode = %v, want informative header before opaque fingerprint", mode)
	}
	if rendered == *candidate.Verbatim.Summary || cost != EstimateBudgetCost(rendered) || cost > 1500 {
		t.Fatalf("rendered mode cost = %d, estimated text cost = %d, budget = 1500", cost, EstimateBudgetCost(rendered))
	}
}

type informativeHeaderRenderer struct{}

func (informativeHeaderRenderer) RenderHeader(*entities.Candidate) string {
	return "Decision from yesterday: use SQLite"
}

func (informativeHeaderRenderer) RenderFingerprint(*entities.Candidate) string {
	return "Fingerprint: 11111111-1111-1111-1111-111111111111"
}

func TestFitRenderedModePrefersInformativeHeaderOverFingerprint(t *testing.T) {
	candidate := createTestCandidateWithScore("header-first", time.Now(), .9, 20)
	long := strings.Repeat("long summary ", 100)
	candidate.Verbatim.Summary = &long
	uc := NewRecallMemory(&mockRecallVectorStore{}, &mockRecallOverlapCache{}, &mockRecallCausalGraph{},
		&mockRecallEmbedder{}, informativeHeaderRenderer{}, DefaultRecallMemoryConfig(), nil, nil)

	mode, rendered, _, ok := uc.fitRenderedMode(candidate, valueobjects.ModeVerbatim, 100)
	if !ok {
		t.Fatal("expected a short rendering to fit")
	}
	if mode != valueobjects.ModeHeader || rendered != "Decision from yesterday: use SQLite" {
		t.Fatalf("rendering = (%v, %q), want useful header before fingerprint", mode, rendered)
	}
}

func TestSelectGreedyDynamicRescoreKeepsBeliefCalibration(t *testing.T) {
	config := DefaultRecallMemoryConfig()
	config.ThresholdFloor = 0
	config.ThresholdCeiling = 1
	config.SessionBoostBeta = 0
	config.SessionBoostMax = 1
	config.DiversityBoostAlpha = 0
	config.CausalPenaltyAlpha = 0
	uc := NewRecallMemory(&mockRecallVectorStore{}, &mockRecallOverlapCache{}, &mockRecallCausalGraph{},
		&mockRecallEmbedder{}, &mockRecallRenderer{}, config, nil, nil)
	candidate := createTestCandidateWithScore("calibrated", time.Now(), 0.8, 10)
	candidate.Relevance = 0.8
	candidate.Density = 1
	candidate.Recency = 1
	candidate.ExtractionConfidence = 1
	candidate.ValidationFreshness = 1
	candidate.LifecycleFactor = 1
	candidate.BeliefCalibration = 0.75

	selected := uc.selectGreedy(context.Background(), []*entities.Candidate{candidate}, 1500, nil)
	if len(selected) != 1 {
		t.Fatalf("selected %d memories, want one", len(selected))
	}
	if math.Abs(candidate.Score-0.6) > 1e-9 {
		t.Fatalf("dynamic score = %v, want calibrated score 0.6", candidate.Score)
	}
}

func (m *mockRecallVectorStore) Search(ctx context.Context, vector []float32, limit int, wing, room *string) ([]*entities.Candidate, error) {
	if m.searchFunc != nil {
		return m.searchFunc(ctx, vector, limit, wing, room)
	}
	return m.candidates, nil
}

func (m *mockRecallVectorStore) SearchLexical(ctx context.Context, query string, limit int, wing, room *string) ([]*entities.Candidate, error) {
	if m.lexicalErr != nil {
		return nil, m.lexicalErr
	}
	return m.lexicalCandidates, nil
}

func (m *mockRecallVectorStore) AddCandidate(ctx context.Context, candidate *entities.Candidate) error {
	return nil
}

func (m *mockRecallVectorStore) Delete(ctx context.Context, id uuid.UUID) error {
	return nil
}

func (m *mockRecallVectorStore) ClearAll(ctx context.Context) error {
	return nil
}

func (m *mockRecallVectorStore) ClearByRoom(ctx context.Context, wing string, room *string) error {
	return nil
}

type mockRecallRenderer struct{}

func (m *mockRecallRenderer) RenderHeader(candidate *entities.Candidate) string {
	return "Header: " + candidate.ID().String()
}

func (m *mockRecallRenderer) RenderFingerprint(candidate *entities.Candidate) string {
	return "Fingerprint: " + candidate.ID().String()
}

// mockRecallMetricsCollector is a mock for the metrics collector
type mockRecallMetricsCollector struct{}

func (m *mockRecallMetricsCollector) IsEnabled() bool                                    { return false }
func (m *mockRecallMetricsCollector) RecordStore(duration time.Duration)                 {}
func (m *mockRecallMetricsCollector) RecordRecall(duration time.Duration)                {}
func (m *mockRecallMetricsCollector) RecordSearch(duration time.Duration, usedHNSW bool) {}
func (m *mockRecallMetricsCollector) RecordEmbed(duration time.Duration)                 {}
func (m *mockRecallMetricsCollector) GetReport(ctx context.Context) ports.MetricsReport {
	return ports.MetricsReport{}
}
func (m *mockRecallMetricsCollector) RecordError()                                             {}
func (m *mockRecallMetricsCollector) RecordStoreResult(factCount int)                          {}
func (m *mockRecallMetricsCollector) RecordRecallResult(selectedCount int, budgetUsed float64) {}
func (m *mockRecallMetricsCollector) UpdateMemoryCount(count int)                              {}
func (m *mockRecallMetricsCollector) UpdateVectorCount(count int)                              {}

// createTestInteractor creates a RecallMemory interactor with mock dependencies
func createTestInteractor(candidates []*entities.Candidate) *RecallMemory {
	vectorStore := &mockRecallVectorStore{candidates: candidates}
	cache := &mockRecallOverlapCache{}
	graph := &mockRecallCausalGraph{}
	embedder := &mockRecallEmbedder{}
	renderer := &mockRecallRenderer{}
	metrics := &mockRecallMetricsCollector{}

	config := DefaultRecallMemoryConfig()
	return NewRecallMemory(vectorStore, cache, graph, embedder, renderer, config, metrics, nil)
}

// TestExecute tests end-to-end RecallMemory use case
func TestExecute(t *testing.T) {
	now := time.Now()

	// Create test candidates with varying properties
	candidates := []*entities.Candidate{
		createTestCandidateWithScore("high-relevance", now, 0.95, 100),
		createTestCandidateWithScore("medium-relevance", now.Add(-1*time.Hour), 0.75, 80),
		createTestCandidateWithScore("low-relevance", now.Add(-24*time.Hour), 0.55, 50),
	}

	interactor := createTestInteractor(candidates)
	interactor.earlyPruningThreshold = 0.5 // Lower threshold to include more candidates

	tests := []struct {
		name          string
		input         RecallMemoryInput
		expectResults bool
		maxBudgetUsed float64
		minMemories   int
	}{
		{
			name: "successful recall with budget",
			input: RecallMemoryInput{
				Query:  "test query",
				Budget: 500,
			},
			expectResults: true,
			maxBudgetUsed: 100.0,
			minMemories:   1,
		},
		{
			name: "recall with default budget",
			input: RecallMemoryInput{
				Query:  "another query",
				Budget: 0, // Should use default
			},
			expectResults: true,
			maxBudgetUsed: 100.0,
			minMemories:   1,
		},
		{
			name: "recall with wing filter",
			input: RecallMemoryInput{
				Query:  "filtered query",
				Budget: 500,
				Wing:   strPtr("test-wing"),
			},
			expectResults: true,
			maxBudgetUsed: 100.0,
			minMemories:   1,
		},
		{
			name: "recall with room filter",
			input: RecallMemoryInput{
				Query:  "room filtered query",
				Budget: 500,
				Room:   strPtr("test-room"),
			},
			expectResults: true,
			maxBudgetUsed: 100.0,
			minMemories:   1,
		},
	}

	ctx := context.Background()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			output, err := interactor.Execute(ctx, tt.input)
			if err != nil {
				t.Fatalf("Execute failed: %v", err)
			}

			if tt.expectResults {
				if output == nil {
					t.Error("Expected output, got nil")
					return
				}

				// Verify memories are selected
				if len(output.Memories) < tt.minMemories {
					t.Errorf("Expected at least %d memories, got %d", tt.minMemories, len(output.Memories))
				}

				// Verify budget is respected
				if output.BudgetUsed > tt.maxBudgetUsed {
					t.Errorf("Budget used (%.1f%%) exceeds maximum (%.1f%%)", output.BudgetUsed, tt.maxBudgetUsed)
				}

				// Verify total tokens
				if output.TotalTokens < 0 {
					t.Error("Total tokens should be non-negative")
				}

				// Verify each selected memory has required fields
				for i, mem := range output.Memories {
					if mem.CandidateID == uuid.Nil {
						t.Errorf("Memory %d has nil CandidateID", i)
					}
					if mem.VerbatimID == uuid.Nil {
						t.Errorf("Memory %d has nil VerbatimID", i)
					}
					if mem.TokenCost <= 0 {
						t.Errorf("Memory %d has invalid TokenCost: %d", i, mem.TokenCost)
					}
					// Rendered content can be empty for some modes, so we don't check
				}
			}
		})
	}
}

// TestScoreCandidatesDetailed tests detailed scoring calculations
func TestScoreCandidatesDetailed(t *testing.T) {
	interactor := createTestInteractor(nil)

	now := time.Now()

	tests := []struct {
		name           string
		candidate      *entities.Candidate
		queryVec       []float32
		checkRelevance bool
		checkDensity   bool
		checkRecency   bool
		recencyMin     float64
		recencyMax     float64
	}{
		{
			name:           "high fact count, recent",
			candidate:      createTestCandidateWithData("1", now.Add(-1*time.Hour), 50, 100),
			queryVec:       createQueryVector(1.0),
			checkRelevance: true,
			checkDensity:   true,
			checkRecency:   true,
			recencyMin:     0.9, // Very recent
			recencyMax:     1.0,
		},
		{
			name:           "low fact count, old",
			candidate:      createTestCandidateWithData("2", now.Add(-30*24*time.Hour), 2, 500),
			queryVec:       createQueryVector(0.5),
			checkRelevance: true,
			checkDensity:   true,
			checkRecency:   true,
			recencyMin:     0.0,
			recencyMax:     0.5, // Old memory
		},
		{
			name:           "medium density with decision type",
			candidate:      createTestCandidateWithType("3", now.Add(-7*24*time.Hour), 20, 200, valueobjects.TypeDecision),
			queryVec:       createQueryVector(0.8),
			checkRelevance: true,
			checkDensity:   true,
			checkRecency:   true,
			recencyMin:     0.0,
			recencyMax:     1.0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			candidates := []*entities.Candidate{tt.candidate}
			scored := interactor.scoreCandidates(candidates, tt.queryVec, nil)

			if len(scored) != 1 {
				t.Fatalf("Expected 1 scored candidate, got %d", len(scored))
			}

			c := scored[0]

			// Verify Relevance is in valid range
			if tt.checkRelevance {
				if c.Relevance < 0 || c.Relevance > 1 {
					t.Errorf("Relevance = %f, expected [0, 1]", c.Relevance)
				}
			}

			// Verify Density is in valid range
			if tt.checkDensity {
				if c.Density < 0 || c.Density > 1 {
					t.Errorf("Density = %f, expected [0, 1]", c.Density)
				}
			}

			// Verify Recency is in expected range
			if tt.checkRecency {
				if c.Recency < tt.recencyMin || c.Recency > tt.recencyMax {
					t.Errorf("Recency = %f, expected [%f, %f]", c.Recency, tt.recencyMin, tt.recencyMax)
				}
			}

			// Verify Score = Relevance * Density * Recency
			expectedScore := c.Relevance * c.Density * c.Recency
			if math.Abs(c.Score-expectedScore) > 0.0001 {
				t.Errorf("Score = %f, expected %f (Relevance * Density * Recency)", c.Score, expectedScore)
			}

			// Verify all scores are non-negative
			if c.Relevance < 0 || c.Density < 0 || c.Recency < 0 || c.Score < 0 {
				t.Error("All scores should be non-negative")
			}
		})
	}
}

// TestScoreCandidatesFactFreeMemoryGetsNeutralDensity pins the neutral
// density for memories with no usable extraction counts (recall precision
// analysis §4.6/K1): FactCount=0 used to receive Density=1.0 — better than
// nearly every real density (with the default sigmoid K=2, μ=0.3, real
// conversational densities stay below ~0.73) — inverting the "neutral"
// intent. The neutral value of the model is the sigmoid evaluated at its
// midpoint μ, i.e. 0.5, computed through the same formula as a real density.
func TestScoreCandidatesFactFreeMemoryGetsNeutralDensity(t *testing.T) {
	uc := createTestInteractor(nil)
	neutral := 1.0 / (1.0 + math.Exp(-uc.densitySigmoidK*(uc.densitySigmoidMu-uc.densitySigmoidMu)))

	t.Run("known zero fact count", func(t *testing.T) {
		candidate := createTestCandidateWithScore("fact-free", time.Now(), 0.5, 100)
		candidate.Memory.FactCount = 0
		scored := uc.scoreCandidates([]*entities.Candidate{candidate}, createQueryVector(0.5), nil)
		if len(scored) != 1 {
			t.Fatalf("expected 1 scored candidate, got %d", len(scored))
		}
		if scored[0].Density != neutral {
			t.Errorf("FactCount=0 density = %v, want neutral sigmoid value %v", scored[0].Density, neutral)
		}
	})

	t.Run("unknown token count cannot compute a density", func(t *testing.T) {
		candidate := createTestCandidateWithScore("token-free", time.Now(), 0.5, 0)
		scored := uc.scoreCandidates([]*entities.Candidate{candidate}, createQueryVector(0.5), nil)
		if len(scored) != 1 {
			t.Fatalf("expected 1 scored candidate, got %d", len(scored))
		}
		if scored[0].Density != neutral {
			t.Errorf("TokenCount=0 density = %v, want neutral sigmoid value %v", scored[0].Density, neutral)
		}
	})
}

// TestSelectGreedy tests the greedy selection algorithm
func TestSelectGreedy(t *testing.T) {
	interactor := createTestInteractor(nil)

	now := time.Now()

	tests := []struct {
		name              string
		candidates        []*entities.Candidate
		budget            int
		expectResults     bool
		expectedMaxTokens int
		checkNoDuplicates bool
	}{
		{
			name: "select highest score candidates first",
			candidates: []*entities.Candidate{
				createTestCandidateWithScoreAndTokens("low", now, 0.3, 50),
				createTestCandidateWithScoreAndTokens("high", now, 0.9, 50),
				createTestCandidateWithScoreAndTokens("medium", now, 0.6, 50),
			},
			budget:            200,
			expectResults:     true,
			expectedMaxTokens: 200,
			checkNoDuplicates: true,
		},
		{
			name: "respect budget limit",
			candidates: []*entities.Candidate{
				createTestCandidateWithScoreAndTokens("a", now, 0.9, 100),
				createTestCandidateWithScoreAndTokens("b", now, 0.8, 100),
				createTestCandidateWithScoreAndTokens("c", now, 0.7, 100),
			},
			budget:            250,
			expectResults:     true,
			expectedMaxTokens: 250,
			checkNoDuplicates: true,
		},
		{
			name: "low relevance fallback",
			candidates: []*entities.Candidate{
				// Add one candidate that will be pruned (below threshold)
				// but the fallback will still include it
				createTestCandidateWithRelevance("low", now, 0.1),
			},
			budget:            500,
			expectResults:     true, // Fallback keeps top candidates
			expectedMaxTokens: 500,
			checkNoDuplicates: true,
		},
		{
			name: "budget too small for any candidate",
			candidates: []*entities.Candidate{
				createTestCandidateWithScoreAndTokens("expensive", now, 0.9, 200),
			},
			budget:            10,
			expectResults:     false,
			expectedMaxTokens: 0,
			checkNoDuplicates: true,
		},
		{
			name: "many candidates with budget constraint",
			candidates: []*entities.Candidate{
				createTestCandidateWithScoreAndTokens("1", now, 0.95, 30),
				createTestCandidateWithScoreAndTokens("2", now, 0.90, 30),
				createTestCandidateWithScoreAndTokens("3", now, 0.85, 30),
				createTestCandidateWithScoreAndTokens("4", now, 0.80, 30),
				createTestCandidateWithScoreAndTokens("5", now, 0.75, 30),
			},
			budget:            100,
			expectResults:     true,
			expectedMaxTokens: 100,
			checkNoDuplicates: true,
		},
	}

	ctx := context.Background()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Pre-score candidates
			queryVec := createQueryVector(1.0)
			scored := interactor.scoreCandidates(tt.candidates, queryVec, nil)
			pruned := interactor.pruneCandidates(scored)

			selected := interactor.selectGreedy(ctx, pruned, tt.budget, nil)

			// Verify budget is respected
			totalTokens := 0
			for _, s := range selected {
				totalTokens += s.TokenCost
			}

			if totalTokens > tt.budget {
				t.Errorf("Total tokens (%d) exceeds budget (%d)", totalTokens, tt.budget)
			}

			if totalTokens > tt.expectedMaxTokens {
				t.Errorf("Total tokens (%d) exceeds expected max (%d)", totalTokens, tt.expectedMaxTokens)
			}

			// Verify no duplicates
			if tt.checkNoDuplicates {
				seen := make(map[uuid.UUID]bool)
				for _, s := range selected {
					if seen[s.CandidateID] {
						t.Errorf("Duplicate candidate ID: %s", s.CandidateID)
					}
					seen[s.CandidateID] = true
					if s.VerbatimID == uuid.Nil {
						t.Errorf("Nil VerbatimID for candidate: %s", s.CandidateID)
					}
				}
			}

			// Verify expected results
			if tt.expectResults && len(selected) == 0 {
				t.Error("Expected results but got none")
			}
		})
	}
}

func TestSelectGreedyRecomputesScoresAfterSelection(t *testing.T) {
	interactor := createTestInteractor(nil)
	config := DefaultRecallMemoryConfig()
	config.CausalPenaltyAlpha = 0
	config.SessionBoostBeta = 0
	config.SessionBoostMax = 1
	config.SessionMemoryBoost = 0
	config.DiversityBoostAlpha = 0
	interactor = NewRecallMemory(&mockRecallVectorStore{}, &mockRecallOverlapCache{}, &mockRecallCausalGraph{}, &mockRecallEmbedder{}, &mockRecallRenderer{}, config, nil, nil)
	now := time.Now()
	candidates := []*entities.Candidate{
		selectorCandidate("11111111-1111-1111-1111-111111111111", .99, []float32{1, 0}, now),
		selectorCandidate("22222222-2222-2222-2222-222222222222", .90, []float32{.6, .8}, now),
		selectorCandidate("33333333-3333-3333-3333-333333333333", .75, []float32{0, 1}, now),
		selectorCandidate("44444444-4444-4444-4444-444444444444", .25, []float32{0, -1}, now),
	}

	selected := interactor.selectGreedy(context.Background(), candidates, 500, nil)
	wantIDs := []uuid.UUID{candidates[0].ID(), candidates[2].ID(), candidates[3].ID(), candidates[1].ID()}
	if len(selected) != len(wantIDs) {
		t.Fatalf("selected %d memories, want %d", len(selected), len(wantIDs))
	}
	for i, want := range wantIDs {
		if selected[i].CandidateID != want {
			t.Fatalf("selection order at %d = %s, want %s", i, selected[i].CandidateID, want)
		}
	}
	if math.Abs(selected[3].Confidence-.18) > .001 {
		t.Fatalf("last marginal score = %.3f, want .180 after recomputing overlap against both selections", selected[3].Confidence)
	}
}

func TestSelectGreedyUsesCurrentCausalSessionAndDiversitySignals(t *testing.T) {
	config := DefaultRecallMemoryConfig()
	config.CausalPenaltyAlpha = .2
	config.SessionBoostBeta = .1
	config.SessionBoostMax = 1.1
	config.SessionMemoryBoost = 1.25
	config.DiversityBoostAlpha = .2
	config.SessionWindowSeconds = 3600
	graph := &mockRecallBatchGraph{edges: []*entities.CausalEdge{
		{FromID: uuid.MustParse("22222222-2222-2222-2222-222222222222"), ToID: uuid.MustParse("11111111-1111-1111-1111-111111111111"), Relation: valueobjects.RelUpdates, Confidence: .9, Status: "confirmed"},
		{FromID: uuid.MustParse("11111111-1111-1111-1111-111111111111"), ToID: uuid.MustParse("22222222-2222-2222-2222-222222222222"), Relation: valueobjects.RelBecause, Confidence: .9, Status: "confirmed"},
	}}
	interactor := NewRecallMemory(&mockRecallVectorStore{}, &mockRecallOverlapCache{}, graph, &mockRecallEmbedder{}, &mockRecallRenderer{}, config, nil, nil)
	now := time.Now()
	first := selectorCandidate("11111111-1111-1111-1111-111111111111", .8, []float32{1, 0}, now, "project")
	causalSession := selectorCandidate("22222222-2222-2222-2222-222222222222", .6, []float32{0, 1}, now.Add(100*time.Second), "decision")
	priorSession := selectorCandidate("33333333-3333-3333-3333-333333333333", .5, []float32{-1, 0}, now.Add(-24*time.Hour), "project")
	coveredSubject := selectorCandidate("44444444-4444-4444-4444-444444444444", .55, []float32{0, -1}, now.Add(-24*time.Hour), "project")
	newSubject := selectorCandidate("55555555-5555-5555-5555-555555555555", .4, []float32{.7, .7}, now.Add(-24*time.Hour), "decision")
	const sessionID = "session-contract"
	interactor.sessionCache[sessionID] = sessionCacheEntry{ids: []uuid.UUID{priorSession.ID()}, expires: now.Add(time.Hour)}

	selected := interactor.selectGreedy(context.Background(), []*entities.Candidate{first, causalSession, priorSession, coveredSubject, newSubject}, 500, strPtr(sessionID))
	wantIDs := []uuid.UUID{first.ID(), causalSession.ID(), priorSession.ID(), coveredSubject.ID(), newSubject.ID()}
	if len(selected) != len(wantIDs) {
		t.Fatalf("selected %d memories, want %d", len(selected), len(wantIDs))
	}
	for i, want := range wantIDs {
		if selected[i].CandidateID != want {
			t.Fatalf("selection order at %d = %s, want %s", i, selected[i].CandidateID, want)
		}
	}
	if graph.calls != 1 {
		t.Fatalf("batch causal relations loaded %d times, want once", graph.calls)
	}
	if causalSession.CausalPenalty != 1.2 || causalSession.SessionBoost != 1.1 || math.Abs(causalSession.Score-.9504) > .001 {
		t.Fatalf("causal/session marginal = score %.4f, causal %.3f, session %.3f", causalSession.Score, causalSession.CausalPenalty, causalSession.SessionBoost)
	}
	if math.Abs(priorSession.Score-.625) > .001 {
		t.Fatalf("prior-session candidate score = %.3f, want .625 after its subject is covered", priorSession.Score)
	}
	wantNewSubjectScore := .4 * (1 - math.Sqrt(.5)) * 1.1
	if math.Abs(newSubject.Score-wantNewSubjectScore) > .001 {
		t.Fatalf("candidate whose subject became covered has score %.3f, want %.3f", newSubject.Score, wantNewSubjectScore)
	}
}

func TestSelectGreedyContinuesWhenBatchCausalReadFails(t *testing.T) {
	config := DefaultRecallMemoryConfig()
	config.CausalPenaltyAlpha = .2
	graph := &mockRecallBatchGraph{err: errors.New("database unavailable")}
	interactor := NewRecallMemory(&mockRecallVectorStore{}, &mockRecallOverlapCache{}, graph, &mockRecallEmbedder{}, &mockRecallRenderer{}, config, nil, nil)
	now := time.Now()
	first := selectorCandidate("11111111-1111-1111-1111-111111111111", .8, []float32{1, 0}, now)
	second := selectorCandidate("22222222-2222-2222-2222-222222222222", .7, []float32{0, 1}, now)

	selected := interactor.selectGreedy(context.Background(), []*entities.Candidate{first, second}, 500, nil)
	if len(selected) != 2 || graph.calls != 1 {
		t.Fatalf("selected %d memories after %d batch reads, want 2 and 1", len(selected), graph.calls)
	}
	if second.CausalPenalty != 1 {
		t.Fatalf("causal factor after batch failure = %.3f, want 1", second.CausalPenalty)
	}
}

func TestSelectGreedyMatchesReferenceSelector(t *testing.T) {
	config := DefaultRecallMemoryConfig()
	config.CausalPenaltyAlpha = 0
	config.SessionBoostBeta = 0
	config.SessionBoostMax = 1
	config.SessionMemoryBoost = 0
	config.DiversityBoostAlpha = 0
	interactor := NewRecallMemory(&mockRecallVectorStore{}, &mockRecallOverlapCache{}, &mockRecallCausalGraph{}, &mockRecallEmbedder{}, &mockRecallRenderer{}, config, nil, nil)
	now := time.Now()
	candidates := []*entities.Candidate{
		selectorCandidate("11111111-1111-1111-1111-111111111111", .99, []float32{1, 0}, now),
		selectorCandidate("22222222-2222-2222-2222-222222222222", .90, []float32{.6, .8}, now),
		selectorCandidate("33333333-3333-3333-3333-333333333333", .75, []float32{0, 1}, now),
		selectorCandidate("44444444-4444-4444-4444-444444444444", .25, []float32{0, -1}, now),
	}
	want := referenceGreedySelection(candidates)
	got := interactor.selectGreedy(context.Background(), candidates, 500, nil)
	if len(got) != len(want) {
		t.Fatalf("selected %d memories, reference selected %d", len(got), len(want))
	}
	for i := range want {
		if got[i].CandidateID != want[i].CandidateID || math.Abs(got[i].Confidence-want[i].score) > .001 {
			t.Fatalf("selection %d = (%s, %.4f), reference=(%s, %.4f)", i, got[i].CandidateID, got[i].Confidence, want[i].CandidateID, want[i].score)
		}
	}
}

func selectorCandidate(id string, relevance float64, embedding []float32, createdAt time.Time, subjects ...string) *entities.Candidate {
	uid := uuid.MustParse(id)
	return &entities.Candidate{
		Memory:               &entities.Fingerprint{ID: uid, Subjects: subjects},
		Verbatim:             &entities.Verbatim{ID: uid, CreatedAt: createdAt},
		Embedding:            embedding,
		Relevance:            relevance,
		Density:              1,
		Recency:              1,
		ExtractionConfidence: 1,
		ValidationFreshness:  1,
		LifecycleFactor:      1,
		BeliefCalibration:    1,
	}
}

func referenceGreedySelection(candidates []*entities.Candidate) []struct {
	CandidateID uuid.UUID
	score       float64
} {
	type result = struct {
		CandidateID uuid.UUID
		score       float64
	}
	remaining := append([]*entities.Candidate(nil), candidates...)
	var chosen []*entities.Candidate
	var resultList []result
	for len(remaining) > 0 {
		scores := make(map[uuid.UUID]float64, len(remaining))
		for _, candidate := range remaining {
			maxOverlap := 0.0
			for _, previous := range chosen {
				maxOverlap = math.Max(maxOverlap, util.CosineSimilarity(candidate.Embedding, previous.Embedding))
			}
			scores[candidate.ID()] = candidate.Relevance * (1 - maxOverlap)
		}
		sort.Slice(remaining, func(i, j int) bool {
			left, right := scores[remaining[i].ID()], scores[remaining[j].ID()]
			if left == right {
				return remaining[i].ID().String() < remaining[j].ID().String()
			}
			return left > right
		})
		best := remaining[0]
		remaining = remaining[1:]
		chosen = append(chosen, best)
		resultList = append(resultList, result{CandidateID: best.ID(), score: scores[best.ID()]})
	}
	return resultList
}

// TestEmbeddingCacheDetailed tests the LRU embedding cache thoroughly
func TestEmbeddingCacheDetailed(t *testing.T) {
	tests := []struct {
		name    string
		maxSize int
		ops     []cacheOp
	}{
		{
			name:    "basic add and get",
			maxSize: 3,
			ops: []cacheOp{
				{op: "set", key: "a", vec: []float32{1.0, 2.0}},
				{op: "get", key: "a", expectFound: true, expectVec: []float32{1.0, 2.0}},
			},
		},
		{
			name:    "eviction when max size reached",
			maxSize: 2,
			ops: []cacheOp{
				{op: "set", key: "a", vec: []float32{1.0}},
				{op: "set", key: "b", vec: []float32{2.0}},
				{op: "set", key: "c", vec: []float32{3.0}}, // Should evict "a"
				{op: "get", key: "a", expectFound: false},
				{op: "get", key: "b", expectFound: true},
				{op: "get", key: "c", expectFound: true},
			},
		},
		{
			name:    "no duplicates on update",
			maxSize: 2,
			ops: []cacheOp{
				// After each set, the order is updated
				{op: "set", key: "a", vec: []float32{1.0}}, // order: [a]
				{op: "set", key: "a", vec: []float32{1.1}}, // a already exists, moves to end: [a]
				{op: "set", key: "b", vec: []float32{2.0}}, // order: [a, b]
				{op: "set", key: "c", vec: []float32{3.0}}, // Evicts "a" (at front): [b, c]
				{op: "get", key: "a", expectFound: false},
				{op: "get", key: "b", expectFound: true},
				{op: "get", key: "c", expectFound: true},
			},
		},
		{
			name:    "access updates LRU order",
			maxSize: 2,
			ops: []cacheOp{
				{op: "set", key: "a", vec: []float32{1.0}}, // order (MRU→LRU): [a]
				{op: "set", key: "b", vec: []float32{2.0}}, // order: [b, a]
				// get("a") promotes "a" to MRU: order becomes [a, b]
				{op: "get", key: "a", expectFound: true},
				// Adding "c" evicts the LRU entry, which is now "b"
				{op: "set", key: "c", vec: []float32{3.0}}, // evicts b → [c, a]
				{op: "get", key: "a", expectFound: true},   // "a" is still present
				{op: "get", key: "b", expectFound: false},  // "b" was evicted
				{op: "get", key: "c", expectFound: true},
			},
		},
		{
			name:    "multiple updates same key",
			maxSize: 2,
			ops: []cacheOp{
				{op: "set", key: "a", vec: []float32{1.0}},
				{op: "set", key: "a", vec: []float32{1.1}},
				{op: "set", key: "a", vec: []float32{1.2}},
				{op: "set", key: "a", vec: []float32{1.3}},
				{op: "get", key: "a", expectFound: true, expectVec: []float32{1.3}},
			},
		},
		{
			name:    "cache size 1",
			maxSize: 1,
			ops: []cacheOp{
				{op: "set", key: "a", vec: []float32{1.0}},
				{op: "set", key: "b", vec: []float32{2.0}}, // Evicts "a"
				{op: "get", key: "a", expectFound: false},
				{op: "get", key: "b", expectFound: true},
				{op: "set", key: "c", vec: []float32{3.0}}, // Evicts "b"
				{op: "get", key: "b", expectFound: false},
				{op: "get", key: "c", expectFound: true},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cache := newEmbeddingCache(tt.maxSize)

			for _, op := range tt.ops {
				switch op.op {
				case "set":
					cache.set(op.key, op.vec)
				case "get":
					vec, found := cache.get(op.key)
					if found != op.expectFound {
						t.Errorf("get(%s) found=%v, expected %v", op.key, found, op.expectFound)
					}
					if op.expectFound && op.expectVec != nil {
						if len(vec) != len(op.expectVec) {
							t.Errorf("get(%s) vec length=%d, expected %d", op.key, len(vec), len(op.expectVec))
						} else {
							for i := range vec {
								if vec[i] != op.expectVec[i] {
									t.Errorf("get(%s) vec[%d]=%v, expected %v", op.key, i, vec[i], op.expectVec[i])
									break
								}
							}
						}
					}
				}
			}
		})
	}
}

type cacheOp struct {
	op          string
	key         string
	vec         []float32
	expectFound bool
	expectVec   []float32
}

// TestCosineSimilarity tests the cosine similarity function
func TestCosineSimilarity(t *testing.T) {
	tests := []struct {
		name     string
		a        []float32
		b        []float32
		expected float64
	}{
		{
			name:     "identical vectors",
			a:        []float32{1, 0, 0},
			b:        []float32{1, 0, 0},
			expected: 1.0,
		},
		{
			name:     "opposite vectors",
			a:        []float32{1, 0, 0},
			b:        []float32{-1, 0, 0},
			expected: -1.0,
		},
		{
			name:     "orthogonal vectors",
			a:        []float32{1, 0, 0},
			b:        []float32{0, 1, 0},
			expected: 0.0,
		},
		{
			name:     "45 degree angle",
			a:        []float32{1, 0},
			b:        []float32{1, 1},
			expected: 1.0 / math.Sqrt(2),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := util.CosineSimilarity(tt.a, tt.b)
			if math.Abs(result-tt.expected) > 0.0001 {
				t.Errorf("CosineSimilarity() = %v, want %v", result, tt.expected)
			}
		})
	}
}

// TestScoreCandidates tests candidate scoring
func TestScoreCandidates(t *testing.T) {
	interactor := createTestInteractor(nil)

	// Create test candidates
	now := time.Now()
	candidates := []*entities.Candidate{
		createTestCandidateWithData("1", now.Add(-1*time.Hour), 10, 100),
		createTestCandidateWithData("2", now.Add(-24*time.Hour), 20, 200),
	}

	queryVec := make([]float32, 384)
	queryVec[0] = 1.0

	scored := interactor.scoreCandidates(candidates, queryVec, nil)

	// Verify all candidates have scores
	for _, c := range scored {
		if c.Relevance < 0 || c.Relevance > 1 {
			t.Errorf("Relevance out of range: %f", c.Relevance)
		}
		if c.Density < 0 || c.Density > 1 {
			t.Errorf("Density out of range: %f", c.Density)
		}
		if c.Recency <= 0 || c.Recency > 1 {
			t.Errorf("Recency out of range: %f", c.Recency)
		}
		if c.Score <= 0 {
			t.Errorf("Score should be positive: %f", c.Score)
		}
	}
}

// TestAdaptiveThreshold tests dynamic threshold computation
func TestAdaptiveThreshold(t *testing.T) {
	interactor := createTestInteractor(nil)

	tests := []struct {
		name    string
		scores  []float64
		wantMin float64
		wantMax float64
	}{
		{"sparse corpus", []float64{0.9, 0.8}, 0.3, 0.3}, // < 3 scores -> fixed 0.3
		{"tight cluster", []float64{0.6, 0.62, 0.58, 0.61}, 0.15, 0.75},
		{"spread out", []float64{0.9, 0.8, 0.5, 0.4, 0.3}, 0.15, 0.75},
		{"high floor", []float64{0.95, 0.94, 0.96}, 0.15, 0.75},
		{"low ceiling", []float64{0.1, 0.12, 0.11}, 0.15, 0.15},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := interactor.adaptiveThreshold(tt.scores)
			if got < tt.wantMin || got > tt.wantMax {
				t.Errorf("adaptiveThreshold(%v) = %f, want between %f and %f", tt.scores, got, tt.wantMin, tt.wantMax)
			}
		})
	}
}

// TestPruneCandidates tests the adaptive confidence pruning
func TestPruneCandidates(t *testing.T) {
	interactor := createTestInteractor(nil)
	interactor.earlyPruningThreshold = 0.5

	now := time.Now()
	candidates := []*entities.Candidate{
		createTestCandidateWithRelevance("1", now, 0.8),
		createTestCandidateWithRelevance("2", now, 0.6),
		createTestCandidateWithRelevance("3", now, 0.3),
	}
	for i, score := range []float64{.8, .6, .3} {
		candidates[i].Score = score
	}

	pruned := interactor.pruneCandidates(candidates)

	// Relevance remains a ranking factor; eligibility uses extraction confidence.
	if len(pruned) != 3 {
		t.Errorf("Expected all three confident candidates, got %d", len(pruned))
	}
}

// TestExecute_ExtremeBudgets tests edge cases for budget parameter
func TestExecute_ExtremeBudgets(t *testing.T) {
	now := time.Now()
	candidates := []*entities.Candidate{
		createTestCandidateWithScoreAndTokens("high", now, 0.9, 30),
	}
	interactor := createTestInteractor(candidates)
	ctx := context.Background()

	tests := []struct {
		name       string
		budget     int
		expectZero bool
	}{
		{"budget zero uses default", 0, false},
		{"budget one gets compact effective floor", 1, false},
		{"budget fits a compact reference", 40, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			output, err := interactor.Execute(ctx, RecallMemoryInput{Query: "test", Budget: tt.budget})
			if err != nil {
				t.Fatalf("Execute failed: %v", err)
			}
			if tt.expectZero && len(output.Memories) != 0 {
				t.Errorf("expected 0 memories for budget=%d, got %d", tt.budget, len(output.Memories))
			}
		})
	}
}

func TestExecuteRejectsInvalidRecallBudget(t *testing.T) {
	interactor := createTestInteractor(nil)
	for _, budget := range []int{-1, 100001} {
		_, err := interactor.Execute(context.Background(), RecallMemoryInput{Query: "valid query", Budget: budget})
		if !errors.Is(err, ErrInvalidRecallBudget) {
			t.Errorf("Execute budget %d error = %v, want invalid recall budget", budget, err)
		}
	}
}

func TestExecuteRecallBudgetRangeAndNormalization(t *testing.T) {
	candidate := createTestCandidateWithScore("budget-contract", time.Now(), .9, 1200)
	interactor := createTestInteractor([]*entities.Candidate{candidate})
	interactor.defaultBudget = 100

	tests := []struct {
		name       string
		query      string
		budget     int
		wantUsed   float64
		wantMax    int
		wantMemory bool
	}{
		{name: "configured default for zero", query: "one two three four five", budget: 0, wantUsed: 13, wantMax: 100, wantMemory: true},
		{name: "short query reduction", query: "short query", budget: 100, wantUsed: 16.25, wantMax: 100, wantMemory: true},
		{name: "long query cannot increase request", query: strings.Repeat("word ", 51), budget: 100, wantUsed: 13, wantMax: 100, wantMemory: true},
		{name: "minimum effective floor keeps compact recall possible", query: "short query", budget: 1, wantUsed: 40.625, wantMax: 32, wantMemory: true},
		{name: "maximum is accepted", query: "one two three four five", budget: 100000, wantUsed: .013, wantMax: 100000, wantMemory: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, err := interactor.Execute(context.Background(), RecallMemoryInput{Query: tt.query, Budget: tt.budget})
			if err != nil {
				t.Fatalf("Execute failed: %v", err)
			}
			if out.TotalTokens > tt.wantMax {
				t.Fatalf("estimated token cost %d exceeds hard maximum %d", out.TotalTokens, tt.wantMax)
			}
			if out.BudgetUnit != "estimated_tokens" {
				t.Fatalf("budget unit = %q, want estimated_tokens", out.BudgetUnit)
			}
			if len(out.Memories) > 0 != tt.wantMemory {
				t.Fatalf("selected %d memories, want memory selected=%v", len(out.Memories), tt.wantMemory)
			}
			if math.Abs(out.BudgetUsed-tt.wantUsed) > .001 {
				t.Fatalf("BudgetUsed = %.3f, want %.3f", out.BudgetUsed, tt.wantUsed)
			}
		})
	}
}

func TestExecuteBudgetFloorKeepsSeedWithinReducedEffectiveBudget(t *testing.T) {
	candidate := createTestCandidateWithScore("minimum-seed", time.Now(), .9, 20)
	candidate.Verbatim.Content = "x"
	interactor := createTestInteractor([]*entities.Candidate{candidate})

	out, err := interactor.Execute(context.Background(), RecallMemoryInput{Query: "short query", Budget: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Memories) != 1 {
		t.Fatalf("selected %d memories, want one compact seed", len(out.Memories))
	}
	if out.TotalTokens > 32 {
		t.Fatalf("seed cost %d exceeds minimum effective budget 32", out.TotalTokens)
	}
	if out.Memories[0].Mode != valueobjects.ModeVerbatim {
		t.Fatalf("selected mode = %v, want the fitting verbatim seed", out.Memories[0].Mode)
	}
}

// TestCalculateTokenCost tests token cost calculation
func TestCalculateTokenCost(t *testing.T) {
	interactor := createTestInteractor(nil)

	c := &entities.Candidate{
		Verbatim: &entities.Verbatim{
			TokenCount: 100,
		},
		Memory: &entities.Fingerprint{
			TokenEstimate: 50,
		},
	}

	tests := []struct {
		mode     valueobjects.RenderMode
		expected int
	}{
		{valueobjects.ModeHeader, EstimateBudgetCost("Header: " + c.ID().String())},
		{valueobjects.ModeFingerprint, EstimateBudgetCost("Fingerprint: " + c.ID().String())},
		{valueobjects.ModeVerbatim, 0},
	}

	for _, tt := range tests {
		result := interactor.calculateTokenCost(c, tt.mode)
		if result != tt.expected {
			t.Errorf("calculateTokenCost(%v) = %d, want %d", tt.mode, result, tt.expected)
		}
	}
}

// TestEmbeddingCache tests the LRU embedding cache
func TestEmbeddingCache(t *testing.T) {
	cache := newEmbeddingCache(2)

	// Add items
	vec1 := []float32{1.0, 2.0, 3.0}
	vec2 := []float32{4.0, 5.0, 6.0}
	vec3 := []float32{7.0, 8.0, 9.0}

	cache.set("key1", vec1)
	cache.set("key2", vec2)

	// Retrieve key1 — this promotes it to most-recently-used.
	// After this get(), LRU order is: key2 (oldest) → key1 (newest).
	if v, ok := cache.get("key1"); !ok {
		t.Error("Expected to find key1")
	} else if len(v) != 3 || v[0] != 1.0 {
		t.Error("Retrieved wrong value for key1")
	}

	// Add third item: cache is full, so the LRU entry (key2) is evicted.
	cache.set("key3", vec3)

	// key2 should be evicted (it was least-recently used after the get above)
	if _, ok := cache.get("key2"); ok {
		t.Error("Expected key2 to be evicted (LRU)")
	}

	// key1 and key3 should still exist
	if _, ok := cache.get("key1"); !ok {
		t.Error("Expected to find key1")
	}
	if _, ok := cache.get("key3"); !ok {
		t.Error("Expected to find key3")
	}
}

func TestFitRenderedModeUsesAvailableBudget(t *testing.T) {
	interactor := createTestInteractor(nil)
	candidate := createTestCandidateWithScore("mode-by-fit", time.Now(), .9, 500)
	candidate.Verbatim.Content = strings.TrimSpace(strings.Repeat("full memory evidence ", 100))
	mode, _, cost, fits := interactor.fitRenderedMode(candidate, valueobjects.ModeVerbatim, 50)
	if !fits || mode != valueobjects.ModeHeader || cost > 50 {
		t.Fatalf("mode under 50 estimated tokens = %v, cost %d, fits %v; want informative header", mode, cost, fits)
	}
	mode, _, cost, fits = interactor.fitRenderedMode(candidate, valueobjects.ModeVerbatim, 2000)
	if !fits || mode != valueobjects.ModeVerbatim || cost > 2000 {
		t.Fatalf("mode under 2000 estimated tokens = %v, cost %d, fits %v; want verbatim", mode, cost, fits)
	}
}

// TestConcurrency tests thread-safety of embedding cache
func TestConcurrency(t *testing.T) {
	cache := newEmbeddingCache(100)
	vec := make([]float32, 384)

	// Concurrent writes
	done := make(chan bool, 10)
	for i := 0; i < 10; i++ {
		go func(idx int) {
			for j := 0; j < 100; j++ {
				key := string(rune('a' + idx))
				cache.set(key, vec)
			}
			done <- true
		}(i)
	}

	// Concurrent reads
	for i := 0; i < 10; i++ {
		go func(idx int) {
			for j := 0; j < 100; j++ {
				key := string(rune('a' + idx))
				cache.get(key)
			}
			done <- true
		}(i)
	}

	// Wait for all goroutines
	for i := 0; i < 20; i++ {
		<-done
	}

	// Cache should still be functional
	cache.set("final", []float32{1.0, 2.0, 3.0})
	if v, ok := cache.get("final"); !ok || v[0] != 1.0 {
		t.Error("Cache not functional after concurrent access")
	}
}

// Benchmarks
func BenchmarkCosineSimilarity(b *testing.B) {
	a := make([]float32, 384)
	b_vec := make([]float32, 384)
	for i := 0; i < 384; i++ {
		a[i] = float32(i) / 384.0
		b_vec[i] = float32(384-i) / 384.0
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		util.CosineSimilarity(a, b_vec)
	}
}

func BenchmarkEmbeddingCache(b *testing.B) {
	cache := newEmbeddingCache(1000)
	vec := make([]float32, 384)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		key := string(rune(i % 100))
		cache.set(key, vec)
		cache.get(key)
	}
}

// BenchmarkSelectGreedy benchmarks the greedy selection algorithm
func BenchmarkSelectGreedy(b *testing.B) {
	uc := createTestInteractor(nil)
	now := time.Now()

	// Create 100 candidates with varying scores
	candidates := make([]*entities.Candidate, 100)
	for i := 0; i < 100; i++ {
		score := 0.95 - float64(i)*0.009 // Decreasing scores from 0.95 to 0.05
		candidates[i] = createTestCandidateWithScoreAndTokens(
			string(rune('a'+i%26))+string(rune('0'+i/26)),
			now.Add(-time.Duration(i)*time.Hour),
			score,
			50,
		)
	}

	queryVec := createQueryVector(1.0)
	scored := uc.scoreCandidates(candidates, queryVec, nil)
	pruned := uc.pruneCandidates(scored)

	ctx := context.Background()

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		// Work on a copy to avoid modifying original data between iterations
		prunedCopy := make([]*entities.Candidate, len(pruned))
		copy(prunedCopy, pruned)
		uc.selectGreedy(ctx, prunedCopy, 4000, nil)
	}
}

// Helper function - generate valid UUIDs from simple IDs
func createTestCandidateWithData(id string, createdAt time.Time, factCount, tokenCount int) *entities.Candidate {
	uid := uuid.New()
	// Create a non-zero embedding for valid cosine similarity
	embedding := make([]float32, 384)
	embedding[0] = 1.0 // Non-zero vector for valid similarity calculation
	return &entities.Candidate{
		Memory: &entities.Fingerprint{
			ID:            uid,
			FactCount:     factCount,
			TokenEstimate: tokenCount / 2,
			Type:          valueobjects.TypeSessionNote,
		},
		Verbatim: &entities.Verbatim{
			ID:         uid,
			TokenCount: tokenCount,
			CreatedAt:  createdAt,
		},
		Embedding:            embedding,
		ExtractionConfidence: 1,
	}
}

func createTestCandidateWithType(id string, createdAt time.Time, factCount, tokenCount int, memType valueobjects.MemoryType) *entities.Candidate {
	c := createTestCandidateWithData(id, createdAt, factCount, tokenCount)
	c.Memory.Type = memType
	return c
}

func createTestCandidateWithRelevance(id string, createdAt time.Time, relevance float64) *entities.Candidate {
	c := createTestCandidateWithData(id, createdAt, 10, 100)
	c.Relevance = relevance
	return c
}

func createTestCandidateWithScore(id string, createdAt time.Time, score float64, tokens int) *entities.Candidate {
	uid := uuid.New()
	embedding := make([]float32, 384)
	embedding[0] = float32(score)
	return &entities.Candidate{
		Memory: &entities.Fingerprint{
			ID:            uid,
			FactCount:     int(score * 100),
			TokenEstimate: tokens / 2,
			Type:          valueobjects.TypeSessionNote,
		},
		Verbatim: &entities.Verbatim{
			ID:         uid,
			TokenCount: tokens,
			CreatedAt:  createdAt,
		},
		Embedding:            embedding,
		Score:                score,
		ExtractionConfidence: 1,
	}
}

func createTestCandidateWithScoreAndTokens(id string, createdAt time.Time, score float64, tokens int) *entities.Candidate {
	return createTestCandidateWithScore(id, createdAt, score, tokens)
}

func createQueryVector(val float32) []float32 {
	vec := make([]float32, 384)
	vec[0] = val
	return vec
}

func strPtr(s string) *string {
	return &s
}

type recordingRecallVectorStore struct {
	mockRecallVectorStore
	mu            sync.Mutex
	denseLimits   []int
	lexicalLimits []int
}

func (m *recordingRecallVectorStore) Search(ctx context.Context, vector []float32, limit int, wing, room *string) ([]*entities.Candidate, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.denseLimits = append(m.denseLimits, limit)
	return nil, nil
}

func (m *recordingRecallVectorStore) SearchLexical(ctx context.Context, query string, limit int, wing, room *string) ([]*entities.Candidate, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lexicalLimits = append(m.lexicalLimits, limit)
	return nil, nil
}

func TestRelevanceSeedsPrioritiseScoreWithinReservedBudget(t *testing.T) {
	uc := NewRecallMemory(&mockRecallVectorStore{}, &mockRecallOverlapCache{}, &mockRecallCausalGraph{},
		&mockRecallEmbedder{}, &mockRecallRenderer{}, DefaultRecallMemoryConfig(), nil, nil)

	long := createTestCandidateWithScore("long", time.Now(), 0.7, 143)
	long.Verbatim.Content = strings.Repeat("word ", 100)
	candidates := []*entities.Candidate{long}
	for i := 0; i < 5; i++ {
		short := createTestCandidateWithScore(fmt.Sprintf("short-%d", i), time.Now(), 0.6, 10)
		short.Verbatim.Content = strings.Repeat("x ", 7)
		candidates = append(candidates, short)
	}

	seeds, seedCandidates := uc.relevanceSeeds(candidates, 1024)
	if len(seeds) == 0 || seeds[0].CandidateID != long.ID() {
		t.Fatalf("relevance seeds = %+v, want the long high-score candidate first", seeds)
	}
	if len(seedCandidates) != len(seeds) {
		t.Fatalf("seed candidates = %d, seeds = %d; want one candidate per seed", len(seedCandidates), len(seeds))
	}
	total := 0
	for _, seed := range seeds {
		total += seed.TokenCost
	}
	if total > 154 {
		t.Fatalf("seed cost = %d, want at most 15%% of 1024 (154)", total)
	}
}

func TestExecuteRanksNonSeedByFinalScoreBeforeOverlappedSeed(t *testing.T) {
	now := time.Now()
	first := createTestCandidateWithScore("overlap-first", now, 0.9, 20)
	second := createTestCandidateWithScore("overlap-second", now, 0.9, 20)
	independent := createTestCandidateWithScore("independent", now.Add(-24*time.Hour), 0.6, 60)
	first.Verbatim.Content = strings.Repeat("word ", 10)
	second.Verbatim.Content = strings.Repeat("word ", 10)
	independent.Verbatim.Content = strings.Repeat("word ", 40)
	first.Embedding = createQueryVector(1)
	second.Embedding = createQueryVector(1)
	independent.Embedding = createQueryVector(1)
	independent.Embedding[1] = 0.6

	config := DefaultRecallMemoryConfig()
	config.QueryExpansionEnabled = false
	config.SearchTimeClusteringEnabled = false
	embedder := &mockRecallEmbedder{encodeFunc: func(ctx context.Context, text string) ([]float32, error) {
		return createQueryVector(1), nil
	}}
	uc := NewRecallMemory(&mockRecallVectorStore{candidates: []*entities.Candidate{first, second, independent}},
		&mockRecallOverlapCache{}, &mockRecallCausalGraph{}, embedder, &mockRecallRenderer{}, config, nil, nil)

	out, err := uc.Execute(context.Background(), RecallMemoryInput{
		Query: "a longer query with enough words", Budget: 300,
	})
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if len(out.Memories) != 3 {
		t.Fatalf("selected %d memories, want 3", len(out.Memories))
	}
	if out.Memories[0].CandidateID != independent.ID() {
		t.Fatalf("first memory = %s, want independent non-seed %s: seeds keep pre-rescore confidence", out.Memories[0].CandidateID, independent.ID())
	}
}

func TestExecuteRespectsBudgetWithRelevanceSeeds(t *testing.T) {
	long := createTestCandidateWithScore("long", time.Now(), 0.7, 143)
	long.Verbatim.Content = strings.Repeat("word ", 100)
	candidates := []*entities.Candidate{long}
	for i := 0; i < 5; i++ {
		short := createTestCandidateWithScore(fmt.Sprintf("short-%d", i), time.Now(), 0.6, 10)
		short.Verbatim.Content = strings.Repeat("x ", 7)
		candidates = append(candidates, short)
	}
	config := DefaultRecallMemoryConfig()
	config.QueryExpansionEnabled = false
	config.SearchTimeClusteringEnabled = false
	uc := NewRecallMemory(&mockRecallVectorStore{candidates: candidates}, &mockRecallOverlapCache{},
		&mockRecallCausalGraph{}, &mockRecallEmbedder{}, &mockRecallRenderer{}, config, nil, nil)

	out, err := uc.Execute(context.Background(), RecallMemoryInput{
		Query: "a longer query with enough words", Budget: 1024,
	})
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if out.TotalTokens > 1024 {
		t.Fatalf("total tokens = %d, want at most 1024 with relevance seeds", out.TotalTokens)
	}
	if len(out.Memories) == 0 {
		t.Fatal("Execute returned no memories")
	}
	foundLong := false
	for _, memory := range out.Memories {
		if memory.CandidateID == long.ID() {
			foundLong = true
			break
		}
	}
	if !foundLong {
		t.Fatal("long high-score candidate was not reserved by the relevance slot")
	}
}

func TestRelevanceSeedsHandleTinyBudgetsAndEqualScores(t *testing.T) {
	uc := NewRecallMemory(&mockRecallVectorStore{}, &mockRecallOverlapCache{}, &mockRecallCausalGraph{},
		&mockRecallEmbedder{}, &mockRecallRenderer{}, DefaultRecallMemoryConfig(), nil, nil)
	for _, budget := range []int{0, 1, 2} {
		first := createTestCandidateWithScore("first", time.Now(), 0.5, 10)
		first.Verbatim.Content = "word"
		seeds, seedCandidates := uc.relevanceSeeds([]*entities.Candidate{first}, budget)
		if len(seeds) != 0 || len(seedCandidates) != 0 {
			t.Fatalf("budget %d produced %d seeds, want none", budget, len(seeds))
		}
	}

	low := createTestCandidateWithScore("low-uuid", time.Now(), 0.7, 10)
	high := createTestCandidateWithScore("high-uuid", time.Now(), 0.7, 10)
	low.Verbatim.Content = "word"
	high.Verbatim.Content = "word"
	seeds, _ := uc.relevanceSeeds([]*entities.Candidate{low, high}, 1024)
	if len(seeds) != 2 {
		t.Fatalf("equal-score seeds = %d, want 2", len(seeds))
	}
	wantFirst := low.ID().String()
	if high.ID().String() < wantFirst {
		wantFirst = high.ID().String()
	}
	if seeds[0].CandidateID.String() != wantFirst {
		t.Fatalf("equal-score tie-break = %s, want %s", seeds[0].CandidateID, wantFirst)
	}
}

func TestExecuteDoesNotDoubleCountPreferenceAndRelevanceSeeds(t *testing.T) {
	primary := createTestCandidateWithScore("primary", time.Now(), 0.9, 20)
	primary.Verbatim.Content = strings.Repeat("word ", 10)
	general := createTestCandidateWithScore("preference", time.Now(), 0.8, 20)
	general.Verbatim.Content = strings.Repeat("word ", 10)
	general.Verbatim.Kind = valueobjects.KindUser
	store := &mockRecallVectorStore{candidates: []*entities.Candidate{primary}}
	config := DefaultRecallMemoryConfig()
	config.QueryExpansionEnabled = false
	config.SearchTimeClusteringEnabled = false
	uc := NewRecallMemory(store, &mockRecallOverlapCache{}, &mockRecallCausalGraph{},
		&mockRecallEmbedder{}, &mockRecallRenderer{}, config, nil, nil)
	uc.tagRepo = nil

	// The general-wing search returns the preference candidate while the
	// primary search returns the relevance candidate.
	uc.vectorStore = &mockRecallVectorStore{
		candidates:        []*entities.Candidate{primary},
		lexicalCandidates: []*entities.Candidate{general},
		searchFunc: func(ctx context.Context, vector []float32, limit int, wing, room *string) ([]*entities.Candidate, error) {
			if wing != nil && *wing == "general" {
				return []*entities.Candidate{general}, nil
			}
			return []*entities.Candidate{primary}, nil
		},
	}

	out, err := uc.Execute(context.Background(), RecallMemoryInput{
		Query: "a longer query with enough words", Budget: 500,
	})
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	seen := make(map[uuid.UUID]bool, len(out.Memories))
	for _, memory := range out.Memories {
		if seen[memory.CandidateID] {
			t.Fatalf("duplicate selected memory %s", memory.CandidateID)
		}
		seen[memory.CandidateID] = true
	}
	if out.TotalTokens > 500 {
		t.Fatalf("total tokens = %d, want at most 500", out.TotalTokens)
	}
}

func TestExpandQueryKeepsTemporalQuestionWords(t *testing.T) {
	variants := expandQuery("when did caroline go to the group", 3)
	if len(variants) < 2 {
		t.Fatalf("expandQuery returned %d variants, want at least an original and a keyword variant", len(variants))
	}
	if !strings.Contains(variants[1], "when") {
		t.Fatalf("keyword variant %q dropped the temporal question word", variants[1])
	}
}

func TestQueryEmbeddingWeightsOriginalVariant(t *testing.T) {
	config := DefaultRecallMemoryConfig()
	config.QueryExpansionEnabled = true
	config.QueryExpansionNumVariants = 1
	embedder := &mockRecallEmbedder{encodeFunc: func(ctx context.Context, text string) ([]float32, error) {
		if text == "When did X happen?" {
			return []float32{1, 0, 0}, nil
		}
		return []float32{0, 1, 0}, nil
	}}
	uc := NewRecallMemory(&mockRecallVectorStore{}, &mockRecallOverlapCache{}, &mockRecallCausalGraph{},
		embedder, &mockRecallRenderer{}, config, nil, nil)

	vec, err := uc.getQueryEmbedding(context.Background(), "When did X happen?")
	if err != nil {
		t.Fatalf("getQueryEmbedding failed: %v", err)
	}
	want := []float32{0.6, 0.4, 0}
	if len(vec) != len(want) {
		t.Fatalf("vector length = %d, want %d", len(vec), len(want))
	}
	for i := range want {
		if math.Abs(float64(vec[i]-want[i])) > 1e-6 {
			t.Fatalf("vector = %v, want %v (original must outweigh the expansion)", vec, want)
		}
	}
}

func TestRecallRequestsConfiguredCandidateDepth(t *testing.T) {
	store := &recordingRecallVectorStore{}
	config := DefaultRecallMemoryConfig()
	config.QueryExpansionEnabled = false
	uc := NewRecallMemory(store, &mockRecallOverlapCache{}, &mockRecallCausalGraph{},
		&mockRecallEmbedder{}, &mockRecallRenderer{}, config, nil, nil)

	if _, err := uc.Execute(context.Background(), RecallMemoryInput{
		Query: "a longer query with several words", Budget: 1000,
	}); err != nil {
		t.Fatalf("Execute failed: %v", err)
	}

	if len(store.denseLimits) == 0 || store.denseLimits[0] != 200 {
		t.Fatalf("primary dense search limit = %v, want first request of 200", store.denseLimits)
	}
	if len(store.lexicalLimits) == 0 || store.lexicalLimits[0] != 200 {
		t.Fatalf("primary lexical search limit = %v, want first request of 200", store.lexicalLimits)
	}
}

func TestExecuteRanksSelectedMemoriesByFinalScore(t *testing.T) {
	now := time.Now()
	high := createTestCandidateWithScore("high-score", now, 0.9, 100)
	cheap := createTestCandidateWithScore("cheap", now, 0.8, 10)
	// Orthogonal embeddings keep the overlap penalty out of the final score.
	high.Embedding = createQueryVector(1)
	cheap.Embedding = createQueryVector(0)
	cheap.Embedding[1] = 1
	// The greedy allocator packs by gain per token, so the short memory is
	// selected first. Final scores are computed after selection; the public
	// result must be ranked by those scores, not by packing order.
	high.Verbatim.Content = strings.Repeat("word ", 30)
	cheap.Verbatim.Content = "x"

	config := DefaultRecallMemoryConfig()
	config.QueryExpansionEnabled = false
	config.SearchTimeClusteringEnabled = false
	embedder := &mockRecallEmbedder{encodeFunc: func(ctx context.Context, text string) ([]float32, error) {
		query := createQueryVector(1)
		query[1] = 0.1
		return query, nil
	}}
	uc := NewRecallMemory(
		&mockRecallVectorStore{candidates: []*entities.Candidate{high, cheap}},
		&mockRecallOverlapCache{}, &mockRecallCausalGraph{}, embedder,
		&mockRecallRenderer{}, config, &mockRecallMetricsCollector{}, nil,
	)

	out, err := uc.Execute(context.Background(), RecallMemoryInput{Query: "query", Budget: 300})
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if len(out.Memories) != 2 {
		t.Fatalf("selected %d memories, want 2", len(out.Memories))
	}
	if out.Memories[0].CandidateID != high.ID() {
		t.Fatalf("first memory = %s, want higher-score %s (allocation order leaked into ranking)", out.Memories[0].CandidateID, high.ID())
	}
	if out.Memories[1].CandidateID != cheap.ID() {
		t.Fatalf("second memory = %s, want lower-score %s", out.Memories[1].CandidateID, cheap.ID())
	}
}

// Ensure interfaces are implemented
var _ ports.Embedder = (*mockRecallEmbedder)(nil)
var _ ports.OverlapCache = (*mockRecallOverlapCache)(nil)
var _ ports.CausalGraph = (*mockRecallCausalGraph)(nil)
var _ ports.VectorStore = (*mockRecallVectorStore)(nil)
var _ ports.FingerprintRenderer = (*mockRecallRenderer)(nil)
var _ ports.MetricsCollector = (*mockRecallMetricsCollector)(nil)

type countingRecallOverlapCache struct {
	data map[string]float64
	gets int
	sets int
}

func (c *countingRecallOverlapCache) key(idA, idB uuid.UUID) string {
	left, right := idA.String(), idB.String()
	if left > right {
		left, right = right, left
	}
	return left + ":" + right
}

func (c *countingRecallOverlapCache) Get(_ context.Context, idA, idB uuid.UUID) (float64, bool) {
	c.gets++
	if c.data == nil {
		return 0, false
	}
	value, ok := c.data[c.key(idA, idB)]
	return value, ok
}

func (c *countingRecallOverlapCache) Set(_ context.Context, idA, idB uuid.UUID, similarity float64) {
	c.sets++
	if c.data == nil {
		c.data = make(map[string]float64)
	}
	c.data[c.key(idA, idB)] = similarity
}

func TestSelectGreedyOverlapCacheTouchesEachPairOnce(t *testing.T) {
	const candidateCount = 6
	candidates := make([]*entities.Candidate, 0, candidateCount)
	for i := 0; i < candidateCount; i++ {
		candidate := createTestCandidateWithScore(fmt.Sprintf("candidate-%d", i), time.Now(), 0.9, 10)
		candidate.Embedding = make([]float32, candidateCount)
		candidate.Embedding[i] = 1
		candidate.Verbatim.Content = "x"
		candidate.Relevance = 1
		candidate.Density = 1
		candidate.Recency = 1
		candidate.ExtractionConfidence = 1
		candidate.ValidationFreshness = 1
		candidate.LifecycleFactor = 1
		candidate.BeliefCalibration = 1
		candidates = append(candidates, candidate)
	}

	cache := &countingRecallOverlapCache{}
	uc := NewRecallMemory(&mockRecallVectorStore{}, cache, &mockRecallCausalGraph{},
		&mockRecallEmbedder{}, &mockRecallRenderer{}, DefaultRecallMemoryConfig(), nil, nil)
	selected := uc.selectGreedy(context.Background(), candidates, 10000, nil)
	if len(selected) != candidateCount {
		t.Fatalf("selected %d memories, want %d", len(selected), candidateCount)
	}

	uniquePairs := candidateCount * (candidateCount - 1) / 2
	if cache.gets > uniquePairs {
		t.Fatalf("overlap cache Get called %d times, want at most %d unique pairs", cache.gets, uniquePairs)
	}
	if cache.sets > uniquePairs {
		t.Fatalf("overlap cache Set called %d times, want at most %d unique pairs", cache.sets, uniquePairs)
	}
}

// ----------------------------------------------------------------------------
// adaptiveThresholdMeanStddev
// ----------------------------------------------------------------------------

func TestAdaptiveThresholdMeanStddev_FewScores(t *testing.T) {
	// < 3 scores → fixed fallback of 0.3
	if got := adaptiveThresholdMeanStddev([]float64{0.8, 0.9}); got != 0.3 {
		t.Errorf("expected 0.3, got %f", got)
	}
	if got := adaptiveThresholdMeanStddev(nil); got != 0.3 {
		t.Errorf("expected 0.3 for nil, got %f", got)
	}
}

func TestAdaptiveThresholdMeanStddev_MeanMinusStddev(t *testing.T) {
	// scores [0.6, 0.7, 0.8] → mean=0.7, variance=((0.1)²+(0)²+(0.1)²)/3≈0.00667, stddev≈0.0816
	// threshold ≈ 0.7 - 0.0816 ≈ 0.618
	scores := []float64{0.6, 0.7, 0.8}
	got := adaptiveThresholdMeanStddev(scores)
	if got < 0.55 || got > 0.7 {
		t.Errorf("expected threshold in [0.55, 0.70], got %f", got)
	}
}

func TestAdaptiveThresholdMeanStddev_IdenticalScores(t *testing.T) {
	// All same → stddev=0 → threshold = mean
	scores := []float64{0.5, 0.5, 0.5}
	got := adaptiveThresholdMeanStddev(scores)
	if math.Abs(got-0.5) > 1e-9 {
		t.Errorf("expected 0.5 for identical scores, got %f", got)
	}
}

// ----------------------------------------------------------------------------
// adaptiveThresholdElbow
// ----------------------------------------------------------------------------

func TestAdaptiveThresholdElbow_FewScores(t *testing.T) {
	// < 3 scores → fixed 0.3
	if got := adaptiveThresholdElbow([]float64{0.9}); got != 0.3 {
		t.Errorf("expected 0.3, got %f", got)
	}
	if got := adaptiveThresholdElbow(nil); got != 0.3 {
		t.Errorf("expected 0.3 for nil, got %f", got)
	}
}

func TestAdaptiveThresholdElbow_ClearElbow(t *testing.T) {
	// Big drop between 0.9 and 0.3 → elbow should cut at or after the big gap.
	// Sorted desc: [0.9, 0.89, 0.88, 0.3, 0.29]
	// Derivatives: [0.01, 0.01, 0.58, 0.01]
	// mean≈0.1525, std≈0.2627, cutoff≈0.415
	// first d > cutoff is index 2 (d=0.58) → return sorted[3] = 0.3
	scores := []float64{0.9, 0.89, 0.88, 0.3, 0.29}
	got := adaptiveThresholdElbow(scores)
	if got > 0.35 {
		t.Errorf("expected elbow threshold ≤ 0.35, got %f", got)
	}
}

func TestAdaptiveThresholdElbow_NoElbow(t *testing.T) {
	// Uniform gap → no derivative exceeds cutoff → returns last element
	scores := []float64{0.9, 0.8, 0.7}
	got := adaptiveThresholdElbow(scores)
	if got < 0.0 || got > 1.0 {
		t.Errorf("expected value in [0, 1], got %f", got)
	}
}

// ----------------------------------------------------------------------------
// adaptiveThreshold dispatch (iqr / elbow / default)
// ----------------------------------------------------------------------------

func TestAdaptiveThresholdDispatch_IQR(t *testing.T) {
	config := DefaultRecallMemoryConfig()
	config.ThresholdMethod = "iqr"
	uc := NewRecallMemory(
		&mockRecallVectorStore{}, &mockRecallOverlapCache{}, &mockRecallCausalGraph{},
		&mockRecallEmbedder{}, &mockRecallRenderer{}, config, &mockRecallMetricsCollector{}, nil,
	)
	scores := []float64{0.8, 0.7, 0.6, 0.5, 0.4}
	got := uc.adaptiveThreshold(scores)
	if got < uc.thresholdFloor || got > uc.thresholdCeiling {
		t.Errorf("iqr threshold %f outside [%f, %f]", got, uc.thresholdFloor, uc.thresholdCeiling)
	}
}

func TestAdaptiveThresholdDispatch_Elbow(t *testing.T) {
	config := DefaultRecallMemoryConfig()
	config.ThresholdMethod = "elbow"
	uc := NewRecallMemory(
		&mockRecallVectorStore{}, &mockRecallOverlapCache{}, &mockRecallCausalGraph{},
		&mockRecallEmbedder{}, &mockRecallRenderer{}, config, &mockRecallMetricsCollector{}, nil,
	)
	scores := []float64{0.9, 0.89, 0.88, 0.3, 0.29}
	got := uc.adaptiveThreshold(scores)
	if got < uc.thresholdFloor || got > uc.thresholdCeiling {
		t.Errorf("elbow threshold %f outside [%f, %f]", got, uc.thresholdFloor, uc.thresholdCeiling)
	}
}

func TestAdaptiveThresholdDispatch_FloorCeiling(t *testing.T) {
	config := DefaultRecallMemoryConfig()
	config.ThresholdFloor = 0.5
	config.ThresholdCeiling = 0.6
	uc := NewRecallMemory(
		&mockRecallVectorStore{}, &mockRecallOverlapCache{}, &mockRecallCausalGraph{},
		&mockRecallEmbedder{}, &mockRecallRenderer{}, config, &mockRecallMetricsCollector{}, nil,
	)
	// Mean-stddev of identical scores = 0.0 → clamped to floor 0.5
	got := uc.adaptiveThreshold([]float64{0.1, 0.1, 0.1})
	if got != 0.5 {
		t.Errorf("expected threshold clamped to floor 0.5, got %f", got)
	}
	// Very high scores → raw > ceiling → clamped to 0.6
	got = uc.adaptiveThreshold([]float64{0.99, 0.98, 0.97})
	if got != 0.6 {
		t.Errorf("expected threshold clamped to ceiling 0.6, got %f", got)
	}
}

// ----------------------------------------------------------------------------
// applyReranker
// ----------------------------------------------------------------------------

// mockRecallReranker implements ports.Reranker for applyReranker tests.
type mockRecallReranker struct {
	rerankFunc func(ctx context.Context, query string, candidates []string) ([]float64, error)
}

func (m *mockRecallReranker) Rerank(ctx context.Context, query string, candidates []string) ([]float64, error) {
	if m.rerankFunc != nil {
		return m.rerankFunc(ctx, query, candidates)
	}
	scores := make([]float64, len(candidates))
	for i := range scores {
		scores[i] = 0.5
	}
	return scores, nil
}

var _ ports.Reranker = (*mockRecallReranker)(nil)

func TestApplyReranker_BlendsScores(t *testing.T) {
	config := DefaultRecallMemoryConfig()
	config.RerankerEnabled = true
	config.RerankerTopK = 10
	reranker := &mockRecallReranker{
		rerankFunc: func(_ context.Context, _ string, candidates []string) ([]float64, error) {
			// Return 1.0 for first candidate, 0.0 for rest
			scores := make([]float64, len(candidates))
			scores[0] = 1.0
			return scores, nil
		},
	}
	config.Reranker = reranker

	uc := NewRecallMemory(
		&mockRecallVectorStore{}, &mockRecallOverlapCache{}, &mockRecallCausalGraph{},
		&mockRecallEmbedder{}, &mockRecallRenderer{}, config, &mockRecallMetricsCollector{}, nil,
	)
	uc.rerankerTopK = 10

	now := time.Now()
	c0 := createTestCandidateWithRelevance("c0", now, 0.8)
	c1 := createTestCandidateWithRelevance("c1", now, 0.8)

	out := uc.applyReranker(context.Background(), "query", []*entities.Candidate{c0, c1})

	// c0: blended = 0.7*0.8 + 0.3*1.0 = 0.86
	// c1: blended = 0.7*0.8 + 0.3*0.0 = 0.56
	if len(out) != 2 {
		t.Fatalf("expected 2 results, got %d", len(out))
	}
	// Re-sorted by blended relevance: c0 should be first
	if math.Abs(out[0].Relevance-0.86) > 0.01 {
		t.Errorf("c0 blended relevance: want ≈0.86, got %f", out[0].Relevance)
	}
	if math.Abs(out[1].Relevance-0.56) > 0.01 {
		t.Errorf("c1 blended relevance: want ≈0.56, got %f", out[1].Relevance)
	}
}

func TestApplyReranker_FallbackOnError(t *testing.T) {
	config := DefaultRecallMemoryConfig()
	config.RerankerTopK = 10
	config.Reranker = &mockRecallReranker{
		rerankFunc: func(_ context.Context, _ string, _ []string) ([]float64, error) {
			return nil, errors.New("reranker unavailable")
		},
	}

	uc := NewRecallMemory(
		&mockRecallVectorStore{}, &mockRecallOverlapCache{}, &mockRecallCausalGraph{},
		&mockRecallEmbedder{}, &mockRecallRenderer{}, config, &mockRecallMetricsCollector{}, nil,
	)
	uc.rerankerTopK = 10

	now := time.Now()
	orig := []*entities.Candidate{
		createTestCandidateWithRelevance("c0", now, 0.9),
		createTestCandidateWithRelevance("c1", now, 0.7),
	}
	// Copy original relevances
	wantRelev := []float64{0.9, 0.7}

	out := uc.applyReranker(context.Background(), "query", orig)
	if len(out) != 2 {
		t.Fatalf("expected 2 results, got %d", len(out))
	}
	// Scores should be unchanged (returned as-is on error)
	for i, c := range out {
		if math.Abs(c.Relevance-wantRelev[i]) > 1e-9 {
			t.Errorf("candidate %d: relevance should be unchanged, want %f got %f", i, wantRelev[i], c.Relevance)
		}
	}
}

func TestApplyReranker_FallsBackWhenAnyScoreIsNonFinite(t *testing.T) {
	for _, invalidScore := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		t.Run(fmt.Sprint(invalidScore), func(t *testing.T) {
			config := DefaultRecallMemoryConfig()
			config.RerankerTopK = 10
			config.Reranker = &mockRecallReranker{rerankFunc: func(_ context.Context, _ string, candidates []string) ([]float64, error) {
				return []float64{invalidScore, 0.2}, nil
			}}
			uc := NewRecallMemory(&mockRecallVectorStore{}, &mockRecallOverlapCache{}, &mockRecallCausalGraph{}, &mockRecallEmbedder{}, &mockRecallRenderer{}, config, &mockRecallMetricsCollector{}, nil)
			uc.rerankerTopK = 10

			now := time.Now()
			first := createTestCandidateWithRelevance("first", now, 0.9)
			second := createTestCandidateWithRelevance("second", now, 0.7)
			out := uc.applyReranker(context.Background(), "query", []*entities.Candidate{first, second})
			if first.Relevance != 0.9 || second.Relevance != 0.7 {
				t.Fatalf("non-finite reranker output partially changed relevance: first=%v second=%v", first.Relevance, second.Relevance)
			}
			if out[0] != first || out[1] != second {
				t.Fatal("non-finite reranker output should preserve the semantic ranking")
			}
		})
	}
}

func TestApplyReranker_UsesIDToBreakRelevanceTies(t *testing.T) {
	config := DefaultRecallMemoryConfig()
	config.RerankerTopK = 10
	config.Reranker = &mockRecallReranker{rerankFunc: func(_ context.Context, _ string, candidates []string) ([]float64, error) {
		return []float64{0.5, 0.5}, nil
	}}
	uc := NewRecallMemory(&mockRecallVectorStore{}, &mockRecallOverlapCache{}, &mockRecallCausalGraph{}, &mockRecallEmbedder{}, &mockRecallRenderer{}, config, &mockRecallMetricsCollector{}, nil)
	uc.rerankerTopK = 10

	now := time.Now()
	lowID := createTestCandidateWithRelevance("low-id", now, 0.8)
	highID := createTestCandidateWithRelevance("high-id", now, 0.8)
	lowID.Memory.ID = uuid.MustParse("11111111-1111-1111-1111-111111111111")
	lowID.Verbatim.ID = lowID.Memory.ID
	highID.Memory.ID = uuid.MustParse("22222222-2222-2222-2222-222222222222")
	highID.Verbatim.ID = highID.Memory.ID

	out := uc.applyReranker(context.Background(), "query", []*entities.Candidate{highID, lowID})
	if out[0] != lowID || out[1] != highID {
		t.Fatal("equal relevance scores should sort by candidate ID")
	}
}

func TestApplyReranker_TopKLimitsInput(t *testing.T) {
	config := DefaultRecallMemoryConfig()
	config.Reranker = &mockRecallReranker{}

	uc := NewRecallMemory(
		&mockRecallVectorStore{}, &mockRecallOverlapCache{}, &mockRecallCausalGraph{},
		&mockRecallEmbedder{}, &mockRecallRenderer{}, config, &mockRecallMetricsCollector{}, nil,
	)
	uc.rerankerTopK = 2 // Only top 2 sent to reranker

	var receivedCount int
	uc.reranker = &mockRecallReranker{
		rerankFunc: func(_ context.Context, _ string, candidates []string) ([]float64, error) {
			receivedCount = len(candidates)
			return make([]float64, len(candidates)), nil
		},
	}

	now := time.Now()
	candidates := []*entities.Candidate{
		createTestCandidateWithRelevance("c0", now, 0.9),
		createTestCandidateWithRelevance("c1", now, 0.8),
		createTestCandidateWithRelevance("c2", now, 0.7),
		createTestCandidateWithRelevance("c3", now, 0.6),
	}

	uc.applyReranker(context.Background(), "query", candidates)

	if receivedCount != 2 {
		t.Errorf("expected reranker to receive 2 candidates (topK=2), got %d", receivedCount)
	}
}

func TestNewRecallMemoryDefaultsInvalidRerankerTopK(t *testing.T) {
	for _, topK := range []int{0, -1} {
		t.Run(fmt.Sprintf("top_k_%d", topK), func(t *testing.T) {
			config := DefaultRecallMemoryConfig()
			config.RerankerEnabled = true
			config.RerankerTopK = topK
			var receivedCount int
			config.Reranker = &mockRecallReranker{
				rerankFunc: func(_ context.Context, _ string, candidates []string) ([]float64, error) {
					receivedCount = len(candidates)
					return make([]float64, len(candidates)), nil
				},
			}

			uc := NewRecallMemory(
				&mockRecallVectorStore{}, &mockRecallOverlapCache{}, &mockRecallCausalGraph{},
				&mockRecallEmbedder{}, &mockRecallRenderer{}, config, &mockRecallMetricsCollector{}, nil,
			)
			candidates := []*entities.Candidate{
				createTestCandidateWithRelevance("c0", time.Now(), 0.9),
				createTestCandidateWithRelevance("c1", time.Now(), 0.8),
			}

			out := uc.applyReranker(context.Background(), "query", candidates)
			if len(out) != 2 {
				t.Fatalf("expected 2 results, got %d", len(out))
			}
			if receivedCount != 2 {
				t.Fatalf("invalid topK %d should default to 30 and rerank both candidates; got %d", topK, receivedCount)
			}
			if uc.rerankerTopK != 30 {
				t.Fatalf("reranker topK = %d, want local default 30", uc.rerankerTopK)
			}
		})
	}
}

func TestNewRecallMemoryInitializesDefaultRerankerBeforeConcurrentUse(t *testing.T) {
	config := DefaultRecallMemoryConfig()
	config.RerankerEnabled = true
	config.Reranker = nil
	uc := NewRecallMemory(
		&mockRecallVectorStore{}, &mockRecallOverlapCache{}, &mockRecallCausalGraph{},
		&mockRecallEmbedder{}, &mockRecallRenderer{}, config, &mockRecallMetricsCollector{}, nil,
	)
	if uc.reranker == nil {
		t.Fatal("enabled reranker should be initialized by the constructor")
	}

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			candidate := createTestCandidateWithRelevance(fmt.Sprintf("c%d", i), time.Now(), 0.8)
			out := uc.applyReranker(context.Background(), "query", []*entities.Candidate{candidate})
			if len(out) != 1 {
				t.Errorf("concurrent rerank returned %d candidates, want 1", len(out))
			}
		}(i)
	}
	wg.Wait()
}

func TestFilterCandidatesValidAt(t *testing.T) {
	now := time.Date(2026, 4, 15, 12, 0, 0, 0, time.UTC)
	expired := createTestCandidateWithRelevance("expired", now, 0.9)
	expiresAt := now.Add(-time.Second)
	expired.Verbatim.ValidUntil = &expiresAt
	future := createTestCandidateWithRelevance("future", now, 0.8)
	startsAt := now.Add(time.Second)
	future.Verbatim.ValidFrom = &startsAt
	current := createTestCandidateWithRelevance("current", now, 0.7)

	got := filterCandidatesValidAt([]*entities.Candidate{expired, future, current}, now)
	if len(got) != 1 || got[0].ID() != current.ID() {
		t.Fatalf("current candidates = %v, want only %s", got, current.ID())
	}
}

func TestFilterCandidatesValidAtDoesNotMutateInputSlice(t *testing.T) {
	now := time.Date(2026, 4, 15, 12, 0, 0, 0, time.UTC)
	expired := createTestCandidateWithRelevance("expired", now, 0.9)
	expiresAt := now.Add(-time.Second)
	expired.Verbatim.ValidUntil = &expiresAt
	valid := createTestCandidateWithRelevance("valid", now, 0.8)
	input := []*entities.Candidate{expired, valid}

	got := filterCandidatesValidAt(input, now)
	if len(got) != 1 || got[0].ID() != valid.ID() {
		t.Fatalf("filtered candidates = %v, want only %s", got, valid.ID())
	}
	if input[0] != expired || input[1] != valid {
		t.Fatalf("input slice was mutated: got [%v, %v]", input[0].ID(), input[1].ID())
	}
}

func TestExecuteUsesCallerSuppliedHistoricalValidityTime(t *testing.T) {
	now := time.Now().UTC()
	then := now.Add(-48 * time.Hour)
	candidate := createTestCandidateWithScore("historical-validity", now.Add(-72*time.Hour), .9, 20)
	validFrom := now.Add(-60 * time.Hour)
	validUntil := now.Add(-36 * time.Hour)
	candidate.Verbatim.ValidFrom = &validFrom
	candidate.Verbatim.ValidUntil = &validUntil
	interactor := createTestInteractor([]*entities.Candidate{candidate})

	out, err := interactor.Execute(context.Background(), RecallMemoryInput{
		Query: "what was valid then", Budget: 200, At: &then,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Memories) != 1 || out.Memories[0].VerbatimID != candidate.Verbatim.ID {
		t.Fatalf("historical recall returned %#v, want the memory valid at %s", out.Memories, then)
	}
	current, err := interactor.Execute(context.Background(), RecallMemoryInput{Query: "what was valid then", Budget: 200})
	if err != nil {
		t.Fatal(err)
	}
	if len(current.Memories) != 0 {
		t.Fatalf("current-time recall returned expired memory: %#v", current.Memories)
	}
}

func TestFilterCandidatesByKind(t *testing.T) {
	now := time.Now()
	user := createTestCandidateWithRelevance("user", now, 0.9)
	user.Verbatim.Kind = valueobjects.KindUser
	project := createTestCandidateWithRelevance("project", now, 0.8)
	project.Verbatim.Kind = valueobjects.KindProject

	kind := valueobjects.KindUser
	got := filterCandidatesByKind([]*entities.Candidate{user, project}, &kind)
	if len(got) != 1 || got[0].ID() != user.ID() {
		t.Fatalf("filtered candidates = %v, want only %s", got, user.ID())
	}
}

func TestFilterCandidatesByKindDoesNotMutateInputSlice(t *testing.T) {
	now := time.Now()
	project := createTestCandidateWithRelevance("project", now, 0.9)
	project.Verbatim.Kind = valueobjects.KindProject
	user := createTestCandidateWithRelevance("user", now, 0.8)
	user.Verbatim.Kind = valueobjects.KindUser
	input := []*entities.Candidate{project, user}

	kind := valueobjects.KindUser
	got := filterCandidatesByKind(input, &kind)
	if len(got) != 1 || got[0].ID() != user.ID() {
		t.Fatalf("filtered candidates = %v, want only %s", got, user.ID())
	}
	if input[0] != project || input[1] != user {
		t.Fatalf("input slice was mutated: got [%v, %v]", input[0].ID(), input[1].ID())
	}
}

func TestRecallReservesBudgetForUserIdentityMemoriesFromGeneralWing(t *testing.T) {
	preference := createTestCandidateWithData("user-preference", time.Now(), 100, 100)
	preference.Verbatim.Kind = valueobjects.KindUser
	preference.Verbatim.Content = "The user prefers concise French responses."
	identity := createTestCandidateWithData("identity", time.Now(), 100, 100)
	identity.Verbatim.Kind = valueobjects.KindIdentity
	identity.Verbatim.Content = "The assistant is a coding agent."
	project := createTestCandidateWithData("project", time.Now(), 100, 100)
	project.Verbatim.Kind = valueobjects.KindProject
	project.Verbatim.Content = "MIRA uses a shared local daemon."

	queriedGeneral := false
	store := &mockRecallVectorStore{searchFunc: func(_ context.Context, _ []float32, _ int, wing, _ *string) ([]*entities.Candidate, error) {
		if wing != nil && *wing == "general" {
			queriedGeneral = true
			return []*entities.Candidate{preference, identity}, nil
		}
		return []*entities.Candidate{project}, nil
	}}
	config := DefaultRecallMemoryConfig()
	config.DefaultBudget = 1000
	config.EnableFTS5 = false
	config.QueryExpansionEnabled = false
	config.ThresholdFloor = 0
	config.ThresholdCeiling = 1
	uc := NewRecallMemory(store, &mockRecallOverlapCache{}, &mockRecallCausalGraph{},
		&mockRecallEmbedder{}, &mockRecallRenderer{}, config, nil, nil)
	wing := "project"
	output, err := uc.Execute(context.Background(), RecallMemoryInput{
		Query: "please apply my preferences",
		Wing:  &wing,
	})
	if err != nil {
		t.Fatalf("recall failed: %v", err)
	}
	if !queriedGeneral {
		t.Fatal("recall did not search the general wing alongside the project wing")
	}
	selected := make(map[uuid.UUID]bool, len(output.Memories))
	for _, memory := range output.Memories {
		selected[memory.CandidateID] = true
	}
	for name, candidate := range map[string]*entities.Candidate{
		"user preference": preference,
		"identity memory": identity,
		"project memory":  project,
	} {
		if !selected[candidate.ID()] {
			t.Errorf("%s was not selected: %+v", name, output.Memories)
		}
	}
	if output.TotalTokens > 800 {
		t.Fatalf("selected estimated cost %d exceeds effective budget 800", output.TotalTokens)
	}
}

func TestScoreCandidatesAppliesBoundedBeliefCalibration(t *testing.T) {
	config := DefaultRecallMemoryConfig()
	config.BeliefCalibration = func(uuid.UUID) float64 { return 9 }
	uc := NewRecallMemory(nil, nil, nil, nil, nil, config, nil, nil)
	candidate := createTestCandidateWithRelevance("calibrated", time.Now(), 1)
	candidate.Embedding = []float32{1}

	uc.scoreCandidates([]*entities.Candidate{candidate}, []float32{1}, nil)
	if candidate.BeliefCalibration != 1.2 {
		t.Fatalf("belief calibration = %.3f, want upper bound 1.2", candidate.BeliefCalibration)
	}
	if candidate.Score < 0 || candidate.Score > 1 {
		t.Fatalf("score = %.3f, want normalized range [0,1]", candidate.Score)
	}
}

func TestScoreCandidatesTagBoostUsesVerbatimID(t *testing.T) {
	uc := NewRecallMemory(nil, nil, nil, nil, nil, DefaultRecallMemoryConfig(), nil, nil)
	candidate := createTestCandidateWithData("tagged", time.Now(), 1, 100)
	verbatimID := candidate.Verbatim.ID
	fingerprintID := uuid.New()
	candidate.Memory.ID = fingerprintID
	candidate.Embedding = []float32{1}

	uc.scoreCandidates([]*entities.Candidate{candidate}, []float32{0, 1}, map[uuid.UUID]bool{verbatimID: true})
	if candidate.Relevance != 0.05 {
		t.Fatalf("relevance = %.2f, want tag boost 0.05 keyed by verbatim ID", candidate.Relevance)
	}

	candidate.Relevance = 0
	uc.scoreCandidates([]*entities.Candidate{candidate}, []float32{0, 1}, map[uuid.UUID]bool{fingerprintID: true})
	if candidate.Relevance != 0 {
		t.Fatalf("relevance = %.2f, want no boost keyed only by fingerprint ID", candidate.Relevance)
	}
}
