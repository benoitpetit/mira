package interactors

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/benoitpetit/mira/internal/domain/entities"
	"github.com/benoitpetit/mira/internal/domain/valueobjects"
	"github.com/benoitpetit/mira/internal/usecases/ports"
	"github.com/google/uuid"
)

func TestTruncateMemoryContentPreservesUTF8(t *testing.T) {
	content := strings.Repeat("é", 600)
	truncated := truncateMemoryContent(content, 500)
	if !utf8.ValidString(truncated) {
		t.Fatal("truncation produced invalid UTF-8")
	}
	if utf8.RuneCountInString(truncated) != 503 {
		t.Fatalf("expected 500 runes plus ellipsis, got %d", utf8.RuneCountInString(truncated))
	}
}

// mockConsolidateRepository embeds mockStoreRepository and overrides the methods
// used by ConsolidateMemories so we can inject test data without a real database.
type mockConsolidateRepository struct {
	*mockStoreRepository
	getTimelineFunc                 func(ctx context.Context, wing string, room *string, memType *valueobjects.MemoryType, since, until *string, limit int, cursor *string) ([]*valueobjects.TimelineItem, error)
	listActiveCandidatesFunc        func(ctx context.Context, wing string, limit int, after *valueobjects.ConsolidationCandidateCursor) (valueobjects.ConsolidationCandidatePage, error)
	getVerbatimFunc                 func(ctx context.Context, id uuid.UUID) (*entities.Verbatim, error)
	getEmbeddingFunc                func(ctx context.Context, id uuid.UUID) (*entities.Embedding, error)
	clearByIDsFunc                  func(ctx context.Context, ids []uuid.UUID) (int, error)
	transactionalLifecycleCalls     int
	claimOrder                      []uuid.UUID
	restoreOrder                    []uuid.UUID
	rejectNonTransactionalLifecycle bool
}

func (m *mockConsolidateRepository) GetTimeline(ctx context.Context, wing string, room *string, memType *valueobjects.MemoryType, since, until *string, limit int, cursor *string) ([]*valueobjects.TimelineItem, error) {
	if m.getTimelineFunc != nil {
		return m.getTimelineFunc(ctx, wing, room, memType, since, until, limit, cursor)
	}
	return nil, nil
}

func (m *mockConsolidateRepository) ListActiveConsolidationCandidates(ctx context.Context, wing string, limit int, after *valueobjects.ConsolidationCandidateCursor) (valueobjects.ConsolidationCandidatePage, error) {
	if m.listActiveCandidatesFunc != nil {
		return m.listActiveCandidatesFunc(ctx, wing, limit, after)
	}
	memType := valueobjects.TypeSessionNote
	items, err := m.GetTimeline(ctx, wing, nil, &memType, nil, nil, limit, nil)
	return valueobjects.ConsolidationCandidatePage{Items: items}, err
}

func (m *mockConsolidateRepository) GetVerbatimByID(ctx context.Context, id uuid.UUID) (*entities.Verbatim, error) {
	if m.getVerbatimFunc != nil {
		return m.getVerbatimFunc(ctx, id)
	}
	return m.mockStoreRepository.GetVerbatimByID(ctx, id)
}

func (m *mockConsolidateRepository) GetEmbeddingByID(ctx context.Context, id uuid.UUID) (*entities.Embedding, error) {
	if m.getEmbeddingFunc != nil {
		return m.getEmbeddingFunc(ctx, id)
	}
	return m.mockStoreRepository.GetEmbeddingByID(ctx, id)
}

func (m *mockConsolidateRepository) ClearByIDs(ctx context.Context, ids []uuid.UUID) (int, error) {
	if m.clearByIDsFunc != nil {
		return m.clearByIDsFunc(ctx, ids)
	}
	return len(ids), nil
}

func (m *mockConsolidateRepository) SetVerbatimLifecycle(_ context.Context, id uuid.UUID, state string, supersededBy *uuid.UUID) error {
	if m.rejectNonTransactionalLifecycle {
		return errors.New("non-transactional lifecycle mutation rejected")
	}
	m.applyLifecycle(id, state, supersededBy)
	return nil
}

func (m *mockConsolidateRepository) SetVerbatimLifecycleTx(_ context.Context, _ *sql.Tx, id uuid.UUID, state string, supersededBy *uuid.UUID) error {
	m.transactionalLifecycleCalls++
	m.applyLifecycle(id, state, supersededBy)
	return nil
}

