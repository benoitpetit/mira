package interactors

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/benoitpetit/mira/internal/domain/entities"
	"github.com/google/uuid"
)

func TestRecallBudgetNeverExceedsEstimatedCost(t *testing.T) {
	uc := NewRecallMemory(&mockRecallVectorStore{}, &mockRecallOverlapCache{}, &mockRecallCausalGraph{}, &mockRecallEmbedder{}, &mockRecallRenderer{}, DefaultRecallMemoryConfig(), nil, nil)
	candidate := createTestCandidateWithScore("code-budget", time.Now(), .9, 10)
	candidate.Verbatim.Content = `{"access_token":"secret-like-placeholder","path":"C:\\repo\\src\\main.go"}`
	setSelectableCandidate(candidate, .9)

	selected := uc.selectGreedy(context.Background(), []*entities.Candidate{candidate}, 100, nil)
	if len(selected) != 1 {
		t.Fatalf("selected %d memories, want one", len(selected))
	}
	wantCost := EstimateBudgetCost(selected[0].Rendered)
	if selected[0].TokenCost != wantCost || selected[0].TokenCost > 100 {
		t.Fatalf("reported cost %d, estimator cost %d under budget 100", selected[0].TokenCost, wantCost)
	}
}

func TestRecallReturnsEmptyWhenNoCandidateQualifies(t *testing.T) {
	candidate := createTestCandidateWithScore("uncertain", time.Now(), .9, 20)
	candidate.Memory.Data.Custom = map[string]any{"extraction_confidence": .05}
	vectorStore := &mockRecallVectorStore{candidates: []*entities.Candidate{candidate}}
	uc := NewRecallMemory(vectorStore, &mockRecallOverlapCache{}, &mockRecallCausalGraph{}, &mockRecallEmbedder{}, &mockRecallRenderer{}, DefaultRecallMemoryConfig(), nil, nil)

	output, err := uc.Execute(context.Background(), RecallMemoryInput{Query: "specific relevant query with detail", Budget: 500})
	if err != nil {
		t.Fatal(err)
	}
	if len(output.Memories) != 0 {
		t.Fatalf("low-confidence noise fallback returned %d memories", len(output.Memories))
	}
}

