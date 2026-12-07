package interactors

import (
	"context"
	"math"

	"github.com/benoitpetit/mira/internal/domain/entities"
	"github.com/benoitpetit/mira/internal/domain/valueobjects"
	"github.com/benoitpetit/mira/internal/usecases/ports"
	"github.com/google/uuid"
)

func (uc *RecallMemory) readCausalRelations(
	ctx context.Context,
	candidates []*entities.Candidate,
) (map[string]valueobjects.RelationType, error) {
	relations := make(map[string]valueobjects.RelationType)
	reader, ok := uc.causalGraph.(ports.CausalRelationBatchReader)
	if !ok {
		return relations, nil
	}
	ids := make([]uuid.UUID, 0, len(candidates))
	seen := make(map[uuid.UUID]struct{}, len(candidates))
	candidatesByID := make(map[uuid.UUID][]*entities.Candidate, len(candidates))
	for _, candidate := range candidates {
		if candidate == nil || candidate.Memory == nil {
			continue
		}
		id := candidate.ID()
		candidatesByID[id] = append(candidatesByID[id], candidate)
		if _, exists := seen[id]; !exists {
			seen[id] = struct{}{}
			ids = append(ids, id)
		}
	}
	edges, err := reader.GetRelationsBetween(ctx, ids)
	if err != nil {
		return relations, err
	}
	type choice struct {
		relation   valueobjects.RelationType
		confidence float64
	}
	selected := make(map[string]choice)
	for _, edge := range edges {
		if edge == nil || (edge.Status != "" && edge.Status != "confirmed") {
			continue
		}
		if edge.Relation == valueobjects.RelContradicts {
			for _, id := range []uuid.UUID{edge.FromID, edge.ToID} {
				for _, candidate := range candidatesByID[id] {
					candidate.CausalConflict = true
				}
			}
		}
		key := directedCandidatePair(edge.FromID, edge.ToID)
		current, exists := selected[key]
		if !exists || edge.Confidence > current.confidence ||
			(edge.Confidence == current.confidence && string(edge.Relation) < string(current.relation)) {
			selected[key] = choice{relation: edge.Relation, confidence: edge.Confidence}
		}
	}
	for key, relation := range selected {
		relations[key] = relation.relation
	}
	return relations, nil
}

func directedCandidatePair(from, to uuid.UUID) string {
	return from.String() + ">" + to.String()
}

func legacyCausalRelationFactor(
	ctx context.Context,
	reader ports.CausalRelationReader,
	candidateID, selectedID uuid.UUID,
	intent QueryIntent,
	alpha float64,
) float64 {
	read := func(from, to uuid.UUID) (valueobjects.RelationType, bool) {
		return reader.RelationBetween(ctx, from, to)
	}
	candidateToSelected, hasCandidateToSelected := read(candidateID, selectedID)
	selectedToCandidate, hasSelectedToCandidate := read(selectedID, candidateID)
	if (hasCandidateToSelected && candidateToSelected == valueobjects.RelContradicts) ||
		(hasSelectedToCandidate && selectedToCandidate == valueobjects.RelContradicts) {
		return 1
	}
	switch {
	case intent.Has(QueryIntentCause):
		if hasCandidateToSelected {
			return causalRelationFactor(candidateToSelected, alpha)
		}
	case intent.Has(QueryIntentDecision) || intent.Has(QueryIntentObligation):
		if hasSelectedToCandidate {
			return causalRelationFactor(selectedToCandidate, alpha)
		}
	default:
		factor := 1.0
		if hasCandidateToSelected {
			factor = math.Max(factor, causalRelationFactor(candidateToSelected, alpha))
		}
		if hasSelectedToCandidate {
			factor = math.Max(factor, causalRelationFactor(selectedToCandidate, alpha))
		}
		return factor
	}
	return 1
}
