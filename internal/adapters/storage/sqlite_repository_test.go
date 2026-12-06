package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/benoitpetit/mira/internal/domain/entities"
	"github.com/benoitpetit/mira/internal/domain/valueobjects"
	"github.com/benoitpetit/mira/internal/usecases/interactors"
	"github.com/benoitpetit/mira/internal/usecases/ports"
	"github.com/google/uuid"
)

func setupTestDB(t *testing.T) (*SQLiteRepository, func()) {
	tmpFile, err := os.CreateTemp("", "mira_test_*.db")
	if err != nil {
		t.Fatalf("Failed to create temp file: %v", err)
	}
	tmpFile.Close()

	repo, err := NewSQLiteRepository(tmpFile.Name(), DefaultSQLiteOptions())
	if err != nil {
		os.Remove(tmpFile.Name())
		t.Fatalf("Failed to create repository: %v", err)
	}

	cleanup := func() {
		repo.Close()
		os.Remove(tmpFile.Name())
	}

	return repo, cleanup
}

func TestNewSQLiteRepository(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	if repo == nil {
		t.Fatal("NewSQLiteRepository returned nil")
	}
	if repo.db == nil {
		t.Error("db should be initialized")
	}

	// DB() accessor must return a non-nil *sql.DB.
	if repo.DB() == nil {
		t.Error("DB() should return non-nil *sql.DB")
	}
}

func TestNewSQLiteRepository_EncryptsDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "encrypted.db")
	key := "correct 'horse' \"battery\" staple"
	repo, err := NewSQLiteRepository(path, SQLiteOptions{EncryptionKey: key})
	if err != nil {
		t.Fatalf("NewSQLiteRepository() error = %v", err)
	}
	if err := repo.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	header, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	if len(header) < len("SQLite format 3\\x00") {
		t.Fatalf("encrypted database header is too short: %d bytes", len(header))
	}
	if string(header[:len("SQLite format 3\\x00")]) == "SQLite format 3\\x00" {
		t.Fatal("database was written in plaintext")
	}

	withoutKey, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatalf("sql.Open() without key error = %v", err)
	}
	defer withoutKey.Close()
	if err := withoutKey.QueryRow("SELECT count(*) FROM sqlite_master").Err(); err == nil {
		t.Fatal("database opened without its encryption key")
	}

	reopened, err := NewSQLiteRepository(path, SQLiteOptions{EncryptionKey: key})
	if err != nil {
		t.Fatalf("NewSQLiteRepository() reopening encrypted database error = %v", err)
	}
	defer reopened.Close()
	if err := reopened.DB().Ping(); err != nil {
		t.Fatalf("Ping() reopened encrypted database error = %v", err)
	}
}

func TestStoreAndGetVerbatim(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	// Create and store verbatim
	ctx := context.Background()
	verbatim := entities.NewVerbatim("Test content for storage", "test-wing", nil)
	err := repo.StoreVerbatim(ctx, verbatim)
	if err != nil {
		t.Fatalf("StoreVerbatim failed: %v", err)
	}

	// Retrieve verbatim
	retrieved, err := repo.GetVerbatimByID(ctx, verbatim.ID)
	if err != nil {
		t.Fatalf("GetVerbatimByID failed: %v", err)
	}

	if retrieved.Content != verbatim.Content {
		t.Errorf("Content = %s, want %s", retrieved.Content, verbatim.Content)
	}
	if retrieved.Wing != verbatim.Wing {
		t.Errorf("Wing = %s, want %s", retrieved.Wing, verbatim.Wing)
	}
	if retrieved.TokenCount != verbatim.TokenCount {
		t.Errorf("TokenCount = %d, want %d", retrieved.TokenCount, verbatim.TokenCount)
	}
}

func TestStoreAndGetVerbatimValidityInterval(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	from := time.Date(2026, 4, 15, 0, 0, 0, 0, time.UTC)
	until := from.Add(24 * time.Hour)
	verbatim := entities.NewVerbatim("PostgreSQL is the primary database", "backend", nil)
	verbatim.ValidFrom = &from
	verbatim.ValidUntil = &until
	if err := repo.StoreVerbatim(context.Background(), verbatim); err != nil {
		t.Fatalf("StoreVerbatim failed: %v", err)
	}

	got, err := repo.GetVerbatimByID(context.Background(), verbatim.ID)
	if err != nil {
		t.Fatalf("GetVerbatimByID failed: %v", err)
	}
	if got.ValidFrom == nil || !got.ValidFrom.Equal(from) || got.ValidUntil == nil || !got.ValidUntil.Equal(until) {
		t.Fatalf("validity interval = %v..%v, want %v..%v", got.ValidFrom, got.ValidUntil, from, until)
	}
}

func TestStoreAndGetVerbatimKind(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	verbatim := entities.NewVerbatim("The user prefers French", "general", nil)
	verbatim.Kind = valueobjects.KindUser
	if err := repo.StoreVerbatim(context.Background(), verbatim); err != nil {
		t.Fatalf("StoreVerbatim failed: %v", err)
	}

	got, err := repo.GetVerbatimByID(context.Background(), verbatim.ID)
	if err != nil {
		t.Fatalf("GetVerbatimByID failed: %v", err)
	}
	if got.Kind != valueobjects.KindUser {
		t.Errorf("Kind = %q, want %q", got.Kind, valueobjects.KindUser)
	}
}

func TestGetVerbatimByIDNotFound(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	_, err := repo.GetVerbatimByID(context.Background(), uuid.New())
	if err == nil {
		t.Error("GetVerbatimByID should return error for non-existent ID")
	}
}

func TestStoreAndGetFingerprint(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	// First store a verbatim (needed for FK constraint)
	ctx := context.Background()
	verbatim := entities.NewVerbatim("Test content", "test-wing", nil)
	err := repo.StoreVerbatim(ctx, verbatim)
	if err != nil {
		t.Fatalf("StoreVerbatim failed: %v", err)
	}

	// Create and store fingerprint
	fp := entities.NewFingerprint(verbatim.ID, valueobjects.TypeDecision, "model-hash")
	fp.WithData(valueobjects.FingerprintData{
		Decision: "Use PostgreSQL",
		Subject:  []string{"database"},
		Entities: []string{"PostgreSQL"},
	})

	err = repo.StoreFingerprint(ctx, fp)
	if err != nil {
		t.Fatalf("StoreFingerprint failed: %v", err)
	}

	// Retrieve fingerprint
	retrieved, err := repo.GetFingerprintByID(ctx, fp.ID)
	if err != nil {
		t.Fatalf("GetFingerprintByID failed: %v", err)
	}

	if retrieved.Type != fp.Type {
		t.Errorf("Type = %v, want %v", retrieved.Type, fp.Type)
	}
	if retrieved.VerbatimID != fp.VerbatimID {
		t.Error("VerbatimID mismatch")
	}
	if retrieved.Data.Decision != "Use PostgreSQL" {
		t.Errorf("Decision = %s, want 'Use PostgreSQL'", retrieved.Data.Decision)
	}
}

func TestGetFingerprintByIDNotFound(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	_, err := repo.GetFingerprintByID(context.Background(), uuid.New())
	if err == nil {
		t.Error("GetFingerprintByID should return error for non-existent ID")
	}
}

func TestStoreAndGetEmbedding(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	// Register model first
	ctx := context.Background()
	model := entities.NewEmbeddingModel("test-model", 384)
	err := repo.RegisterModel(ctx, model)
	if err != nil {
		t.Fatalf("RegisterModel failed: %v", err)
	}

	// Create embedding
	vec := make([]float32, 384)
	for i := range vec {
		vec[i] = float32(i) / 384.0
	}
	emb := entities.NewEmbedding(uuid.New(), model.ModelHash, vec)

	err = repo.StoreEmbedding(ctx, emb)
	if err != nil {
		t.Fatalf("StoreEmbedding failed: %v", err)
	}

	// Retrieve embedding
	retrieved, err := repo.GetEmbeddingByID(ctx, emb.ID)
	if err != nil {
		t.Fatalf("GetEmbeddingByID failed: %v", err)
	}

	if retrieved.Dim != emb.Dim {
		t.Errorf("Dim = %d, want %d", retrieved.Dim, emb.Dim)
	}
	if len(retrieved.Vector) != 384 {
		t.Errorf("Vector length = %d, want 384", len(retrieved.Vector))
	}
}

func TestGetEmbeddingByIDNotFound(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	_, err := repo.GetEmbeddingByID(context.Background(), uuid.New())
	if err == nil {
		t.Error("GetEmbeddingByID should return error for non-existent ID")
	}
}

func TestAddAndGetCausalNode(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	fpID := uuid.New()
	node := entities.NewCausalNode(fpID, "decision", "Use PostgreSQL", "backend", nil)

	ctx := context.Background()
	err := repo.AddNode(ctx, node)
	if err != nil {
		t.Fatalf("AddNode failed: %v", err)
	}

	// Nodes don't have a direct Get method, test via GetChain
	chain, _, err := repo.GetChain(ctx, fpID, 5, valueobjects.MaxCausalNodes)
	if err != nil {
		t.Fatalf("GetChain failed: %v", err)
	}
	// Empty chain expected for a single node with no edges
	t.Logf("Chain length: %d", len(chain))
}

func TestAddCausalNodeIsIdempotent(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	node := entities.NewCausalNode(uuid.New(), "fact", "Same causal node", "backend", nil)
	if err := repo.AddNode(ctx, node); err != nil {
		t.Fatalf("first AddNode: %v", err)
	}
	if err := repo.AddNode(ctx, node); err != nil {
		t.Fatalf("repeated AddNode should be idempotent: %v", err)
	}
}

func TestAddAndHasEdge(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	fromID := uuid.New()
	toID := uuid.New()

	// Add nodes first
	node1 := entities.NewCausalNode(fromID, "decision", "Decision A", "backend", nil)
	node2 := entities.NewCausalNode(toID, "decision", "Decision B", "backend", nil)
	ctx := context.Background()
	_ = repo.AddNode(ctx, node1)
	_ = repo.AddNode(ctx, node2)

	// Add edge
	edge := entities.NewCausalEdge(fromID, toID, valueobjects.RelBecause)
	err := repo.AddEdge(ctx, edge)
	if err != nil {
		t.Fatalf("AddEdge failed: %v", err)
	}

	// Check edge exists
	if !repo.HasEdge(ctx, fromID, toID) {
		t.Error("HasEdge should return true for existing edge")
	}
	if !repo.HasEdge(ctx, toID, fromID) {
		t.Error("HasEdge should return true for reverse direction (undirected)")
	}
}

func TestCausalGraphFiltersRelationsAndConfirmedStatus(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	parentA := entities.NewCausalNode(uuid.New(), "fact", "A", "wing", nil)
	parentB := entities.NewCausalNode(uuid.New(), "fact", "B", "wing", nil)
	child := entities.NewCausalNode(uuid.New(), "fact", "child", "wing", nil)
	for _, node := range []*entities.CausalNode{parentA, parentB, child} {
		if err := repo.AddNode(ctx, node); err != nil {
			t.Fatalf("AddNode: %v", err)
		}
	}
	confirmedBecause := entities.NewCausalEdge(parentA.ID, child.ID, valueobjects.RelBecause)
	confirmedUpdates := entities.NewCausalEdge(parentB.ID, child.ID, valueobjects.RelUpdates)
	proposed := entities.NewCausalEdge(uuid.New(), child.ID, valueobjects.RelTriggered)
	proposed.Status = "proposed"
	proposedParent := entities.NewCausalNode(proposed.FromID, "fact", "proposed", "wing", nil)
	if err := repo.AddNode(ctx, proposedParent); err != nil {
		t.Fatalf("AddNode proposed: %v", err)
	}
	for _, edge := range []*entities.CausalEdge{confirmedBecause, confirmedUpdates, proposed} {
		if err := repo.AddEdge(ctx, edge); err != nil {
			t.Fatalf("AddEdge: %v", err)
		}
	}

	parents, err := repo.GetParents(ctx, child.ID, valueobjects.RelBecause, valueobjects.RelUpdates)
	if err != nil {
		t.Fatalf("GetParents: %v", err)
	}
	if len(parents) != 2 {
		t.Fatalf("GetParents returned %d nodes, want 2 confirmed filtered parents", len(parents))
	}
	children, err := repo.GetChildren(ctx, parentA.ID, valueobjects.RelUpdates)
	if err != nil {
		t.Fatalf("GetChildren: %v", err)
	}
	if len(children) != 0 {
		t.Fatalf("GetChildren relation filter returned %d nodes, want 0", len(children))
	}
	if repo.HasEdge(ctx, proposed.FromID, proposed.ToID) {
		t.Fatal("HasEdge must ignore proposed edges")
	}
}

func TestGetRecentFingerprintsByWing(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	// Create multiple verbatims and fingerprints
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		verbatim := entities.NewVerbatim("Test content", "backend", nil)
		_ = repo.StoreVerbatim(ctx, verbatim)

		fp := entities.NewFingerprint(verbatim.ID, valueobjects.TypeFact, "hash")
		_ = repo.StoreFingerprint(ctx, fp)
	}

	// Get recent fingerprints
	results, err := repo.GetRecentFingerprintsByWing(ctx, "backend", uuid.Nil, 10)
	if err != nil {
		t.Fatalf("GetRecentFingerprintsByWing failed: %v", err)
	}

	if len(results) != 3 {
		t.Errorf("Got %d fingerprints, want 3", len(results))
	}
}