func (m *mockConsolidateRepository) SupersedeConsolidationSourceTx(ctx context.Context, tx *sql.Tx, source *entities.Verbatim, _ uuid.UUID, id uuid.UUID, _ time.Time) error {
	m.claimOrder = append(m.claimOrder, source.ID)
	return m.SetVerbatimLifecycleTx(ctx, tx, source.ID, entities.LifecycleSuperseded, &id)
}

func (m *mockConsolidateRepository) ClaimConsolidationRevocationTx(ctx context.Context, tx *sql.Tx, synthesis *entities.Verbatim) (bool, error) {
	if synthesis.LifecycleState == entities.LifecycleContested {
		if synthesis.Metadata["consolidation_revoked"] == true {
			return true, nil
		}
		return false, errors.New("unrelated contested synthesis")
	}
	if synthesis.LifecycleState != entities.LifecycleActive {
		return false, errors.New("synthesis not active")
	}
	synthesis.Metadata["consolidation_revoked"] = true
	return false, m.SetVerbatimLifecycleTx(ctx, tx, synthesis.ID, entities.LifecycleContested, nil)
}

func (m *mockConsolidateRepository) RestoreConsolidationSourceTx(ctx context.Context, tx *sql.Tx, id, synthesisID uuid.UUID) error {
	m.restoreOrder = append(m.restoreOrder, id)
	v, err := m.GetVerbatimByID(ctx, id)
	if err != nil {
		return err
	}
	synthesis, err := m.GetVerbatimByID(ctx, synthesisID)
	if err != nil {
		return err
	}
	if !(v.LifecycleState == entities.LifecycleSuperseded && v.SupersededBy != nil && *v.SupersededBy == synthesisID) && !(v.LifecycleState == entities.LifecycleActive && synthesis.LifecycleState == entities.LifecycleContested) {
		return errors.New("source no longer belongs to synthesis")
	}
	return m.SetVerbatimLifecycleTx(ctx, tx, id, entities.LifecycleActive, nil)
}

func (m *mockConsolidateRepository) SyncBeliefSourceTx(context.Context, *sql.Tx, uuid.UUID, *entities.Belief) error {
	return nil
}

func (m *mockConsolidateRepository) applyLifecycle(id uuid.UUID, state string, supersededBy *uuid.UUID) {
	verbatim := m.verbatims[id]
	if verbatim == nil && m.getVerbatimFunc != nil {
		verbatim, _ = m.getVerbatimFunc(context.Background(), id)
	}
	if verbatim != nil {
		verbatim.LifecycleState = state
		verbatim.SupersededBy = supersededBy
	}
}

// Add missing methods to satisfy the full Repository interface

func (m *mockConsolidateRepository) DB() *sql.DB { return nil }

func (m *mockConsolidateRepository) Close() error { return nil }

func (m *mockConsolidateRepository) GetCandidatesWithEmbeddings(ctx context.Context, ids []uuid.UUID, wing, room *string) ([]*entities.Candidate, error) {
	return nil, nil
}

func (m *mockConsolidateRepository) GetAllEmbeddings(ctx context.Context) ([]*entities.Embedding, error) {
	return nil, nil
}

func (m *mockConsolidateRepository) SearchLexical(ctx context.Context, query string, limit int, wing, room *string) ([]*entities.Candidate, error) {
	return nil, nil
}

func (m *mockConsolidateRepository) UpdateVerbatimSummary(_ context.Context, _ uuid.UUID, _ string, _ int) error {
	return nil
}

var _ ports.Repository = (*mockConsolidateRepository)(nil)

// mockConsolidateFingerprintExtractor is a minimal FingerprintExtractor for tests.
type mockConsolidateFingerprintExtractor struct{}

func (m *mockConsolidateFingerprintExtractor) ExtractPipeline(ctx context.Context, verbatim *entities.Verbatim, forcedType *valueobjects.MemoryType) (*entities.Fingerprint, *entities.Embedding, error) {
	memType := valueobjects.TypeFact
	if forcedType != nil {
		memType = *forcedType
	}
	fp := entities.NewFingerprint(verbatim.ID, memType, "test-model")
	emb := entities.NewEmbedding(verbatim.ID, "test-model", make([]float32, 4))
	return fp, emb, nil
}

func (m *mockConsolidateFingerprintExtractor) ModelHash() string { return "test-model" }

func (m *mockConsolidateFingerprintExtractor) DetectCausalRelations(ctx context.Context, newFp *entities.Fingerprint, recentFps []*entities.Fingerprint, verbatimContent string) ([]*entities.CausalEdge, error) {
	return nil, nil
}

