// UpdateMemory use case
package interactors

import (
	"context"
	"fmt"

	"github.com/benoitpetit/mira/internal/domain/entities"
	"github.com/benoitpetit/mira/internal/domain/valueobjects"
	"github.com/benoitpetit/mira/internal/security"
	"github.com/benoitpetit/mira/internal/usecases/ports"
	"github.com/google/uuid"
)

// UpdateMemoryInput contains the input for updating a memory
type UpdateMemoryInput struct {
	ID      uuid.UUID
	Content string
}

// UpdateMemoryOutput contains the output of updating a memory
type UpdateMemoryOutput struct {
	Verbatim *entities.Verbatim
}

// UpdateMemory implements the update memory use case
type UpdateMemory struct {
	repo             ports.Repository
	extractor        ports.FingerprintExtractor
	vectorStore      ports.VectorStore
	causalDetector   ports.CausalRelationDetector
	maxContentLength int
}

// WithCausalDetector enables causal relation rebuilding after updates while
// keeping the constructor compatible with lightweight embedders and tests.
func (uc *UpdateMemory) WithCausalDetector(detector ports.CausalRelationDetector) *UpdateMemory {
	uc.causalDetector = detector
	return uc
}

// WithMaxContentLength configures the maximum updated content length in Unicode code points.
func (uc *UpdateMemory) WithMaxContentLength(maxContentLength int) *UpdateMemory {
	if maxContentLength <= 0 {
		maxContentLength = valueobjects.DefaultMaxContentLength
	}
	uc.maxContentLength = maxContentLength
	return uc
}

// NewUpdateMemory creates a new update memory interactor
func NewUpdateMemory(repo ports.Repository, extractor ports.FingerprintExtractor, vectorStore ports.VectorStore) *UpdateMemory {
	return &UpdateMemory{
		repo:        repo,
		extractor:   extractor,
		vectorStore: vectorStore,
	}
}

