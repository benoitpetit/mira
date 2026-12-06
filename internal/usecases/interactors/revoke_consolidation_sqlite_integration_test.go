package interactors

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/benoitpetit/mira/internal/adapters/storage"
	"github.com/benoitpetit/mira/internal/domain/entities"
	"github.com/google/uuid"
)

func TestRevokeConsolidationRollsBackOnSQLRestoreFailure(t *testing.T) {
	ctx := context.Background()
	repo, err := storage.NewSQLiteRepository(filepath.Join(t.TempDir(), "memory.db"), storage.DefaultSQLiteOptions())
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()

	synthesisID := uuid.MustParse("00000000-0000-4000-8000-000000000010")
	firstID := uuid.MustParse("00000000-0000-4000-8000-000000000001")
	failingID := uuid.MustParse("00000000-0000-4000-8000-000000000002")
	synthesis := entities.NewVerbatim("synthesis", "revoke-rollback", nil)
	synthesis.ID = synthesisID
	synthesis.Metadata["consolidated_from"] = []string{failingID.String(), firstID.String()}
	for _, id := range []uuid.UUID{firstID, failingID} {
		source := entities.NewVerbatim("source "+id.String(), "revoke-rollback", nil)
		source.ID = id
		source.LifecycleState = entities.LifecycleSuperseded
		source.SupersededBy = &synthesisID
		if err := repo.StoreVerbatim(ctx, source); err != nil {
			t.Fatalf("store source: %v", err)
		}
	}
	if err := repo.StoreVerbatim(ctx, synthesis); err != nil {
		t.Fatalf("store synthesis: %v", err)
	}

	_, err = repo.DB().ExecContext(ctx, fmt.Sprintf(`
		CREATE TRIGGER fail_second_restore
		BEFORE UPDATE OF lifecycle_state ON verbatim
		WHEN hex(OLD.id) = '%X'
		BEGIN
			SELECT RAISE(ABORT, 'forced restore failure');
		END`, failingID[:]))
	if err != nil {
		t.Fatalf("create failure trigger: %v", err)
	}

	err = NewRevokeConsolidation(repo, &mockConsolidateVectorStore{}).Execute(ctx, synthesisID)
	if err == nil {
		t.Fatal("expected SQL restore failure")
	}
	if !strings.Contains(err.Error(), "forced restore failure") {
		t.Fatalf("error = %v, want injected SQL trigger failure", err)
	}

	for _, id := range []uuid.UUID{firstID, failingID} {
		got, err := repo.GetVerbatimByID(ctx, id)
		if err != nil {
			t.Fatalf("load source %s: %v", id, err)
		}
		if got.LifecycleState != entities.LifecycleSuperseded || got.SupersededBy == nil || *got.SupersededBy != synthesisID {
			t.Errorf("source %s changed despite transaction failure: state=%q superseded_by=%v", id, got.LifecycleState, got.SupersededBy)
		}
	}
	gotSynthesis, err := repo.GetVerbatimByID(ctx, synthesisID)
	if err != nil {
		t.Fatalf("load synthesis: %v", err)
	}
	if gotSynthesis.LifecycleState != entities.LifecycleActive {
		t.Errorf("synthesis state = %q after rollback, want active", gotSynthesis.LifecycleState)
	}
	if gotSynthesis.Metadata["consolidation_revoked"] == true {
		t.Error("revocation marker persisted despite transaction failure")
	}
}
