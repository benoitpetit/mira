package interactors

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/benoitpetit/mira/internal/domain/entities"
	"github.com/benoitpetit/mira/internal/usecases/ports"
	"github.com/google/uuid"
)

type consolidationRevocationClaimer interface {
	ClaimConsolidationRevocationTx(context.Context, *sql.Tx, *entities.Verbatim) (bool, error)
}

type consolidationSourceRestorer interface {
	RestoreConsolidationSourceTx(context.Context, *sql.Tx, uuid.UUID, uuid.UUID) error
}

// RevocationCommittedError reports a committed partial revocation or a failed
// post-commit index rebuild. Retrying the same revocation repairs the index.
type RevocationCommittedError struct {
	SynthesisID uuid.UUID
	RestoredIDs []uuid.UUID
	SkippedIDs  []uuid.UUID
	RepairError error
}

func (e *RevocationCommittedError) Error() string {
	message := fmt.Sprintf("consolidation revocation committed for %s; restored sources: %v; skipped sources: %v", e.SynthesisID, e.RestoredIDs, e.SkippedIDs)
	if e.RepairError != nil {
		message += fmt.Sprintf("; vector index repair failed: %v; retry revocation for synthesis %s to rebuild the index", e.RepairError, e.SynthesisID)
	}
	return message
}

func (e *RevocationCommittedError) Unwrap() error { return e.RepairError }

// RevokeConsolidation reactivates the source memories of a synthesis, marks the
// synthesis contested, then rebuilds the derived vector index. It never deletes evidence.
type RevokeConsolidation struct {
	repository  ports.Repository
	vectorStore ports.VectorStore
}

func NewRevokeConsolidation(repository ports.Repository, vectorStores ...ports.VectorStore) *RevokeConsolidation {
	var vectorStore ports.VectorStore
	if len(vectorStores) > 0 {
		vectorStore = vectorStores[0]
	}
	return &RevokeConsolidation{repository: repository, vectorStore: vectorStore}
}

func (uc *RevokeConsolidation) Execute(ctx context.Context, synthesizedID uuid.UUID) error {
	if uc.vectorStore == nil {
		return fmt.Errorf("vector store is required for reliable consolidation revocation")
	}
	if _, ok := uc.vectorStore.(ports.VectorStoreRepairer); !ok {
		return fmt.Errorf("vector store does not support rebuild required for consolidation revocation")
	}
	claimer, ok := uc.repository.(consolidationRevocationClaimer)
	if !ok {
		return fmt.Errorf("repository does not support conditional synthesis revocation")
	}

	restorer, ok := uc.repository.(consolidationSourceRestorer)
	if !ok {
		return fmt.Errorf("repository does not support conditional consolidation revocation")
	}
	synthesis, err := uc.repository.GetVerbatimByID(ctx, synthesizedID)
	if err != nil {
		fingerprint, fpErr := uc.repository.GetFingerprintByID(ctx, synthesizedID)
		if fpErr != nil || fingerprint == nil {
			return fmt.Errorf("load synthesis: %w", err)
		}
		synthesizedID = fingerprint.VerbatimID
		synthesis, err = uc.repository.GetVerbatimByID(ctx, synthesizedID)
		if err != nil {
			return fmt.Errorf("load synthesis: %w", err)
		}
	}
	ids, err := parseConsolidationSourceIDs(synthesis.Metadata["consolidated_from"])
	if err != nil {
		return fmt.Errorf("invalid consolidation source metadata: %w", err)
	}
	if len(ids) == 0 {
		return fmt.Errorf("consolidation source metadata is empty")
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i].String() < ids[j].String() })
	for _, sourceID := range ids {
		if sourceID == synthesizedID {
			return fmt.Errorf("synthesis cannot reference itself as a source")
		}
	}

	tx, err := uc.repository.Begin()
	if err != nil {
		return fmt.Errorf("begin consolidation revocation: %w", err)
	}
	defer tx.Rollback() //nolint:errcheck // intentional: no-op after commit
	alreadyRevoked, err := claimer.ClaimConsolidationRevocationTx(ctx, tx, synthesis)
	if err != nil {
		return fmt.Errorf("claim consolidation revocation: %w", err)
	}
	outcome := &RevocationCommittedError{SynthesisID: synthesizedID}
	if !alreadyRevoked {
		for _, raw := range ids {
			if err := restorer.RestoreConsolidationSourceTx(ctx, tx, raw, synthesizedID); err != nil {
				if errors.Is(err, ports.ErrConsolidationSourceChanged) {
					outcome.SkippedIDs = append(outcome.SkippedIDs, raw)
					continue
				}
				return err
			}
			outcome.RestoredIDs = append(outcome.RestoredIDs, raw)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit consolidation revocation: %w", err)
	}
	if err := repairVectorStore(ctx, uc.vectorStore); err != nil {
		outcome.RepairError = err
	}
	if outcome.RepairError != nil || len(outcome.SkippedIDs) > 0 {
		return outcome
	}
	return nil
}

func parseConsolidationSourceIDs(value any) ([]uuid.UUID, error) {
	var result []uuid.UUID
	seen := make(map[uuid.UUID]struct{})
	parse := func(raw string) error {
		id, err := uuid.Parse(strings.TrimSpace(raw))
		if err != nil {
			return fmt.Errorf("source ID %q is not a UUID", raw)
		}
		if _, exists := seen[id]; exists {
			return fmt.Errorf("duplicate source ID %s", id)
		}
		seen[id] = struct{}{}
		result = append(result, id)
		return nil
	}
	if values, ok := value.([]any); ok {
		for _, item := range values {
			raw, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("source ID has type %T, want string", item)
			}
			if err := parse(raw); err != nil {
				return nil, err
			}
		}
	} else if values, ok := value.([]string); ok {
		for _, item := range values {
			if err := parse(item); err != nil {
				return nil, err
			}
		}
	} else {
		return nil, fmt.Errorf("source list has type %T, want string array", value)
	}
	return result, nil
}
