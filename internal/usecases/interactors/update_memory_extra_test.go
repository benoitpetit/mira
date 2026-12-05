package interactors

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	_ "github.com/benoitpetit/go-sqlcipher/v4"
	"github.com/benoitpetit/mira/internal/domain/entities"
	"github.com/benoitpetit/mira/internal/domain/valueobjects"
	"github.com/benoitpetit/mira/internal/usecases/ports"
	"github.com/google/uuid"
)

// ── mock repo for update extra tests ─────────────────────────────────────────

// updateMockRepo is a fully in-memory repository for UpdateMemory unit tests.
// It lets callers inject errors for specific operations.
type updateMockRepo struct {
	verbatims         map[uuid.UUID]*entities.Verbatim
	fingerprints      map[uuid.UUID]*entities.Fingerprint
	embeddings        map[uuid.UUID]*entities.Embedding
	getVerbatimErr    error
	getFingerprintErr error
	beginErr          error
	beginReturnsNil   bool
	deleteVerbatimErr error
	storeFpErr        error
	storeEmbErr       error
	beginRolledBack   bool // returns a pre-rolled-back tx so Commit fails
}

func newUpdateMockRepo() *updateMockRepo {
	return &updateMockRepo{
		verbatims:    make(map[uuid.UUID]*entities.Verbatim),
		fingerprints: make(map[uuid.UUID]*entities.Fingerprint),
		embeddings:   make(map[uuid.UUID]*entities.Embedding),
	}
}

func seedUpdateMockRepo(repo *updateMockRepo, id uuid.UUID, content, wing string) {
	repo.verbatims[id] = &entities.Verbatim{ID: id, Content: content, Wing: wing}
	repo.fingerprints[id] = entities.NewFingerprint(id, valueobjects.TypeFact, "test-hash")
}

func (r *updateMockRepo) Begin() (*sql.Tx, error) {
	if r.beginErr != nil {
		return nil, r.beginErr
	}
	if r.beginReturnsNil {
		return nil, nil
	}
	if r.beginRolledBack {
		db, _ := sql.Open("sqlite3", ":memory:")
		tx, _ := db.Begin()
		_ = tx.Rollback()
		return tx, nil
	}
	return testDB.Begin()
}

func (r *updateMockRepo) GetVerbatimByID(_ context.Context, id uuid.UUID) (*entities.Verbatim, error) {
	if r.getVerbatimErr != nil {
		return nil, r.getVerbatimErr
	}
	v, ok := r.verbatims[id]
	if !ok {
		return nil, errors.New("verbatim not found")
	}
	return v, nil
}

func (r *updateMockRepo) DeleteVerbatimByID(_ context.Context, id uuid.UUID) error {
	if r.deleteVerbatimErr != nil {
		return r.deleteVerbatimErr
	}
	delete(r.verbatims, id)
	return nil
}

func (r *updateMockRepo) DeleteVerbatimByIDTx(_ context.Context, _ *sql.Tx, id uuid.UUID) error {
	if r.deleteVerbatimErr != nil {
		return r.deleteVerbatimErr
	}
	delete(r.verbatims, id)
	return nil
}

func (r *updateMockRepo) StoreVerbatim(_ context.Context, v *entities.Verbatim) error {
	r.verbatims[v.ID] = v
	return nil
}
func (r *updateMockRepo) StoreVerbatimTx(_ context.Context, _ *sql.Tx, v *entities.Verbatim) error {
	r.verbatims[v.ID] = v
	return nil
}

func (r *updateMockRepo) StoreFingerprint(_ context.Context, fp *entities.Fingerprint) error {
	if r.storeFpErr != nil {
		return r.storeFpErr
	}
	r.fingerprints[fp.VerbatimID] = fp
	return nil
}
func (r *updateMockRepo) StoreFingerprintTx(_ context.Context, _ *sql.Tx, fp *entities.Fingerprint) error {
	if r.storeFpErr != nil {
		return r.storeFpErr
	}
	r.fingerprints[fp.VerbatimID] = fp
	return nil
}

