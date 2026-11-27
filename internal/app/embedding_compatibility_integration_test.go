package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/benoitpetit/mira/internal/adapters/storage"
	"github.com/benoitpetit/mira/internal/adapters/vector"
	"github.com/benoitpetit/mira/internal/config"
	"github.com/benoitpetit/mira/internal/domain/entities"
	"github.com/benoitpetit/mira/internal/domain/valueobjects"
)

func newEmbeddingMigrationFixture(t *testing.T, embedder *migrationTestEmbedder, missingSecond bool) (*Application, *storage.SQLiteRepository) {
	t.Helper()
	dir := t.TempDir()
	repo, err := storage.NewSQLiteRepository(filepath.Join(dir, "mira.db"), storage.SQLiteOptions{})
	if err != nil {
		if strings.Contains(err.Error(), "requires cgo to work") && !requireSQLiteIntegrationTests() {
			t.Skip("SQLite migration integration test requires CGO; CI sets MIRA_REQUIRE_SQLITE=1")
		}
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })

	for _, hash := range []string{"old-model", "target-model"} {
		model := entities.NewEmbeddingModel(hash, 2)
		model.ModelHash = hash
		if err := repo.RegisterModel(context.Background(), model); err != nil {
			t.Fatal(err)
		}
	}
	for i, content := range []string{"first memory", "second memory"} {
		verbatim := entities.NewVerbatim(content, "test-wing", nil)
		if err := repo.StoreVerbatim(context.Background(), verbatim); err != nil {
			t.Fatal(err)
		}
		fingerprint := entities.NewFingerprint(verbatim.ID, valueobjects.TypeFact, "old-model")
		if err := repo.StoreFingerprint(context.Background(), fingerprint); err != nil {
			t.Fatal(err)
		}
		if i == 1 && missingSecond {
			continue
		}
		if err := repo.StoreEmbedding(context.Background(), entities.NewEmbedding(verbatim.ID, "old-model", []float32{1, 0})); err != nil {
			t.Fatal(err)
		}
	}

	cfg := config.Default()
	cfg.Storage.Path = dir
	cfg.Storage.Type = "sqlite"
	cfg.Embeddings.CurrentModel = "target-model"
	cfg.Embeddings.ModelHash = "target-model"
	cfg.Embeddings.Dimension = 2
	cfg.Embeddings.UseSimpleEmbedder = false
	state := &embeddingCompatibilityState{}
	state.set(EmbeddingCompatibility{
		State:     embeddingStateMigrationRequired,
		ModelHash: "target-model",
		Dimension: 2,
		Message:   "stored embeddings require migration",
	})
	return &Application{config: cfg, repository: repo, embedder: embedder, embeddingCompatibility: state}, repo
}

func requireSQLiteIntegrationTests() bool {
	return strings.TrimSpace(os.Getenv("MIRA_REQUIRE_SQLITE")) == "1"
}

func TestFailedReembedLeavesOldVectorsAndCompatibilityBlocked(t *testing.T) {
	app, repo := newEmbeddingMigrationFixture(t, &migrationTestEmbedder{
		vector:   []float32{0, 1},
		failAt:   2,
		modelErr: errors.New("interrupted model call"),
	}, false)
	before, err := repo.GetAllEmbeddings(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	if _, err := app.ReembedAll(context.Background()); err == nil {
		t.Fatal("ReembedAll succeeded after the target embedder failed")
	}
	after, err := repo.GetAllEmbeddings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) {
		t.Fatalf("embedding rows after failed migration = %d, before = %d", len(after), len(before))
	}
	for _, row := range after {
		if row.ModelHash != "old-model" || row.Vector[0] != 1 || row.Vector[1] != 0 {
			t.Fatalf("failed migration changed authoritative vector: %+v", row)
		}
	}
	if app.EmbeddingCompatibility().Compatible {
		t.Fatal("failed migration cleared the compatibility block")
	}
}

func TestSuccessfulReembedRestoresCompatibilityAndMissingCoverage(t *testing.T) {
	app, repo := newEmbeddingMigrationFixture(t, &migrationTestEmbedder{vector: []float32{0, 1}}, true)
	if _, err := app.ReembedAll(context.Background()); err != nil {
		t.Fatalf("ReembedAll: %v", err)
	}

	status := app.EmbeddingCompatibility()
	if !status.Compatible || status.State != embeddingStateCompatible {
		t.Fatalf("compatibility after successful migration = %+v", status)
	}
	if status.MemoryCount != 2 || status.EmbeddingCount != 2 {
		t.Fatalf("coverage after migration = %d/%d, want 2/2", status.EmbeddingCount, status.MemoryCount)
	}
	rows, err := repo.GetAllEmbeddings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("persisted embeddings = %d, want missing vector repaired", len(rows))
	}
	for _, row := range rows {
		if row.ModelHash != "target-model" || row.Vector[0] != 0 || row.Vector[1] != 1 {
			t.Fatalf("reembedded row = %+v, want target model vector", row)
		}
	}
}

