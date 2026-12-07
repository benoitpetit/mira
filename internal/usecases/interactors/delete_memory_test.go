package interactors

import (
	"context"
	"errors"
	"testing"

	"github.com/benoitpetit/mira/internal/domain/entities"
	"github.com/benoitpetit/mira/internal/usecases/ports"
	"github.com/google/uuid"
)

// mockDeleteRepo wraps mockStoreRepository and allows overriding DeleteVerbatimByID.
type mockDeleteRepo struct {
	*mockStoreRepository
	deleteFunc func(ctx context.Context, id uuid.UUID) error
}

func (m *mockDeleteRepo) DeleteVerbatimByID(ctx context.Context, id uuid.UUID) error {
	if m.deleteFunc != nil {
		return m.deleteFunc(ctx, id)
	}
	return m.mockStoreRepository.DeleteVerbatimByID(ctx, id)
}

// mockDeleteVectorStore is a minimal VectorStore for DeleteMemory tests.
type mockDeleteVectorStore struct {
	deleteFunc func(ctx context.Context, id uuid.UUID) error
}

func (m *mockDeleteVectorStore) Search(ctx context.Context, vector []float32, limit int, wing, room *string) ([]*entities.Candidate, error) {
	return nil, nil
}
func (m *mockDeleteVectorStore) SearchLexical(ctx context.Context, query string, limit int, wing, room *string) ([]*entities.Candidate, error) {
	return nil, nil
}
func (m *mockDeleteVectorStore) AddCandidate(ctx context.Context, c *entities.Candidate) error {
	return nil
}
func (m *mockDeleteVectorStore) Delete(ctx context.Context, id uuid.UUID) error {
	if m.deleteFunc != nil {
		return m.deleteFunc(ctx, id)
	}
	return nil
}
func (m *mockDeleteVectorStore) ClearAll(ctx context.Context) error { return nil }
func (m *mockDeleteVectorStore) ClearByRoom(ctx context.Context, wing string, room *string) error {
	return nil
}

var _ ports.VectorStore = (*mockDeleteVectorStore)(nil)

// TestDeleteMemory_Success verifies that Execute removes the verbatim from both stores.
func TestDeleteMemory_Success(t *testing.T) {
	ctx := context.Background()
	id := uuid.New()

	repo := &mockDeleteRepo{mockStoreRepository: newMockStoreRepository()}
	// Pre-populate so we can verify deletion
	repo.verbatims[id] = &entities.Verbatim{ID: id, Content: "hello", Wing: "w"}

	vectorDeleteCalled := false
	vs := &mockDeleteVectorStore{
		deleteFunc: func(_ context.Context, gotID uuid.UUID) error {
			vectorDeleteCalled = true
			if gotID != id {
				t.Errorf("vector Delete: expected id %s, got %s", id, gotID)
			}
			return nil
		},
	}

	uc := NewDeleteMemory(repo, vs)
	if err := uc.Execute(ctx, DeleteMemoryInput{ID: id}); err != nil {
		t.Fatalf("Execute returned unexpected error: %v", err)
	}

	if _, exists := repo.verbatims[id]; exists {
		t.Error("verbatim should have been removed from repository")
	}
	if !vectorDeleteCalled {
		t.Error("vector store Delete should have been called")
	}
}

// TestDeleteMemory_RepoError verifies that a repository failure is propagated.
func TestDeleteMemory_RepoError(t *testing.T) {
	ctx := context.Background()
	id := uuid.New()
	want := errors.New("db failure")

	repo := &mockDeleteRepo{
		mockStoreRepository: newMockStoreRepository(),
		deleteFunc:          func(_ context.Context, _ uuid.UUID) error { return want },
	}

	uc := NewDeleteMemory(repo, &mockDeleteVectorStore{})
	err := uc.Execute(ctx, DeleteMemoryInput{ID: id})
	if err == nil {
		t.Fatal("expected error when repository returns an error")
	}
	if !errors.Is(err, want) {
		t.Errorf("expected error wrapping %q, got %q", want, err)
	}
}