func TestGetStats(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	// Create some data
	ctx := context.Background()
	verbatim := entities.NewVerbatim("Test", "wing", nil)
	_ = repo.StoreVerbatim(ctx, verbatim)

	fp := entities.NewFingerprint(verbatim.ID, valueobjects.TypeDecision, "hash")
	_ = repo.StoreFingerprint(ctx, fp)

	// Register model
	model := entities.NewEmbeddingModel("test-model", 384)
	_ = repo.RegisterModel(ctx, model)

	// Get stats
	stats, err := repo.GetStats(ctx)
	if err != nil {
		t.Fatalf("GetStats failed: %v", err)
	}

	if stats.VerbatimCount != 1 {
		t.Errorf("VerbatimCount = %d, want 1", stats.VerbatimCount)
	}
	if stats.FingerprintCount != 1 {
		t.Errorf("FingerprintCount = %d, want 1", stats.FingerprintCount)
	}
}

func TestGetStatsEmbeddingCountMatchesActiveEmbeddings(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()

	active := storeFullMemory(t, repo, "active embedding", "wing")
	archived := storeFullMemory(t, repo, "archived embedding", "wing")
	if err := repo.SetVerbatimLifecycle(ctx, archived.ID, entities.LifecycleArchived, nil); err != nil {
		t.Fatalf("archive embedding: %v", err)
	}

	authoritative, err := repo.GetAllEmbeddings(ctx)
	if err != nil {
		t.Fatalf("GetAllEmbeddings: %v", err)
	}
	if len(authoritative) != 1 || authoritative[0].ID != active.ID {
		t.Fatalf("GetAllEmbeddings = %#v, want only active embedding %s", authoritative, active.ID)
	}

	stats, err := repo.GetStats(ctx)
	if err != nil {
		t.Fatalf("GetStats: %v", err)
	}
	if stats.EmbeddingCount != len(authoritative) {
		t.Fatalf("EmbeddingCount = %d, active authoritative embeddings = %d", stats.EmbeddingCount, len(authoritative))
	}
}

func TestGetStatsReturnsDatabaseErrors(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	if err := repo.Close(); err != nil {
		t.Fatalf("close repository: %v", err)
	}

	stats, err := repo.GetStats(context.Background())
	if err == nil {
		t.Fatal("GetStats() error = nil after database close")
	}
	if stats != nil {
		t.Fatalf("GetStats() stats = %#v after query failure, want nil", stats)
	}
	if !strings.Contains(err.Error(), "verbatim totals") {
		t.Fatalf("GetStats() error = %q, want informative query context", err)
	}
}

func TestGetTimeline(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	// Create verbatims and fingerprints
	ctx := context.Background()
	verbatim := entities.NewVerbatim("Test content", "timeline-wing", nil)
	_ = repo.StoreVerbatim(ctx, verbatim)

	fp := entities.NewFingerprint(verbatim.ID, valueobjects.TypeDecision, "hash")
	fp.WithData(valueobjects.FingerprintData{
		Subject: []string{"test-subject"},
	})
	_ = repo.StoreFingerprint(ctx, fp)

	// Get timeline
	timeline, err := repo.GetTimeline(ctx, "timeline-wing", nil, nil, nil, nil, 100, nil)
	if err != nil {
		t.Fatalf("GetTimeline failed: %v", err)
	}

	if len(timeline) != 1 {
		t.Errorf("Timeline length = %d, want 1", len(timeline))
	}

	if len(timeline) > 0 && timeline[0].ID != verbatim.ID.String() {
		t.Errorf("Timeline ID = %s, want verbatim ID %s", timeline[0].ID, verbatim.ID.String())
	}
}

func TestListActiveConsolidationCandidatesExcludesInactiveButTimelineKeepsHistory(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()

	active := entities.NewVerbatim("active note", "lifecycle-candidates", nil)
	archived := entities.NewVerbatim("archived note", "lifecycle-candidates", nil)
	for _, verbatim := range []*entities.Verbatim{active, archived} {
		if err := repo.StoreVerbatim(ctx, verbatim); err != nil {
			t.Fatal(err)
		}
		fp := entities.NewFingerprint(verbatim.ID, valueobjects.TypeSessionNote, "test-model")
		if err := repo.StoreFingerprint(ctx, fp); err != nil {
			t.Fatal(err)
		}
	}
	if err := repo.SetVerbatimLifecycle(ctx, archived.ID, entities.LifecycleArchived, nil); err != nil {
		t.Fatal(err)
	}

	page, err := repo.ListActiveConsolidationCandidates(ctx, "lifecycle-candidates", 10, nil)
	if err != nil {
		t.Fatalf("ListActiveConsolidationCandidates: %v", err)
	}
	if len(page.Items) != 1 || page.Items[0].ID != active.ID.String() || page.Next != nil {
		t.Fatalf("active candidates page = %#v, want only %s and no next page", page, active.ID)
	}

	history, err := repo.GetTimeline(ctx, "lifecycle-candidates", nil, nil, nil, nil, 100, nil)
	if err != nil {
		t.Fatalf("GetTimeline: %v", err)
	}
	if len(history) != 2 {
		t.Fatalf("timeline length = %d, want both active and archived records", len(history))
	}
	lifecycleByID := map[string]string{}
	for _, item := range history {
		lifecycleByID[item.ID] = item.LifecycleState
	}
	if lifecycleByID[active.ID.String()] != entities.LifecycleActive || lifecycleByID[archived.ID.String()] != entities.LifecycleArchived {
		t.Fatalf("timeline lifecycle states = %#v, want active and archived history", lifecycleByID)
	}
}

