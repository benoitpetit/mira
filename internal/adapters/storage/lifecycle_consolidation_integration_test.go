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
	defer repo.Close()
	ctx := context.Background()
	source := entities.NewVerbatim("source", "test", nil)
	synth := entities.NewVerbatim("synthesis", "test", nil)
	for _, v := range []*entities.Verbatim{source, synth} {
		if err := repo.StoreVerbatim(ctx, v); err != nil {
			t.Fatal(err)
		}
		defer repo.DeleteVerbatimByID(ctx, v.ID)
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
	tx.Rollback()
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
	tx.Rollback()
	tx, err = repo.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err = repo.RestoreConsolidationSourceTx(ctx, tx, source.ID, uuid.New()); err == nil {
		t.Fatal("wrong synthesis restored source")
	}
	tx.Rollback()
	tx, err = repo.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err = repo.RestoreConsolidationSourceTx(ctx, tx, source.ID, synth.ID); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
}
