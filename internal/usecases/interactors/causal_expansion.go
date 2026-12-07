package interactors

import (
	"context"
	"fmt"

	"github.com/benoitpetit/mira/internal/domain/entities"
	"github.com/benoitpetit/mira/internal/usecases/ports"
	"github.com/google/uuid"
)

const (
	causalExpansionDepth = 3
	causalExpansionLimit = 24
)

func expandCausalCandidates(
	ctx context.Context,
	graph ports.CausalGraph,
	hydrator ports.CausalCandidateHydrator,
	seeds []*entities.Candidate,
	intent QueryIntent,
) ([]*entities.Candidate, error) {
	if graph == nil || hydrator == nil || len(seeds) == 0 {
		return nil, nil
	}
	seen := make(map[uuid.UUID]struct{}, len(seeds)+causalExpansionLimit)
	frontier := make([]uuid.UUID, 0, len(seeds))
	for _, seed := range seeds {
		if seed == nil || seed.Verbatim == nil {
			continue
		}
		if _, exists := seen[seed.Verbatim.ID]; !exists {
			seen[seed.Verbatim.ID] = struct{}{}
			frontier = append(frontier, seed.Verbatim.ID)
		}
	}
	neighborIDs := make([]uuid.UUID, 0, causalExpansionLimit)
	for depth := 0; depth < causalExpansionDepth && len(frontier) > 0 && len(neighborIDs) < causalExpansionLimit; depth++ {
		next := make([]uuid.UUID, 0)
		for _, id := range frontier {
			var neighbors []*entities.CausalNode
			var err error
			switch {
			case intent.Has(QueryIntentCause):
				neighbors, err = graph.GetParents(ctx, id)
			case intent.Has(QueryIntentDecision) || intent.Has(QueryIntentObligation):
				neighbors, err = graph.GetChildren(ctx, id)
			default:
				var parents, children []*entities.CausalNode
				parents, err = graph.GetParents(ctx, id)
				if err == nil {
					children, err = graph.GetChildren(ctx, id)
				}
				neighbors = append(neighbors, parents...)
				neighbors = append(neighbors, children...)
			}
			if err != nil {
				return nil, fmt.Errorf("expand causal recall from %s: %w", id, err)
			}
			for _, neighbor := range neighbors {
				if neighbor == nil || neighbor.ID == uuid.Nil {
					continue
				}
				if _, exists := seen[neighbor.ID]; exists {
					continue
				}
				seen[neighbor.ID] = struct{}{}
				neighborIDs = append(neighborIDs, neighbor.ID)
				next = append(next, neighbor.ID)
				if len(neighborIDs) >= causalExpansionLimit {
					break
				}
			}
			if len(neighborIDs) >= causalExpansionLimit {
				break
			}
		}
		frontier = next
	}
	if len(neighborIDs) == 0 {
		return nil, nil
	}
	candidates, err := hydrator.GetCausalCandidates(ctx, neighborIDs)
	if err != nil {
		return nil, fmt.Errorf("hydrate causal recall candidates: %w", err)
	}
	byID := make(map[uuid.UUID]*entities.Candidate, len(candidates))
	for _, candidate := range candidates {
		if candidate != nil && candidate.Verbatim != nil {
			byID[candidate.Verbatim.ID] = candidate
		}
	}
	ordered := make([]*entities.Candidate, 0, len(byID))
	for _, id := range neighborIDs {
		if candidate := byID[id]; candidate != nil {
			ordered = append(ordered, candidate)
		}
	}
	return ordered, nil
}