func (r *updateMockRepo) StoreEmbedding(_ context.Context, emb *entities.Embedding) error {
	if r.storeEmbErr != nil {
		return r.storeEmbErr
	}
	r.embeddings[emb.ID] = emb
	return nil
}
func (r *updateMockRepo) StoreEmbeddingTx(_ context.Context, _ *sql.Tx, emb *entities.Embedding) error {
	if r.storeEmbErr != nil {
		return r.storeEmbErr
	}
	r.embeddings[emb.ID] = emb
	return nil
}

// Stubs for remaining interface methods.
func (r *updateMockRepo) GetFingerprintByID(_ context.Context, _ uuid.UUID) (*entities.Fingerprint, error) {
	return nil, nil
}
func (r *updateMockRepo) GetFingerprintByVerbatimID(_ context.Context, verbatimID uuid.UUID) (*entities.Fingerprint, error) {
	if r.getFingerprintErr != nil {
		return nil, r.getFingerprintErr
	}
	fp, ok := r.fingerprints[verbatimID]
	if !ok {
		return nil, errors.New("fingerprint not found")
	}
	return fp, nil
}
func (r *updateMockRepo) GetRecentFingerprintsByWing(_ context.Context, _ string, _ uuid.UUID, _ int) ([]*entities.Fingerprint, error) {
	return nil, nil
}
func (r *updateMockRepo) GetRecentFingerprintsByWingTx(_ context.Context, _ *sql.Tx, _ string, _ uuid.UUID, _ int) ([]*entities.Fingerprint, error) {
	return nil, nil
}
func (r *updateMockRepo) GetEmbeddingByID(_ context.Context, _ uuid.UUID) (*entities.Embedding, error) {
	return nil, nil
}
func (r *updateMockRepo) AddNode(_ context.Context, _ *entities.CausalNode) error { return nil }
func (r *updateMockRepo) AddNodeTx(_ context.Context, _ *sql.Tx, _ *entities.CausalNode) error {
	return nil
}
func (r *updateMockRepo) AddEdge(_ context.Context, _ *entities.CausalEdge) error { return nil }
func (r *updateMockRepo) AddEdgeTx(_ context.Context, _ *sql.Tx, _ *entities.CausalEdge) error {
	return nil
}
func (r *updateMockRepo) HasEdge(_ context.Context, _, _ uuid.UUID) bool { return false }
func (r *updateMockRepo) GetChain(_ context.Context, _ uuid.UUID, _, _ int) ([]*entities.CausalNode, bool, error) {
	return nil, false, nil
}
func (r *updateMockRepo) GetConsequences(_ context.Context, _ uuid.UUID, _, _ int) ([]*entities.CausalNode, bool, error) {
	return nil, false, nil
}
func (r *updateMockRepo) GetParents(_ context.Context, _ uuid.UUID, _ ...valueobjects.RelationType) ([]*entities.CausalNode, error) {
	return nil, nil
}
func (r *updateMockRepo) GetChildren(_ context.Context, _ uuid.UUID, _ ...valueobjects.RelationType) ([]*entities.CausalNode, error) {
	return nil, nil
}
func (r *updateMockRepo) RegisterModel(_ context.Context, _ *entities.EmbeddingModel) error {
	return nil
}
func (r *updateMockRepo) GetAllModels(_ context.Context) ([]string, error) { return nil, nil }
func (r *updateMockRepo) GetStats(_ context.Context) (*valueobjects.Stats, error) {
	return nil, nil
}
func (r *updateMockRepo) GetTimeline(_ context.Context, _ string, _ *string, _ *valueobjects.MemoryType, _, _ *string, _ int, _ *string) ([]*valueobjects.TimelineItem, error) {
	return nil, nil
}
func (r *updateMockRepo) ArchiveOldMemories(_ context.Context) (*valueobjects.ArchiveResult, error) {
	return nil, nil
}
func (r *updateMockRepo) ClearAll(_ context.Context) error { return nil }
func (r *updateMockRepo) ClearByRoom(_ context.Context, _ string, _ *string) (int, error) {
	return 0, nil
}
func (r *updateMockRepo) ClearByIDs(_ context.Context, _ []uuid.UUID) (int, error) {
	return 0, nil
}
func (r *updateMockRepo) StoreTags(_ context.Context, _ uuid.UUID, _ []string, _ string) error {
	return nil
}
func (r *updateMockRepo) GetVerbatimsByTags(_ context.Context, _ []string, _ int) ([]uuid.UUID, error) {
	return nil, nil
}
func (r *updateMockRepo) GetTagsForVerbatim(_ context.Context, _ uuid.UUID) ([]string, error) {
	return nil, nil
}