// Execute updates a verbatim's content and regenerates its fingerprint and embedding.
// The delete and re-insert happen inside a single transaction so that a storage
// failure during re-insert leaves the original verbatim intact (no data loss).
func (uc *UpdateMemory) Execute(ctx context.Context, input UpdateMemoryInput) (*UpdateMemoryOutput, error) {
	if checker, ok := uc.extractor.(ports.EmbeddingCompatibilityChecker); ok {
		if err := checker.CheckEmbeddingCompatibility(); err != nil {
			return nil, fmt.Errorf("update blocked: %w", err)
		}
	}
	input.Content, _ = security.RedactSecrets(input.Content)
	// 1. Load existing verbatim
	verbatim, err := uc.repo.GetVerbatimByID(ctx, input.ID)
	if err != nil {
		// Store and recall surfaces expose fingerprint IDs. Resolve those IDs
		// to their source verbatim before applying the same atomic update path.
		if fingerprint, fingerprintErr := uc.repo.GetFingerprintByID(ctx, input.ID); fingerprintErr == nil && fingerprint != nil {
			input.ID = fingerprint.VerbatimID
			verbatim, err = uc.repo.GetVerbatimByID(ctx, input.ID)
		}
	}
	if err != nil {
		return nil, fmt.Errorf("failed to load verbatim: %w", err)
	}
	if err := (StoreMemoryInput{
		Content: input.Content, Wing: verbatim.Wing, Room: verbatim.Room,
		ValidFrom: verbatim.ValidFrom, ValidUntil: verbatim.ValidUntil,
	}).ValidateWithMaxContentLength(uc.maxContentLength); err != nil {
		return nil, fmt.Errorf("validation failed: %w", err)
	}
	declaredFingerprint, err := uc.repo.GetFingerprintByVerbatimID(ctx, input.ID)
	if err != nil {
		return nil, fmt.Errorf("failed to load existing fingerprint: %w", err)
	}
	if declaredFingerprint == nil || !declaredFingerprint.Type.IsValid() {
		return nil, fmt.Errorf("cannot preserve invalid existing memory type")
	}
	declaredType := declaredFingerprint.Type

	// Work on a copy so an extractor or transaction failure cannot mutate a
	// repository/mock object before the replacement is committed.
	updated := *verbatim
	updated.Metrics, err = security.RedactMetrics(verbatim.Metrics)
	if err != nil {
		return nil, fmt.Errorf("invalid metrics: %w", err)
	}
	updated.Content = input.Content
	verbatim = &updated

	// 3. Regenerate fingerprint and embedding
	fp, emb, err := uc.extractor.ExtractPipeline(ctx, verbatim, &declaredType)
	if err != nil {
		return nil, fmt.Errorf("extraction failed: %w", err)
	}
	// The update changes content, not the memory's declared type. Keep both the
	// typed column and structured representation aligned even if an extractor
	// ignores the forced type argument.
	fp.Type = declaredType
	fp.Data.Type = string(declaredType)
	recentFingerprints, causalEdges := prepareCausalRelations(ctx, uc.repo, fp, verbatim, input.Content, uc.causalDetector, nil)

	// 4. Atomically delete old records and insert new ones in a single transaction.
	//    If the insert fails, the transaction rolls back and the original verbatim
	//    is preserved — unlike the previous code which deleted first, then inserted.
	tx, err := uc.repo.Begin()
	if err != nil {
		return nil, fmt.Errorf("failed to begin transaction: %w", err)
	}
	if tx != nil {
		if err := uc.repo.DeleteVerbatimByIDTx(ctx, tx, input.ID); err != nil {
			_ = tx.Rollback()
			return nil, fmt.Errorf("failed to delete old verbatim: %w", err)
		}
		if err := uc.repo.StoreVerbatimTx(ctx, tx, verbatim); err != nil {
			_ = tx.Rollback()
			return nil, fmt.Errorf("failed to store verbatim: %w", err)
		}
		if err := uc.repo.StoreFingerprintTx(ctx, tx, fp); err != nil {
			_ = tx.Rollback()
			return nil, fmt.Errorf("failed to store fingerprint: %w", err)
		}
		if err := uc.repo.StoreEmbeddingTx(ctx, tx, emb); err != nil {
			_ = tx.Rollback()
			return nil, fmt.Errorf("failed to store embedding: %w", err)
		}
		if beliefRepo, ok := uc.repo.(ports.BeliefSourceRepository); ok {
			if err := beliefRepo.SyncBeliefSourceTx(ctx, tx, input.ID, deriveBeliefFromFingerprint(fp, verbatim)); err != nil {
				_ = tx.Rollback()
				return nil, fmt.Errorf("failed to reconcile belief support: %w", err)
			}
		}
		if err := applyCausalLifecycleChanges(ctx, tx, uc.repo, verbatim, fp, recentFingerprints, causalEdges); err != nil {
			_ = tx.Rollback()
			return nil, fmt.Errorf("failed to apply causal lifecycle changes: %w", err)
		}
		if err := tx.Commit(); err != nil {
			return nil, fmt.Errorf("failed to commit transaction: %w", err)
		}
	} else {
		if err := applyCausalLifecycleChanges(ctx, nil, uc.repo, verbatim, fp, recentFingerprints, causalEdges); err != nil {
			return nil, fmt.Errorf("failed to apply causal lifecycle changes: %w", err)
		}
		// Fallback path (no transaction support): surface each write failure so a
		// partial replacement cannot be reported as a successful update.
		if err := uc.repo.DeleteVerbatimByID(ctx, input.ID); err != nil {
			return nil, fmt.Errorf("failed to delete old verbatim: %w", err)
		}
		if err := uc.repo.StoreVerbatim(ctx, verbatim); err != nil {
			return nil, fmt.Errorf("failed to store updated verbatim: %w", err)
		}
		if err := uc.repo.StoreFingerprint(ctx, fp); err != nil {
			return nil, fmt.Errorf("failed to store updated fingerprint: %w", err)
		}
		if err := uc.repo.StoreEmbedding(ctx, emb); err != nil {
			return nil, fmt.Errorf("failed to store updated embedding: %w", err)
		}
	}

	// 5. Update vector store (outside the DB transaction — it is a separate store).
	// If synchronization fails, rebuild from the authoritative repository.
	vectorErr := uc.vectorStore.Delete(ctx, input.ID)
	if vectorErr == nil {
		vectorErr = uc.vectorStore.AddCandidate(ctx, entities.NewCandidate(fp, verbatim, emb.Vector))
	}
	if vectorErr != nil {
		if repairErr := repairVectorStore(ctx, uc.vectorStore); repairErr != nil {
			return nil, fmt.Errorf("memory updated but vector index repair failed: %w", repairErr)
		}
	}

	// Rebuild all derived indexes from the replacement fingerprint.
	reindexMemoryDerivedDataWithEdges(ctx, uc.repo, fp, verbatim, input.Content, causalEdges, nil)

	return &UpdateMemoryOutput{Verbatim: verbatim}, nil
}