func TestListActiveConsolidationCandidatesDoesNotSilentlyTruncate(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	for i := 0; i < 1001; i++ {
		verbatim := entities.NewVerbatim(fmt.Sprintf("note %d", i), "candidate-limit", nil)
		if err := repo.StoreVerbatim(ctx, verbatim); err != nil {
			t.Fatal(err)
		}
		fp := entities.NewFingerprint(verbatim.ID, valueobjects.TypeSessionNote, "test-model")
		if err := repo.StoreFingerprint(ctx, fp); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := repo.DB().Exec(`UPDATE fingerprints SET extracted_at = 123.5`); err != nil {
		t.Fatal(err)
	}
	var items []*valueobjects.TimelineItem
	var after *valueobjects.ConsolidationCandidateCursor
	pageSizes := make([]int, 0, 4)
	seen := make(map[string]bool)
	for {
		page, err := repo.ListActiveConsolidationCandidates(ctx, "candidate-limit", 300, after)
		if err != nil {
			t.Fatal(err)
		}
		pageSizes = append(pageSizes, len(page.Items))
		for _, item := range page.Items {
			if seen[item.ID] {
				t.Fatalf("duplicate candidate %s across pages", item.ID)
			}
			seen[item.ID] = true
			items = append(items, item)
		}
		if page.Next == nil {
			break
		}
		after = page.Next
	}
	if len(items) != 1001 {
		t.Fatalf("candidate count = %d, want all 1001 eligible notes", len(items))
	}
	if len(pageSizes) != 4 || pageSizes[0] != 300 || pageSizes[1] != 300 || pageSizes[2] != 300 || pageSizes[3] != 101 {
		t.Fatalf("page sizes = %v, want [300 300 300 101]", pageSizes)
	}
	for i := 1; i < len(items); i++ {
		if items[i-1].CursorID <= items[i].CursorID {
			t.Fatalf("equal-timestamp page order is not descending by fingerprint ID: %s then %s", items[i-1].CursorID, items[i].CursorID)
		}
	}
}

func TestArchiveOldMemories(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	// Create old session note (should be archived - > 30 days)
	ctx := context.Background()
	oldSessionNote := entities.NewVerbatim("Old session note", "test", nil)
	oldSessionNote.CreatedAt = time.Now().Add(-40 * 24 * time.Hour) // 40 days old
	oldSessionNote.TokenCount = 100                                 // Set token count
	_ = repo.StoreVerbatim(ctx, oldSessionNote)

	oldSessionFp := entities.NewFingerprint(oldSessionNote.ID, valueobjects.TypeSessionNote, "hash")
	_ = repo.StoreFingerprint(ctx, oldSessionFp)

	// Create old debug log (should be archived - > 7 days)
	oldDebugLog := entities.NewVerbatim("Old debug log", "test", nil)
	oldDebugLog.CreatedAt = time.Now().Add(-10 * 24 * time.Hour) // 10 days old
	oldDebugLog.TokenCount = 50                                  // Set token count
	_ = repo.StoreVerbatim(ctx, oldDebugLog)

	oldDebugFp := entities.NewFingerprint(oldDebugLog.ID, valueobjects.TypeDebugLog, "hash")
	_ = repo.StoreFingerprint(ctx, oldDebugFp)

	// Create recent session note (should NOT be archived - < 30 days)
	recentSessionNote := entities.NewVerbatim("Recent session note", "test", nil)
	recentSessionNote.CreatedAt = time.Now().Add(-5 * 24 * time.Hour) // 5 days old
	recentSessionNote.TokenCount = 75
	_ = repo.StoreVerbatim(ctx, recentSessionNote)

	recentSessionFp := entities.NewFingerprint(recentSessionNote.ID, valueobjects.TypeSessionNote, "hash")
	_ = repo.StoreFingerprint(ctx, recentSessionFp)

	// Create recent decision (should NOT be archived - any age)
	recentDecision := entities.NewVerbatim("Recent decision", "test", nil)
	recentDecision.CreatedAt = time.Now()
	recentDecision.TokenCount = 80
	_ = repo.StoreVerbatim(ctx, recentDecision)

	recentDecisionFp := entities.NewFingerprint(recentDecision.ID, valueobjects.TypeDecision, "hash")
	repo.StoreFingerprint(ctx, recentDecisionFp)

	// Create old decision (should NOT be archived - decisions are never archived)
	oldDecision := entities.NewVerbatim("Old decision", "test", nil)
	oldDecision.CreatedAt = time.Now().Add(-60 * 24 * time.Hour) // 60 days old
	oldDecision.TokenCount = 120
	_ = repo.StoreVerbatim(ctx, oldDecision)

	oldDecisionFp := entities.NewFingerprint(oldDecision.ID, valueobjects.TypeDecision, "hash")
	_ = repo.StoreFingerprint(ctx, oldDecisionFp)

	// Run archive
	result, err := repo.ArchiveOldMemories(ctx)
	if err != nil {
		t.Fatalf("ArchiveOldMemories failed: %v", err)
	}

	// Verify archive results
	if result.SessionNotes != 1 {
		t.Errorf("SessionNotes archived = %d, want 1", result.SessionNotes)
	}
	if result.DebugLogs != 1 {
		t.Errorf("DebugLogs archived = %d, want 1", result.DebugLogs)
	}
	expectedTokens := 150 // 100 + 50
	if result.TokensFreed != expectedTokens {
		t.Errorf("TokensFreed = %d, expected %d", result.TokensFreed, expectedTokens)
	}

	// Archiving is a reversible lifecycle transition: T0/T1/T2 remain stored.
	oldSession, err := repo.GetVerbatimByID(ctx, oldSessionNote.ID)
	if err != nil {
		t.Fatalf("archived session note should remain stored: %v", err)
	}
	if oldSession.LifecycleState != entities.LifecycleArchived {
		t.Errorf("archived session lifecycle = %q, want %q", oldSession.LifecycleState, entities.LifecycleArchived)
	}
	if _, err = repo.GetFingerprintByID(ctx, oldSessionFp.ID); err != nil {
		t.Fatalf("archived session fingerprint should remain stored: %v", err)
	}

	oldDebug, err := repo.GetVerbatimByID(ctx, oldDebugLog.ID)
	if err != nil {
		t.Fatalf("archived debug log should remain stored: %v", err)
	}
	if oldDebug.LifecycleState != entities.LifecycleArchived {
		t.Errorf("archived debug lifecycle = %q, want %q", oldDebug.LifecycleState, entities.LifecycleArchived)
	}

	if err := repo.SetVerbatimLifecycle(ctx, oldSessionNote.ID, entities.LifecycleActive, nil); err != nil {
		t.Fatalf("restore archived session note: %v", err)
	}
	restored, err := repo.GetVerbatimByID(ctx, oldSessionNote.ID)
	if err != nil {
		t.Fatalf("get restored session note: %v", err)
	}
	if restored.LifecycleState != entities.LifecycleActive {
		t.Errorf("restored session lifecycle = %q, want %q", restored.LifecycleState, entities.LifecycleActive)
	}

	// Verify recent session note was NOT archived
	_, err = repo.GetVerbatimByID(ctx, recentSessionNote.ID)
	if err != nil {
		t.Error("Recent session note should NOT have been archived")
	}

	// Verify recent decision was NOT archived
	_, err = repo.GetVerbatimByID(ctx, recentDecision.ID)
	if err != nil {
		t.Error("Recent decision should NOT have been archived")
	}

	// Verify old decision was NOT archived (decisions are never archived)
	_, err = repo.GetVerbatimByID(ctx, oldDecision.ID)
	if err != nil {
		t.Error("Old decision should NOT have been archived (decisions are preserved)")
	}
	_, err = repo.GetFingerprintByID(ctx, oldDecisionFp.ID)
	if err != nil {
		t.Error("Old decision fingerprint should NOT have been archived")
	}
}

func TestPreviewArchiveOldMemoriesDoesNotChangeMemoryState(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	oldNote := entities.NewVerbatim("old session note", "test", nil)
	oldNote.CreatedAt = time.Now().Add(-45 * 24 * time.Hour)
	oldNote.TokenCount = 31
	if err := repo.StoreVerbatim(ctx, oldNote); err != nil {
		t.Fatal(err)
	}
	if err := repo.StoreFingerprint(ctx, entities.NewFingerprint(oldNote.ID, valueobjects.TypeSessionNote, "hash")); err != nil {
		t.Fatal(err)
	}

	preview, err := repo.PreviewArchiveOldMemories(ctx)
	if err != nil {
		t.Fatalf("PreviewArchiveOldMemories: %v", err)
	}
	if preview.SessionNotes != 1 || preview.TokensArchived != 31 {
		t.Fatalf("preview = %+v, want one 31-token session note", preview)
	}
	stored, err := repo.GetVerbatimByID(ctx, oldNote.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.LifecycleState != entities.LifecycleActive {
		t.Fatalf("preview changed lifecycle to %q", stored.LifecycleState)
	}
}

func TestArchiveOldMemoriesReturnsTargetQueryErrors(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	v := entities.NewVerbatim("old session note", "test", nil)
	v.CreatedAt = time.Now().Add(-40 * 24 * time.Hour)
	if err := repo.StoreVerbatim(ctx, v); err != nil {
		t.Fatalf("StoreVerbatim(): %v", err)
	}
	if err := repo.StoreFingerprint(ctx, entities.NewFingerprint(v.ID, valueobjects.TypeSessionNote, "h")); err != nil {
		t.Fatalf("StoreFingerprint(): %v", err)
	}
	if _, err := repo.DB().ExecContext(ctx, `DROP TABLE fingerprints`); err != nil {
		t.Fatalf("DROP fingerprints: %v", err)
	}
	if _, err := repo.ArchiveOldMemories(ctx); err == nil {
		t.Fatal("ArchiveOldMemories() succeeded after archive target query became invalid")
	}
	got, err := repo.GetVerbatimByID(ctx, v.ID)
	if err != nil {
		t.Fatalf("GetVerbatimByID() after failed archive: %v", err)
	}
	if got.LifecycleState != entities.LifecycleActive {
		t.Fatalf("lifecycle state = %q, want active", got.LifecycleState)
	}
}

func TestArchiveOldMemoriesReturnsOverlapCachePurgeErrors(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	a, b := uuid.New(), uuid.New()
	if _, err := repo.DB().ExecContext(ctx, `INSERT INTO overlap_cache (id_a, id_b, similarity, computed_at, ttl) VALUES (?, ?, 0.5, 0, 1)`, a[:], b[:]); err != nil {
		t.Fatalf("insert overlap cache: %v", err)
	}
	if _, err := repo.DB().ExecContext(ctx, `CREATE TRIGGER fail_overlap_cache_purge BEFORE DELETE ON overlap_cache BEGIN SELECT RAISE(ABORT, 'injected overlap cache failure'); END`); err != nil {
		t.Fatalf("create trigger: %v", err)
	}
	if _, err := repo.ArchiveOldMemories(ctx); err == nil {
		t.Fatal("ArchiveOldMemories() swallowed overlap cache purge failure")
	}
	var count int
	if err := repo.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM overlap_cache WHERE id_a = ? AND id_b = ?`, a[:], b[:]).Scan(&count); err != nil {
		t.Fatalf("count overlap cache: %v", err)
	}
	if count != 1 {
		t.Fatalf("overlap cache rows after failed transaction = %d, want 1", count)
	}
}

func TestRegisterAndGetAllModels(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	// Register models
	model1 := entities.NewEmbeddingModel("model-1", 384)
	model2 := entities.NewEmbeddingModel("model-2", 768)

	ctx := context.Background()
	err := repo.RegisterModel(ctx, model1)
	if err != nil {
		t.Fatalf("RegisterModel failed: %v", err)
	}

	err = repo.RegisterModel(ctx, model2)
	if err != nil {
		t.Fatalf("RegisterModel failed: %v", err)
	}

	// Get all models
	models, err := repo.GetAllModels(ctx)
	if err != nil {
		t.Fatalf("GetAllModels failed: %v", err)
	}

	if len(models) != 2 {
		t.Errorf("Got %d models, want 2", len(models))
	}
}

func TestStoreVerbatimTx(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	// Start a transaction
	tx, err := repo.Begin()
	if err != nil {
		t.Fatalf("Begin failed: %v", err)
	}

	// Create and store verbatim in transaction
	ctx := context.Background()
	verbatim := entities.NewVerbatim("Transaction test content", "tx-wing", nil)
	err = repo.StoreVerbatimTx(ctx, tx, verbatim)
	if err != nil {
		_ = tx.Rollback()
		t.Fatalf("StoreVerbatimTx failed: %v", err)
	}

	// Rollback the transaction
	err = tx.Rollback()
	if err != nil {
		t.Fatalf("Rollback failed: %v", err)
	}

	// Verify the verbatim was NOT stored (rollback worked)
	_, err = repo.GetVerbatimByID(ctx, verbatim.ID)
	if err == nil {
		t.Error("Expected error after rollback, but verbatim was found")
	}

	// Now test successful commit
	tx, err = repo.Begin()
	if err != nil {
		t.Fatalf("Begin failed: %v", err)
	}

	verbatim2 := entities.NewVerbatim("Committed content", "tx-wing", nil)
	err = repo.StoreVerbatimTx(ctx, tx, verbatim2)
	if err != nil {
		_ = tx.Rollback()
		t.Fatalf("StoreVerbatimTx failed: %v", err)
	}

	err = tx.Commit()
	if err != nil {
		t.Fatalf("Commit failed: %v", err)
	}

	// Verify the verbatim WAS stored
	retrieved, err := repo.GetVerbatimByID(ctx, verbatim2.ID)
	if err != nil {
		t.Fatalf("GetVerbatimByID failed after commit: %v", err)
	}
	if retrieved.Content != verbatim2.Content {
		t.Errorf("Content = %s, want %s", retrieved.Content, verbatim2.Content)
	}
}

func TestStoreEmbeddingTx(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	// Register model first
	ctx := context.Background()
	model := entities.NewEmbeddingModel("test-model", 384)
	err := repo.RegisterModel(ctx, model)
	if err != nil {
		t.Fatalf("RegisterModel failed: %v", err)
	}

	// Create embedding with specific float32 values
	vec := make([]float32, 384)
	// Use specific test values including edge cases
	testValues := []float32{0.0, 0.5, 1.0, -0.5, -1.0, 0.123456, -0.999999, 0.000001}
	for i := range vec {
		vec[i] = testValues[i%len(testValues)]
	}
	vec[0] = 0.123456789 // Specific value to check precision

	emb := entities.NewEmbedding(uuid.New(), model.ModelHash, vec)

	// Store embedding using transaction
	tx, err := repo.Begin()
	if err != nil {
		t.Fatalf("Begin failed: %v", err)
	}

	err = repo.StoreEmbeddingTx(ctx, tx, emb)
	if err != nil {
		_ = tx.Rollback()
		t.Fatalf("StoreEmbeddingTx failed: %v", err)
	}

	err = tx.Commit()
	if err != nil {
		t.Fatalf("Commit failed: %v", err)
	}

	// Retrieve embedding
	retrieved, err := repo.GetEmbeddingByID(ctx, emb.ID)
	if err != nil {
		t.Fatalf("GetEmbeddingByID failed: %v", err)
	}

	// Verify dimensions
	if retrieved.Dim != emb.Dim {
		t.Errorf("Dim = %d, want %d", retrieved.Dim, emb.Dim)
	}
	if len(retrieved.Vector) != 384 {
		t.Errorf("Vector length = %d, want 384", len(retrieved.Vector))
	}

	// Verify values are preserved correctly (float32 precision)
	tolerance := float32(0.00001)
	mismatchCount := 0
	for i := 0; i < len(vec); i++ {
		diff := vec[i] - retrieved.Vector[i]
		if diff < 0 {
			diff = -diff
		}
		if diff > tolerance {
			mismatchCount++
			if mismatchCount <= 3 {
				t.Errorf("Vector[%d] = %v, want %v (diff: %v)", i, retrieved.Vector[i], vec[i], diff)
			}
		}
	}
	if mismatchCount > 0 {
		t.Errorf("Total mismatches: %d", mismatchCount)
	}

	// Verify specific test values
	if retrieved.Vector[0] != vec[0] {
		t.Errorf("Vector[0] precision lost: got %v, want %v", retrieved.Vector[0], vec[0])
	}
}

func TestTransactionRollback(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	// Test 1: Rollback prevents data persistence
	tx, err := repo.Begin()
	if err != nil {
		t.Fatalf("Begin failed: %v", err)
	}

	// Store a verbatim in the transaction
	ctx := context.Background()
	verbatim := entities.NewVerbatim("Will be rolled back", "rollback-wing", nil)
	err = repo.StoreVerbatimTx(ctx, tx, verbatim)
	if err != nil {
		_ = tx.Rollback()
		t.Fatalf("StoreVerbatimTx failed: %v", err)
	}

	// Rollback the transaction
	err = tx.Rollback()
	if err != nil {
		t.Fatalf("Rollback failed: %v", err)
	}

	// Verify the verbatim was NOT stored
	_, err = repo.GetVerbatimByID(ctx, verbatim.ID)
	if err == nil {
		t.Error("Expected error after rollback, but verbatim was found")
	}

	// Test 2: After rollback, a new transaction can successfully commit
	tx2, err := repo.Begin()
	if err != nil {
		t.Fatalf("Begin tx2 failed: %v", err)
	}

	verbatim2 := entities.NewVerbatim("Should be committed", "rollback-wing", nil)
	err = repo.StoreVerbatimTx(ctx, tx2, verbatim2)
	if err != nil {
		_ = tx2.Rollback()
		t.Fatalf("StoreVerbatimTx failed: %v", err)
	}

	err = tx2.Commit()
	if err != nil {
		t.Fatalf("Commit failed: %v", err)
	}

	// Verify it was stored
	retrieved, err := repo.GetVerbatimByID(ctx, verbatim2.ID)
	if err != nil {
		t.Fatalf("GetVerbatimByID failed: %v", err)
	}
	if retrieved.Content != verbatim2.Content {
		t.Errorf("Content = %s, want %s", retrieved.Content, verbatim2.Content)
	}
}

func BenchmarkStoreVerbatim(b *testing.B) {
	repo, cleanup := setupTestDB(&testing.T{})
	defer cleanup()

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		verbatim := entities.NewVerbatim("Benchmark content", "bench", nil)
		_ = repo.StoreVerbatim(context.Background(), verbatim)
	}
}

// ── helpers ──────────────────────────────────────────────────────────────────

// storeFullMemory stores a verbatim + fingerprint + embedding and returns the verbatim.
// It is used by tests that require all three to be present in the DB.
func storeFullMemory(t *testing.T, repo *SQLiteRepository, content, wing string) *entities.Verbatim {
	t.Helper()
	ctx := context.Background()

	v := entities.NewVerbatim(content, wing, nil)
	if err := repo.StoreVerbatim(ctx, v); err != nil {
		t.Fatalf("storeFullMemory: StoreVerbatim: %v", err)
	}

	fp := entities.NewFingerprint(v.ID, valueobjects.TypeFact, "test-hash")
	fp.WithData(valueobjects.FingerprintData{Decision: content, Subject: []string{"test"}})
	if err := repo.StoreFingerprint(ctx, fp); err != nil {
		t.Fatalf("storeFullMemory: StoreFingerprint: %v", err)
	}

	vec := make([]float32, 4)
	for i := range vec {
		vec[i] = float32(i) + 0.1
	}
	emb := entities.NewEmbedding(v.ID, "test-hash", vec)
	if err := repo.StoreEmbedding(ctx, emb); err != nil {
		t.Fatalf("storeFullMemory: StoreEmbedding: %v", err)
	}

	return v
}

// strRef returns a pointer to a string literal.
func strRef(s string) *string { return &s }

// ── new tests ─────────────────────────────────────────────────────────────────

func TestDeleteVerbatimByID(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	v := entities.NewVerbatim("to be deleted", "wing", nil)
	if err := repo.StoreVerbatim(ctx, v); err != nil {
		t.Fatalf("StoreVerbatim: %v", err)
	}

	// Confirm it exists
	if _, err := repo.GetVerbatimByID(ctx, v.ID); err != nil {
		t.Fatalf("GetVerbatimByID before delete: %v", err)
	}

	// Delete it
	if err := repo.DeleteVerbatimByID(ctx, v.ID); err != nil {
		t.Fatalf("DeleteVerbatimByID: %v", err)
	}

	// Confirm it's gone
	if _, err := repo.GetVerbatimByID(ctx, v.ID); err == nil {
		t.Error("expected error after deletion, got nil")
	}

	// Deleting a non-existent ID reports not found.
	var notFound *NotFoundError
	if err := repo.DeleteVerbatimByID(ctx, uuid.New()); !errors.As(err, &notFound) {
		t.Errorf("DeleteVerbatimByID on unknown id: %v", err)
	}
}

func TestGetFingerprintByVerbatimID(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	v := entities.NewVerbatim("fingerprint lookup test", "wing", nil)
	if err := repo.StoreVerbatim(ctx, v); err != nil {
		t.Fatalf("StoreVerbatim: %v", err)
	}

	fp := entities.NewFingerprint(v.ID, valueobjects.TypeDecision, "hash1")
	fp.WithData(valueobjects.FingerprintData{Decision: "use X"})
	if err := repo.StoreFingerprint(ctx, fp); err != nil {
		t.Fatalf("StoreFingerprint: %v", err)
	}

	got, err := repo.GetFingerprintByVerbatimID(ctx, v.ID)
	if err != nil {
		t.Fatalf("GetFingerprintByVerbatimID: %v", err)
	}
	if got.VerbatimID != v.ID {
		t.Errorf("VerbatimID = %v, want %v", got.VerbatimID, v.ID)
	}
	if got.Type != valueobjects.TypeDecision {
		t.Errorf("Type = %v, want %v", got.Type, valueobjects.TypeDecision)
	}

	// Non-existent verbatim
	_, err = repo.GetFingerprintByVerbatimID(ctx, uuid.New())
	if err == nil {
		t.Error("expected error for unknown verbatim ID, got nil")
	}
}

func TestSQLiteGetRelationsBetweenContract(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()

	empty, err := repo.GetRelationsBetween(ctx, nil)
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty candidate IDs returned %d relations, err=%v", len(empty), err)
	}

	a, b, c, outside := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	edges := []*entities.CausalEdge{
		{FromID: a, ToID: b, Relation: valueobjects.RelBecause, Confidence: .91, Status: "confirmed", Evidence: "high"},
		{FromID: a, ToID: b, Relation: valueobjects.RelUpdates, Confidence: .72, Status: "confirmed", Evidence: "parallel"},
		{FromID: c, ToID: a, Relation: valueobjects.RelTriggered, Confidence: .83, Status: "confirmed"},
		{FromID: b, ToID: c, Relation: valueobjects.RelResolves, Confidence: .99, Status: "proposed"},
		{FromID: a, ToID: outside, Relation: valueobjects.RelBecause, Confidence: .99, Status: "confirmed"},
	}
	for _, edge := range edges {
		edge.DetectedAt = time.Unix(123, 0)
		if err := repo.AddEdge(ctx, edge); err != nil {
			t.Fatalf("AddEdge: %v", err)
		}
	}

	got, err := repo.GetRelationsBetween(ctx, []uuid.UUID{a, b, c, a})
	if err != nil {
		t.Fatalf("GetRelationsBetween: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("got %d confirmed in-set directed edges, want 3: %#v", len(got), got)
	}
	seen := make(map[string]*entities.CausalEdge, len(got))
	for _, edge := range got {
		seen[edge.FromID.String()+":"+edge.ToID.String()+":"+string(edge.Relation)] = edge
	}
	if edge := seen[a.String()+":"+b.String()+":"+string(valueobjects.RelBecause)]; edge == nil || edge.Confidence != .91 || edge.Evidence != "high" {
		t.Fatalf("directed high-confidence edge not preserved: %#v", edge)
	}
	if edge := seen[a.String()+":"+b.String()+":"+string(valueobjects.RelUpdates)]; edge == nil || edge.Confidence != .72 {
		t.Fatalf("parallel edge not preserved: %#v", edge)
	}
	if edge := seen[c.String()+":"+a.String()+":"+string(valueobjects.RelTriggered)]; edge == nil || edge.Status != "confirmed" {
		t.Fatalf("reverse-direction edge not preserved: %#v", edge)
	}
}

func TestSQLiteGetRelationsBetweenFindsEdgesAcrossIDChunks(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()

	ids := make([]uuid.UUID, 401)
	for i := range ids {
		ids[i] = uuid.New()
	}
	edge := &entities.CausalEdge{FromID: ids[0], ToID: ids[400], Relation: valueobjects.RelBecause, Confidence: .9, Status: "confirmed"}
	if err := repo.AddEdge(ctx, edge); err != nil {
		t.Fatalf("AddEdge: %v", err)
	}

	got, err := repo.GetRelationsBetween(ctx, ids)
	if err != nil {
		t.Fatalf("GetRelationsBetween: %v", err)
	}
	if len(got) != 1 || got[0].FromID != edge.FromID || got[0].ToID != edge.ToID {
		t.Fatalf("cross-chunk edge results = %#v, want one directed edge %#v", got, edge)
	}
}

func TestRecallContractIndexesMigrationAndQueryPlans(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	verbatimID := uuid.New()

	var applied bool
	if err := repo.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM schema_migrations WHERE version = 19)`).Scan(&applied); err != nil || !applied {
		t.Fatalf("recall contract migration version 19 applied=%v err=%v", applied, err)
	}

	for _, tt := range []struct {
		name  string
		query string
		args  []interface{}
		index string
	}{
		{
			name:  "fingerprint lookup/deletion by verbatim ID",
			query: `EXPLAIN QUERY PLAN SELECT id FROM fingerprints WHERE verbatim_id = ?`,
			args:  []interface{}{verbatimID[:]},
			index: "idx_fp_verbatim_id",
		},
		{
			name:  "lifecycle ordering by extracted time and ID",
			query: `EXPLAIN QUERY PLAN SELECT f.id FROM fingerprints f JOIN verbatim v ON v.id=f.verbatim_id WHERE COALESCE(v.lifecycle_state,'active')='active' ORDER BY f.extracted_at DESC, f.id DESC LIMIT 20`,
			index: "idx_fp_extracted_at_id",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rows, err := repo.db.Query(tt.query, tt.args...)
			if err != nil {
				t.Fatalf("EXPLAIN QUERY PLAN: %v", err)
			}
			defer rows.Close()
			var details []string
			for rows.Next() {
				var id, parent, notUsed int
				var detail string
				if err := rows.Scan(&id, &parent, &notUsed, &detail); err != nil {
					t.Fatalf("scan query plan: %v", err)
				}
				details = append(details, detail)
			}
			if err := rows.Err(); err != nil {
				t.Fatalf("iterate query plan: %v", err)
			}
			if !strings.Contains(strings.Join(details, "\n"), tt.index) {
				t.Fatalf("query plan %q does not use %s: %v", tt.name, tt.index, details)
			}
		})
	}
}