func (r *updateMockRepo) SaveAuditLog(_ context.Context, _ *entities.AuditLog) error {
	return nil
}

func (r *updateMockRepo) ListAuditLogs(_ context.Context, _, _ int) ([]*entities.AuditLog, error) {
	return nil, nil
}

func (r *updateMockRepo) GetPolicyByTokenHash(_ context.Context, _ string) (*entities.AccessPolicy, error) {
	return nil, nil
}

func (r *updateMockRepo) SavePolicy(_ context.Context, _ *entities.AccessPolicy) error {
	return nil
}

func (r *updateMockRepo) DeletePolicy(_ context.Context, _ string) error {
	return nil
}

func (r *updateMockRepo) ListPolicies(_ context.Context) ([]*entities.AccessPolicy, error) {
	return nil, nil
}

// Add missing methods to satisfy the full Repository interface

func (r *updateMockRepo) DB() *sql.DB { return testDB }

func (r *updateMockRepo) Close() error { return nil }

func (r *updateMockRepo) GetCandidatesWithEmbeddings(_ context.Context, _ []uuid.UUID, _, _ *string) ([]*entities.Candidate, error) {
	return nil, nil
}

func (r *updateMockRepo) GetAllEmbeddings(_ context.Context) ([]*entities.Embedding, error) {
	return nil, nil
}

func (r *updateMockRepo) SearchLexical(_ context.Context, _ string, _ int, _, _ *string) ([]*entities.Candidate, error) {
	return nil, nil
}

func (r *updateMockRepo) UpdateVerbatimSummary(_ context.Context, _ uuid.UUID, _ string, _ int) error {
	return nil
}

var _ ports.Repository = (*updateMockRepo)(nil)

// errUpdateExtractor makes ExtractPipeline fail.
type errUpdateExtractor struct{ *mockUpdateExtractor }

func (e *errUpdateExtractor) ExtractPipeline(_ context.Context, _ *entities.Verbatim, _ *valueobjects.MemoryType) (*entities.Fingerprint, *entities.Embedding, error) {
	return nil, nil, errors.New("extractor error")
}

// ── Tests ─────────────────────────────────────────────────────────────────────

func TestUpdateMemory_GetVerbatimByIDFailure(t *testing.T) {
	repo := newUpdateMockRepo()
	repo.getVerbatimErr = errors.New("not found")
	uc := NewUpdateMemory(repo, &mockUpdateExtractor{}, &mockUpdateVectorStore{})
	_, err := uc.Execute(context.Background(), UpdateMemoryInput{
		ID:      uuid.New(),
		Content: "new content",
	})
	if err == nil {
		t.Fatal("expected error when verbatim is not found")
	}
}

