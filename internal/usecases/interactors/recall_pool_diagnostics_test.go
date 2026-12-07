package interactors

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/benoitpetit/mira/internal/domain/entities"
	"github.com/google/uuid"
)

func poolDiagnosticsCandidate(id string, score float64) *entities.Candidate {
	candidate := createTestCandidateWithScore(id, time.Now().Add(-time.Hour), score, 20)
	parsed := uuid.MustParse(id)
	candidate.Memory.ID = parsed
	candidate.Verbatim.ID = parsed
	return candidate
}

func poolDiagnosticsInteractor(dense, lexical []*entities.Candidate) *RecallMemory {
	store := &mockRecallVectorStore{candidates: dense, lexicalCandidates: lexical}
	config := DefaultRecallMemoryConfig()
	return NewRecallMemory(store, &mockRecallOverlapCache{}, &mockRecallCausalGraph{}, &mockRecallEmbedder{}, &mockRecallRenderer{}, config, &mockRecallMetricsCollector{}, nil)
}

func TestExecuteCapturesPoolDiagnosticsWhenTracePoolsEnabled(t *testing.T) {
	const (
		denseOne   = "11111111-1111-4111-8111-111111111111"
		denseTwo   = "22222222-2222-4222-8222-222222222222"
		lexicalTwo = denseTwo
		lexicalOne = "33333333-3333-4333-8333-333333333333"
	)
	uc := poolDiagnosticsInteractor(
		[]*entities.Candidate{poolDiagnosticsCandidate(denseOne, 0.95), poolDiagnosticsCandidate(denseTwo, 0.85)},
		[]*entities.Candidate{poolDiagnosticsCandidate(lexicalTwo, 0.85), poolDiagnosticsCandidate(lexicalOne, 0.75)},
	)

	out, err := uc.Execute(context.Background(), RecallMemoryInput{Query: "what did the team decide", Budget: 500, TracePools: true})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	diag := out.PoolDiagnostics
	if diag == nil {
		t.Fatal("PoolDiagnostics is nil with TracePools=true")
	}
	if got, want := strings.Join(diag.DenseIDs, ","), denseOne+","+denseTwo; got != want {
		t.Errorf("DenseIDs = %q, want %q", got, want)
	}
	if got, want := strings.Join(diag.LexicalIDs, ","), lexicalTwo+","+lexicalOne; got != want {
		t.Errorf("LexicalIDs = %q, want %q", got, want)
	}
	fusedSet := make(map[string]bool, len(diag.FusedIDs))
	for _, id := range diag.FusedIDs {
		fusedSet[id] = true
	}
	for _, want := range []string{denseOne, denseTwo, lexicalOne} {
		if !fusedSet[want] {
			t.Errorf("FusedIDs = %v, missing %s", diag.FusedIDs, want)
		}
	}
	// ScoredIDs is captured after scoring/clustering but before pruning, so
	// it can legitimately differ from FusedIDs; the strongest candidates stay.
	scoredSet := make(map[string]bool, len(diag.ScoredIDs))
	for _, id := range diag.ScoredIDs {
		scoredSet[id] = true
	}
	for _, want := range []string{denseOne, denseTwo} {
		if !scoredSet[want] {
			t.Errorf("ScoredIDs = %v, missing %s", diag.ScoredIDs, want)
		}
	}
	selectedFromOutput := make(map[string]bool, len(out.Memories))
	for _, memory := range out.Memories {
		selectedFromOutput[memory.VerbatimID.String()] = true
	}
	if len(diag.SelectedIDs) != len(selectedFromOutput) {
		t.Fatalf("SelectedIDs = %v, output memories = %v", diag.SelectedIDs, selectedFromOutput)
	}
	for _, id := range diag.SelectedIDs {
		if !selectedFromOutput[id] {
			t.Errorf("SelectedIDs contains %s not present in output memories", id)
		}
	}
}

func TestExecuteWithoutTracePoolsKeepsNormalWireResponse(t *testing.T) {
	const id = "44444444-4444-4444-8444-444444444444"
	newUC := func() *RecallMemory {
		return poolDiagnosticsInteractor(
			[]*entities.Candidate{poolDiagnosticsCandidate(id, 0.9)},
			[]*entities.Candidate{poolDiagnosticsCandidate(id, 0.9)},
		)
	}

	normal, err := newUC().Execute(context.Background(), RecallMemoryInput{Query: "what did the team decide", Budget: 500})
	if err != nil {
		t.Fatalf("Execute without trace: %v", err)
	}
	if normal.PoolDiagnostics != nil {
		t.Fatalf("PoolDiagnostics = %+v, want nil without TracePools", normal.PoolDiagnostics)
	}
	payload, err := json.Marshal(normal)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	if strings.Contains(string(payload), "pool_diagnostics") {
		t.Fatalf("normal wire response contains pool_diagnostics: %s", payload)
	}

	traced, err := newUC().Execute(context.Background(), RecallMemoryInput{Query: "what did the team decide", Budget: 500, TracePools: true})
	if err != nil {
		t.Fatalf("Execute with trace: %v", err)
	}
	if len(normal.Memories) != len(traced.Memories) || normal.TotalTokens != traced.TotalTokens || normal.BudgetUsed != traced.BudgetUsed {
		t.Fatalf("tracing changed the recall result: normal=%+v traced=%+v", normal, traced)
	}
	for i := range normal.Memories {
		if normal.Memories[i].VerbatimID != traced.Memories[i].VerbatimID {
			t.Fatalf("tracing changed selected memory %d: %s vs %s", i, normal.Memories[i].VerbatimID, traced.Memories[i].VerbatimID)
		}
	}
	tracedPayload, err := json.Marshal(traced)
	if err != nil {
		t.Fatalf("json.Marshal traced: %v", err)
	}
	if !strings.Contains(string(tracedPayload), "pool_diagnostics") {
		t.Fatalf("traced wire response is missing pool_diagnostics: %s", tracedPayload)
	}
}
