package app

import (
	"context"
	"errors"
	"testing"

	"github.com/benoitpetit/mira/internal/domain/entities"
	"github.com/benoitpetit/mira/internal/usecases/ports"
	"github.com/google/uuid"
)

type migrationTestEmbedder struct {
	calls    int
	failAt   int
	vector   []float32
	modelErr error
}

func (e *migrationTestEmbedder) Encode(context.Context, string) ([]float32, error) {
	e.calls++
	if e.failAt == e.calls {
		return nil, e.modelErr
	}
	return append([]float32(nil), e.vector...), nil
}

var _ ports.Embedder = (*migrationTestEmbedder)(nil)

func TestEmbeddingMigrationRetainsCurrentVectorsWhenPreparationFails(t *testing.T) {
	old := entities.NewEmbedding(uuid.New(), "old-model", []float32{1, 0})
	oldVector := append([]float32(nil), old.Vector...)
	memories := []embeddingMigrationMemory{{id: uuid.New(), content: "first"}, {id: uuid.New(), content: "second"}}
	embedder := &migrationTestEmbedder{vector: []float32{0, 1}, failAt: 2, modelErr: errors.New("model unavailable")}

	prepared, err := encodeEmbeddingMigration(context.Background(), embedder, memories, "new-model", 2)
	if err == nil || prepared != nil {
		t.Fatalf("prepared=%v err=%v, want no promotable batch", prepared, err)
	}
	if old.ModelHash != "old-model" || len(old.Vector) != len(oldVector) || old.Vector[0] != oldVector[0] || old.Vector[1] != oldVector[1] {
		t.Fatalf("authoritative vector changed before promotion: %+v", old)
	}
}

func TestEmbeddingMigrationCanRetryAfterPreparationFailure(t *testing.T) {
	memories := []embeddingMigrationMemory{{id: uuid.New(), content: "first"}, {id: uuid.New(), content: "second"}}
	failing := &migrationTestEmbedder{vector: []float32{0, 1}, failAt: 2, modelErr: errors.New("interrupted")}
	if prepared, err := encodeEmbeddingMigration(context.Background(), failing, memories, "new-model", 2); err == nil || prepared != nil {
		t.Fatalf("first attempt prepared=%v err=%v, want retryable failure", prepared, err)
	}

	resumed := &migrationTestEmbedder{vector: []float32{0, 1}}
	prepared, err := encodeEmbeddingMigration(context.Background(), resumed, memories, "new-model", 2)
	if err != nil {
		t.Fatalf("retry migration: %v", err)
	}
	if len(prepared) != len(memories) {
		t.Fatalf("prepared %d embeddings, want %d", len(prepared), len(memories))
	}
	for i, embedding := range prepared {
		if embedding.ID != memories[i].id || embedding.ModelHash != "new-model" || embedding.Dim != 2 || len(embedding.Vector) != 2 {
			t.Fatalf("prepared[%d] = %+v, want verified target metadata", i, embedding)
		}
	}
}

func TestModelDimensionMismatchDoesNotProducePromotableBatch(t *testing.T) {
	memories := []embeddingMigrationMemory{{id: uuid.New(), content: "document"}}
	embedder := &migrationTestEmbedder{vector: []float32{0.1, 0.2, 0.3}}
	prepared, err := encodeEmbeddingMigration(context.Background(), embedder, memories, "new-model", 2)
	if err == nil || prepared != nil {
		t.Fatalf("prepared=%v err=%v, want rejected dimension mismatch", prepared, err)
	}
}

func TestActiveMigrationEmbeddingsRepairsMissingActiveRowsWithoutIndexingArchived(t *testing.T) {
	activeID, archivedID := uuid.New(), uuid.New()
	active := entities.NewEmbedding(activeID, "target", []float32{1, 0})
	archived := entities.NewEmbedding(archivedID, "target", []float32{0, 1})

	got, err := activeMigrationEmbeddings([]uuid.UUID{activeID}, []*entities.Embedding{active, archived})
	if err != nil {
		t.Fatalf("activeMigrationEmbeddings: %v", err)
	}
	if len(got) != 1 || got[0].ID != activeID {
		t.Fatalf("active replacement set = %+v, want only active memory %s", got, activeID)
	}
	if _, err := activeMigrationEmbeddings([]uuid.UUID{activeID}, nil); err == nil {
		t.Fatal("missing active replacement was accepted")
	}
}