func TestEmbeddingCompatibilityReadFailureFailsClosed(t *testing.T) {
	app, repo := newEmbeddingMigrationFixture(t, &migrationTestEmbedder{vector: []float32{0, 1}}, false)
	if _, err := repo.DB().ExecContext(context.Background(), "DROP TABLE embeddings"); err != nil {
		t.Fatalf("drop embeddings table: %v", err)
	}

	status := app.refreshEmbeddingCompatibility(context.Background())
	if status.Compatible || status.State != embeddingStateUnknown || !strings.Contains(status.Message, "cannot inspect stored embeddings") {
		t.Fatalf("compatibility after repository read failure = %+v, want unknown and blocked", status)
	}
	guarded := compatibilityGuardedEmbedder{inner: app.embedder, state: app.embeddingCompatibility}
	if _, err := guarded.Encode(context.Background(), "query"); err == nil {
		t.Fatal("semantic operation was allowed after compatibility could not be read")
	}
}

func TestModelUnavailableKeepsReembedAccessibleAndVectorsUnchanged(t *testing.T) {
	app, repo := newEmbeddingMigrationFixture(t, &migrationTestEmbedder{vector: []float32{0, 1}}, false)
	app.embedderLoadErr = errors.New("model files are unavailable")

	status := app.refreshEmbeddingCompatibility(context.Background())
	if status.Compatible || status.State != embeddingStateModelUnavailable {
		t.Fatalf("compatibility with unavailable model = %+v, want model unavailable", status)
	}
	if _, err := app.ReembedAll(context.Background()); err == nil || !strings.Contains(err.Error(), "failed to load") {
		t.Fatalf("ReembedAll error = %v, want actionable model-load error", err)
	}
	rows, err := repo.GetAllEmbeddings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.ModelHash != "old-model" || row.Vector[0] != 1 || row.Vector[1] != 0 {
			t.Fatalf("unavailable model changed authoritative vector: %+v", row)
		}
	}
}

func TestInterruptedReembedRemainsBlockedAfterRestart(t *testing.T) {
	app, repo := newEmbeddingMigrationFixture(t, &migrationTestEmbedder{
		vector:   []float32{0, 1},
		failAt:   2,
		modelErr: errors.New("interrupted model call"),
	}, false)
	if _, err := app.ReembedAll(context.Background()); err == nil {
		t.Fatal("ReembedAll succeeded after the target embedder failed")
	}
	if err := repo.Close(); err != nil {
		t.Fatalf("close repository before simulated restart: %v", err)
	}

	restartedRepo, err := storage.NewSQLiteRepository(filepath.Join(app.config.Storage.Path, "mira.db"), storage.SQLiteOptions{})
	if err != nil {
		t.Fatalf("reopen repository after interrupted migration: %v", err)
	}
	t.Cleanup(func() { _ = restartedRepo.Close() })
	restarted := &Application{
		config:                 app.config,
		repository:             restartedRepo,
		embedder:               app.embedder,
		embeddingCompatibility: &embeddingCompatibilityState{},
	}
	status := restarted.refreshEmbeddingCompatibility(context.Background())
	if status.Compatible || status.State != embeddingStateMigrationRequired {
		t.Fatalf("compatibility after restart = %+v, want migration required", status)
	}
	if status.MemoryCount != 2 || status.EmbeddingCount != 2 {
		t.Fatalf("coverage after restart = %d/%d, want 2/2 old vectors", status.EmbeddingCount, status.MemoryCount)
	}
}

func TestReembedBlocksWhenReplacementHNSWCannotBePersisted(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("HNSW persistence is not supported on Windows")
	}
	app, repo := newEmbeddingMigrationFixture(t, &migrationTestEmbedder{vector: []float32{0, 1}}, false)
	indexDir := t.TempDir()
	indexPath := filepath.Join(indexDir, "vectors.bin")
	if err := os.Mkdir(indexPath, 0o700); err != nil {
		t.Fatalf("create blocking index path: %v", err)
	}
	index, err := vector.NewHNSWStore(repo, 2, indexPath, vector.DefaultHNSWOptions())
	if err != nil {
		t.Fatalf("create HNSW store: %v", err)
	}
	index.SetModelHash("target-model")
	app.hnswIndex = index

	count, err := app.ReembedAll(context.Background())
	if err == nil || !strings.Contains(err.Error(), "persist the verified replacement HNSW index") {
		t.Fatalf("ReembedAll = (%d, %v), want committed migration with HNSW persistence error", count, err)
	}
	if count != 2 {
		t.Fatalf("ReembedAll migrated %d rows, want 2 committed replacements", count)
	}
	status := app.EmbeddingCompatibility()
	if status.Compatible || status.State != embeddingStateIndexRebuildNeeded {
		t.Fatalf("compatibility after HNSW persistence failure = %+v, want index rebuild required", status)
	}
	rows, err := repo.GetAllEmbeddings(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.ModelHash != "target-model" || row.Vector[0] != 0 || row.Vector[1] != 1 {
			t.Fatalf("promoted row after HNSW persistence failure = %+v, want committed target vector", row)
		}
	}
}