func TestUpdateMemoryFailsWhenExistingFingerprintIsMissing(t *testing.T) {
	repo := newUpdateMockRepo()
	id := uuid.New()
	repo.verbatims[id] = &entities.Verbatim{ID: id, Content: "original", Wing: "w"}
	uc := NewUpdateMemory(repo, &mockUpdateExtractor{}, &mockUpdateVectorStore{})

	_, err := uc.Execute(context.Background(), UpdateMemoryInput{ID: id, Content: "updated"})
	if err == nil || !strings.Contains(err.Error(), "failed to load existing fingerprint") {
		t.Fatalf("expected missing fingerprint error, got %v", err)
	}
	if repo.verbatims[id].Content != "original" {
		t.Fatalf("missing fingerprint changed original content: %q", repo.verbatims[id].Content)
	}
}

func TestUpdateMemory_ExtractPipelineFailure(t *testing.T) {
	repo := newUpdateMockRepo()
	id := uuid.New()
	seedUpdateMockRepo(repo, id, "original", "w")

	uc := NewUpdateMemory(repo, &errUpdateExtractor{&mockUpdateExtractor{}}, &mockUpdateVectorStore{})
	_, err := uc.Execute(context.Background(), UpdateMemoryInput{ID: id, Content: "new content"})
	if err == nil {
		t.Fatal("expected error when extraction fails")
	}
}

func TestUpdateMemory_BeginTxFailure(t *testing.T) {
	repo := newUpdateMockRepo()
	id := uuid.New()
	seedUpdateMockRepo(repo, id, "original", "w")
	repo.beginErr = errors.New("begin failed")

	uc := NewUpdateMemory(repo, &mockUpdateExtractor{}, &mockUpdateVectorStore{})
	_, err := uc.Execute(context.Background(), UpdateMemoryInput{ID: id, Content: "new content"})
	if err == nil {
		t.Fatal("expected error when Begin fails")
	}
}

func TestUpdateMemory_DeleteVerbatimTxFailure(t *testing.T) {
	repo := newUpdateMockRepo()
	id := uuid.New()
	seedUpdateMockRepo(repo, id, "original", "w")
	repo.deleteVerbatimErr = errors.New("delete failed")

	uc := NewUpdateMemory(repo, &mockUpdateExtractor{}, &mockUpdateVectorStore{})
	_, err := uc.Execute(context.Background(), UpdateMemoryInput{ID: id, Content: "new content"})
	if err == nil {
		t.Fatal("expected error when DeleteVerbatimByIDTx fails")
	}
}

func TestUpdateMemory_StoreFingerprintTxFailure(t *testing.T) {
	repo := newUpdateMockRepo()
	id := uuid.New()
	seedUpdateMockRepo(repo, id, "original", "w")
	repo.storeFpErr = errors.New("fp store failed")

	uc := NewUpdateMemory(repo, &mockUpdateExtractor{}, &mockUpdateVectorStore{})
	_, err := uc.Execute(context.Background(), UpdateMemoryInput{ID: id, Content: "new content"})
	if err == nil {
		t.Fatal("expected error when StoreFingerprintTx fails")
	}
}

func TestUpdateMemory_StoreEmbeddingTxFailure(t *testing.T) {
	repo := newUpdateMockRepo()
	id := uuid.New()
	seedUpdateMockRepo(repo, id, "original", "w")
	repo.storeEmbErr = errors.New("emb store failed")

	uc := NewUpdateMemory(repo, &mockUpdateExtractor{}, &mockUpdateVectorStore{})
	_, err := uc.Execute(context.Background(), UpdateMemoryInput{ID: id, Content: "new content"})
	if err == nil {
		t.Fatal("expected error when StoreEmbeddingTx fails")
	}
}

func TestUpdateMemory_CommitFailure(t *testing.T) {
	repo := newUpdateMockRepo()
	id := uuid.New()
	seedUpdateMockRepo(repo, id, "original", "w")
	repo.beginRolledBack = true // tx is pre-rolled-back → Commit will fail

	uc := NewUpdateMemory(repo, &mockUpdateExtractor{}, &mockUpdateVectorStore{})
	_, err := uc.Execute(context.Background(), UpdateMemoryInput{ID: id, Content: "new content"})
	if err == nil {
		t.Fatal("expected error when Commit fails")
	}
}

