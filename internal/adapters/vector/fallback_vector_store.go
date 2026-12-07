package vector

import (
	"context"
	"fmt"
	"strings"

	"github.com/benoitpetit/mira/internal/domain/entities"
	"github.com/benoitpetit/mira/internal/usecases/ports"
	"github.com/google/uuid"
)

// fallbackVectorStore wraps a primary VectorStore and transparently falls back
// to a secondary store when the primary is unavailable (e.g. HNSW not ready).
type fallbackVectorStore struct {
	primary  ports.VectorStore
	fallback ports.VectorStore
}

// NewFallbackVectorStore creates a new fallback-aware vector store.
func NewFallbackVectorStore(primary, fallback ports.VectorStore) *fallbackVectorStore {
	return &fallbackVectorStore{
		primary:  primary,
		fallback: fallback,
	}
}

// Search tries the primary store first and falls back if it reports "not ready".
func (f *fallbackVectorStore) Search(ctx context.Context, vector []float32, limit int, wing, room *string) ([]*entities.Candidate, error) {
	res, err := f.primary.Search(ctx, vector, limit, wing, room)
	if err != nil && f.fallback != nil && isNotReady(err) {
		return f.fallback.Search(ctx, vector, limit, wing, room)
	}
	return res, err
}

// SearchLexical tries the primary store first and falls back if it reports "not ready".
func (f *fallbackVectorStore) SearchLexical(ctx context.Context, query string, limit int, wing, room *string) ([]*entities.Candidate, error) {
	res, err := f.primary.SearchLexical(ctx, query, limit, wing, room)
	if err != nil && f.fallback != nil && isNotReady(err) {
		return f.fallback.SearchLexical(ctx, query, limit, wing, room)
	}
	return res, err
}

func (f *fallbackVectorStore) GetCausalCandidates(ctx context.Context, ids []uuid.UUID) ([]*entities.Candidate, error) {
	if hydrator, ok := f.primary.(ports.CausalCandidateHydrator); ok {
		candidates, err := hydrator.GetCausalCandidates(ctx, ids)
		if err != nil || len(candidates) > 0 {
			return candidates, err
		}
	}
	if hydrator, ok := f.fallback.(ports.CausalCandidateHydrator); ok {
		return hydrator.GetCausalCandidates(ctx, ids)
	}
	return nil, nil
}

// AddCandidate updates the primary store and uses the repository-backed
// fallback when the primary index is unavailable.
func (f *fallbackVectorStore) AddCandidate(ctx context.Context, candidate *entities.Candidate) error {
	err := f.primary.AddCandidate(ctx, candidate)
	if err != nil && f.fallback != nil && isNotReady(err) {
		return f.fallback.AddCandidate(ctx, candidate)
	}
	return err
}

// Delete updates the primary store and uses the repository-backed fallback
// when the primary index is unavailable.
func (f *fallbackVectorStore) Delete(ctx context.Context, id uuid.UUID) error {
	err := f.primary.Delete(ctx, id)
	if err != nil && f.fallback != nil && isNotReady(err) {
		return f.fallback.Delete(ctx, id)
	}
	return err
}

// ClearAll updates the primary store and uses the repository-backed fallback
// when the primary index is unavailable.
func (f *fallbackVectorStore) ClearAll(ctx context.Context) error {
	err := f.primary.ClearAll(ctx)
	if err != nil && f.fallback != nil && isNotReady(err) {
		return f.fallback.ClearAll(ctx)
	}
	return err
}

// ClearByRoom updates the primary store and uses the repository-backed
// fallback when the primary index is unavailable.
func (f *fallbackVectorStore) ClearByRoom(ctx context.Context, wing string, room *string) error {
	err := f.primary.ClearByRoom(ctx, wing, room)
	if err != nil && f.fallback != nil && isNotReady(err) {
		return f.fallback.ClearByRoom(ctx, wing, room)
	}
	return err
}

// Rebuild repairs the primary index from its authoritative embedding source.
// The fallback store remains available while the rebuild is in progress.
func (f *fallbackVectorStore) Rebuild(ctx context.Context) error {
	repairer, ok := f.primary.(ports.VectorStoreRepairer)
	if !ok {
		if f.fallback != nil {
			// The repository-backed fallback reads authoritative embeddings
			// directly and has no derived index to rebuild.
			return nil
		}
		return fmt.Errorf("primary vector store does not support rebuild")
	}
	if err := repairer.Rebuild(ctx); err != nil && f.fallback != nil && isNotReady(err) {
		// A permanently unavailable primary (for example, HNSW on Windows)
		// does not make authoritative repository data inconsistent.
		return nil
	} else {
		return err
	}
}

// SearchExact performs an exact content match via the fallback store.
// It uses lexical search with a generous limit and filters for verbatim equality.
func (f *fallbackVectorStore) SearchExact(ctx context.Context, query string, limit int, wing, room *string) ([]*entities.Candidate, error) {
	if f.fallback == nil {
		return nil, nil
	}
	candidates, err := f.fallback.SearchLexical(ctx, query, limit*5, wing, room)
	if err != nil {
		return nil, err
	}
	var exact []*entities.Candidate
	trimmedQuery := strings.TrimSpace(query)
	for _, c := range candidates {
		if c.Verbatim != nil && strings.EqualFold(strings.TrimSpace(c.Verbatim.Content), trimmedQuery) {
			exact = append(exact, c)
			if len(exact) >= limit {
				break
			}
		}
	}
	return exact, nil
}

// isNotReady heuristically detects "index not ready" errors from HNSW.
func isNotReady(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "not ready") || strings.Contains(msg, "not supported")
}

var _ ports.VectorStore = (*fallbackVectorStore)(nil)