// TestDeleteMemory_VectorErrorNonFatal verifies that a vector store error does not
// cause Execute to return an error (the comment in delete_memory.go marks it non-fatal).
func TestDeleteMemory_VectorErrorNonFatal(t *testing.T) {
	ctx := context.Background()
	id := uuid.New()

	repo := &mockDeleteRepo{mockStoreRepository: newMockStoreRepository()}
	vs := &mockDeleteVectorStore{
		deleteFunc: func(_ context.Context, _ uuid.UUID) error {
			return errors.New("vector index unavailable")
		},
	}

	uc := NewDeleteMemory(repo, vs)
	if err := uc.Execute(ctx, DeleteMemoryInput{ID: id}); err != nil {
		t.Fatalf("Execute should succeed even when vector store fails, got: %v", err)
	}
}

// TestDeleteMemory_VectorReceivesCorrectID verifies the correct UUID is forwarded.
func TestDeleteMemory_VectorReceivesCorrectID(t *testing.T) {
	ctx := context.Background()
	id := uuid.New()

	repo := &mockDeleteRepo{mockStoreRepository: newMockStoreRepository()}
	var gotID uuid.UUID
	vs := &mockDeleteVectorStore{
		deleteFunc: func(_ context.Context, receivedID uuid.UUID) error {
			gotID = receivedID
			return nil
		},
	}

	uc := NewDeleteMemory(repo, vs)
	_ = uc.Execute(ctx, DeleteMemoryInput{ID: id})

	if gotID != id {
		t.Errorf("vector store received wrong id: want %s, got %s", id, gotID)
	}
}

// compile-time interface checks
var _ ports.Repository = (*mockDeleteRepo)(nil)
var _ ports.VectorStore = (*mockDeleteVectorStore)(nil)

func TestDeleteMemory_ResolvesFingerprintID(t *testing.T) {
	ctx := context.Background()
	repo := &mockDeleteRepo{mockStoreRepository: newMockStoreRepository()}
	vID, fpID := uuid.New(), uuid.New()
	repo.verbatims[vID] = &entities.Verbatim{ID: vID}
	repo.fingerprints[fpID] = &entities.Fingerprint{ID: fpID, VerbatimID: vID}
	var deleted uuid.UUID
	vs := &mockDeleteVectorStore{deleteFunc: func(_ context.Context, id uuid.UUID) error { deleted = id; return nil }}
	if err := NewDeleteMemory(repo, vs).Execute(ctx, DeleteMemoryInput{ID: fpID}); err != nil {
		t.Fatal(err)
	}
	if _, ok := repo.verbatims[vID]; ok {
		t.Fatal("verbatim remains")
	}
	if deleted != vID {
		t.Fatalf("index deleted %s, want %s", deleted, vID)
	}
}

type deleteFingerprintErrorRepo struct {
	*mockDeleteRepo
	err error
}

func (r *deleteFingerprintErrorRepo) GetFingerprintByID(context.Context, uuid.UUID) (*entities.Fingerprint, error) {
	return nil, r.err
}

func TestDeleteMemory_FingerprintLookupFailureDoesNotDelete(t *testing.T) {
	want := errors.New("fingerprint database unavailable")
	repo := &deleteFingerprintErrorRepo{mockDeleteRepo: &mockDeleteRepo{mockStoreRepository: newMockStoreRepository()}, err: want}
	called := false
	repo.deleteFunc = func(context.Context, uuid.UUID) error { called = true; return nil }
	err := NewDeleteMemory(repo, &mockDeleteVectorStore{}).Execute(context.Background(), DeleteMemoryInput{ID: uuid.New()})
	if !errors.Is(err, want) || called {
		t.Fatalf("error=%v deleted=%v", err, called)
	}
}

func TestDeleteMemory_VerbatimIDDoesNotRequireFingerprintLookup(t *testing.T) {
	repo := &deleteFingerprintErrorRepo{mockDeleteRepo: &mockDeleteRepo{mockStoreRepository: newMockStoreRepository()}, err: errors.New("lookup failed")}
	id := uuid.New()
	repo.verbatims[id] = &entities.Verbatim{ID: id}
	if err := NewDeleteMemory(repo, &mockDeleteVectorStore{}).Execute(context.Background(), DeleteMemoryInput{ID: id}); err != nil {
		t.Fatal(err)
	}
}
