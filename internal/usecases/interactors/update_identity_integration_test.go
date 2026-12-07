package interactors

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/benoitpetit/mira/internal/adapters/storage"
	"github.com/benoitpetit/mira/internal/adapters/vector"
	"github.com/benoitpetit/mira/internal/domain/entities"
	"github.com/google/uuid"
)

func identityTestStore(t *testing.T, repo integrationMemoryRepo) (*StoreMemory, string) {
	t.Helper()
	model := entities.NewEmbeddingModel("test-model", 384)
	model.ModelHash = "test-model"
	if err := repo.RegisterModel(context.Background(), model); err != nil {
		t.Fatal(err)
	}
	wing := uuid.NewString()
	t.Cleanup(func() {
		if _, err := repo.ClearByRoom(context.Background(), wing, nil); err != nil {
			t.Error(err)
		}
	})
	return NewStoreMemory(repo, &integrationExtractor{}, nil, vector.NewBruteForceVectorStore(repo), nil, nil), wing
}

func TestReplacementCollisionRollback(t *testing.T) {
	test := func(t *testing.T, repo integrationMemoryRepo) {
		ctx := context.Background()
		store, wing := identityTestStore(t, repo)
		var originals []*StoreMemoryOutput
		for _, content := range []string{"original A", "existing B"} {
			v, err := store.Execute(ctx, StoreMemoryInput{Content: content, Wing: wing})
			if err != nil {
				t.Fatal(err)
			}
			originals = append(originals, v)
		}
		update := NewUpdateMemory(repo, &integrationExtractor{}, vector.NewBruteForceVectorStore(repo))
		if _, err := update.Execute(ctx, UpdateMemoryInput{ID: uuid.MustParse(originals[0].VerbatimID), Content: "existing B"}); err == nil || !strings.Contains(err.Error(), originals[1].VerbatimID) {
			t.Fatalf("expected a conflict with %s, got %v", originals[1].VerbatimID, err)
		}
		for i, content := range []string{"original A", "existing B"} {
			id := uuid.MustParse(originals[i].VerbatimID)
			v, err := repo.GetVerbatimByID(ctx, id)
			if err != nil || v.Content != content {
				t.Fatalf("original memory: %v %v", v, err)
			}
			fp, err := repo.GetFingerprintByVerbatimID(ctx, id)
			if err != nil || fp.ID.String() != originals[i].FingerprintID {
				t.Fatalf("original fingerprint: %v %v", fp, err)
			}
			if emb, err := repo.GetEmbeddingByID(ctx, id); err != nil || emb == nil {
				t.Fatalf("original embedding: %v %v", emb, err)
			}
			var n int
			if err := repo.DB().QueryRow(`SELECT COUNT(*) FROM memory_provenance p JOIN verbatim v ON v.id=p.verbatim_id WHERE v.wing=$1 AND v.content=$2`, wing, content).Scan(&n); err != nil || n != 1 {
				t.Fatalf("events after collision: %d %v", n, err)
			}
		}
	}
	t.Run("SQLite", func(t *testing.T) {
		repo, err := storage.NewSQLiteRepository(filepath.Join(t.TempDir(), "memory.db"), storage.DefaultSQLiteOptions())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = repo.Close() })
		test(t, repo)
	})
	t.Run("Postgres", func(t *testing.T) { test(t, openIntegrationPostgres(t)) })
}

type pausedReplacement struct {
	*storage.PostgreSQLRepository
	ready   chan int
	release chan struct{}
}

func (r *pausedReplacement) StoreEmbeddingTx(ctx context.Context, tx *sql.Tx, e *entities.Embedding) error {
	if err := r.PostgreSQLRepository.StoreEmbeddingTx(ctx, tx, e); err != nil {
		return err
	}
	var pid int
	if err := tx.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&pid); err != nil {
		return err
	}
	r.ready <- pid
	select {
	case <-r.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestPostgresReplacementOverlapsStore(t *testing.T) {
	repo := openIntegrationPostgres(t)
	store, wing := identityTestStore(t, repo)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	a, err := store.Execute(ctx, StoreMemoryInput{Content: "original A", Wing: wing})
	if err != nil {
		t.Fatal(err)
	}
	gate := &pausedReplacement{repo, make(chan int, 1), make(chan struct{})}
	updateDone := make(chan error, 1)
	go func() {
		_, err := NewUpdateMemory(gate, &integrationExtractor{}, vector.NewBruteForceVectorStore(repo)).Execute(ctx, UpdateMemoryInput{ID: uuid.MustParse(a.VerbatimID), Content: "new B"})
		updateDone <- err
	}()
	var pid int
	select {
	case pid = <-gate.ready:
	case err := <-updateDone:
		t.Fatalf("update before barrier: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	type result struct {
		out *StoreMemoryOutput
		err error
	}
	storeDone := make(chan result, 1)
	go func() {
		out, err := store.Execute(ctx, StoreMemoryInput{Content: "new B", Wing: wing})
		storeDone <- result{out, err}
	}()
	// Release the uncommitted replacement only once the store has finished or
	// PostgreSQL observes a backend waiting for this transaction (no sleep race).
	var got result
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
wait:
	for {
		select {
		case got = <-storeDone:
			break wait
		case <-ticker.C:
			var waiting bool
			if err := repo.DB().QueryRowContext(ctx, `SELECT EXISTS (SELECT FROM pg_stat_activity WHERE $1=ANY(pg_blocking_pids(pid)))`, pid).Scan(&waiting); err != nil {
				t.Fatal(err)
			}
			if waiting {
				break wait
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	close(gate.release)
	if err := <-updateDone; err != nil {
		t.Fatal(err)
	}
	if got.out == nil && got.err == nil {
		got = <-storeDone
	}
	if got.err != nil {
		t.Fatal(got.err)
	}
	var n int
	if err := repo.DB().QueryRow(`SELECT COUNT(*) FROM verbatim WHERE wing=$1 AND content='new B' AND lifecycle_state='active'`, wing).Scan(&n); err != nil || n != 1 || got.out.VerbatimID != a.VerbatimID {
		t.Fatalf("active B count=%d, store ID=%s, update ID=%s, err=%v", n, got.out.VerbatimID, a.VerbatimID, err)
	}
}