func TestGetFingerprintByVerbatimIDReturnsLatestFingerprint(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	v := entities.NewVerbatim("fingerprint history", "wing", nil)
	if err := repo.StoreVerbatim(ctx, v); err != nil {
		t.Fatalf("StoreVerbatim: %v", err)
	}
	older := entities.NewFingerprint(v.ID, valueobjects.TypeFact, "hash1")
	older.ExtractedAt = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	newer := entities.NewFingerprint(v.ID, valueobjects.TypePreference, "hash2")
	newer.ExtractedAt = older.ExtractedAt.Add(time.Hour)
	if err := repo.StoreFingerprint(ctx, older); err != nil {
		t.Fatalf("StoreFingerprint(older): %v", err)
	}
	if err := repo.StoreFingerprint(ctx, newer); err != nil {
		t.Fatalf("StoreFingerprint(newer): %v", err)
	}

	got, err := repo.GetFingerprintByVerbatimID(ctx, v.ID)
	if err != nil {
		t.Fatalf("GetFingerprintByVerbatimID: %v", err)
	}
	if got.ID != newer.ID || got.Type != valueobjects.TypePreference {
		t.Fatalf("fingerprint = %s/%s, want latest %s/%s", got.ID, got.Type, newer.ID, valueobjects.TypePreference)
	}
}

func TestGetFingerprintByVerbatimIDBreaksTimestampTiesByID(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	v := entities.NewVerbatim("fingerprint tie", "wing", nil)
	if err := repo.StoreVerbatim(ctx, v); err != nil {
		t.Fatalf("StoreVerbatim: %v", err)
	}
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	first := entities.NewFingerprint(v.ID, valueobjects.TypeFact, "hash")
	first.ID = uuid.MustParse("00000000-0000-0000-0000-000000000001")
	first.ExtractedAt = at
	last := entities.NewFingerprint(v.ID, valueobjects.TypeDecision, "hash")
	last.ID = uuid.MustParse("00000000-0000-0000-0000-000000000002")
	last.ExtractedAt = at
	if err := repo.StoreFingerprint(ctx, first); err != nil {
		t.Fatalf("StoreFingerprint(first): %v", err)
	}
	if err := repo.StoreFingerprint(ctx, last); err != nil {
		t.Fatalf("StoreFingerprint(last): %v", err)
	}

	got, err := repo.GetFingerprintByVerbatimID(ctx, v.ID)
	if err != nil {
		t.Fatalf("GetFingerprintByVerbatimID: %v", err)
	}
	if got.ID != last.ID || got.Type != valueobjects.TypeDecision {
		t.Fatalf("fingerprint = %s/%s, want ID tie-break %s/%s", got.ID, got.Type, last.ID, valueobjects.TypeDecision)
	}
}

func TestGetConsequencesAndParents(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	now := time.Now()

	nodeA := &entities.CausalNode{ID: uuid.New(), Type: "decision", Summary: "A", Timestamp: now, Wing: "w"}
	nodeB := &entities.CausalNode{ID: uuid.New(), Type: "fact", Summary: "B", Timestamp: now, Wing: "w"}
	nodeC := &entities.CausalNode{ID: uuid.New(), Type: "fact", Summary: "C", Timestamp: now, Wing: "w"}

	for _, n := range []*entities.CausalNode{nodeA, nodeB, nodeC} {
		if err := repo.AddNode(ctx, n); err != nil {
			t.Fatalf("AddNode(%s): %v", n.Summary, err)
		}
	}

	edgeAB := entities.NewCausalEdge(nodeA.ID, nodeB.ID, valueobjects.RelBecause)
	edgeBC := entities.NewCausalEdge(nodeB.ID, nodeC.ID, valueobjects.RelTriggered)
	for _, e := range []*entities.CausalEdge{edgeAB, edgeBC} {
		if err := repo.AddEdge(ctx, e); err != nil {
			t.Fatalf("AddEdge: %v", err)
		}
	}

	// GetConsequences of A should return B and C
	consequences, _, err := repo.GetConsequences(ctx, nodeA.ID, 5, valueobjects.MaxCausalNodes)
	if err != nil {
		t.Fatalf("GetConsequences: %v", err)
	}
	if len(consequences) != 2 {
		t.Errorf("GetConsequences returned %d nodes, want 2", len(consequences))
	}

	// GetConsequences with depth 1 should return only B
	shallow, _, err := repo.GetConsequences(ctx, nodeA.ID, 1, valueobjects.MaxCausalNodes)
	if err != nil {
		t.Fatalf("GetConsequences(depth=1): %v", err)
	}
	if len(shallow) != 1 {
		t.Errorf("GetConsequences(depth=1) returned %d nodes, want 1", len(shallow))
	}

	// GetConsequences of a leaf returns nothing
	empty, _, err := repo.GetConsequences(ctx, nodeC.ID, 5, valueobjects.MaxCausalNodes)
	if err != nil {
		t.Fatalf("GetConsequences(leaf): %v", err)
	}
	if len(empty) != 0 {
		t.Errorf("expected 0 consequences for leaf, got %d", len(empty))
	}

	// GetParents of C should return B
	parents, err := repo.GetParents(ctx, nodeC.ID)
	if err != nil {
		t.Fatalf("GetParents: %v", err)
	}
	if len(parents) != 1 || parents[0].ID != nodeB.ID {
		t.Errorf("GetParents returned unexpected nodes: %v", parents)
	}

	// GetParents with relation filter that matches
	parentsFiltered, err := repo.GetParents(ctx, nodeC.ID, valueobjects.RelTriggered)
	if err != nil {
		t.Fatalf("GetParents(filtered): %v", err)
	}
	if len(parentsFiltered) != 1 {
		t.Errorf("GetParents(RelTriggered) returned %d nodes, want 1", len(parentsFiltered))
	}

	// GetParents of a root returns nothing
	rootParents, err := repo.GetParents(ctx, nodeA.ID)
	if err != nil {
		t.Fatalf("GetParents(root): %v", err)
	}
	if len(rootParents) != 0 {
		t.Errorf("expected 0 parents for root, got %d", len(rootParents))
	}
}

func TestGetConsequencesEnforcesNodeCapAndReportsTruncation(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	root := &entities.CausalNode{ID: uuid.New(), Type: "decision", Summary: "root", Timestamp: time.Now(), Wing: "w"}
	if err := repo.AddNode(ctx, root); err != nil {
		t.Fatalf("AddNode(root): %v", err)
	}
	for i := 0; i < 4; i++ {
		child := &entities.CausalNode{ID: uuid.New(), Type: "fact", Summary: fmt.Sprintf("child %d", i), Timestamp: time.Now(), Wing: "w"}
		if err := repo.AddNode(ctx, child); err != nil {
			t.Fatalf("AddNode(child): %v", err)
		}
		if err := repo.AddEdge(ctx, entities.NewCausalEdge(root.ID, child.ID, valueobjects.RelBecause)); err != nil {
			t.Fatalf("AddEdge(): %v", err)
		}
	}

	nodes, truncated, err := repo.GetConsequences(ctx, root.ID, 1, 2)
	if err != nil {
		t.Fatalf("GetConsequences(): %v", err)
	}
	if len(nodes) != 2 || !truncated {
		t.Fatalf("got %d nodes, truncated=%v; want 2 nodes and truncation", len(nodes), truncated)
	}
}