func (m *mockConsolidateFingerprintExtractor) Encode(ctx context.Context, text string) ([]float32, error) {
	return make([]float32, 4), nil
}

func (m *mockConsolidateFingerprintExtractor) Summarize(ctx context.Context, texts []string) (string, error) {
	return "consolidated fact", nil
}

var _ ports.Extractor = (*mockConsolidateFingerprintExtractor)(nil) //nolint:staticcheck // test double covers the legacy composite interface

// buildConsolidateNote creates a TimelineItem, Verbatim, and Embedding tuple with the
// given embedding vector for use in consolidation tests.
func buildConsolidateNote(id uuid.UUID, content string, emb []float32) (
	item *valueobjects.TimelineItem, verbatim *entities.Verbatim, embedding *entities.Embedding,
) {
	item = &valueobjects.TimelineItem{
		ID:       id.String(),
		CursorID: uuid.NewString(),
		Summary:  "summary of " + content,
		Type:     valueobjects.TypeSessionNote,
	}
	verbatim = &entities.Verbatim{
		ID:      id,
		Content: content,
		Wing:    "test-wing",
	}
	embedding = entities.NewEmbedding(id, "test-model", emb)
	return
}

// TestConsolidate_FewerThanTwoNotes verifies the early-return path when there is
// nothing to consolidate.
func TestConsolidate_FewerThanTwoNotes(t *testing.T) {
	ctx := context.Background()

	id1 := uuid.New()
	item1, v1, e1 := buildConsolidateNote(id1, "only one note", []float32{1, 0, 0, 0})

	repo := &mockConsolidateRepository{
		mockStoreRepository: newMockStoreRepository(),
		getTimelineFunc: func(_ context.Context, _ string, _ *string, _ *valueobjects.MemoryType, _, _ *string, _ int, _ *string) ([]*valueobjects.TimelineItem, error) {
			return []*valueobjects.TimelineItem{item1}, nil
		},
		getVerbatimFunc: func(_ context.Context, id uuid.UUID) (*entities.Verbatim, error) {
			if id == id1 {
				return v1, nil
			}
			return nil, errors.New("not found")
		},
		getEmbeddingFunc: func(_ context.Context, id uuid.UUID) (*entities.Embedding, error) {
			if id == id1 {
				return e1, nil
			}
			return nil, errors.New("not found")
		},
	}

	uc := NewConsolidateMemories(repo, &mockConsolidateVectorStore{}, nil, &mockConsolidateFingerprintExtractor{})
	out, err := uc.Execute(ctx, ConsolidateMemoriesInput{Wing: "test-wing"})
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if out.ConsolidatedCount != 0 {
		t.Errorf("ConsolidatedCount: want 0, got %d", out.ConsolidatedCount)
	}
	if out.RemovedCount != 0 {
		t.Errorf("RemovedCount: want 0, got %d", out.RemovedCount)
	}
}

