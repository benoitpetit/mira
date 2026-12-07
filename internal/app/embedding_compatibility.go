package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/benoitpetit/mira/internal/domain/entities"
	"github.com/benoitpetit/mira/internal/domain/valueobjects"
	"github.com/benoitpetit/mira/internal/usecases/ports"
)

const (
	embeddingStateChecking           = "checking"
	embeddingStateCompatible         = "compatible"
	embeddingStateMigrationRequired  = "migration_required"
	embeddingStateUnknown            = "unknown"
	embeddingStateModelUnavailable   = "model_unavailable"
	embeddingStateIndexRebuildNeeded = "index_rebuild_required"
)

// ErrEmbeddingCompatibility marks semantic operations refused because persisted
// vectors cannot be safely compared with the configured embedding model.
var ErrEmbeddingCompatibility = errors.New("embedding compatibility check failed")

// EmbeddingCompatibility describes whether all persisted vectors match the
// configured model and dimension. It is also used by health and doctor output.
type EmbeddingCompatibility struct {
	State          string `json:"state"`
	Compatible     bool   `json:"compatible"`
	ModelHash      string `json:"model_hash"`
	Dimension      int    `json:"dimension"`
	MemoryCount    int    `json:"memory_count"`
	EmbeddingCount int    `json:"embedding_count"`
	Message        string `json:"message,omitempty"`
}

func inspectEmbeddingCompatibility(rows []*entities.Embedding, memoryCount int, modelHash string, dimension int) EmbeddingCompatibility {
	status := EmbeddingCompatibility{
		State:          embeddingStateCompatible,
		Compatible:     true,
		ModelHash:      modelHash,
		Dimension:      dimension,
		MemoryCount:    memoryCount,
		EmbeddingCount: len(rows),
	}
	var problems []string
	if modelHash == "" || dimension <= 0 {
		problems = append(problems, "configured model hash and dimension must be valid")
	}
	if len(rows) != memoryCount {
		problems = append(problems, fmt.Sprintf("embedding coverage is incomplete (%d vectors for %d memories)", len(rows), memoryCount))
	}
	for _, row := range rows {
		if row == nil {
			problems = append(problems, "stored embedding row is empty")
			continue
		}
		if row.ModelHash != modelHash {
			problems = append(problems, fmt.Sprintf("stored model hash %q differs from configured model hash %q", row.ModelHash, modelHash))
		}
		if row.Dim != dimension || len(row.Vector) != dimension {
			problems = append(problems, fmt.Sprintf("stored embedding dimension metadata/vector is %d/%d, configured dimension is %d", row.Dim, len(row.Vector), dimension))
		}
	}
	if len(problems) > 0 {
		status.State = embeddingStateMigrationRequired
		status.Compatible = false
		status.Message = strings.Join(problems, "; ")
	}
	return status
}

type embeddingCompatibilityState struct {
	mu     sync.RWMutex
	status EmbeddingCompatibility
}

func (s *embeddingCompatibilityState) set(status EmbeddingCompatibility) {
	s.mu.Lock()
	s.status = status
	s.mu.Unlock()
}

func (s *embeddingCompatibilityState) get() EmbeddingCompatibility {
	if s == nil {
		return EmbeddingCompatibility{State: embeddingStateUnknown, Message: "compatibility state is unavailable"}
	}
	s.mu.RLock()
	status := s.status
	s.mu.RUnlock()
	if status.State == "" {
		return EmbeddingCompatibility{State: embeddingStateChecking, Message: "persisted embeddings have not been checked"}
	}
	return status
}

func (s EmbeddingCompatibility) operationError() error {
	if s.Compatible && s.State == embeddingStateCompatible {
		return nil
	}
	message := s.Message
	if message == "" {
		message = "the configured model has not been verified against persisted vectors"
	}
	if s.State == embeddingStateModelUnavailable {
		return fmt.Errorf("%w: %s", ErrEmbeddingCompatibility, message)
	}
	return fmt.Errorf("%w: %s; repair with `mira reembed` after the configured model is available", ErrEmbeddingCompatibility, message)
}

type compatibilityGuardedEmbedder struct {
	inner ports.Embedder
	state *embeddingCompatibilityState
}

type compatibilityGuardedExtractor struct {
	inner interface {
		ports.FingerprintExtractor
		ports.Embedder
		ports.CausalRelationDetector
		ports.Summarizer
	}
	queryEmbedder ports.Embedder
	state         *embeddingCompatibilityState
}

func (e compatibilityGuardedExtractor) CheckEmbeddingCompatibility() error {
	return e.state.get().operationError()
}

func (e compatibilityGuardedExtractor) ModelHash() string { return e.inner.ModelHash() }

func (e compatibilityGuardedExtractor) Encode(ctx context.Context, text string) ([]float32, error) {
	return (compatibilityGuardedEmbedder{inner: e.inner, state: e.state}).Encode(ctx, text)
}

func (e compatibilityGuardedExtractor) EncodeQuery(ctx context.Context, text string) ([]float32, error) {
	return (compatibilityGuardedEmbedder{inner: e.queryEmbedder, state: e.state}).EncodeQuery(ctx, text)
}

func (e compatibilityGuardedExtractor) ExtractPipeline(ctx context.Context, verbatim *entities.Verbatim, forcedType *valueobjects.MemoryType) (*entities.Fingerprint, *entities.Embedding, error) {
	if err := e.CheckEmbeddingCompatibility(); err != nil {
		return nil, nil, err
	}
	return e.inner.ExtractPipeline(ctx, verbatim, forcedType)
}

func (e compatibilityGuardedExtractor) DetectCausalRelations(ctx context.Context, fingerprint *entities.Fingerprint, recent []*entities.Fingerprint, content string) ([]*entities.CausalEdge, error) {
	return e.inner.DetectCausalRelations(ctx, fingerprint, recent, content)
}

func (e compatibilityGuardedExtractor) Summarize(ctx context.Context, texts []string) (string, error) {
	return e.inner.Summarize(ctx, texts)
}

func (e compatibilityGuardedEmbedder) Encode(ctx context.Context, text string) ([]float32, error) {
	if err := e.state.get().operationError(); err != nil {
		return nil, err
	}
	if e.inner == nil {
		return nil, fmt.Errorf("embedding compatibility check passed but embedder is not initialized")
	}
	return e.inner.Encode(ctx, text)
}

// EncodeQuery preserves models with asymmetric query/passage inputs while
// applying the same fail-closed compatibility gate as passage encoding.
func (e compatibilityGuardedEmbedder) EncodeQuery(ctx context.Context, text string) ([]float32, error) {
	if err := e.state.get().operationError(); err != nil {
		return nil, err
	}
	if queryEmbedder, ok := e.inner.(ports.QueryEmbedder); ok {
		return queryEmbedder.EncodeQuery(ctx, text)
	}
	if e.inner == nil {
		return nil, fmt.Errorf("embedding compatibility check passed but embedder is not initialized")
	}
	return e.inner.Encode(ctx, text)
}