func TestUpdateMemory_NilTxFallback(t *testing.T) {
	repo := newUpdateMockRepo()
	id := uuid.New()
	seedUpdateMockRepo(repo, id, "original", "w")
	repo.beginReturnsNil = true // triggers the else branch in Execute

	uc := NewUpdateMemory(repo, &mockUpdateExtractor{}, &mockUpdateVectorStore{})
	out, err := uc.Execute(context.Background(), UpdateMemoryInput{ID: id, Content: "updated via fallback"})
	if err != nil {
		t.Fatalf("nil-tx fallback should succeed, got %v", err)
	}
	if out == nil || out.Verbatim == nil {
		t.Fatal("expected non-nil output")
	}
	if out.Verbatim.Content != "updated via fallback" {
		t.Errorf("content not updated: got %q", out.Verbatim.Content)
	}
}

func TestUpdateMemory_RejectsInvalidContentBeforeExtraction(t *testing.T) {
	repo := newUpdateMockRepo()
	id := uuid.New()
	seedUpdateMockRepo(repo, id, "original", "w")

	uc := NewUpdateMemory(repo, &mockUpdateExtractor{}, &mockUpdateVectorStore{})
	if _, err := uc.Execute(context.Background(), UpdateMemoryInput{ID: id, Content: ""}); err == nil {
		t.Fatal("expected empty content to be rejected")
	}
	if repo.verbatims[id].Content != "original" {
		t.Fatalf("invalid update mutated existing content: %q", repo.verbatims[id].Content)
	}
}

func TestUpdateMemoryUsesConfiguredContentLimit(t *testing.T) {
	repo := newUpdateMockRepo()
	id := uuid.New()
	repo.verbatims[id] = &entities.Verbatim{ID: id, Content: "original", Wing: "w"}

	uc := NewUpdateMemory(repo, &mockUpdateExtractor{}, &mockUpdateVectorStore{}).WithMaxContentLength(70000)
	_, err := uc.Execute(context.Background(), UpdateMemoryInput{ID: id, Content: strings.Repeat("é", 70001)})
	if err == nil || !strings.Contains(err.Error(), "maximum length of 70000 characters") {
		t.Fatalf("expected configured content limit error, got %v", err)
	}
	if repo.verbatims[id].Content != "original" {
		t.Fatalf("invalid update mutated existing content: %q", repo.verbatims[id].Content)
	}
}

type redactionExtractor struct {
	*mockStoreExtractor
	seen string
}

func (e *redactionExtractor) ExtractPipeline(ctx context.Context, v *entities.Verbatim, typ *valueobjects.MemoryType) (*entities.Fingerprint, *entities.Embedding, error) {
	e.seen = v.Content
	return e.mockStoreExtractor.ExtractPipeline(ctx, v, typ)
}