// TestConsolidate_SimilarNotesAreMerged verifies that two notes with identical
// embeddings (cosine similarity = 1.0 ≥ default threshold 0.92) are consolidated.
func TestConsolidate_SimilarNotesAreMerged(t *testing.T) {
	ctx := context.Background()

	id1, id2 := uuid.MustParse("ffffffff-ffff-4fff-8fff-ffffffffffff"), uuid.MustParse("00000000-0000-4000-8000-000000000001")
	// Both notes have the same embedding direction → cosine similarity = 1.0
	sameVec := []float32{1, 0, 0, 0}
	item1, v1, e1 := buildConsolidateNote(id1, "first similar note", sameVec)
	item2, v2, e2 := buildConsolidateNote(id2, "second similar note", sameVec)
	now := time.Now()
	early, late := now.Add(-2*time.Hour), now.Add(-time.Hour)
	soon, later := now.Add(time.Hour), now.Add(2*time.Hour)
	v1.ValidFrom, v1.ValidUntil = &early, &soon
	v2.ValidFrom, v2.ValidUntil = &late, &later

	verbatims := map[uuid.UUID]*entities.Verbatim{id1: v1, id2: v2}
	embeddings := map[uuid.UUID]*entities.Embedding{id1: e1, id2: e2}

	addCandidateCalled := false
	deletedFromIndex := make(map[uuid.UUID]bool)
	vs := &mockStoreVectorStore{}

	var removedIDs []uuid.UUID

	repo := &mockConsolidateRepository{
		mockStoreRepository: newMockStoreRepository(),
		getTimelineFunc: func(_ context.Context, _ string, _ *string, _ *valueobjects.MemoryType, _, _ *string, _ int, _ *string) ([]*valueobjects.TimelineItem, error) {
			return []*valueobjects.TimelineItem{item1, item2}, nil
		},
		getVerbatimFunc: func(_ context.Context, id uuid.UUID) (*entities.Verbatim, error) {
			if v, ok := verbatims[id]; ok {
				return v, nil
			}
			return nil, errors.New("not found")
		},
		getEmbeddingFunc: func(_ context.Context, id uuid.UUID) (*entities.Embedding, error) {
			if e, ok := embeddings[id]; ok {
				return e, nil
			}
			return nil, errors.New("not found")
		},
		clearByIDsFunc: func(_ context.Context, ids []uuid.UUID) (int, error) {
			removedIDs = append(removedIDs, ids...)
			return len(ids), nil
		},
	}

	// Use a capturing vector store to verify AddCandidate is called.
	capturingVS := &mockConsolidateVectorStore{
		addFunc: func(_ context.Context, _ *entities.Candidate) error {
			addCandidateCalled = true
			return nil
		},
		deleteFunc: func(_ context.Context, id uuid.UUID) error {
			deletedFromIndex[id] = true
			return nil
		},
	}
	_ = vs

	uc := NewConsolidateMemories(repo, capturingVS, nil, &mockConsolidateFingerprintExtractor{})
	out, err := uc.Execute(ctx, ConsolidateMemoriesInput{Wing: "test-wing"})
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}

	if out.ConsolidatedCount != 1 {
		t.Errorf("ConsolidatedCount: want 1, got %d", out.ConsolidatedCount)
	}
	if out.RemovedCount != 2 {
		t.Errorf("RemovedCount: want 2, got %d", out.RemovedCount)
	}
	for _, synthesis := range repo.mockStoreRepository.verbatims {
		if synthesis.ValidFrom == nil || !synthesis.ValidFrom.Equal(late) || synthesis.ValidUntil == nil || !synthesis.ValidUntil.Equal(soon) {
			t.Errorf("synthesis validity = %v to %v, want %v to %v", synthesis.ValidFrom, synthesis.ValidUntil, late, soon)
		}
	}
	if addCandidateCalled || len(deletedFromIndex) != 0 || capturingVS.rebuildCalls != 1 {
		t.Errorf("consolidation must rebuild without stale deltas: add=%t deletes=%d rebuilds=%d", addCandidateCalled, len(deletedFromIndex), capturingVS.rebuildCalls)
	}
	if len(removedIDs) != 0 {
		t.Errorf("source rows must not be destructively removed, got %d IDs", len(removedIDs))
	}
	if repo.transactionalLifecycleCalls != 2 {
		t.Errorf("expected 2 transactional lifecycle transitions, got %d", repo.transactionalLifecycleCalls)
	}
	if len(repo.claimOrder) != 2 || repo.claimOrder[0] != id2 || repo.claimOrder[1] != id1 {
		t.Errorf("claim order = %v", repo.claimOrder)
	}
	if v1.LifecycleState != entities.LifecycleSuperseded || v2.LifecycleState != entities.LifecycleSuperseded {
		t.Errorf("source lifecycle states = %q/%q, want superseded/superseded", v1.LifecycleState, v2.LifecycleState)
	}

}

// TestConsolidate_DissimilarNotesAreNotMerged verifies that orthogonal notes
// (cosine similarity = 0.0) do not form a cluster.
func TestConsolidate_DissimilarNotesAreNotMerged(t *testing.T) {
	ctx := context.Background()

	id1, id2 := uuid.New(), uuid.New()
	// Orthogonal vectors → cosine similarity = 0.0 < default threshold 0.92
	item1, v1, e1 := buildConsolidateNote(id1, "note about topic A", []float32{1, 0, 0, 0})
	item2, v2, e2 := buildConsolidateNote(id2, "note about topic B", []float32{0, 1, 0, 0})

	verbatims := map[uuid.UUID]*entities.Verbatim{id1: v1, id2: v2}
	embeddings := map[uuid.UUID]*entities.Embedding{id1: e1, id2: e2}

	repo := &mockConsolidateRepository{
		mockStoreRepository: newMockStoreRepository(),
		getTimelineFunc: func(_ context.Context, _ string, _ *string, _ *valueobjects.MemoryType, _, _ *string, _ int, _ *string) ([]*valueobjects.TimelineItem, error) {
			return []*valueobjects.TimelineItem{item1, item2}, nil
		},
		getVerbatimFunc: func(_ context.Context, id uuid.UUID) (*entities.Verbatim, error) {
			if v, ok := verbatims[id]; ok {
				return v, nil
			}
			return nil, errors.New("not found")
		},
		getEmbeddingFunc: func(_ context.Context, id uuid.UUID) (*entities.Embedding, error) {
			if e, ok := embeddings[id]; ok {
				return e, nil
			}
			return nil, errors.New("not found")
		},
	}

	uc := NewConsolidateMemories(repo, &mockConsolidateVectorStore{}, nil, &mockConsolidateFingerprintExtractor{})
	out, err := uc.Execute(ctx, ConsolidateMemoriesInput{Wing: "test-wing"})
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}

	if out.ConsolidatedCount != 0 {
		t.Errorf("ConsolidatedCount: want 0, got %d", out.ConsolidatedCount)
	}
	if out.RemovedCount != 0 {
		t.Errorf("RemovedCount: want 0, got %d", out.RemovedCount)
	}
}

