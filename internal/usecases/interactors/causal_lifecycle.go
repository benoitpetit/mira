package interactors

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"

	"github.com/benoitpetit/mira/internal/domain/entities"
	"github.com/benoitpetit/mira/internal/domain/valueobjects"
	"github.com/benoitpetit/mira/internal/usecases/ports"
	"github.com/google/uuid"
)

// applyCausalLifecycleChanges persists only explicit, high-confidence update
// and contradiction edges with the memory transaction that produced them.
func applyCausalLifecycleChanges(
	ctx context.Context,
	tx *sql.Tx,
	repository ports.Repository,
	current *entities.Verbatim,
	currentFingerprint *entities.Fingerprint,
	recent []*entities.Fingerprint,
	edges []*entities.CausalEdge,
) error {
	if current == nil || currentFingerprint == nil {
		return nil
	}
	priorVerbatimIDs := make(map[uuid.UUID]uuid.UUID, len(recent))
	for _, fingerprint := range recent {
		if fingerprint != nil {
			priorVerbatimIDs[fingerprint.ID] = fingerprint.VerbatimID
		}
	}
	type action struct {
		state string
	}
	actions := make(map[uuid.UUID]action)
	var lifecycleEdges []*entities.CausalEdge
	for _, edge := range edges {
		if edge == nil || edge.ToID != currentFingerprint.ID || edge.Status != "confirmed" || edge.Confidence < entities.CausalLifecycleConfidenceThreshold || strings.TrimSpace(edge.Evidence) == "" {
			continue
		}
		priorID, ok := priorVerbatimIDs[edge.FromID]
		if !ok || priorID == uuid.Nil || priorID == current.ID {
			continue
		}
		switch edge.Relation {
		case valueobjects.RelUpdates:
			if actions[priorID].state != entities.LifecycleContested {
				actions[priorID] = action{state: entities.LifecycleSuperseded}
			}
		case valueobjects.RelContradicts:
			actions[priorID] = action{state: entities.LifecycleContested}
		}
		if edge.Relation == valueobjects.RelUpdates || edge.Relation == valueobjects.RelContradicts {
			lifecycleEdges = append(lifecycleEdges, edge)
		}
	}
	if len(actions) == 0 {
		return nil
	}
	if tx == nil {
		return fmt.Errorf("high-confidence causal lifecycle changes require a transaction")
	}
	writer, ok := repository.(ports.TransactionalLifecycleRepository)
	if !ok {
		return fmt.Errorf("repository does not support transactional lifecycle changes")
	}
	if err := repository.AddNodeTx(ctx, tx, causalNode(currentFingerprint, current)); err != nil {
		return fmt.Errorf("store causal node in memory transaction: %w", err)
	}
	for _, edge := range lifecycleEdges {
		if err := repository.AddEdgeTx(ctx, tx, edge); err != nil {
			return fmt.Errorf("store lifecycle causal edge in memory transaction: %w", err)
		}
	}
	ids := make([]uuid.UUID, 0, len(actions))
	for id := range actions {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i].String() < ids[j].String() })
	currentContested := false
	for _, id := range ids {
		change := actions[id]
		var supersededBy *uuid.UUID
		if change.state == entities.LifecycleSuperseded {
			supersededBy = &current.ID
		}
		if err := writer.SetVerbatimLifecycleTx(ctx, tx, id, change.state, supersededBy); err != nil {
			return fmt.Errorf("update related memory lifecycle: %w", err)
		}
		if change.state == entities.LifecycleContested {
			currentContested = true
		}
	}
	if currentContested {
		if err := writer.SetVerbatimLifecycleTx(ctx, tx, current.ID, entities.LifecycleContested, nil); err != nil {
			return fmt.Errorf("mark current memory contested: %w", err)
		}
		current.LifecycleState = entities.LifecycleContested
		current.SupersededBy = nil
	}
	return nil
}

func causalNode(fingerprint *entities.Fingerprint, verbatim *entities.Verbatim) *entities.CausalNode {
	summary := fingerprint.Data.Decision
	if summary == "" && len(fingerprint.Data.Subject) > 0 {
		summary = fingerprint.Data.Subject[0]
	}
	if summary == "" {
		summary = fmt.Sprintf("Memory %s", verbatim.ID.String()[:8])
	}
	return entities.NewCausalNode(fingerprint.ID, string(fingerprint.Type), summary, verbatim.Wing, verbatim.Room)
}