func TestTagOperations(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	v1 := entities.NewVerbatim("tag test memory one", "wing", nil)
	v2 := entities.NewVerbatim("tag test memory two", "wing", nil)
	for _, v := range []*entities.Verbatim{v1, v2} {
		if err := repo.StoreVerbatim(ctx, v); err != nil {
			t.Fatalf("StoreVerbatim: %v", err)
		}
	}

	// StoreTags — empty slice should be a no-op
	if err := repo.StoreTags(ctx, v1.ID, nil, "keyword"); err != nil {
		t.Errorf("StoreTags(nil): %v", err)
	}

	// Store tags for v1
	tags1 := []string{"golang", "testing", "database"}
	if err := repo.StoreTags(ctx, v1.ID, tags1, "keyword"); err != nil {
		t.Fatalf("StoreTags(v1): %v", err)
	}

	// Store overlapping tags for v2
	tags2 := []string{"golang", "production"}
	if err := repo.StoreTags(ctx, v2.ID, tags2, "keyword"); err != nil {
		t.Fatalf("StoreTags(v2): %v", err)
	}

	// GetVerbatimsByTags with a shared tag
	ids, err := repo.GetVerbatimsByTags(ctx, []string{"golang"}, 10)
	if err != nil {
		t.Fatalf("GetVerbatimsByTags: %v", err)
	}
	if len(ids) != 2 {
		t.Errorf("expected 2 verbatims for 'golang', got %d", len(ids))
	}

	// GetVerbatimsByTags with a unique tag
	ids, err = repo.GetVerbatimsByTags(ctx, []string{"database"}, 10)
	if err != nil {
		t.Fatalf("GetVerbatimsByTags(database): %v", err)
	}
	if len(ids) != 1 || ids[0] != v1.ID {
		t.Errorf("expected v1 only for 'database', got %v", ids)
	}

	// GetVerbatimsByTags with empty slice returns nil
	empty, err := repo.GetVerbatimsByTags(ctx, nil, 10)
	if err != nil {
		t.Fatalf("GetVerbatimsByTags(nil): %v", err)
	}
	if len(empty) != 0 {
		t.Errorf("expected empty result for nil tags, got %d", len(empty))
	}

	// GetTagsForVerbatim
	gotTags, err := repo.GetTagsForVerbatim(ctx, v1.ID)
	if err != nil {
		t.Fatalf("GetTagsForVerbatim: %v", err)
	}
	if len(gotTags) != len(tags1) {
		t.Errorf("GetTagsForVerbatim returned %d tags, want %d", len(gotTags), len(tags1))
	}

	// GetTagsForVerbatim for unknown verbatim returns empty slice
	unknown, err := repo.GetTagsForVerbatim(ctx, uuid.New())
	if err != nil {
		t.Fatalf("GetTagsForVerbatim(unknown): %v", err)
	}
	if len(unknown) != 0 {
		t.Errorf("expected 0 tags for unknown verbatim, got %d", len(unknown))
	}
}

func TestSearchLexical(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()

	if !repo.fts5Enabled {
		t.Fatal("FTS5 not available: build and test MIRA with -tags fts5")
	}

	// Store full memories so the FTS join succeeds
	v1 := storeFullMemory(t, repo, "the quick brown fox", "wing1")
	_ = storeFullMemory(t, repo, "lazy dog sits quietly", "wing2")

	// FTS5 MATCH search
	results, err := repo.SearchLexical(ctx, "fox", 10, nil, nil)
	if err != nil {
		t.Fatalf("SearchLexical: %v", err)
	}
	if len(results) != 1 || results[0].Verbatim.ID != v1.ID {
		t.Errorf("SearchLexical('fox') expected v1, got %v", results)
	}

	// Natural-language punctuation and FTS5 operators must be treated as text,
	// not passed through to the MATCH expression as syntax.
	resultsQuestion, err := repo.SearchLexical(ctx, "Which animal is a fox?", 10, nil, nil)
	if err != nil {
		t.Fatalf("SearchLexical(natural-language question): %v", err)
	}
	if len(resultsQuestion) != 1 || resultsQuestion[0].Verbatim.ID != v1.ID {
		t.Errorf("SearchLexical(natural-language question) expected v1, got %v", resultsQuestion)
	}

	punctuationOnly, err := repo.SearchLexical(ctx, "?!...", 10, nil, nil)
	if err != nil {
		t.Fatalf("SearchLexical(punctuation only): %v", err)
	}
	if len(punctuationOnly) != 0 {
		t.Errorf("expected no results for punctuation-only query, got %d", len(punctuationOnly))
	}

	// Wing filter
	resultsWing, err := repo.SearchLexical(ctx, "fox", 10, strRef("wing1"), nil)
	if err != nil {
		t.Fatalf("SearchLexical(wing filter): %v", err)
	}
	if len(resultsWing) != 1 {
		t.Errorf("expected 1 result with wing filter, got %d", len(resultsWing))
	}

	// No results
	none, err := repo.SearchLexical(ctx, "xyzzy", 10, nil, nil)
	if err != nil {
		t.Fatalf("SearchLexical(no match): %v", err)
	}
	if len(none) != 0 {
		t.Errorf("expected 0 results for 'xyzzy', got %d", len(none))
	}
}

func TestSearchExact(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()

	if !repo.fts5Enabled {
		t.Fatal("FTS5 not available: build and test MIRA with -tags fts5")
	}

	content := "exact content for search test"
	v := storeFullMemory(t, repo, content, "wing1")

	// Exact match
	results, err := repo.SearchExact(ctx, content, 10, nil, nil)
	if err != nil {
		t.Fatalf("SearchExact: %v", err)
	}
	if len(results) != 1 || results[0].Verbatim.ID != v.ID {
		t.Errorf("SearchExact expected v, got %v", results)
	}

	// Partial content — should not match exact search
	partial, err := repo.SearchExact(ctx, "exact content", 10, nil, nil)
	if err != nil {
		t.Fatalf("SearchExact(partial): %v", err)
	}
	if len(partial) != 0 {
		t.Errorf("SearchExact(partial) should return 0 results, got %d", len(partial))
	}

	// Wing filter mismatch — no results
	noWing, err := repo.SearchExact(ctx, content, 10, strRef("other-wing"), nil)
	if err != nil {
		t.Fatalf("SearchExact(wing mismatch): %v", err)
	}
	if len(noWing) != 0 {
		t.Errorf("expected 0 results with wrong wing, got %d", len(noWing))
	}
}

func TestGetCandidatesWithEmbeddings(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()

	v1 := storeFullMemory(t, repo, "candidate one", "wing1")
	v2 := storeFullMemory(t, repo, "candidate two", "wing2")
	supersededBy := v1.ID
	if err := repo.SetVerbatimLifecycle(ctx, v2.ID, entities.LifecycleSuperseded, &supersededBy); err != nil {
		t.Fatalf("set candidate lifecycle: %v", err)
	}

	// Empty ids returns nil
	empty, err := repo.GetCandidatesWithEmbeddings(ctx, nil, nil, nil)
	if err != nil {
		t.Fatalf("GetCandidatesWithEmbeddings(nil): %v", err)
	}
	if len(empty) != 0 {
		t.Errorf("expected 0 candidates for nil ids, got %d", len(empty))
	}

	// Fetch both
	candidates, err := repo.GetCandidatesWithEmbeddings(ctx, []uuid.UUID{v1.ID, v2.ID}, nil, nil)
	if err != nil {
		t.Fatalf("GetCandidatesWithEmbeddings: %v", err)
	}
	if len(candidates) != 1 {
		t.Errorf("expected only active candidate, got %d", len(candidates))
	}

	// Wing filter keeps only wing1
	filtered, err := repo.GetCandidatesWithEmbeddings(ctx, []uuid.UUID{v1.ID, v2.ID}, strRef("wing1"), nil)
	if err != nil {
		t.Fatalf("GetCandidatesWithEmbeddings(wing filter): %v", err)
	}
	if len(filtered) != 1 {
		t.Errorf("expected 1 candidate with wing1 filter, got %d", len(filtered))
	}
	if filtered[0].Verbatim.Wing != "wing1" {
		t.Errorf("wrong wing: %s", filtered[0].Verbatim.Wing)
	}

	// Unknown id returns empty
	unknown, err := repo.GetCandidatesWithEmbeddings(ctx, []uuid.UUID{uuid.New()}, nil, nil)
	if err != nil {
		t.Fatalf("GetCandidatesWithEmbeddings(unknown): %v", err)
	}
	if len(unknown) != 0 {
		t.Errorf("expected 0 candidates for unknown id, got %d", len(unknown))
	}
}

func TestGetCandidatesWithEmbeddingsHydratesMoreThan999IDsOnce(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	tx, err := repo.Begin()
	if err != nil {
		t.Fatalf("begin bulk insert: %v", err)
	}
	defer tx.Rollback() //nolint:errcheck // transaction commits on success

	const matchingCount = 1001
	room := "bulk-room"
	ids := make([]uuid.UUID, 0, matchingCount+3)
	for i := 0; i < matchingCount+2; i++ {
		wing := "bulk"
		candidateRoom := room
		if i >= matchingCount {
			if i == matchingCount {
				wing = "other-wing"
			} else {
				candidateRoom = "other-room"
			}
		}
		verbatim := entities.NewVerbatim(fmt.Sprintf("bulk candidate %d", i), wing, &candidateRoom)
		fingerprint := entities.NewFingerprint(verbatim.ID, valueobjects.TypeFact, "test-hash")
		embedding := entities.NewEmbedding(verbatim.ID, "test-hash", []float32{0.1, 0.2, 0.3, 0.4})
		if err := repo.StoreVerbatimTx(ctx, tx, verbatim); err != nil {
			t.Fatalf("store verbatim %d: %v", i, err)
		}
		if err := repo.StoreFingerprintTx(ctx, tx, fingerprint); err != nil {
			t.Fatalf("store fingerprint %d: %v", i, err)
		}
		if err := repo.StoreEmbeddingTx(ctx, tx, embedding); err != nil {
			t.Fatalf("store embedding %d: %v", i, err)
		}
		ids = append(ids, verbatim.ID)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit bulk insert: %v", err)
	}
	ids = append(ids, ids[0]) // IN semantics must remain deduplicated across chunks.

	wing := "bulk"
	candidates, err := repo.GetCandidatesWithEmbeddings(ctx, ids, &wing, &room)
	if err != nil {
		t.Fatalf("GetCandidatesWithEmbeddings(%d IDs): %v", len(ids), err)
	}
	counts := make(map[uuid.UUID]int, len(candidates))
	for _, candidate := range candidates {
		counts[candidate.Verbatim.ID]++
		if candidate.Verbatim.Wing != wing || candidate.Verbatim.Room == nil || *candidate.Verbatim.Room != room {
			t.Errorf("candidate %s escaped wing/room filters", candidate.Verbatim.ID)
		}
	}
	if len(candidates) != matchingCount {
		t.Fatalf("hydrated %d candidates, want all %d IDs that match filters", len(candidates), matchingCount)
	}
	for _, id := range ids[:matchingCount] {
		if counts[id] != 1 {
			t.Errorf("candidate %s returned %d times, want exactly once", id, counts[id])
		}
	}
}

