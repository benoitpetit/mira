package interactors

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/benoitpetit/mira/internal/adapters/storage"
	"github.com/benoitpetit/mira/internal/adapters/vector"
	"github.com/benoitpetit/mira/internal/domain/entities"
	"github.com/benoitpetit/mira/internal/domain/valueobjects"
	"github.com/benoitpetit/mira/internal/usecases/ports"
	"github.com/google/uuid"
)

type integrationExtractor struct{ mockStoreExtractor }

func (e *integrationExtractor) Encode(context.Context, string) ([]float32, error) {
	v := make([]float32, 384)
	v[0] = 1
	return v, nil
}
func (e *integrationExtractor) ExtractPipeline(ctx context.Context, v *entities.Verbatim, forced *valueobjects.MemoryType) (*entities.Fingerprint, *entities.Embedding, error) {
	fp, emb, err := e.mockStoreExtractor.ExtractPipeline(ctx, v, forced)
	emb.Vector[0] = 1
	v.TokenCount = 8
	fp.FactCount = 1
	fp.TokenEstimate = 8
	return fp, emb, err
}

type integrationMemoryRepo interface {
	ports.Repository
	ports.EmbeddingSource
}

func TestStoreDeleteIntegrationSQLite(t *testing.T) {
	repo, err := storage.NewSQLiteRepository(filepath.Join(t.TempDir(), "memory.db"), storage.DefaultSQLiteOptions())
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	testStoreDeleteIntegration(t, repo)
}

func openIntegrationPostgres(t *testing.T) *storage.PostgreSQLRepository {
	t.Helper()
	raw := os.Getenv("MIRA_POSTGRES_URL")
	if raw == "" {
		if os.Getenv("MIRA_REQUIRE_POSTGRES") == "1" {
			t.Fatal("MIRA_POSTGRES_URL required")
		}
		t.Skip("disposable postgres required")
	}
	u, err := url.Parse(raw)
	if err != nil || !strings.HasSuffix(u.Path, "_test") {
		t.Fatal("test database must end in _test")
	}
	repo, err := storage.NewPostgreSQLRepository(storage.PostgreSQLOptions{URL: raw, MaxConns: 4, MinConns: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repo.Close() })
	return repo
}
func TestStoreDeleteIntegrationPostgres(t *testing.T) {
	repo := openIntegrationPostgres(t)
	testStoreDeleteIntegration(t, repo)
	testConcurrentStore(t, repo, repo)
}