func TestConsolidateReadsEveryCandidatePage(t *testing.T) {
	ctx := context.Background()
	id1, id2 := uuid.New(), uuid.New()
	item1, verbatim1, embedding1 := buildConsolidateNote(id1, "note on topic one", []float32{1, 0, 0, 0})
	item2, verbatim2, embedding2 := buildConsolidateNote(id2, "note on topic two", []float32{0, 1, 0, 0})
	cursor := &valueobjects.ConsolidationCandidateCursor{ExtractedAt: 12.5, FingerprintID: uuid.New()}
	pageCalls := 0
	repo := &mockConsolidateRepository{
		mockStoreRepository: newMockStoreRepository(),
		listActiveCandidatesFunc: func(_ context.Context, wing string, limit int, after *valueobjects.ConsolidationCandidateCursor) (valueobjects.ConsolidationCandidatePage, error) {
			pageCalls++
			if wing != "test-wing" || limit != consolidationCandidatePageSize {
				t.Fatalf("candidate query scope = %q/%d, want test-wing/%d", wing, limit, consolidationCandidatePageSize)
			}
			switch pageCalls {
			case 1:
				if after != nil {
					t.Fatalf("first page cursor = %#v, want nil", after)
				}
				return valueobjects.ConsolidationCandidatePage{Items: []*valueobjects.TimelineItem{item1}, Next: cursor}, nil
			case 2:
				if after == nil || after.ExtractedAt != cursor.ExtractedAt || after.FingerprintID != cursor.FingerprintID {
					t.Fatalf("second page cursor = %#v, want %#v", after, cursor)
				}
				return valueobjects.ConsolidationCandidatePage{Items: []*valueobjects.TimelineItem{item2}}, nil
			default:
				t.Fatalf("unexpected page call %d", pageCalls)
				return valueobjects.ConsolidationCandidatePage{}, nil
			}
		},
		getVerbatimFunc: func(_ context.Context, id uuid.UUID) (*entities.Verbatim, error) {
			if id == id1 {
				return verbatim1, nil
			}
			return verbatim2, nil
		},
		getEmbeddingFunc: func(_ context.Context, id uuid.UUID) (*entities.Embedding, error) {
			if id == id1 {
				return embedding1, nil
			}
			return embedding2, nil
		},
	}
	uc := NewConsolidateMemories(repo, &mockConsolidateVectorStore{}, nil, &mockConsolidateFingerprintExtractor{})
	if _, err := uc.Execute(ctx, ConsolidateMemoriesInput{Wing: "test-wing"}); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if pageCalls != 2 {
		t.Fatalf("candidate pages read = %d, want 2", pageCalls)
	}
}

// TestConsolidate_GetTimelineError verifies that a repository error on GetTimeline
// is propagated as an error from Execute.
func TestConsolidate_GetTimelineError(t *testing.T) {
	ctx := context.Background()
	want := errors.New("timeline unavailable")

	repo := &mockConsolidateRepository{
		mockStoreRepository: newMockStoreRepository(),
		getTimelineFunc: func(_ context.Context, _ string, _ *string, _ *valueobjects.MemoryType, _, _ *string, _ int, _ *string) ([]*valueobjects.TimelineItem, error) {
			return nil, want
		},
	}

	uc := NewConsolidateMemories(repo, &mockConsolidateVectorStore{}, nil, &mockConsolidateFingerprintExtractor{})
	_, err := uc.Execute(ctx, ConsolidateMemoriesInput{Wing: "test-wing"})
	if err == nil {
		t.Fatal("expected error when GetTimeline fails")
	}
	if !errors.Is(err, want) {
		t.Errorf("expected error wrapping %q, got %q", want, err)
	}
}