func TestUpdateMemoryRedactsSecretsAndPreservesProvenance(t *testing.T) {
	repo := newUpdateMockRepo()
	repo.beginReturnsNil = true
	id := uuid.New()
	seedUpdateMockRepo(repo, id, "old", "w")
	provenance := entities.MemoryProvenance{Source: "bridge", Role: "assistant", Client: "client", SessionID: "session"}
	repo.verbatims[id].Metadata = map[string]any{"provenance": provenance, "other": "kept"}
	repo.verbatims[id].Metrics = map[string]any{"password": "hunter two"}
	extractor := &redactionExtractor{mockStoreExtractor: &mockStoreExtractor{}}
	uc := NewUpdateMemory(repo, extractor, &mockStoreVectorStore{})
	out, err := uc.Execute(context.Background(), UpdateMemoryInput{ID: id, Content: "password=hunter2 is private"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(extractor.seen, "hunter2") || strings.Contains(out.Verbatim.Content, "hunter2") || strings.Contains(repo.verbatims[id].Content, "hunter2") {
		t.Fatal("secret reached extraction or storage")
	}
	if out.Verbatim.Metrics["password"] == "hunter two" {
		t.Fatal("secret persisted in metrics")
	}
	if out.Verbatim.Metadata["provenance"] != provenance || out.Verbatim.Metadata["other"] != "kept" {
		t.Fatalf("metadata lost: %#v", out.Verbatim.Metadata)
	}
}

type lifecycleUpdateRepo struct {
	*updateMockRepo
	transactionDB *sql.DB
	recent        []*entities.Fingerprint
	transitions   []lifecycleTransition
}

func (r *lifecycleUpdateRepo) Begin() (*sql.Tx, error) { return r.transactionDB.Begin() }

func (r *lifecycleUpdateRepo) GetRecentFingerprintsByWing(_ context.Context, _ string, _ uuid.UUID, _ int) ([]*entities.Fingerprint, error) {
	return r.recent, nil
}

func (r *lifecycleUpdateRepo) SetVerbatimLifecycleTx(_ context.Context, tx *sql.Tx, id uuid.UUID, state string, supersededBy *uuid.UUID) error {
	if tx == nil {
		return errors.New("lifecycle update must share the memory transaction")
	}
	verbatim := r.verbatims[id]
	if verbatim == nil {
		return errors.New("lifecycle memory not found")
	}
	verbatim.LifecycleState = state
	verbatim.SupersededBy = supersededBy
	r.transitions = append(r.transitions, lifecycleTransition{id: id, state: state, supersededBy: supersededBy, transaction: tx})
	return nil
}

func TestUpdateMemoryAppliesCausalLifecycleInTransaction(t *testing.T) {
	txDB, err := sql.Open("redaction-test", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = txDB.Close() })
	repo := &lifecycleUpdateRepo{updateMockRepo: newUpdateMockRepo(), transactionDB: txDB}
	currentID := uuid.New()
	oldID := uuid.New()
	seedUpdateMockRepo(repo.updateMockRepo, currentID, "old current policy", "w")
	oldFP := entities.NewFingerprint(oldID, valueobjects.TypeFact, "test-hash")
	oldFP.ID = oldID
	oldFP.WithData(valueobjects.FingerprintData{Subject: []string{"MIRA service policy"}})
	repo.recent = []*entities.Fingerprint{oldFP}
	repo.verbatims[oldID] = &entities.Verbatim{ID: oldID, Content: "Old MIRA service policy", Wing: "w", LifecycleState: entities.LifecycleActive}
	repo.fingerprints[oldID] = oldFP
	vectorStore := &mockUpdateVectorStore{}
	uc := NewUpdateMemory(repo, &mockUpdateExtractor{}, vectorStore).WithCausalDetector(explicitRelationDetector{relation: valueobjects.RelUpdates, confidence: .95})
	updated, err := uc.Execute(context.Background(), UpdateMemoryInput{ID: currentID, Content: "The MIRA service policy replaces the prior policy."})
	if err != nil {
		t.Fatalf("UpdateMemory.Execute failed: %v", err)
	}
	old := repo.verbatims[oldID]
	if old.LifecycleState != entities.LifecycleSuperseded || old.SupersededBy == nil || *old.SupersededBy != updated.Verbatim.ID {
		t.Fatalf("updated memory did not supersede prior memory in transaction: %+v", old)
	}
	if len(repo.transitions) != 1 || repo.transitions[0].transaction == nil {
		t.Fatalf("lifecycle transition was not issued through the update transaction: %+v", repo.transitions)
	}
}

func (*updateMockRepo) ClaimMemoryTx(context.Context, *sql.Tx, *entities.Verbatim, *entities.Fingerprint) (*ports.StoredMemory, error) {
	return nil, nil
}
