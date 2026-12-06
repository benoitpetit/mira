package interactors

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/benoitpetit/mira/internal/domain/entities"
	"github.com/benoitpetit/mira/internal/domain/valueobjects"
	"github.com/google/uuid"
)

type causalExpansionGraph struct {
	mockRecallCausalGraph
	children map[uuid.UUID][]*entities.CausalNode
	parents  map[uuid.UUID][]*entities.CausalNode
	edges    []*entities.CausalEdge
}

func (g *causalExpansionGraph) GetChildren(_ context.Context, id uuid.UUID, _ ...valueobjects.RelationType) ([]*entities.CausalNode, error) {
	return g.children[id], nil
}

func (g *causalExpansionGraph) GetParents(_ context.Context, id uuid.UUID, _ ...valueobjects.RelationType) ([]*entities.CausalNode, error) {
	return g.parents[id], nil
}

func (g *causalExpansionGraph) GetRelationsBetween(context.Context, []uuid.UUID) ([]*entities.CausalEdge, error) {
	return g.edges, nil
}

type causalExpansionHydrator struct {
	candidates map[uuid.UUID]*entities.Candidate
	requested  []uuid.UUID
}

type causalExpansionStore struct {
	mockRecallVectorStore
	hydrator *causalExpansionHydrator
}

func (s *causalExpansionStore) Search(context.Context, []float32, int, *string, *string) ([]*entities.Candidate, error) {
	return s.candidates, nil
}

func (s *causalExpansionStore) GetCausalCandidates(ctx context.Context, ids []uuid.UUID) ([]*entities.Candidate, error) {
	return s.hydrator.GetCausalCandidates(ctx, ids)
}

func (h *causalExpansionHydrator) GetCausalCandidates(_ context.Context, ids []uuid.UUID) ([]*entities.Candidate, error) {
	h.requested = append(h.requested, ids...)
	out := make([]*entities.Candidate, 0, len(ids))
	for _, id := range ids {
		if candidate := h.candidates[id]; candidate != nil {
			out = append(out, candidate)
		}
	}
	return out, nil
}

func TestCausalExpansionRetainsDirectionalMultiHopConflictEvidence(t *testing.T) {
	rootID, causeID, conflictID, descendantID := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	cause := &entities.CausalNode{ID: causeID}
	conflict := &entities.CausalNode{ID: conflictID}
	descendant := &entities.CausalNode{ID: descendantID}
	graph := &causalExpansionGraph{
		children: map[uuid.UUID][]*entities.CausalNode{rootID: {descendant}},
		parents: map[uuid.UUID][]*entities.CausalNode{
			rootID:  {cause},
			causeID: {conflict},
		},
	}
	causeCandidate := createTestCandidateWithScore("causal-cause", time.Now(), .8, 20)
	causeCandidate.Verbatim.ID = causeID
	causeCandidate.Memory.ID = causeID
	conflictCandidate := createTestCandidateWithScore("causal-conflict", time.Now(), .7, 20)
	conflictCandidate.Verbatim.ID = conflictID
	conflictCandidate.Memory.ID = conflictID
	conflictCandidate.Verbatim.LifecycleState = entities.LifecycleContested
	hydrator := &causalExpansionHydrator{candidates: map[uuid.UUID]*entities.Candidate{
		causeID: causeCandidate, conflictID: conflictCandidate,
		descendantID: createTestCandidateWithScore("wrong-direction", time.Now(), .9, 20),
	}}
	hydrator.candidates[descendantID].Verbatim.ID = descendantID
	hydrator.candidates[descendantID].Memory.ID = descendantID
	root := createTestCandidateWithScore("causal-root", time.Now(), .9, 20)
	root.Verbatim.ID = rootID
	root.Memory.ID = rootID

	expanded, err := expandCausalCandidates(context.Background(), graph, hydrator, []*entities.Candidate{root}, QueryIntentCause)
	if err != nil {
		t.Fatal(err)
	}
	if len(expanded) != 2 || expanded[0].Verbatim.ID != causeID || expanded[1].Verbatim.ID != conflictID {
		t.Fatalf("expanded causal candidates = %#v, want cause then two-hop contested evidence", expanded)
	}
	renderer := NewRecallMemory(nil, nil, nil, nil, NewDefaultFingerprintRenderer(), DefaultRecallMemoryConfig(), nil, nil)
	if !strings.Contains(renderer.render(conflictCandidate, valueobjects.ModeHeader), "[CONTESTED]") {
		t.Fatal("contested causal evidence was rendered without its lifecycle status")
	}
}

func TestRecallExpandsCauseChainAndShowsBothConflictStatuses(t *testing.T) {
	rootID, causeID, conflictID := uuid.New(), uuid.New(), uuid.New()
	cause := &entities.CausalNode{ID: causeID}
	conflict := &entities.CausalNode{ID: conflictID}
	graph := &causalExpansionGraph{
		parents: map[uuid.UUID][]*entities.CausalNode{
			rootID:  {cause},
			causeID: {conflict},
		},
		edges: []*entities.CausalEdge{{
			FromID: causeID, ToID: conflictID, Relation: valueobjects.RelContradicts, Status: "confirmed", Confidence: .95,
		}},
	}
	root := createTestCandidateWithScore("root", time.Now(), .9, 20)
	root.Verbatim.ID, root.Memory.ID = rootID, rootID
	causeCandidate := createTestCandidateWithScore("cause", time.Now(), .8, 20)
	causeCandidate.Verbatim.ID, causeCandidate.Memory.ID = causeID, causeID
	causeCandidate.Memory.Data.Reason = []string{"because it is durable"}
	conflictCandidate := createTestCandidateWithScore("conflict", time.Now(), .7, 20)
	conflictCandidate.Verbatim.ID, conflictCandidate.Memory.ID = conflictID, conflictID
	conflictCandidate.Verbatim.LifecycleState = entities.LifecycleContested
	conflictCandidate.Memory.Data.Reason = []string{"because it failed"}
	hydrator := &causalExpansionHydrator{candidates: map[uuid.UUID]*entities.Candidate{causeID: causeCandidate, conflictID: conflictCandidate}}
	store := &causalExpansionStore{
		mockRecallVectorStore: mockRecallVectorStore{candidates: []*entities.Candidate{root}},
		hydrator:              hydrator,
	}
	config := DefaultRecallMemoryConfig()
	config.EnableFTS5 = false
	config.QueryExpansionEnabled = false
	config.SearchTimeClusteringEnabled = false
	config.ThresholdFloor = 0
	config.ThresholdCeiling = 1
	uc := NewRecallMemory(store, &mockRecallOverlapCache{}, graph, &mockRecallEmbedder{}, NewDefaultFingerprintRenderer(), config, nil, nil)

	out, err := uc.Execute(context.Background(), RecallMemoryInput{Query: "Why did this happen?", Budget: 1000})
	if err != nil {
		t.Fatal(err)
	}
	rendered := map[uuid.UUID]string{}
	for _, selected := range out.Memories {
		rendered[selected.VerbatimID] = selected.Rendered
	}
	if !strings.Contains(rendered[causeID], "[ACTIVE CONFLICT]") {
		t.Errorf("active causal evidence = %q, want visible active-conflict status", rendered[causeID])
	}
	if !strings.Contains(rendered[conflictID], "[CONTESTED CONFLICT]") {
		t.Errorf("contested causal evidence = %q, want visible contested-conflict status", rendered[conflictID])
	}
}