// TestConsolidate_CustomThreshold verifies that a custom similarity threshold is respected.
func TestConsolidate_CustomThreshold(t *testing.T) {
	ctx := context.Background()

	id1, id2 := uuid.New(), uuid.New()
	// Cosine similarity ≈ 0.71 (45° apart) — above 0.5 but below 0.92 (default)
	item1, v1, e1 := buildConsolidateNote(id1, "note A", []float32{1, 1, 0, 0})
	item2, v2, e2 := buildConsolidateNote(id2, "note B", []float32{1, 0, 0, 0})

	verbatims := map[uuid.UUID]*entities.Verbatim{id1: v1, id2: v2}
	embeddings := map[uuid.UUID]*entities.Embedding{id1: e1, id2: e2}

	repo := &mockConsolidateRepository{
		mockStoreRepository: newMockStoreRepository(),
		getTimelineFunc: func(_ context.Context, _ string, _ *string, _ *valueobjects.MemoryType, _, _ *string, _ int, _ *string) ([]*valueobjects.TimelineItem, error) {
			return []*valueobjects.TimelineItem{item1, item2}, nil
		},
		getVerbatimFunc: func(_ context.Context, id uuid.UUID) (*entities.Verbatim, error) {
			if v, ok := verbatims[id]; ok {
				return v, nil
			}
			return nil, errors.New("not found")
		},
		getEmbeddingFunc: func(_ context.Context, id uuid.UUID) (*entities.Embedding, error) {
			if e, ok := embeddings[id]; ok {
				return e, nil
			}
			return nil, errors.New("not found")
		},
	}

	ucLow := NewConsolidateMemories(repo, &mockConsolidateVectorStore{}, nil, &mockConsolidateFingerprintExtractor{})
	outLow, err := ucLow.Execute(ctx, ConsolidateMemoriesInput{Wing: "test-wing", SimilarityThreshold: 0.5})
	if err != nil {
		t.Fatalf("Execute (low threshold) failed: %v", err)
	}
	// At threshold 0.5, the two notes SHOULD cluster.
	if outLow.ConsolidatedCount != 1 {
		t.Errorf("threshold=0.5: ConsolidatedCount want 1, got %d", outLow.ConsolidatedCount)
	}

	ucHigh := NewConsolidateMemories(repo, &mockConsolidateVectorStore{}, nil, &mockConsolidateFingerprintExtractor{})
	outHigh, err := ucHigh.Execute(ctx, ConsolidateMemoriesInput{Wing: "test-wing", SimilarityThreshold: 0.99})
	if err != nil {
		t.Fatalf("Execute (high threshold) failed: %v", err)
	}
	// At threshold 0.99, cosine ≈ 0.71 is below → no cluster.
	if outHigh.ConsolidatedCount != 0 {
		t.Errorf("threshold=0.99: ConsolidatedCount want 0, got %d", outHigh.ConsolidatedCount)
	}
}

// mockConsolidateVectorStore captures AddCandidate calls for consolidation tests.
type mockConsolidateVectorStore struct {
	addFunc      func(ctx context.Context, c *entities.Candidate) error
	deleteFunc   func(ctx context.Context, id uuid.UUID) error
	rebuildFunc  func(ctx context.Context) error
	rebuildCalls int
}

func (m *mockConsolidateVectorStore) Search(ctx context.Context, vector []float32, limit int, wing, room *string) ([]*entities.Candidate, error) {
	return nil, nil
}
func (m *mockConsolidateVectorStore) SearchLexical(ctx context.Context, query string, limit int, wing, room *string) ([]*entities.Candidate, error) {
	return nil, nil
}
func (m *mockConsolidateVectorStore) AddCandidate(ctx context.Context, c *entities.Candidate) error {
	if m.addFunc != nil {
		return m.addFunc(ctx, c)
	}
	return nil
}
func (m *mockConsolidateVectorStore) Delete(ctx context.Context, id uuid.UUID) error {
	if m.deleteFunc != nil {
		return m.deleteFunc(ctx, id)
	}
	return nil
}
func (m *mockConsolidateVectorStore) ClearAll(ctx context.Context) error { return nil }
func (m *mockConsolidateVectorStore) ClearByRoom(ctx context.Context, wing string, room *string) error {
	return nil
}
func (m *mockConsolidateVectorStore) Rebuild(ctx context.Context) error {
	m.rebuildCalls++
	if m.rebuildFunc != nil {
		return m.rebuildFunc(ctx)
	}
	return nil
}

var _ ports.VectorStore = (*mockConsolidateVectorStore)(nil)

