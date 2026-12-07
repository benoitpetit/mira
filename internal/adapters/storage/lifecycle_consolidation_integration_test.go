package storage

import (
	"context"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/benoitpetit/mira/internal/domain/entities"
	"github.com/benoitpetit/mira/internal/domain/valueobjects"
	"github.com/google/uuid"
)

func TestPostgreSQLConsolidationConditionalTransitions(t *testing.T) {
	raw := os.Getenv("MIRA_POSTGRES_URL")
	if raw == "" {
		if os.Getenv("MIRA_REQUIRE_POSTGRES") == "1" {
			t.Fatal("MIRA_POSTGRES_URL required")
		}
		t.Skip("disposable PostgreSQL required")
	}
	parsed, err := url.Parse(raw)
	if err != nil || !strings.HasSuffix(parsed.Path, "_test") {
		t.Fatal("test database name must end in _test")
	}
	repo, err := NewPostgreSQLRepository(PostgreSQLOptions{URL: raw, MaxConns: 2, MinConns: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := repo.Close(); err != nil {
			t.Errorf("close repository: %v", err)
		}
	})
	ctx := context.Background()
	source := entities.NewVerbatim("source", "test", nil)
	synth := entities.NewVerbatim("synthesis", "test", nil)
	synth.Metadata["consolidated_from"] = []string{source.ID.String()}
	for _, v := range []*entities.Verbatim{source, synth} {
		if err := repo.StoreVerbatim(ctx, v); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := repo.DeleteVerbatimByID(ctx, v.ID); err != nil {
				t.Errorf("delete integration fixture %s: %v", v.ID, err)
			}
		})
	}
	model := entities.NewEmbeddingModel("consolidation-test", 2)
	if err := repo.RegisterModel(ctx, model); err != nil {
		t.Fatal(err)
	}
	fp := entities.NewFingerprint(source.ID, valueobjects.TypeSessionNote, model.ModelHash)
	if err := repo.StoreFingerprint(ctx, fp); err != nil {
		t.Fatal(err)
	}
	stale := *source
	stale.Content = "old"
	tx, err := repo.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err = repo.SupersedeConsolidationSourceTx(ctx, tx, &stale, fp.ID, synth.ID, time.Now()); err == nil {
		t.Fatal("stale source claimed")
	}
	if err := tx.Rollback(); err != nil {
		t.Fatalf("rollback stale-source transaction: %v", err)
	}
	tx, err = repo.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err = repo.SupersedeConsolidationSourceTx(ctx, tx, source, fp.ID, synth.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	tx, err = repo.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err = repo.SupersedeConsolidationSourceTx(ctx, tx, source, fp.ID, uuid.New(), time.Now()); err == nil {
		t.Fatal("already superseded source claimed")
	}
	if err := tx.Rollback(); err != nil {
		t.Fatalf("rollback superseded-source transaction: %v", err)
	}
	tx, err = repo.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err = repo.RestoreConsolidationSourceTx(ctx, tx, source.ID, uuid.New()); err == nil {
		t.Fatal("wrong synthesis restored source")
	}
	if err := tx.Rollback(); err != nil {
		t.Fatalf("rollback wrong-synthesis transaction: %v", err)
	}
	snapshot, err := repo.GetVerbatimByID(ctx, synth.ID)
	if err != nil {
		t.Fatal(err)
	}
	tx, err = repo.Begin()
	if err != nil {
		t.Fatal(err)
	}
	already, err := repo.ClaimConsolidationRevocationTx(ctx, tx, snapshot)
	if err != nil || already {
		t.Fatalf("claim: already=%t error=%v", already, err)
	}
	if err = repo.RestoreConsolidationSourceTx(ctx, tx, source.ID, synth.ID); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	snapshot, err = repo.GetVerbatimByID(ctx, synth.ID)
	if err != nil {
		t.Fatal(err)
	}
	tx, err = repo.Begin()
	if err != nil {
		t.Fatal(err)
	}
	already, err = repo.ClaimConsolidationRevocationTx(ctx, tx, snapshot)
	if err != nil || !already {
		t.Fatalf("retry: already=%t error=%v", already, err)
	}
	if err := tx.Rollback(); err != nil {
		t.Errorf("rollback retry transaction: %v", err)
	}
}

func TestSQLiteRevocationClaimRejectsChangedProvenance(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	synth := entities.NewVerbatim("synthesis", "wing", nil)
	synth.Metadata["consolidated_from"] = []string{uuid.NewString()}
	if err := repo.StoreVerbatim(ctx, synth); err != nil {
		t.Fatal(err)
	}
	snapshot, err := repo.GetVerbatimByID(ctx, synth.ID)
	if err != nil {
		t.Fatal(err)
	}
	changed := `{"consolidated_from":["` + uuid.NewString() + `"]}`
	if _, err = repo.DB().ExecContext(ctx, "UPDATE verbatim SET metadata=? WHERE id=?", changed, synth.ID[:]); err != nil {
		t.Fatal(err)
	}
	tx, err := repo.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := tx.Rollback(); err != nil {
			t.Errorf("rollback changed-provenance transaction: %v", err)
		}
	}()
	if _, err = repo.ClaimConsolidationRevocationTx(ctx, tx, snapshot); err == nil {
		t.Fatal("changed provenance accepted")
	}
}