func testStoreDeleteIntegration(t *testing.T, repo integrationMemoryRepo) {
	t.Helper()
	ctx := context.Background()
	model := entities.NewEmbeddingModel("test-model", 384)
	model.ModelHash = "test-model"
	if err := repo.RegisterModel(ctx, model); err != nil {
		t.Fatal(err)
	}
	vectors := vector.NewBruteForceVectorStore(repo)
	extract := &integrationExtractor{}
	store := NewStoreMemory(repo, extract, nil, vectors, nil, nil)
	wing := "integration-" + strings.ReplaceAll(uuid.NewString(), "-", "")
	defer func() {
		if _, err := repo.ClearByRoom(context.Background(), wing, nil); err != nil {
			t.Errorf("clean test wing: %v", err)
		}
	}()
	from := time.Now().UTC().Truncate(time.Second).Add(-24 * time.Hour)
	until := from.Add(72 * time.Hour)
	input := StoreMemoryInput{Content: "uniquely searchable integration evidence", Wing: wing, ValidFrom: &from, ValidUntil: &until}
	first, err := store.Execute(ctx, input)
	if err != nil {
		t.Fatal(err)
	}
	retry, err := store.Execute(ctx, input)
	if err != nil || retry.VerbatimID != first.VerbatimID {
		t.Fatalf("same dates: first=%+v retry=%+v err=%v", first, retry, err)
	}
	changed := until.Add(time.Hour)
	input.ValidUntil = &changed
	different, err := store.Execute(ctx, input)
	if err != nil || different.VerbatimID == first.VerbatimID {
		t.Fatalf("different dates: %+v %v", different, err)
	}
	input.Provenance = &entities.MemoryProvenance{Source: "integration", Role: "user", Client: "test", SessionID: "session"}
	captured, err := store.Execute(ctx, input)
	if err != nil || captured.VerbatimID != different.VerbatimID {
		t.Fatalf("provenance capture: %+v %v", captured, err)
	}
	input.Provenance.SessionID = "second-session"
	capturedAgain, err := store.Execute(ctx, input)
	if err != nil || capturedAgain.VerbatimID != captured.VerbatimID {
		t.Fatalf("provenance retry: %+v %v", capturedAgain, err)
	}
	v, err := repo.GetVerbatimByID(ctx, uuid.MustParse(captured.VerbatimID))
	if err != nil {
		t.Fatal(err)
	}
	prov, ok := v.Metadata["provenance"].(entities.MemoryProvenance)
	if !ok || prov.Source != "unknown" {
		t.Fatalf("provenance lost: %#v", v.Metadata)
	}
	rows, err := repo.DB().QueryContext(ctx, `SELECT p.provenance FROM memory_provenance p JOIN verbatim v ON v.id=p.verbatim_id WHERE v.wing=$1 AND v.valid_until=$2 ORDER BY p.event_id`, wing, float64(changed.Unix()))
	if err != nil {
		t.Fatal(err)
	}
	var sessions []string
	for rows.Next() {
		var raw []byte
		var p entities.MemoryProvenance
		if err := rows.Scan(&raw); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			t.Fatal(err)
		}
		sessions = append(sessions, p.SessionID)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if strings.Join(sessions, ",") != "unknown,session,second-session" {
		t.Fatalf("capture history: %v", sessions)
	}
	// Updates replace T0 in a transaction. The stable ID must keep its events,
	// and its former identity must be available to a new store.
	updatedID := uuid.MustParse(captured.VerbatimID)
	if _, err := NewUpdateMemory(repo, extract, vectors).Execute(ctx, UpdateMemoryInput{ID: updatedID, Content: "corrected integration evidence"}); err != nil {
		t.Fatal(err)
	}
	var events int
	if err := repo.DB().QueryRow(`SELECT COUNT(p.event_id) FROM memory_provenance p JOIN verbatim v ON v.id=p.verbatim_id WHERE v.wing=$1 AND v.content='corrected integration evidence'`, wing).Scan(&events); err != nil || events != 3 {
		t.Fatalf("history after replacement: %d %v", events, err)
	}
	restored, err := store.Execute(ctx, input)
	if err != nil || restored.VerbatimID == captured.VerbatimID {
		t.Fatalf("stale identity after replacement: %v %v", restored, err)
	}
	cfg := DefaultRecallMemoryConfig()
	cfg.SearchTimeClusteringEnabled = false
	cfg.EarlyPruningThreshold = 0
	recall := NewRecallMemory(vectors, nil, nil, extract, &mockRecallRenderer{}, cfg, nil, nil)
	before, err := recall.Execute(ctx, RecallMemoryInput{Query: input.Content, Wing: &wing, Budget: 2000})
	if err != nil {
		t.Fatal(err)
	}
	id := uuid.MustParse(first.VerbatimID)
	seen := false
	for _, m := range before.Memories {
		if m.VerbatimID == id {
			seen = true
		}
	}
	if !seen {
		t.Fatalf("stored memory absent from recall: %+v", before)
	}
	del := NewDeleteMemory(repo, vectors)
	if err := del.Execute(ctx, DeleteMemoryInput{ID: uuid.MustParse(first.FingerprintID)}); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.GetVerbatimByID(ctx, id); err == nil {
		t.Fatal("deleted verbatim still present")
	}
	if _, err := repo.GetEmbeddingByID(ctx, id); err == nil {
		t.Fatal("deleted embedding still present")
	}
	after, err := recall.Execute(ctx, RecallMemoryInput{Query: input.Content, Wing: &wing, Budget: 2000})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range after.Memories {
		if m.VerbatimID == id {
			t.Fatal("deleted memory remains in recall")
		}
	}
	err = del.Execute(ctx, DeleteMemoryInput{ID: uuid.New()})
	var missing interface{ IsNotFound() bool }
	if !errors.As(err, &missing) || !missing.IsNotFound() {
		t.Fatalf("missing ID: %v", err)
	}
}

func TestConcurrentStoreIndependentSQLite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "concurrent.db")
	repo, err := storage.NewSQLiteRepository(path, storage.DefaultSQLiteOptions())
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	second, err := storage.NewSQLiteRepository(path, storage.DefaultSQLiteOptions())
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	testConcurrentStore(t, repo, second)
}
func testConcurrentStore(t *testing.T, repo, second integrationMemoryRepo) {
	t.Helper()
	model := entities.NewEmbeddingModel("test-model", 384)
	model.ModelHash = "test-model"
	if err := repo.RegisterModel(context.Background(), model); err != nil {
		t.Fatal(err)
	}
	wing := "concurrent-" + uuid.NewString()
	defer func() {
		if _, err := repo.ClearByRoom(context.Background(), wing, nil); err != nil {
			t.Errorf("clean test wing: %v", err)
		}
	}()
	const n = 8
	type result struct {
		out *StoreMemoryOutput
		err error
	}
	results := make(chan result, n)
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		r := []integrationMemoryRepo{repo, second}[i%2]
		go func() {
			store := NewStoreMemory(r, &integrationExtractor{}, nil, vector.NewBruteForceVectorStore(r), nil, nil)
			<-start
			out, err := store.Execute(context.Background(), StoreMemoryInput{Content: "concurrent identical memory", Wing: wing, Provenance: &entities.MemoryProvenance{Source: "agent", SessionID: uuid.NewString()}})
			results <- result{out, err}
		}()
	}
	close(start)
	var id string
	for i := 0; i < n; i++ {
		r := <-results
		if r.err != nil {
			t.Errorf("concurrent store: %v", r.err)
			continue
		}
		if id == "" {
			id = r.out.VerbatimID
		}
		if r.out.VerbatimID != id {
			t.Errorf("duplicate IDs %s and %s", id, r.out.VerbatimID)
		}
	}
	var count, events int
	if err := repo.DB().QueryRow(`SELECT COUNT(DISTINCT v.id),COUNT(p.event_id) FROM verbatim v LEFT JOIN memory_provenance p ON p.verbatim_id=v.id WHERE wing=$1`, wing).Scan(&count, &events); err != nil || count != 1 || events != n {
		t.Fatalf("concurrent rows=%d events=%d err=%v", count, events, err)
	}
}