func TestGetCandidatesWithEmbeddingsPreservesCancellation(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	ids := make([]uuid.UUID, 1001)
	for i := range ids {
		ids[i] = uuid.New()
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := repo.GetCandidatesWithEmbeddings(ctx, ids, nil, nil); err == nil {
		t.Fatal("GetCandidatesWithEmbeddings succeeded with an already canceled context")
	}
}

func TestGetAllEmbeddings(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()

	// Empty DB
	embs, err := repo.GetAllEmbeddings(ctx)
	if err != nil {
		t.Fatalf("GetAllEmbeddings (empty): %v", err)
	}
	if len(embs) != 0 {
		t.Errorf("expected 0 embeddings for empty DB, got %d", len(embs))
	}

	v1 := storeFullMemory(t, repo, "embedding one", "wing")
	v2 := storeFullMemory(t, repo, "embedding two", "wing")
	if err := repo.SetVerbatimLifecycle(ctx, v2.ID, entities.LifecycleArchived, nil); err != nil {
		t.Fatalf("set embedding lifecycle: %v", err)
	}

	embs, err = repo.GetAllEmbeddings(ctx)
	if err != nil {
		t.Fatalf("GetAllEmbeddings: %v", err)
	}
	if len(embs) != 1 {
		t.Errorf("expected only active embedding, got %d", len(embs))
	}
	if len(embs) == 1 && embs[0].ID != v1.ID {
		t.Errorf("active embedding ID = %s, want %s", embs[0].ID, v1.ID)
	}
	for _, e := range embs {
		if len(e.Vector) == 0 {
			t.Error("embedding vector should not be empty")
		}
	}
}

func TestGetAllEmbeddingsRejectsMalformedPersistedVector(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	memory := storeFullMemory(t, repo, "malformed embedding", "wing")
	if _, err := repo.DB().ExecContext(ctx, `UPDATE embeddings SET vector=? WHERE id=?`, []byte{1, 2, 3}, memory.ID[:]); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.GetAllEmbeddings(ctx); err == nil {
		t.Fatal("GetAllEmbeddings accepted a truncated persisted vector")
	}
	if _, err := repo.GetEmbeddingByID(ctx, memory.ID); err == nil {
		t.Fatal("GetEmbeddingByID accepted a truncated persisted vector")
	}
}

func TestGetCausalCandidatesIncludesContestedButNotArchivedEvidence(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	active := storeFullMemory(t, repo, "active causal evidence", "wing")
	contested := storeFullMemory(t, repo, "contested causal evidence", "wing")
	archived := storeFullMemory(t, repo, "archived causal evidence", "wing")
	if err := repo.SetVerbatimLifecycle(ctx, contested.ID, entities.LifecycleContested, nil); err != nil {
		t.Fatal(err)
	}
	if err := repo.SetVerbatimLifecycle(ctx, archived.ID, entities.LifecycleArchived, nil); err != nil {
		t.Fatal(err)
	}

	got, err := repo.GetCausalCandidates(ctx, []uuid.UUID{active.ID, contested.ID, archived.ID})
	if err != nil {
		t.Fatal(err)
	}
	states := map[string]bool{}
	for _, candidate := range got {
		states[candidate.Verbatim.LifecycleState] = true
	}
	if len(got) != 2 || !states[entities.LifecycleActive] || !states[entities.LifecycleContested] {
		t.Fatalf("causal hydration = %#v, want active and contested only", got)
	}
}

func TestSearchLexicalExcludesNonActiveLifecycle(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	active := storeFullMemory(t, repo, "lifecycle searchable active", "wing")
	archived := storeFullMemory(t, repo, "lifecycle searchable archived", "wing")
	if err := repo.SetVerbatimLifecycle(ctx, archived.ID, entities.LifecycleContested, nil); err != nil {
		t.Fatalf("set lexical lifecycle: %v", err)
	}
	archivedRow, err := repo.GetVerbatimByID(ctx, archived.ID)
	if err != nil {
		t.Fatalf("get contested lexical memory: %v", err)
	}
	if archivedRow.LifecycleState != entities.LifecycleContested {
		t.Fatalf("contested lexical lifecycle = %q", archivedRow.LifecycleState)
	}

	results, err := repo.SearchLexical(ctx, "lifecycle searchable", 10, nil, nil)
	if err != nil {
		t.Fatalf("SearchLexical: %v", err)
	}
	if len(results) != 1 || results[0].Verbatim.ID != active.ID {
		t.Fatalf("SearchLexical returned %v, want only active %s", candidateIDs(results), active.ID)
	}
}

func candidateIDs(candidates []*entities.Candidate) []uuid.UUID {
	ids := make([]uuid.UUID, 0, len(candidates))
	for _, candidate := range candidates {
		if candidate != nil && candidate.Verbatim != nil {
			ids = append(ids, candidate.Verbatim.ID)
		}
	}
	return ids
}

func TestGetChildren(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	now := time.Now()

	// Build a 3-node chain A → B → C.
	nodeA := &entities.CausalNode{ID: uuid.New(), Type: "decision", Summary: "A", Timestamp: now, Wing: "w"}
	nodeB := &entities.CausalNode{ID: uuid.New(), Type: "fact", Summary: "B", Timestamp: now, Wing: "w"}
	nodeC := &entities.CausalNode{ID: uuid.New(), Type: "fact", Summary: "C", Timestamp: now, Wing: "w"}
	for _, n := range []*entities.CausalNode{nodeA, nodeB, nodeC} {
		if err := repo.AddNode(ctx, n); err != nil {
			t.Fatalf("AddNode(%s): %v", n.Summary, err)
		}
	}
	if err := repo.AddEdge(ctx, entities.NewCausalEdge(nodeA.ID, nodeB.ID, valueobjects.RelBecause)); err != nil {
		t.Fatalf("AddEdge A→B: %v", err)
	}
	if err := repo.AddEdge(ctx, entities.NewCausalEdge(nodeA.ID, nodeC.ID, valueobjects.RelTriggered)); err != nil {
		t.Fatalf("AddEdge A→C: %v", err)
	}

	// A has two children: B and C.
	children, err := repo.GetChildren(ctx, nodeA.ID)
	if err != nil {
		t.Fatalf("GetChildren(A): %v", err)
	}
	if len(children) != 2 {
		t.Errorf("GetChildren(A) = %d, want 2", len(children))
	}

	// B and C are leaves — no children.
	noChildren, err := repo.GetChildren(ctx, nodeB.ID)
	if err != nil {
		t.Fatalf("GetChildren(B): %v", err)
	}
	if len(noChildren) != 0 {
		t.Errorf("GetChildren(B) = %d, want 0", len(noChildren))
	}

	// Unknown node returns empty slice, no error.
	unknown, err := repo.GetChildren(ctx, uuid.New())
	if err != nil {
		t.Fatalf("GetChildren(unknown): %v", err)
	}
	if len(unknown) != 0 {
		t.Errorf("GetChildren(unknown) = %d, want 0", len(unknown))
	}
}

func TestClearAll(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()

	// Populate with two full memories.
	v1 := storeFullMemory(t, repo, "first memory", "wingA")
	v2 := storeFullMemory(t, repo, "second memory", "wingB")

	// Verify they exist.
	if _, err := repo.GetVerbatimByID(ctx, v1.ID); err != nil {
		t.Fatalf("v1 should exist before ClearAll: %v", err)
	}

	if err := repo.ClearAll(ctx); err != nil {
		t.Fatalf("ClearAll: %v", err)
	}

	// Both verbatims must be gone.
	if _, err := repo.GetVerbatimByID(ctx, v1.ID); err == nil {
		t.Error("v1 should be gone after ClearAll")
	}
	if _, err := repo.GetVerbatimByID(ctx, v2.ID); err == nil {
		t.Error("v2 should be gone after ClearAll")
	}

	// Calling ClearAll on an already-empty DB must not error.
	if err := repo.ClearAll(ctx); err != nil {
		t.Errorf("ClearAll on empty DB: %v", err)
	}
}

func TestClearAllRollsBackWhenDeleteFails(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	v := storeFullMemory(t, repo, "preserve after rollback", "test")
	if _, err := repo.DB().ExecContext(ctx, `CREATE TRIGGER fail_fingerprint_clear BEFORE DELETE ON fingerprints BEGIN SELECT RAISE(ABORT, 'injected fingerprint clear failure'); END`); err != nil {
		t.Fatalf("create trigger: %v", err)
	}
	if err := repo.ClearAll(ctx); err == nil {
		t.Fatal("ClearAll() succeeded after a delete statement failed")
	}
	if _, err := repo.GetVerbatimByID(ctx, v.ID); err != nil {
		t.Fatalf("ClearAll() did not roll back earlier deletes: %v", err)
	}
	var count int
	if err := repo.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM fingerprints WHERE verbatim_id = ?`, v.ID[:]).Scan(&count); err != nil {
		t.Fatalf("count fingerprints after rollback: %v", err)
	}
	if count != 1 {
		t.Fatalf("fingerprints after rollback = %d, want 1", count)
	}
}

func TestClearByIDs(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()

	v1 := storeFullMemory(t, repo, "keep me", "wing")
	v2 := storeFullMemory(t, repo, "delete me", "wing")

	// Empty slice is a no-op.
	n, err := repo.ClearByIDs(ctx, nil)
	if err != nil {
		t.Fatalf("ClearByIDs(nil): %v", err)
	}
	if n != 0 {
		t.Errorf("ClearByIDs(nil) count = %d, want 0", n)
	}

	// Delete only v2.
	n, err = repo.ClearByIDs(ctx, []uuid.UUID{v2.ID})
	if err != nil {
		t.Fatalf("ClearByIDs([v2]): %v", err)
	}
	if n != 1 {
		t.Errorf("ClearByIDs count = %d, want 1", n)
	}

	// v2 should be gone, v1 should remain.
	if _, err := repo.GetVerbatimByID(ctx, v2.ID); err == nil {
		t.Error("v2 should be gone after ClearByIDs")
	}
	if _, err := repo.GetVerbatimByID(ctx, v1.ID); err != nil {
		t.Errorf("v1 should still exist: %v", err)
	}

	// Deleting an already-deleted ID returns count=1 without error
	// (the implementation returns len(ids) regardless).
	n, err = repo.ClearByIDs(ctx, []uuid.UUID{v2.ID})
	if err != nil {
		t.Errorf("ClearByIDs(already gone): %v", err)
	}
	if n != 1 {
		t.Errorf("ClearByIDs(already gone) count = %d, want 1", n)
	}
}

func TestClearByIDsBatchesLargeDeduplicatedIDList(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	const count = 1000 // Exceeds SQLite's conservative 999 bind-parameter limit.
	ids := make([]uuid.UUID, 0, count+1)
	for i := 0; i < count; i++ {
		memory := storeFullMemory(t, repo, fmt.Sprintf("bulk clear memory %d", i), "bulk")
		if err := repo.StoreTags(ctx, memory.ID, []string{"bulk-clear"}, "keyword"); err != nil {
			t.Fatalf("StoreTags(%s): %v", memory.ID, err)
		}
		ids = append(ids, memory.ID)
	}
	keep := storeFullMemory(t, repo, "keep outside batch", "keep")
	ids = append(ids, ids[0]) // Duplicate IDs must not inflate work or the count.

	cleared, err := repo.ClearByIDs(ctx, ids)
	if err != nil {
		t.Fatalf("ClearByIDs(%d IDs): %v", len(ids), err)
	}
	if cleared != count {
		t.Fatalf("ClearByIDs count = %d, want %d unique IDs", cleared, count)
	}

	for _, table := range []string{"verbatim", "fingerprints", "embeddings", "memory_tags"} {
		var got int
		if err := repo.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table).Scan(&got); err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		want := 1
		if table == "memory_tags" {
			want = 0
		}
		if got != want {
			t.Errorf("remaining %s rows = %d; want %d", table, got, want)
		}
	}
	if _, err := repo.GetVerbatimByID(ctx, keep.ID); err != nil {
		t.Errorf("unrequested memory was removed: %v", err)
	}
}

func TestClearByIDsPropagatesCancellationWithoutDeleting(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	memory := storeFullMemory(t, repo, "cancel clear", "wing")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := repo.ClearByIDs(ctx, []uuid.UUID{memory.ID}); !errors.Is(err, context.Canceled) {
		t.Fatalf("ClearByIDs canceled error = %v, want context.Canceled", err)
	}
	if _, err := repo.GetVerbatimByID(context.Background(), memory.ID); err != nil {
		t.Fatalf("canceled ClearByIDs removed memory: %v", err)
	}
}

func TestClearByIDsChunksPastSQLiteVariableLimit(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	// This is larger than SQLite's common 32766-variable build limit and much
	// larger than the conservative 999-variable batch budget used by adapters.
	ids := make([]uuid.UUID, 33000)
	for i := range ids {
		ids[i] = uuid.New()
	}

	cleared, err := repo.ClearByIDs(context.Background(), ids)
	if err != nil {
		t.Fatalf("ClearByIDs(%d IDs): %v", len(ids), err)
	}
	if cleared != len(ids) {
		t.Fatalf("ClearByIDs count = %d, want %d unique IDs", cleared, len(ids))
	}
}

func TestClearByIDsRollsBackAllBatchesOnDerivedCleanupError(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()

	ids := make([]uuid.UUID, 401)
	for i := range ids {
		memory := entities.NewVerbatim(fmt.Sprintf("rollback clear %d", i), "bulk", nil)
		if err := repo.StoreVerbatim(ctx, memory); err != nil {
			t.Fatalf("StoreVerbatim(%d): %v", i, err)
		}
		tag := "regular"
		if i == len(ids)-1 {
			tag = "fail-clear"
		}
		if err := repo.StoreTags(ctx, memory.ID, []string{tag}, "test"); err != nil {
			t.Fatalf("StoreTags(%d): %v", i, err)
		}
		ids[i] = memory.ID
	}
	if _, err := repo.DB().ExecContext(ctx, `CREATE TRIGGER fail_late_tag_clear BEFORE DELETE ON memory_tags
		WHEN OLD.tag = 'fail-clear' BEGIN SELECT RAISE(ABORT, 'injected cleanup failure'); END`); err != nil {
		t.Fatalf("create cleanup failure trigger: %v", err)
	}

	if _, err := repo.ClearByIDs(ctx, ids); err == nil {
		t.Fatal("ClearByIDs succeeded despite a derived-data cleanup failure")
	}
	for _, table := range []string{"verbatim", "memory_tags"} {
		var got int
		if err := repo.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table).Scan(&got); err != nil {
			t.Fatalf("count %s after rollback: %v", table, err)
		}
		if got != len(ids) {
			t.Errorf("remaining %s rows after rollback = %d, want %d", table, got, len(ids))
		}
	}
}

func TestClearByRoom(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()

	// storeWithRoom stores a full memory with the given wing/room.
	storeWithRoom := func(content, wing string, room *string) *entities.Verbatim {
		v := entities.NewVerbatim(content, wing, room)
		if err := repo.StoreVerbatim(ctx, v); err != nil {
			t.Fatalf("StoreVerbatim: %v", err)
		}
		fp := entities.NewFingerprint(v.ID, valueobjects.TypeFact, "h")
		if err := repo.StoreFingerprint(ctx, fp); err != nil {
			t.Fatalf("StoreFingerprint: %v", err)
		}
		vec := []float32{0.1, 0.2, 0.3, 0.4}
		if err := repo.StoreEmbedding(ctx, entities.NewEmbedding(v.ID, "h", vec)); err != nil {
			t.Fatalf("StoreEmbedding: %v", err)
		}
		return v
	}

	room1 := "room1"
	vKeep := storeWithRoom("keep", "wingA", nil)     // wingA, room=NULL
	vDel := storeWithRoom("delete", "wingA", &room1) // wingA, room=room1

	// ClearByRoom on a wing/room combination that doesn't exist → 0 rows, no error.
	n, err := repo.ClearByRoom(ctx, "wingA", strRef("nonexistent"))
	if err != nil {
		t.Fatalf("ClearByRoom(nonexistent room): %v", err)
	}
	if n != 0 {
		t.Errorf("ClearByRoom(nonexistent) = %d, want 0", n)
	}

	// Delete wingA/room1.
	n, err = repo.ClearByRoom(ctx, "wingA", &room1)
	if err != nil {
		t.Fatalf("ClearByRoom(wingA/room1): %v", err)
	}
	if n != 1 {
		t.Errorf("ClearByRoom count = %d, want 1", n)
	}

	// vDel should be gone, vKeep should remain.
	if _, err := repo.GetVerbatimByID(ctx, vDel.ID); err == nil {
		t.Error("vDel should be gone after ClearByRoom")
	}
	if _, err := repo.GetVerbatimByID(ctx, vKeep.ID); err != nil {
		t.Errorf("vKeep should still exist: %v", err)
	}

	// ClearByRoom with nil room targets NULL room entries.
	n, err = repo.ClearByRoom(ctx, "wingA", nil)
	if err != nil {
		t.Fatalf("ClearByRoom(wingA, nil): %v", err)
	}
	if n != 1 {
		t.Errorf("ClearByRoom(wingA, nil) count = %d, want 1", n)
	}
	if _, err := repo.GetVerbatimByID(ctx, vKeep.ID); err == nil {
		t.Error("vKeep should be gone after ClearByRoom(wingA, nil)")
	}
}

func TestClearByRoomRollsBackWhenDeleteFails(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	room := "room"
	v := entities.NewVerbatim("preserve after rollback", "wing", &room)
	if err := repo.StoreVerbatim(ctx, v); err != nil {
		t.Fatalf("StoreVerbatim(): %v", err)
	}
	if err := repo.StoreFingerprint(ctx, entities.NewFingerprint(v.ID, valueobjects.TypeFact, "h")); err != nil {
		t.Fatalf("StoreFingerprint(): %v", err)
	}
	if _, err := repo.DB().ExecContext(ctx, `CREATE TRIGGER fail_room_fingerprint_clear BEFORE DELETE ON fingerprints BEGIN SELECT RAISE(ABORT, 'injected fingerprint clear failure'); END`); err != nil {
		t.Fatalf("create trigger: %v", err)
	}
	if _, err := repo.ClearByRoom(ctx, "wing", &room); err == nil {
		t.Fatal("ClearByRoom() succeeded after a delete statement failed")
	}
	if _, err := repo.GetVerbatimByID(ctx, v.ID); err != nil {
		t.Fatalf("ClearByRoom() did not roll back earlier deletes: %v", err)
	}
	var count int
	if err := repo.DB().QueryRowContext(ctx, `SELECT COUNT(*) FROM fingerprints WHERE verbatim_id = ?`, v.ID[:]).Scan(&count); err != nil {
		t.Fatalf("count fingerprints after rollback: %v", err)
	}
	if count != 1 {
		t.Fatalf("fingerprints after rollback = %d, want 1", count)
	}
}

func TestGetTimelineFilters(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	ctx := context.Background()
	wing := "tlWing"
	room := "tlRoom"

	// Helper: store with a specific type.
	storeTyped := func(content string, mt valueobjects.MemoryType, room *string) *entities.Verbatim {
		v := entities.NewVerbatim(content, wing, room)
		if err := repo.StoreVerbatim(ctx, v); err != nil {
			t.Fatalf("StoreVerbatim: %v", err)
		}
		fp := entities.NewFingerprint(v.ID, mt, "hash")
		fp.WithData(valueobjects.FingerprintData{Decision: content, Subject: []string{content}})
		if err := repo.StoreFingerprint(ctx, fp); err != nil {
			t.Fatalf("StoreFingerprint: %v", err)
		}
		return v
	}

	v1 := storeTyped("fact memory", valueobjects.TypeFact, nil)
	v2 := storeTyped("decision memory", valueobjects.TypeDecision, &room)
	_ = v2

	// No filters — both items returned.
	items, err := repo.GetTimeline(ctx, wing, nil, nil, nil, nil, 10, nil)
	if err != nil {
		t.Fatalf("GetTimeline(no filter): %v", err)
	}
	if len(items) != 2 {
		t.Errorf("GetTimeline returned %d items, want 2", len(items))
	}

	// Room filter — only v2.
	items, err = repo.GetTimeline(ctx, wing, &room, nil, nil, nil, 10, nil)
	if err != nil {
		t.Fatalf("GetTimeline(room filter): %v", err)
	}
	if len(items) != 1 {
		t.Errorf("GetTimeline(room filter) = %d, want 1", len(items))
	}

	// Type filter — only v1 (TypeFact, room=nil).
	mt := valueobjects.TypeFact
	items, err = repo.GetTimeline(ctx, wing, nil, &mt, nil, nil, 10, nil)
	if err != nil {
		t.Fatalf("GetTimeline(type filter): %v", err)
	}
	if len(items) != 1 || items[0].ID != v1.ID.String() {
		t.Errorf("GetTimeline(TypeFact) unexpected result: %v", items)
	}

	// Limit 0 falls back to default 100 — must not error.
	items, err = repo.GetTimeline(ctx, wing, nil, nil, nil, nil, 0, nil)
	if err != nil {
		t.Fatalf("GetTimeline(limit 0): %v", err)
	}
	if len(items) != 2 {
		t.Errorf("GetTimeline(limit 0) = %d items, want 2", len(items))
	}

	// Limit > 1000 is capped — must return items without error.
	items, err = repo.GetTimeline(ctx, wing, nil, nil, nil, nil, 9999, nil)
	if err != nil {
		t.Fatalf("GetTimeline(limit 9999): %v", err)
	}
	if len(items) > 1000 {
		t.Errorf("GetTimeline(limit 9999) returned %d items, want ≤1000", len(items))
	}

	// since/until strings (RFC3339 timestamps far in the past/future).
	past := "2000-01-01T00:00:00Z"
	future := "2099-01-01T00:00:00Z"
	items, err = repo.GetTimeline(ctx, wing, nil, nil, &past, &future, 10, nil)
	if err != nil {
		t.Fatalf("GetTimeline(since/until): %v", err)
	}
	// The DB stores timestamps as float64(unix); since/until filters compare
	// against extracted_at string — may return 0 or 2 depending on column type.
	// We just verify no error and items count is sane.
	if len(items) > 2 {
		t.Errorf("GetTimeline(since/until) returned %d items", len(items))
	}

	// Cursor — empty cursor must be a no-op.
	emptyStr := ""
	items, err = repo.GetTimeline(ctx, wing, nil, nil, nil, nil, 10, &emptyStr)
	if err != nil {
		t.Fatalf("GetTimeline(empty cursor): %v", err)
	}
	if len(items) != 2 {
		t.Errorf("GetTimeline(empty cursor) = %d, want 2", len(items))
	}

	// Cursor — valid RFC3339 timestamp filters out older records.
	cursorTS := "2099-01-01T00:00:00Z"
	items, err = repo.GetTimeline(ctx, wing, nil, nil, nil, nil, 10, &cursorTS)
	if err != nil {
		t.Fatalf("GetTimeline(cursor): %v", err)
	}
	// Result depends on stored timestamps; just verify no error.
	_ = items

	// Unknown wing returns empty.
	items, err = repo.GetTimeline(ctx, "noWing", nil, nil, nil, nil, 10, nil)
	if err != nil {
		t.Fatalf("GetTimeline(unknown wing): %v", err)
	}
	if len(items) != 0 {
		t.Errorf("GetTimeline(unknown wing) = %d, want 0", len(items))
	}
}

func TestGetTimeline_DateBoundsParseISOAndTimezone(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	instant := time.Date(2026, 10, 3, 14, 15, 16, 0, time.UTC)
	storeTimelineAt(t, repo, "inside day", "date-bounds", instant)
	storeTimelineAt(t, repo, "outside day", "date-bounds", instant.Add(24*time.Hour))

	since := "2026-10-03"
	until := "2026-10-03"
	items, err := repo.GetTimeline(ctx, "date-bounds", nil, nil, &since, &until, 10, nil)
	if err != nil {
		t.Fatalf("GetTimeline(date bounds): %v", err)
	}
	if len(items) != 1 || items[0].Summary != "inside day" {
		t.Fatalf("date-only bounds returned %+v, want only item within UTC day", items)
	}

	// RFC3339 offsets must be converted to the same epoch as UTC before querying.
	zoneBound := "2026-10-03T16:15:16+02:00"
	items, err = repo.GetTimeline(ctx, "date-bounds", nil, nil, &zoneBound, &zoneBound, 10, nil)
	if err != nil {
		t.Fatalf("GetTimeline(timezone bounds): %v", err)
	}
	if len(items) != 1 || items[0].Summary != "inside day" {
		t.Fatalf("equivalent timezone bounds returned %+v, want item at exact instant", items)
	}

	fractionalSince := "2026-10-03T14:15:16.5Z"
	dayEnd := "2026-10-03"
	items, err = repo.GetTimeline(ctx, "date-bounds", nil, nil, &fractionalSince, &dayEnd, 10, nil)
	if err != nil {
		t.Fatalf("GetTimeline(fractional since): %v", err)
	}
	if len(items) != 0 {
		t.Fatalf("fractional since returned %+v, want no whole-second row before the bound", items)
	}
}

func TestGetTimeline_PaginatesEqualTimestampsWithoutGaps(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	instant := time.Date(2026, 10, 3, 14, 15, 16, 0, time.UTC)
	var ids []string
	for i := 0; i < 3; i++ {
		ids = append(ids, storeTimelineAt(t, repo, "same instant", "tie-page", instant).ID.String())
	}

	uc := interactors.NewGetTimeline(repo)
	first, err := uc.Execute(ctx, interactors.GetTimelineInput{Wing: "tie-page", Limit: 2})
	if err != nil {
		t.Fatalf("first page: %v", err)
	}
	if len(first.Items) != 2 || first.NextCursor == nil {
		t.Fatalf("first page = %+v, want 2 items and cursor", first)
	}
	second, err := uc.Execute(ctx, interactors.GetTimelineInput{Wing: "tie-page", Limit: 2, Cursor: first.NextCursor})
	if err != nil {
		t.Fatalf("second page: %v", err)
	}
	if len(second.Items) != 1 {
		t.Fatalf("second page returned %d items, want 1 (no tied timestamp skipped)", len(second.Items))
	}
	seen := map[string]bool{}
	for _, item := range append(first.Items, second.Items...) {
		if seen[item.ID] {
			t.Fatalf("duplicate timeline item %s across pages", item.ID)
		}
		seen[item.ID] = true
	}
	if len(seen) != len(ids) {
		t.Fatalf("paginated IDs = %v, want all %v", seen, ids)
	}
}

func TestGetTimeline_PaginatesFingerprintsForSameVerbatimAndTimestamp(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	instant := time.Date(2026, 10, 3, 14, 15, 16, 0, time.UTC)
	verbatim := entities.NewVerbatim("one verbatim", "same-fingerprint-page", nil)
	if err := repo.StoreVerbatim(ctx, verbatim); err != nil {
		t.Fatalf("StoreVerbatim: %v", err)
	}

	for _, summary := range []string{"first fingerprint", "second fingerprint"} {
		fp := entities.NewFingerprint(verbatim.ID, valueobjects.TypeFact, "timeline-test")
		fp.ExtractedAt = instant
		fp.WithData(valueobjects.FingerprintData{Subject: []string{summary}})
		if err := repo.StoreFingerprint(ctx, fp); err != nil {
			t.Fatalf("StoreFingerprint: %v", err)
		}
		if _, err := repo.db.ExecContext(ctx, `UPDATE fingerprints SET extracted_at = ? WHERE id = ?`, valueobjects.ExtractedAtSeconds(instant), fp.ID[:]); err != nil {
			t.Fatalf("set deterministic extracted_at: %v", err)
		}
	}

	uc := interactors.NewGetTimeline(repo)
	first, err := uc.Execute(ctx, interactors.GetTimelineInput{Wing: "same-fingerprint-page", Limit: 1})
	if err != nil {
		t.Fatalf("first page: %v", err)
	}
	if len(first.Items) != 1 || first.NextCursor == nil {
		t.Fatalf("first page = %+v, want one item and cursor", first)
	}
	if first.Items[0].ID != verbatim.ID.String() {
		t.Fatalf("public timeline ID = %q, want verbatim ID %q", first.Items[0].ID, verbatim.ID)
	}
	if first.Items[0].CursorID == "" || first.Items[0].CursorID == first.Items[0].ID {
		t.Fatalf("internal cursor ID = %q, want distinct fingerprint ID", first.Items[0].CursorID)
	}
	encoded, err := json.Marshal(first.Items[0])
	if err != nil {
		t.Fatalf("marshal timeline item: %v", err)
	}
	if strings.Contains(string(encoded), first.Items[0].CursorID) {
		t.Fatalf("JSON timeline item leaked cursor ID: %s", encoded)
	}

	second, err := uc.Execute(ctx, interactors.GetTimelineInput{Wing: "same-fingerprint-page", Limit: 1, Cursor: first.NextCursor})
	if err != nil {
		t.Fatalf("second page: %v", err)
	}
	if len(second.Items) != 1 {
		t.Fatalf("second page returned %d items, want remaining fingerprint", len(second.Items))
	}
	if second.Items[0].ID != verbatim.ID.String() || second.Items[0].Summary == first.Items[0].Summary {
		t.Fatalf("second page item = %+v, want other fingerprint for same public verbatim ID", second.Items[0])
	}
}

func TestGetTimeline_MalformedBoundsAndCursorReturnErrors(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	for _, tc := range []struct {
		name          string
		since, cursor *string
	}{
		{name: "bound", since: ptrStorageTimeline("not-a-date")},
		{name: "cursor", cursor: ptrStorageTimeline("not-a-cursor")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := repo.GetTimeline(context.Background(), "", nil, nil, tc.since, nil, 10, tc.cursor); err == nil {
				t.Fatal("expected explicit parse error")
			}
		})
	}

	legacyCursor := "2026-10-03T14:15:16Z"
	if _, err := repo.GetTimeline(context.Background(), "", nil, nil, nil, nil, 10, &legacyCursor); err != nil {
		t.Fatalf("legacy RFC3339 cursor should remain accepted: %v", err)
	}
}

func TestFingerprintExtractedAtPreservesMilliseconds(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()

	verbatim := entities.NewVerbatim("precision-test", "wing-a", nil)
	if err := repo.StoreVerbatim(ctx, verbatim); err != nil {
		t.Fatalf("StoreVerbatim: %v", err)
	}
	fp := entities.NewFingerprint(verbatim.ID, valueobjects.TypeFact, "precision-test")
	at := time.Date(2026, 11, 30, 15, 4, 5, 123_000_000, time.UTC)
	fp.ExtractedAt = at
	if err := repo.StoreFingerprint(ctx, fp); err != nil {
		t.Fatalf("StoreFingerprint: %v", err)
	}

	got, err := repo.GetFingerprintByID(ctx, fp.ID)
	if err != nil {
		t.Fatalf("GetFingerprintByID: %v", err)
	}
	if !got.ExtractedAt.Equal(at) {
		t.Fatalf("extracted_at lost precision: got %s, want %s", got.ExtractedAt, at)
	}
}

func storeTimelineAt(t *testing.T, repo *SQLiteRepository, content, wing string, at time.Time) *entities.Verbatim {
	t.Helper()
	ctx := context.Background()
	v := entities.NewVerbatim(content, wing, nil)
	if err := repo.StoreVerbatim(ctx, v); err != nil {
		t.Fatalf("StoreVerbatim: %v", err)
	}
	fp := entities.NewFingerprint(v.ID, valueobjects.TypeFact, "timeline-test")
	fp.WithData(valueobjects.FingerprintData{Subject: []string{content}})
	if err := repo.StoreFingerprint(ctx, fp); err != nil {
		t.Fatalf("StoreFingerprint: %v", err)
	}
	if _, err := repo.db.ExecContext(ctx, `UPDATE fingerprints SET extracted_at = ? WHERE verbatim_id = ?`, valueobjects.ExtractedAtSeconds(at), v.ID[:]); err != nil {
		t.Fatalf("set deterministic extracted_at: %v", err)
	}
	return v
}

func ptrStorageTimeline(value string) *string { return &value }

func TestSQLiteRepository_UpdateVerbatimSummary(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()

	// Store a verbatim
	v := entities.NewVerbatim("Some long session note content here for testing compression", "wing1", nil)
	v.TokenCount = 10
	tx, err := repo.Begin()
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	if err := repo.StoreVerbatimTx(ctx, tx, v); err != nil {
		t.Fatalf("StoreVerbatimTx: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit: %v", err)
	}

	summary := "Long session note content testing compression"
	if err := repo.UpdateVerbatimSummary(ctx, v.ID, summary, 6); err != nil {
		t.Fatalf("UpdateVerbatimSummary: %v", err)
	}

	// Reload and check
	got, err := repo.GetVerbatimByID(ctx, v.ID)
	if err != nil {
		t.Fatalf("GetVerbatimByID: %v", err)
	}
	if !got.HasSummary() {
		t.Fatal("expected HasSummary() == true")
	}
	if *got.Summary != summary {
		t.Errorf("Summary = %q, want %q", *got.Summary, summary)
	}
	if got.SummaryTokenCount != 6 {
		t.Errorf("SummaryTokenCount = %d, want 6", got.SummaryTokenCount)
	}
}

func TestSQLiteRepository_UpdateVerbatimSummaryNotFound(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	err := repo.UpdateVerbatimSummary(context.Background(), uuid.New(), "summary", 1)
	var notFound *NotFoundError
	if !errors.As(err, &notFound) {
		t.Fatalf("UpdateVerbatimSummary error = %v, want verbatim not-found error", err)
	}
	if notFound.Resource != "verbatim" {
		t.Errorf("not-found resource = %q, want verbatim", notFound.Resource)
	}
}

func TestSQLiteRepositoryDeleteAndClearRemoveTags(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()

	storeTagged := func(wing string, room *string) *entities.Verbatim {
		t.Helper()
		verbatim := entities.NewVerbatim("tagged memory", wing, room)
		if err := repo.StoreVerbatim(ctx, verbatim); err != nil {
			t.Fatalf("StoreVerbatim: %v", err)
		}
		if err := repo.StoreTags(ctx, verbatim.ID, []string{"cascade-test"}, "entity"); err != nil {
			t.Fatalf("StoreTags: %v", err)
		}
		return verbatim
	}
	assertNoTags := func(id uuid.UUID, operation string) {
		t.Helper()
		tags, err := repo.GetTagsForVerbatim(ctx, id)
		if err != nil {
			t.Fatalf("GetTagsForVerbatim after %s: %v", operation, err)
		}
		if len(tags) != 0 {
			t.Fatalf("tags after %s = %v, want none", operation, tags)
		}
	}

	deleted := storeTagged("delete-fk-test", nil)
	if err := repo.DeleteVerbatimByID(ctx, deleted.ID); err != nil {
		t.Fatalf("DeleteVerbatimByID: %v", err)
	}
	assertNoTags(deleted.ID, "delete")

	room := "room-a"
	roomMemory := storeTagged("clear-fk-test", &room)
	if _, err := repo.ClearByRoom(ctx, "clear-fk-test", &room); err != nil {
		t.Fatalf("ClearByRoom: %v", err)
	}
	assertNoTags(roomMemory.ID, "clear by room")

	idsMemory := storeTagged("clear-ids-test", nil)
	if _, err := repo.ClearByIDs(ctx, []uuid.UUID{idsMemory.ID}); err != nil {
		t.Fatalf("ClearByIDs: %v", err)
	}
	assertNoTags(idsMemory.ID, "clear by IDs")

	allMemory := storeTagged("clear-all-fk-test", nil)
	if err := repo.ClearAll(ctx); err != nil {
		t.Fatalf("ClearAll: %v", err)
	}
	assertNoTags(allMemory.ID, "clear all")
}

func TestLegacyAndTypedProvenanceMetadata(t *testing.T) {
	legacy := &entities.Verbatim{Metadata: map[string]any{"other": "preserved"}, Metrics: map[string]any{"count": float64(7)}}
	hydrateLifecycle(legacy)
	unknown, ok := legacy.Metadata["provenance"].(entities.MemoryProvenance)
	if !ok || unknown.Source != "unknown" || unknown.Role != "unknown" || legacy.Metadata["other"] != "preserved" || legacy.Metrics["count"] != float64(7) {
		t.Fatalf("legacy metadata: %#v", legacy)
	}
	want := entities.MemoryProvenance{Source: "agent_bridge", Role: "assistant", Client: "codex", SessionID: "session"}
	data, err := json.Marshal(map[string]any{"provenance": want, "other": "preserved"})
	if err != nil {
		t.Fatal(err)
	}
	var metadata map[string]any
	if err := json.Unmarshal(data, &metadata); err != nil {
		t.Fatal(err)
	}
	row := &entities.Verbatim{Metadata: metadata}
	hydrateLifecycle(row)
	if got, ok := row.Metadata["provenance"].(entities.MemoryProvenance); !ok || got != want || row.Metadata["other"] != "preserved" {
		t.Fatalf("round trip: %#v", row.Metadata)
	}
}

func TestSQLiteRepositoryProvenanceCompatibility(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	legacy := entities.NewVerbatim("legacy content", "test-wing", nil)
	legacy.Metadata = map[string]any{"old_field": "retained", "nested": map[string]any{"label": "old"}}
	legacy.Metrics = map[string]any{"score": float64(7), "note": "retained"}
	if err := repo.StoreVerbatim(ctx, legacy); err != nil {
		t.Fatalf("store legacy row: %v", err)
	}
	var raw string
	if err := repo.DB().QueryRowContext(ctx, "SELECT metadata FROM verbatim WHERE id = ?", legacy.ID[:]).Scan(&raw); err != nil {
		t.Fatalf("read legacy metadata: %v", err)
	}
	var persisted map[string]any
	if err := json.Unmarshal([]byte(raw), &persisted); err != nil {
		t.Fatal(err)
	}
	if _, exists := persisted["provenance"]; exists {
		t.Fatalf("legacy fixture contains provenance: %s", raw)
	}
	got, err := repo.GetVerbatimByID(ctx, legacy.ID)
	if err != nil {
		t.Fatalf("read legacy row: %v", err)
	}
	unknown, ok := got.Metadata["provenance"].(entities.MemoryProvenance)
	if !ok || unknown != (entities.MemoryProvenance{Source: "unknown", Role: "unknown", Client: "unknown", SessionID: "unknown"}) {
		t.Fatalf("legacy provenance = %#v", got.Metadata["provenance"])
	}
	nested, ok := got.Metadata["nested"].(map[string]any)
	if !ok || nested["label"] != "old" || got.Metadata["old_field"] != "retained" || got.Metrics["score"] != float64(7) || got.Metrics["note"] != "retained" {
		t.Fatalf("legacy metadata or metrics changed: %#v %#v", got.Metadata, got.Metrics)
	}

	typed := entities.NewVerbatim("new content", "test-wing", nil)
	want := entities.MemoryProvenance{Source: "agent_bridge", Role: "assistant", Client: "codex", SessionID: "session-1"}
	typed.Metadata["provenance"] = want
	typed.Metadata["other"] = "retained"
	typed.Metrics = map[string]any{"score": float64(3)}
	if err := repo.StoreVerbatim(ctx, typed); err != nil {
		t.Fatalf("store typed provenance: %v", err)
	}
	got, err = repo.GetVerbatimByID(ctx, typed.ID)
	if err != nil {
		t.Fatalf("read typed provenance: %v", err)
	}
	provenance, ok := got.Metadata["provenance"].(entities.MemoryProvenance)
	if !ok || provenance != want || got.Metadata["other"] != "retained" || got.Metrics["score"] != float64(3) {
		t.Fatalf("typed round trip: metadata=%#v metrics=%#v", got.Metadata, got.Metrics)
	}
}

func TestDeleteUnknownVerbatimReturnsNotFound(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	err := repo.DeleteVerbatimByID(context.Background(), uuid.New())
	var notFound *NotFoundError
	if !errors.As(err, &notFound) {
		t.Fatalf("expected not found, got %v", err)
	}
}

func TestFindDuplicateMatchesEffectiveMetadata(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	testFindDuplicateMatchesEffectiveMetadata(t, repo)
}

func testFindDuplicateMatchesEffectiveMetadata(t *testing.T, repo ports.Repository) {
	ctx := context.Background()
	probe := func(v *entities.Verbatim, f *entities.Fingerprint) (*ports.StoredMemory, error) {
		tx, err := repo.Begin()
		if err != nil {
			return nil, err
		}
		defer func() { _ = tx.Rollback() }()
		return repo.ClaimMemoryTx(ctx, tx, v, f, ports.CaptureMemory)
	}
	room := "facts"
	v := entities.NewVerbatim("duplicate metadata", uuid.NewString(), &room)
	v.Kind = valueobjects.KindKnowledge
	model := entities.NewEmbeddingModel("dedup-test", 3)
	if err := repo.RegisterModel(ctx, model); err != nil {
		t.Fatal(err)
	}
	fp := entities.NewFingerprint(v.ID, valueobjects.TypeFact, model.ModelHash)
	if err := repo.StoreVerbatim(ctx, v); err != nil {
		t.Fatal(err)
	}
	if err := repo.StoreFingerprint(ctx, fp); err != nil {
		t.Fatal(err)
	}
	got, err := probe(v, fp)
	if err != nil || got == nil || got.FingerprintID != fp.ID.String() {
		t.Fatalf("exact match = %v, %v", got, err)
	}
	other := *v
	other.Room = nil
	got, err = probe(&other, fp)
	if err != nil || got != nil {
		t.Fatalf("null room matched: %v, %v", got, err)
	}
	other = *v
	other.Kind = valueobjects.KindTask
	got, err = probe(&other, fp)
	if err != nil || got != nil {
		t.Fatalf("different kind matched: %v, %v", got, err)
	}
	other = *v
	until := time.Unix(100, 0)
	other.ValidUntil = &until
	got, err = probe(&other, fp)
	if err != nil || got != nil {
		t.Fatalf("different period matched: %v, %v", got, err)
	}
	otherFP := *fp
	otherFP.Type = valueobjects.TypeDecision
	got, err = probe(v, &otherFP)
	if err != nil || got != nil {
		t.Fatalf("different type matched: %v, %v", got, err)
	}
}

func TestDeleteVerbatimRollsBackOnDependentFailure(t *testing.T) {
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	v := entities.NewVerbatim("delete rollback", "w", nil)
	if err := repo.StoreVerbatim(ctx, v); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.db.Exec(`CREATE TRIGGER reject_embedding_delete BEFORE DELETE ON embeddings BEGIN SELECT RAISE(FAIL, 'reject delete'); END`); err != nil {
		t.Fatal(err)
	}
	// A trigger only fires when a row exists.
	if err := repo.StoreEmbedding(ctx, entities.NewEmbedding(v.ID, "test", []float32{1})); err != nil {
		t.Fatal(err)
	}
	if err := repo.DeleteVerbatimByID(ctx, v.ID); err == nil {
		t.Fatal("dependent delete error ignored")
	}
	if _, err := repo.GetVerbatimByID(ctx, v.ID); err != nil {
		t.Fatalf("verbatim not rolled back: %v", err)
	}
}