func TestRevokeConsolidationUsesAtomicLifecycleTransaction(t *testing.T) {
	ctx := context.Background()
	sourceID := uuid.New()
	synthesisID := uuid.New()
	source := &entities.Verbatim{ID: sourceID, LifecycleState: entities.LifecycleSuperseded, SupersededBy: &synthesisID}
	synthesis := &entities.Verbatim{
		ID:             synthesisID,
		LifecycleState: entities.LifecycleActive,
		Metadata:       map[string]any{"consolidated_from": []string{sourceID.String()}},
	}
	repo := &mockConsolidateRepository{
		mockStoreRepository:             newMockStoreRepository(),
		rejectNonTransactionalLifecycle: true,
		getVerbatimFunc: func(_ context.Context, id uuid.UUID) (*entities.Verbatim, error) {
			switch id {
			case sourceID:
				return source, nil
			case synthesisID:
				return synthesis, nil
			default:
				return nil, errors.New("memory not found")
			}
		},
	}
	repo.verbatims[sourceID] = source
	repo.verbatims[synthesisID] = synthesis
	repo.fingerprints[uuid.New()] = entities.NewFingerprint(sourceID, valueobjects.TypeFact, "test-model")

	vectorStore := &mockConsolidateVectorStore{}
	if err := NewRevokeConsolidation(repo, vectorStore).Execute(ctx, synthesisID); err != nil {
		t.Fatalf("first revoke failed: %v", err)
	}
	if err := NewRevokeConsolidation(repo, vectorStore).Execute(ctx, synthesisID); err != nil {
		t.Fatalf("second revoke should be idempotent: %v", err)
	}
	if repo.transactionalLifecycleCalls != 2 {
		t.Errorf("transactional lifecycle calls = %d, want 2", repo.transactionalLifecycleCalls)
	}
	if source.LifecycleState != entities.LifecycleActive {
		t.Errorf("source lifecycle = %q, want active", source.LifecycleState)
	}
	if synthesis.LifecycleState != entities.LifecycleContested {
		t.Errorf("synthesis lifecycle = %q, want contested", synthesis.LifecycleState)
	}
	if vectorStore.rebuildCalls != 2 {
		t.Errorf("vector rebuild calls = %d, want one per idempotent revoke", vectorStore.rebuildCalls)
	}
}

func TestRevokeConsolidationRejectsMalformedSourceBeforeMutation(t *testing.T) {
	ctx := context.Background()
	synthesisID := uuid.New()
	synthesis := &entities.Verbatim{
		ID:             synthesisID,
		LifecycleState: entities.LifecycleActive,
		Metadata:       map[string]any{"consolidated_from": []any{"not-a-uuid"}},
	}
	repo := &mockConsolidateRepository{
		mockStoreRepository: newMockStoreRepository(),
		getVerbatimFunc: func(_ context.Context, id uuid.UUID) (*entities.Verbatim, error) {
			if id == synthesisID {
				return synthesis, nil
			}
			return nil, errors.New("memory not found")
		},
	}
	if err := NewRevokeConsolidation(repo, &mockConsolidateVectorStore{}).Execute(ctx, synthesisID); err == nil {
		t.Fatal("expected malformed source metadata to fail")
	}
	if repo.transactionalLifecycleCalls != 0 {
		t.Fatalf("lifecycle writes = %d, want none", repo.transactionalLifecycleCalls)
	}
	if synthesis.LifecycleState != entities.LifecycleActive {
		t.Fatalf("synthesis lifecycle = %q, want unchanged active", synthesis.LifecycleState)
	}
}

func TestRevokeConsolidationReportsCommittedRepairFailure(t *testing.T) {
	ctx := context.Background()
	sourceID := uuid.New()
	synthesisID := uuid.New()
	source := &entities.Verbatim{ID: sourceID, LifecycleState: entities.LifecycleSuperseded, SupersededBy: &synthesisID}
	synthesis := &entities.Verbatim{ID: synthesisID, LifecycleState: entities.LifecycleActive, Metadata: map[string]any{"consolidated_from": []string{sourceID.String()}}}
	repo := &mockConsolidateRepository{
		mockStoreRepository: newMockStoreRepository(),
		getVerbatimFunc: func(_ context.Context, id uuid.UUID) (*entities.Verbatim, error) {
			if id == sourceID {
				return source, nil
			}
			if id == synthesisID {
				return synthesis, nil
			}
			return nil, errors.New("memory not found")
		},
	}
	repo.verbatims[sourceID] = source
	repo.fingerprints[uuid.New()] = entities.NewFingerprint(sourceID, valueobjects.TypeFact, "test-model")
	vectorStore := &mockConsolidateVectorStore{rebuildFunc: func(context.Context) error { return errors.New("rebuild failed") }}
	if err := NewRevokeConsolidation(repo, vectorStore).Execute(ctx, synthesisID); err == nil || !strings.Contains(err.Error(), "committed") || !strings.Contains(err.Error(), "retry") || !strings.Contains(err.Error(), sourceID.String()) {
		t.Fatalf("expected truthful committed repair error, got %v", err)
	}
	if source.LifecycleState != entities.LifecycleActive || synthesis.LifecycleState != entities.LifecycleContested {
		t.Fatalf("SQL lifecycle not committed: source=%q synthesis=%q", source.LifecycleState, synthesis.LifecycleState)
	}
	vectorStore.rebuildFunc = nil
	if err := NewRevokeConsolidation(repo, vectorStore).Execute(ctx, synthesisID); err != nil {
		t.Fatalf("retry after repair failure failed: %v", err)
	}
}

