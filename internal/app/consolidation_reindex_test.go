package app

import (
	"context"
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/benoitpetit/mira/internal/adapters/storage"
	"github.com/benoitpetit/mira/internal/adapters/vector"
	"github.com/benoitpetit/mira/internal/domain/entities"
	"github.com/benoitpetit/mira/internal/domain/valueobjects"
	"github.com/benoitpetit/mira/internal/usecases/interactors"
)

type failedRebuildVector struct{ *vector.HNSWStore }

func (*failedRebuildVector) Rebuild(context.Context) error {
	return errors.New("simulated index failure")
}

type reindexTestExtractor struct{}

func (reindexTestExtractor) ExtractPipeline(_ context.Context, v *entities.Verbatim, typ *valueobjects.MemoryType) (*entities.Fingerprint, *entities.Embedding, error) {
	return entities.NewFingerprint(v.ID, *typ, "test"), entities.NewEmbedding(v.ID, "test", []float32{1, 0}), nil
}
func (reindexTestExtractor) ModelHash() string { return "test" }
func (reindexTestExtractor) DetectCausalRelations(context.Context, *entities.Fingerprint, []*entities.Fingerprint, string) ([]*entities.CausalEdge, error) {
	return nil, nil
}
func (reindexTestExtractor) Encode(context.Context, string) ([]float32, error) {
	return []float32{1, 0}, nil
}
func (reindexTestExtractor) Summarize(context.Context, []string) (string, error) {
	return "combined", nil
}

func TestConsolidationCommittedFailureCanBeRepairedByReindex(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("HNSW persistence is not supported on Windows")
	}
	ctx := context.Background()
	repo, err := storage.NewSQLiteRepository(filepath.Join(t.TempDir(), "db"), storage.DefaultSQLiteOptions())
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	for _, content := range []string{"first source", "second source"} {
		v := entities.NewVerbatim(content, "wing", nil)
		if err = repo.StoreVerbatim(ctx, v); err != nil {
			t.Fatal(err)
		}
		if err = repo.StoreFingerprint(ctx, entities.NewFingerprint(v.ID, valueobjects.TypeSessionNote, "test")); err != nil {
			t.Fatal(err)
		}
		if err = repo.StoreEmbedding(ctx, entities.NewEmbedding(v.ID, "test", []float32{1, 0})); err != nil {
			t.Fatal(err)
		}
	}
	index, err := vector.NewHNSWStore(repo, 2, "", vector.DefaultHNSWOptions())
	if err != nil {
		t.Fatal(err)
	}
	if err = index.BuildFromStore(ctx); err != nil {
		t.Fatal(err)
	}
	uc := interactors.NewConsolidateMemories(repo, &failedRebuildVector{index}, nil, reindexTestExtractor{})
	_, err = uc.Execute(ctx, interactors.ConsolidateMemoriesInput{Wing: "wing"})
	if err == nil || !strings.Contains(err.Error(), "committed") || !strings.Contains(err.Error(), "mira reindex") {
		t.Fatalf("expected committed error with recovery command, got %v", err)
	}
	var total int
	if err = repo.DB().QueryRowContext(ctx, "SELECT count(*) FROM verbatim").Scan(&total); err != nil || total != 3 {
		t.Fatalf("unexpected rows=%d err=%v", total, err)
	}
	out, err := uc.Execute(ctx, interactors.ConsolidateMemoriesInput{Wing: "wing"})
	if err != nil || out.ConsolidatedCount != 0 {
		t.Fatalf("retry: %+v %v", out, err)
	}
	if err = repo.DB().QueryRowContext(ctx, "SELECT count(*) FROM verbatim").Scan(&total); err != nil || total != 3 {
		t.Fatalf("retry duplicated synthesis: rows=%d err=%v", total, err)
	}
	before, err := index.Search(ctx, []float32{1, 0}, 10, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range before {
		if c.Verbatim.Content == "combined" {
			t.Fatal("synthesis unexpectedly searchable before repair")
		}
	}
	// The CLI and daemon reindex both call this same application maintenance path.
	application := &Application{hnswIndex: index}
	if err = application.RebuildVectorIndex(ctx); err != nil {
		t.Fatal(err)
	}
	results, err := index.Search(ctx, []float32{1, 0}, 10, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 || results[0].Verbatim.Content != "combined" {
		t.Fatalf("repaired search results: %+v", results)
	}
}
