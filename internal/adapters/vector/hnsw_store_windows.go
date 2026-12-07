//go:build windows
// +build windows

package vector

import (
	"context"
	"errors"

	"github.com/benoitpetit/mira/internal/domain/entities"
	"github.com/benoitpetit/mira/internal/domain/valueobjects"
	"github.com/benoitpetit/mira/internal/usecases/ports"
	"github.com/google/uuid"
)

// HNSWStore is not supported on Windows due to dependencies
// The library uses unix-specific file operations (renameio.TempFile)
// On Windows, MIRA falls back to the portable repository-backed brute-force store.

type HNSWStore struct {
	notSupported bool
}

// HNSWOptions configures the HNSW index
type HNSWOptions struct {
	M              int
	Ml             float64
	EfConstruction int
	EfSearch       int
	Seed           int64
}

// DefaultHNSWOptions returns default HNSW options (not supported on Windows)
func DefaultHNSWOptions() HNSWOptions {
	return HNSWOptions{Seed: 42}
}

// NewHNSWStore creates a new HNSW index (not supported on Windows)
func NewHNSWStore(store ports.EmbeddingSource, dimension int, indexPath string, opts HNSWOptions) (*HNSWStore, error) {
	return nil, errors.New("HNSW vector store is not supported on Windows. Use the brute-force repository fallback instead")
}

// SetModelHash sets the expected embedding model hash (no-op on Windows).
func (h *HNSWStore) SetModelHash(hash string) {}

// SetEncryptionKey sets the AES-256-GCM encryption key (no-op on Windows).
func (h *HNSWStore) SetEncryptionKey(key []byte) {}

// Search searches for nearest neighbors (not supported on Windows)
func (h *HNSWStore) Search(ctx context.Context, vector []float32, limit int, wing, room *string) ([]*entities.Candidate, error) {
	return nil, errors.New("HNSW vector store is not supported on Windows")
}

// SearchLexical performs full-text search (not supported on Windows)
func (h *HNSWStore) SearchLexical(ctx context.Context, query string, limit int, wing, room *string) ([]*entities.Candidate, error) {
	return nil, errors.New("HNSW vector store is not supported on Windows")
}

// SearchExact performs exact search (not supported on Windows)
func (h *HNSWStore) SearchExact(ctx context.Context, query string, limit int, wing, room *string) ([]*entities.Candidate, error) {
	return nil, errors.New("HNSW vector store is not supported on Windows")
}

// AddCandidate adds a candidate to the index (not supported on Windows)
func (h *HNSWStore) AddCandidate(ctx context.Context, c *entities.Candidate) error {
	return errors.New("HNSW vector store is not supported on Windows")
}

// GetCausalCandidates is not supported on Windows.
func (h *HNSWStore) GetCausalCandidates(context.Context, []uuid.UUID) ([]*entities.Candidate, error) {
	return nil, errors.New("HNSW vector store is not supported on Windows")
}

// Delete removes a vector from the index (not supported on Windows)
func (h *HNSWStore) Delete(ctx context.Context, id uuid.UUID) error {
	return errors.New("HNSW vector store is not supported on Windows")
}

// ClearAll removes all vectors from the index (not supported on Windows)
func (h *HNSWStore) ClearAll(ctx context.Context) error {
	return errors.New("HNSW vector store is not supported on Windows")
}

// ClearByRoom removes vectors by wing/room (not supported on Windows)
func (h *HNSWStore) ClearByRoom(ctx context.Context, wing string, room *string) error {
	return errors.New("HNSW vector store is not supported on Windows")
}

// Stats returns index statistics (not supported on Windows)
func (h *HNSWStore) Stats() int {
	return 0
}

// CompareEmbeddingIDs reports no HNSW entries on the unsupported platform.
func (h *HNSWStore) CompareEmbeddingIDs(authoritativeIDs []uuid.UUID) (missing, orphaned int) {
	return len(authoritativeIDs), 0
}

// IsReady returns whether the index is ready (not supported on Windows)
func (h *HNSWStore) IsReady() bool {
	return false
}

// BuildFromStore builds the index from the store (not supported on Windows)
func (h *HNSWStore) BuildFromStore(ctx context.Context) error {
	return errors.New("HNSW vector store is not supported on Windows")
}

// Rebuild rebuilds the index (not supported on Windows).
func (h *HNSWStore) Rebuild(ctx context.Context) error {
	return errors.New("HNSW vector store is not supported on Windows")
}

// ReplaceFrom is not supported on Windows, where MIRA uses the repository-backed vector store.
func (h *HNSWStore) ReplaceFrom(_ *HNSWStore) error {
	return errors.New("HNSW vector store is not supported on Windows")
}

// Save persists the index (not supported on Windows)
func (h *HNSWStore) Save() error {
	return nil
}

// Load restores the index (not supported on Windows)
func (h *HNSWStore) Load() error {
	return errors.New("HNSW vector store is not supported on Windows")
}

// EmbeddingSource interface methods (not supported on Windows)
func (h *HNSWStore) GetEmbeddings(ctx context.Context, modelHash string) ([]entities.Embedding, error) {
	return nil, errors.New("HNSW vector store is not supported on Windows")
}

func (h *HNSWStore) GetEmbeddingByID(ctx context.Context, id uuid.UUID) (*entities.Embedding, error) {
	return nil, errors.New("HNSW vector store is not supported on Windows")
}

// VectorStore interface methods (not supported on Windows)
func (h *HNSWStore) SearchWithFilters(ctx context.Context, vector []float32, limit int, wing, room *string, since, until *int64) ([]entities.Candidate, error) {
	return nil, errors.New("HNSW vector store is not supported on Windows")
}

func (h *HNSWStore) SearchCandidates(ctx context.Context, vector []float32, limit int, minSimilarity float64) ([]entities.Candidate, error) {
	return nil, errors.New("HNSW vector store is not supported on Windows")
}

func (h *HNSWStore) GetStats(ctx context.Context) (map[string]interface{}, error) {
	return map[string]interface{}{
		"error": "HNSW not supported on Windows",
	}, nil
}

func (h *HNSWStore) AddEmbedding(ctx context.Context, embedding *entities.Embedding) error {
	return errors.New("HNSW vector store is not supported on Windows")
}

func (h *HNSWStore) DeleteEmbedding(ctx context.Context, id uuid.UUID) error {
	return errors.New("HNSW vector store is not supported on Windows")
}

func (h *HNSWStore) RenderMemory(ctx context.Context, fp *entities.Fingerprint, verbatim *entities.Verbatim, mode valueobjects.RenderMode) (*valueobjects.SelectedMemory, error) {
	return nil, errors.New("HNSW vector store is not supported on Windows")
}