func TestRecallLowConfidenceOptIn(t *testing.T) {
	candidate := createTestCandidateWithScore("explore", time.Now(), .9, 20)
	candidate.Memory.Data.Custom = map[string]any{"extraction_confidence": .05}
	uc := NewRecallMemory(&mockRecallVectorStore{candidates: []*entities.Candidate{candidate}}, &mockRecallOverlapCache{}, &mockRecallCausalGraph{}, &mockRecallEmbedder{}, &mockRecallRenderer{}, DefaultRecallMemoryConfig(), nil, nil)

	output, err := uc.Execute(context.Background(), RecallMemoryInput{Query: "specific relevant query with detail", Budget: 500, IncludeLowConfidence: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(output.Memories) != 1 {
		t.Fatalf("low-confidence opt-in returned %d memories, want one", len(output.Memories))
	}
}

func TestRecallKeepsRelevantMemoryWithoutExtractedFacts(t *testing.T) {
	candidate := createTestCandidateWithScore("unparsed-fact", time.Now(), .9, 20)
	candidate.Memory.FactCount = 0
	candidate.Verbatim.Content = "The test deployment marker is MIRA_SHARED_DAEMON_SENTINEL_ORBITAL_7391."
	candidate.Embedding = make([]float32, 384)
	candidate.Embedding[0] = 1
	queryEmbedding := make([]float32, 384)
	queryEmbedding[0] = 1
	embedder := &mockRecallEmbedder{encodeFunc: func(context.Context, string) ([]float32, error) {
		return queryEmbedding, nil
	}}
	config := DefaultRecallMemoryConfig()
	config.QueryExpansionEnabled = false
	uc := NewRecallMemory(&mockRecallVectorStore{candidates: []*entities.Candidate{candidate}}, &mockRecallOverlapCache{}, &mockRecallCausalGraph{}, embedder, &mockRecallRenderer{}, config, nil, nil)

	output, err := uc.Execute(context.Background(), RecallMemoryInput{Query: "test deployment marker sentinel", Budget: 500})
	if err != nil {
		t.Fatal(err)
	}
	if len(output.Memories) != 1 || !strings.Contains(output.Memories[0].Rendered, "MIRA_SHARED_DAEMON_SENTINEL_ORBITAL_7391") {
		t.Fatalf("relevant memory without extracted facts was not recalled: %+v", output.Memories)
	}
}

func TestRecallKeepsSparseMemoryBelowDensityMidpoint(t *testing.T) {
	candidate := createTestCandidateWithScore("sparse-fact", time.Now(), .9, 16)
	candidate.Memory.FactCount = 1
	candidate.Verbatim.TokenCount = 16
	candidate.Verbatim.Content = "The test deployment marker is MIRA_SHARED_DAEMON_SENTINEL_ORBITAL_7391."
	candidate.Embedding = make([]float32, 384)
	candidate.Embedding[0] = 1
	queryEmbedding := make([]float32, 384)
	queryEmbedding[0] = 1
	embedder := &mockRecallEmbedder{encodeFunc: func(context.Context, string) ([]float32, error) {
		return queryEmbedding, nil
	}}
	config := DefaultRecallMemoryConfig()
	config.QueryExpansionEnabled = false
	uc := NewRecallMemory(&mockRecallVectorStore{candidates: []*entities.Candidate{candidate}}, &mockRecallOverlapCache{}, &mockRecallCausalGraph{}, embedder, &mockRecallRenderer{}, config, nil, nil)

	output, err := uc.Execute(context.Background(), RecallMemoryInput{Query: "test deployment marker sentinel", Budget: 500})
	if err != nil {
		t.Fatal(err)
	}
	if len(output.Memories) != 1 || !strings.Contains(output.Memories[0].Rendered, "MIRA_SHARED_DAEMON_SENTINEL_ORBITAL_7391") {
		t.Fatalf("relevant sparse memory was not recalled: %+v", output.Memories)
	}
}

func TestLexicalRRFResultSurvivesWeakCosine(t *testing.T) {
	dense := createTestCandidateWithScore("dense", time.Now(), .9, 50)
	// Keep the two candidates orthogonal: this test is about lexical RRF
	// surviving weak cosine, not about the similarity-cluster representative.
	dense.Embedding = make([]float32, 384)
	dense.Embedding[1] = 1
	weakLexical := createTestCandidateWithScore("lexical", time.Now(), .9, 50)
	weakLexical.Embedding = make([]float32, 384)
	weakLexical.Embedding[0] = 1
	vectorStore := &mockRecallVectorStore{
		candidates:        []*entities.Candidate{dense},
		lexicalCandidates: []*entities.Candidate{weakLexical},
	}
	uc := NewRecallMemory(vectorStore, &mockRecallOverlapCache{}, &mockRecallCausalGraph{}, &mockRecallEmbedder{}, &mockRecallRenderer{}, DefaultRecallMemoryConfig(), nil, nil)

	output, err := uc.Execute(context.Background(), RecallMemoryInput{Query: "lexical exact term with enough words", Budget: 500})
	if err != nil {
		t.Fatal(err)
	}
	for _, selected := range output.Memories {
		if selected.CandidateID == weakLexical.ID() && containsString(selected.Sources, "lexical") {
			return
		}
	}
	t.Fatalf("weak-cosine lexical RRF candidate was discarded: %+v", output.Memories)
}

func TestRecallExcludesMemoryIDs(t *testing.T) {
	candidate := createTestCandidateWithScore("already-injected", time.Now(), .9, 20)
	uc := NewRecallMemory(&mockRecallVectorStore{candidates: []*entities.Candidate{candidate}}, &mockRecallOverlapCache{}, &mockRecallCausalGraph{}, &mockRecallEmbedder{}, &mockRecallRenderer{}, DefaultRecallMemoryConfig(), nil, nil)

	output, err := uc.Execute(context.Background(), RecallMemoryInput{Query: "relevant query with enough detail", Budget: 500, ExcludeMemoryIDs: []uuid.UUID{candidate.ID()}})
	if err != nil {
		t.Fatal(err)
	}
	if len(output.Memories) != 0 {
		t.Fatalf("excluded memory was recalled: %+v", output.Memories)
	}
}

func TestRenderModeUsesMarginalGainPerCost(t *testing.T) {
	uc := NewRecallMemory(&mockRecallVectorStore{}, &mockRecallOverlapCache{}, &mockRecallCausalGraph{}, &mockRecallEmbedder{}, &mockRecallRenderer{}, DefaultRecallMemoryConfig(), nil, nil)
	long := createTestCandidateWithScore("long-high-score", time.Now(), .9, 300)
	long.Verbatim.Content = strings.TrimSpace(strings.Repeat("detailed evidence ", 120))
	setSelectableCandidate(long, .9)
	short := createTestCandidateWithScore("short-good-score", time.Now(), .55, 8)
	short.Verbatim.Content = "Use WAL mode for SQLite."
	setSelectableCandidate(short, .55)

	selected := uc.selectGreedy(context.Background(), []*entities.Candidate{long, short}, 1000, nil)
	if len(selected) != 2 {
		t.Fatalf("selected %d memories, want two", len(selected))
	}
	if selected[0].CandidateID != short.ID() {
		t.Fatalf("first selected memory = %s, want higher gain-per-cost short memory %s", selected[0].CandidateID, short.ID())
	}
}

func TestHeaderRenderIncludesUsefulSummary(t *testing.T) {
	candidate := createTestCandidateWithScore("summary-header", time.Now(), .9, 30)
	summary := "Keep the local database owner singular across clients."
	candidate.Verbatim.Summary = &summary
	rendered := NewDefaultFingerprintRenderer().RenderHeader(candidate)
	if !strings.Contains(rendered, summary) {
		t.Fatalf("header %q does not contain evidence summary %q", rendered, summary)
	}
}

func setSelectableCandidate(candidate *entities.Candidate, relevance float64) {
	candidate.Relevance = relevance
	candidate.Density = 1
	candidate.Recency = 1
	candidate.SessionBoost = 1
	candidate.ExtractionConfidence = 1
	candidate.ValidationFreshness = 1
	candidate.LifecycleFactor = 1
	candidate.BeliefCalibration = 1
}

func containsString(values []string, value string) bool {
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
}
