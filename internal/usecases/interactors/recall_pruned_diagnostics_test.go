package interactors

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/benoitpetit/mira/internal/domain/entities"
)

func prunedDiagnosticsCandidate(id string, confidence float64) *entities.Candidate {
	candidate := poolDiagnosticsCandidate(id, 0.9)
	candidate.Memory.Data.Custom = map[string]any{"extraction_confidence": confidence}
	return candidate
}

func prunedDiagnosticsInteractor(primary, broad []*entities.Candidate, maxCandidates int) *RecallMemory {
	store := &mockRecallVectorStore{}
	store.searchFunc = func(_ context.Context, _ []float32, limit int, _, _ *string) ([]*entities.Candidate, error) {
		if limit > maxCandidates {
			return broad, nil
		}
		return primary, nil
	}
	store.lexicalCandidates = nil
	config := DefaultRecallMemoryConfig()
	config.MaxCandidates = maxCandidates
	config.SearchTimeClusteringEnabled = false
	config.QueryExpansionEnabled = false
	return NewRecallMemory(store, &mockRecallOverlapCache{}, &mockRecallCausalGraph{}, &mockRecallEmbedder{}, &mockRecallRenderer{}, config, &mockRecallMetricsCollector{}, nil)
}

func TestExecuteCapturesPrunedStateBetweenScoringAndAllocator(t *testing.T) {
	const (
		lowID  = "55555555-5555-4555-8555-555555555555"
		midID  = "77777777-7777-4777-8777-777777777777"
		highID = "66666666-6666-4666-8666-666666666666"
	)
	primary := []*entities.Candidate{
		prunedDiagnosticsCandidate(lowID, 0.1),
		prunedDiagnosticsCandidate("88888888-8888-4888-8888-888888888888", 0.8),
		prunedDiagnosticsCandidate("99999999-9999-4999-8999-999999999999", 0.9),
		prunedDiagnosticsCandidate(midID, 0.5),
		prunedDiagnosticsCandidate(highID, 1),
	}
	uc := prunedDiagnosticsInteractor(primary, nil, 200)

	out, err := uc.Execute(context.Background(), RecallMemoryInput{Query: "what did the team decide about travel", Budget: 500, TracePools: true})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	diag := out.PoolDiagnostics
	if diag == nil {
		t.Fatal("PoolDiagnostics is nil with TracePools=true")
	}
	scored := make(map[string]bool, len(diag.ScoredIDs))
	for _, id := range diag.ScoredIDs {
		scored[id] = true
	}
	if !scored[lowID] {
		t.Fatalf("ScoredIDs = %v, want low-confidence candidate %s present before pruning", diag.ScoredIDs, lowID)
	}
	pruned := make(map[string]bool, len(diag.PrunedIDs))
	for _, id := range diag.PrunedIDs {
		pruned[id] = true
	}
	if pruned[lowID] {
		t.Errorf("PrunedIDs = %v, want low-confidence %s ejected by pruning", diag.PrunedIDs, lowID)
	}
	if !pruned[highID] || !pruned[midID] {
		t.Errorf("PrunedIDs = %v, want high and mid confidence candidates retained", diag.PrunedIDs)
	}
	if diag.FallbackUsed {
		t.Error("FallbackUsed = true on the normal path")
	}
	if len(diag.PrunedIDs) == 0 {
		t.Fatal("PrunedIDs is empty")
	}
}

func TestExecuteCapturesFinalPrunedStateWhenFallbackUsed(t *testing.T) {
	const (
		primaryID = "aaaa1111-1111-4111-8111-111111111111"
		broadID   = "bbbb2222-2222-4222-8222-222222222222"
	)
	uc := prunedDiagnosticsInteractor(
		[]*entities.Candidate{prunedDiagnosticsCandidate(primaryID, 1)},
		[]*entities.Candidate{
			prunedDiagnosticsCandidate(broadID, 1),
			prunedDiagnosticsCandidate("cccc3333-3333-4333-8333-333333333333", 1),
			prunedDiagnosticsCandidate("dddd4444-4444-4444-8444-444444444444", 1),
		},
		200,
	)

	out, err := uc.Execute(context.Background(), RecallMemoryInput{Query: "what did the team decide about travel", Budget: 500, TracePools: true})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	diag := out.PoolDiagnostics
	if diag == nil {
		t.Fatal("PoolDiagnostics is nil with TracePools=true")
	}
	if !diag.FallbackUsed {
		t.Fatal("FallbackUsed = false although the broad fallback path ran")
	}
	// The broad fallback rebuilds pruned; diagnostics must show the final
	// allocator input, not the one-item intermediate state.
	found := false
	for _, id := range diag.PrunedIDs {
		if id == broadID {
			found = true
		}
	}
	if !found {
		t.Fatalf("PrunedIDs = %v, want broad fallback candidate %s", diag.PrunedIDs, broadID)
	}
	if !strings.Contains(strings.Join(diag.PrunedIDs, ","), primaryID) {
		t.Fatalf("PrunedIDs = %v, want primary candidate %s retained", diag.PrunedIDs, primaryID)
	}
}

func TestExecuteWithoutTracePoolsOmitsPrunedIDsFromWireResponse(t *testing.T) {
	uc := prunedDiagnosticsInteractor(
		[]*entities.Candidate{prunedDiagnosticsCandidate("eeee5555-5555-4555-8555-555555555555", 1)},
		nil,
		200,
	)
	out, err := uc.Execute(context.Background(), RecallMemoryInput{Query: "what did the team decide about travel", Budget: 500})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if out.PoolDiagnostics != nil {
		t.Fatalf("PoolDiagnostics = %+v, want nil without TracePools", out.PoolDiagnostics)
	}
	payload, err := json.Marshal(out)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	if strings.Contains(string(payload), "pruned_ids") || strings.Contains(string(payload), "fallback_used") {
		t.Fatalf("normal wire response contains diagnostics: %s", payload)
	}
}
