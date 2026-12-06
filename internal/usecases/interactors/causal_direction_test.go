package interactors

import (
	"context"
	"testing"

	"github.com/benoitpetit/mira/internal/domain/valueobjects"
	"github.com/google/uuid"
)

type directedLegacyGraph struct {
	mockRecallCausalGraph
	relations map[string]valueobjects.RelationType
}

func (g *directedLegacyGraph) RelationBetween(_ context.Context, fromID, toID uuid.UUID) (valueobjects.RelationType, bool) {
	relation, ok := g.relations[directedCandidatePair(fromID, toID)]
	return relation, ok
}

func TestLegacyCausalFactorUsesDirectionForQueryNeed(t *testing.T) {
	causeID, effectID := uuid.New(), uuid.New()
	graph := &directedLegacyGraph{relations: map[string]valueobjects.RelationType{
		directedCandidatePair(causeID, effectID): valueobjects.RelBecause,
		directedCandidatePair(effectID, causeID): valueobjects.RelUpdates,
	}}

	if got := legacyCausalRelationFactor(context.Background(), graph, causeID, effectID, QueryIntentCause, .2); got != 1.2 {
		t.Fatalf("cause intent factor = %v, want cause→effect relation factor 1.2", got)
	}
	if got := legacyCausalRelationFactor(context.Background(), graph, causeID, effectID, QueryIntentDecision, .2); got != 1.1 {
		t.Fatalf("decision intent factor = %v, want selected→candidate relation factor 1.1", got)
	}
}

func TestLegacyCausalConflictIsSymmetricAcrossDirections(t *testing.T) {
	firstID, secondID := uuid.New(), uuid.New()
	graph := &directedLegacyGraph{relations: map[string]valueobjects.RelationType{
		directedCandidatePair(firstID, secondID): valueobjects.RelContradicts,
	}}
	if got := legacyCausalRelationFactor(context.Background(), graph, secondID, firstID, QueryIntentDecision, .2); got != 1 {
		t.Fatalf("contradiction factor = %v, want neutral factor 1", got)
	}
}
