// DeleteMemory use case
package interactors

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/benoitpetit/mira/internal/usecases/ports"
	"github.com/google/uuid"
)

// DeleteMemoryInput contains the input for deleting a memory
type DeleteMemoryInput struct {
	ID uuid.UUID
}

// DeleteMemory implements the delete memory use case
type DeleteMemory struct {
	repo        ports.Repository
	vectorStore ports.VectorStore
}

// NewDeleteMemory creates a new delete memory interactor
func NewDeleteMemory(repo ports.Repository, vectorStore ports.VectorStore) *DeleteMemory {
	return &DeleteMemory{
		repo:        repo,
		vectorStore: vectorStore,
	}
}

// Execute deletes a memory by ID from the repository and vector index.
func (uc *DeleteMemory) Execute(ctx context.Context, input DeleteMemoryInput) error {
	id := input.ID
	verbatim, err := uc.repo.GetVerbatimByID(ctx, id)
	if err != nil && !deleteNotFound(err) {
		return fmt.Errorf("failed to resolve verbatim: %w", err)
	}
	if verbatim == nil {
		fp, fpErr := uc.repo.GetFingerprintByID(ctx, id)
		if fpErr != nil && !deleteNotFound(fpErr) {
			return fmt.Errorf("failed to resolve fingerprint: %w", fpErr)
		}
		if fp != nil {
			id = fp.VerbatimID
		}
	}
	if err := uc.repo.DeleteVerbatimByID(ctx, id); err != nil {
		return fmt.Errorf("failed to delete verbatim: %w", err)
	}
	if err := uc.vectorStore.Delete(ctx, id); err != nil {
		// The repository is authoritative. Repair the derived index when possible;
		// deletion remains non-fatal for stores without a mutable derived index.
		repairErr := repairVectorStore(ctx, uc.vectorStore)
		slog.Warn("failed to remove memory from vector store", "id", id, "error", err, "repair_error", repairErr)
	}
	return nil
}

func deleteNotFound(err error) bool {
	var classified interface{ IsNotFound() bool }
	return errors.As(err, &classified) && classified.IsNotFound()
}