func TestConsolidateExcludesTemporallyInvalidSources(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		name        string
		from, until *time.Time
	}{
		{name: "future", from: func() *time.Time { v := now.Add(time.Hour); return &v }()},
		{name: "expired", until: func() *time.Time { v := now.Add(-time.Hour); return &v }()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id1, id2 := uuid.New(), uuid.New()
			item1, v1, e1 := buildConsolidateNote(id1, "current", []float32{1, 0})
			item2, v2, e2 := buildConsolidateNote(id2, "invalid", []float32{1, 0})
			v2.ValidFrom, v2.ValidUntil = tc.from, tc.until
			vs := map[uuid.UUID]*entities.Verbatim{id1: v1, id2: v2}
			es := map[uuid.UUID]*entities.Embedding{id1: e1, id2: e2}
			repo := &mockConsolidateRepository{mockStoreRepository: newMockStoreRepository(),
				getTimelineFunc: func(context.Context, string, *string, *valueobjects.MemoryType, *string, *string, int, *string) ([]*valueobjects.TimelineItem, error) {
					return []*valueobjects.TimelineItem{item1, item2}, nil
				},
				getVerbatimFunc:  func(_ context.Context, id uuid.UUID) (*entities.Verbatim, error) { return vs[id], nil },
				getEmbeddingFunc: func(_ context.Context, id uuid.UUID) (*entities.Embedding, error) { return es[id], nil },
			}
			out, err := NewConsolidateMemories(repo, &mockConsolidateVectorStore{}, nil, &mockConsolidateFingerprintExtractor{}).Execute(context.Background(), ConsolidateMemoriesInput{Wing: "test-wing"})
			if err != nil {
				t.Fatal(err)
			}
			if out.ConsolidatedCount != 0 {
				t.Fatalf("invalid source consolidated: %+v", out)
			}
		})
	}
}

func TestRevocationLocksSourcesInUUIDOrder(t *testing.T) {
	ctx := context.Background()
	low := uuid.MustParse("00000000-0000-4000-8000-000000000001")
	high := uuid.MustParse("ffffffff-ffff-4fff-8fff-ffffffffffff")
	synthID := uuid.New()
	synth := &entities.Verbatim{ID: synthID, LifecycleState: entities.LifecycleActive, Metadata: map[string]any{"consolidated_from": []string{high.String(), low.String()}}}
	a := &entities.Verbatim{ID: low, LifecycleState: entities.LifecycleSuperseded, SupersededBy: &synthID}
	b := &entities.Verbatim{ID: high, LifecycleState: entities.LifecycleSuperseded, SupersededBy: &synthID}
	values := map[uuid.UUID]*entities.Verbatim{low: a, high: b, synthID: synth}
	repo := &mockConsolidateRepository{mockStoreRepository: newMockStoreRepository(), getVerbatimFunc: func(_ context.Context, id uuid.UUID) (*entities.Verbatim, error) { return values[id], nil }}
	if err := NewRevokeConsolidation(repo, &mockConsolidateVectorStore{}).Execute(ctx, synthID); err != nil {
		t.Fatal(err)
	}
	if len(repo.restoreOrder) != 2 || repo.restoreOrder[0] != low || repo.restoreOrder[1] != high {
		t.Fatalf("restore order = %v", repo.restoreOrder)
	}
}

func (*mockConsolidateRepository) ClaimMemoryTx(context.Context, *sql.Tx, *entities.Verbatim, *entities.Fingerprint, ports.ClaimMode) (*ports.StoredMemory, error) {
	return nil, nil
}
