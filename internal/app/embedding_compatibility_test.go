package app

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/benoitpetit/mira/internal/adapters/extraction"
	"github.com/benoitpetit/mira/internal/config"
	"github.com/benoitpetit/mira/internal/domain/entities"
	"github.com/benoitpetit/mira/internal/domain/valueobjects"
	"github.com/benoitpetit/mira/internal/usecases/ports"
)

func TestConfiguredEmbeddingIdentityIsUsedForStoredVectors(t *testing.T) {
	const configuredHash = "external-provider-identity-hash"
	cfg := config.Default()
	cfg.Embeddings.Provider = config.EmbeddingProviderOpenAICompatible
	cfg.Embeddings.CurrentModel = "text-embedding-3-small"
	cfg.Embeddings.Endpoint = "https://embeddings.example/v1"
	cfg.Embeddings.Dimension = 2
	cfg.Embeddings.ModelHash = configuredHash
	cfg.Extraction.LLM.Enabled = false

	compatibility := &embeddingCompatibilityState{}
	compatibility.set(EmbeddingCompatibility{
		State:      embeddingStateCompatible,
		Compatible: true,
		ModelHash:  configuredHash,
		Dimension:  2,
	})
	app := &Application{
		config:                 cfg,
		embedder:               extraction.NewSimpleEmbedder(2),
		embeddingCompatibility: compatibility,
	}
	if err := app.initExtractor(); err != nil {
		t.Fatalf("initExtractor: %v", err)
	}

	verbatim := entities.NewVerbatim("We chose SQLite because it is local.", "project", nil)
	fingerprint, embedding, err := app.extractor.ExtractPipeline(context.Background(), verbatim, (*valueobjects.MemoryType)(nil))
	if err != nil {
		t.Fatalf("ExtractPipeline: %v", err)
	}
	if fingerprint.ModelHash != configuredHash {
		t.Errorf("fingerprint model hash = %q, want configured embedding identity %q", fingerprint.ModelHash, configuredHash)
	}
	if embedding.ModelHash != configuredHash {
		t.Errorf("stored embedding model hash = %q, want configured embedding identity %q", embedding.ModelHash, configuredHash)
	}
}

func TestEmbeddingCompatibilityBlocksMixedModelsAndDimensions(t *testing.T) {
	rows := []*entities.Embedding{
		entities.NewEmbedding(entities.NewVerbatim("one", "test", nil).ID, "target", []float32{1, 0}),
		entities.NewEmbedding(entities.NewVerbatim("two", "test", nil).ID, "old-model", []float32{1, 0}),
		entities.NewEmbedding(entities.NewVerbatim("three", "test", nil).ID, "target", []float32{1, 0, 0}),
	}

	status := inspectEmbeddingCompatibility(rows, 3, "target", 2)
	if status.Compatible {
		t.Fatal("mixed models and dimensions were reported compatible")
	}
	if status.State != embeddingStateMigrationRequired {
		t.Fatalf("state = %q, want %q", status.State, embeddingStateMigrationRequired)
	}
	if !strings.Contains(status.Message, "model hash") || !strings.Contains(status.Message, "dimension") {
		t.Fatalf("diagnostic should identify both mismatches: %q", status.Message)
	}
}

func TestEmbeddingCompatibilityBlocksMissingCoverage(t *testing.T) {
	rows := []*entities.Embedding{
		entities.NewEmbedding(entities.NewVerbatim("one", "test", nil).ID, "target", []float32{1, 0}),
	}
	status := inspectEmbeddingCompatibility(rows, 2, "target", 2)
	if status.Compatible || !strings.Contains(status.Message, "coverage") {
		t.Fatalf("compatibility = %+v, want coverage migration required", status)
	}
}

func TestEmbeddingCompatibilityAcceptsEmptyAndMatchingStores(t *testing.T) {
	if status := inspectEmbeddingCompatibility(nil, 0, "target", 2); !status.Compatible {
		t.Fatalf("empty store compatibility = %+v, want compatible", status)
	}
	id := entities.NewVerbatim("one", "test", nil).ID
	rows := []*entities.Embedding{entities.NewEmbedding(id, "target", []float32{1, 0})}
	if status := inspectEmbeddingCompatibility(rows, 1, "target", 2); !status.Compatible {
		t.Fatalf("matching store compatibility = %+v, want compatible", status)
	}
}

type compatibilityTestEmbedder struct{ calls int }

func (e *compatibilityTestEmbedder) Encode(context.Context, string) ([]float32, error) {
	e.calls++
	return []float32{1, 0}, nil
}

func TestEmbeddingCompatibilityGuardBlocksUntilReembed(t *testing.T) {
	underlying := &compatibilityTestEmbedder{}
	state := &embeddingCompatibilityState{}
	state.set(EmbeddingCompatibility{
		State:     embeddingStateMigrationRequired,
		Message:   "stored embedding model hash differs",
		ModelHash: "target",
		Dimension: 2,
	})
	guarded := compatibilityGuardedEmbedder{inner: underlying, state: state}

	if _, err := guarded.Encode(context.Background(), "query"); err == nil || !strings.Contains(err.Error(), "mira reembed") {
		t.Fatalf("guard error = %v, want mira reembed guidance", err)
	}
	if underlying.calls != 0 {
		t.Fatalf("underlying embedder calls = %d, want 0 while incompatible", underlying.calls)
	}

	state.set(EmbeddingCompatibility{State: embeddingStateCompatible, Compatible: true})
	if _, err := guarded.Encode(context.Background(), "query"); err != nil {
		t.Fatalf("guard after compatibility restored: %v", err)
	}
	if underlying.calls != 1 {
		t.Fatalf("underlying embedder calls = %d, want 1 after migration", underlying.calls)
	}
}

type queryCompatibilityTestEmbedder struct {
	encodeCalls      int
	encodeQueryCalls int
}

func (e *queryCompatibilityTestEmbedder) Encode(context.Context, string) ([]float32, error) {
	e.encodeCalls++
	return []float32{1, 0}, nil
}

func (e *queryCompatibilityTestEmbedder) EncodeQuery(context.Context, string) ([]float32, error) {
	e.encodeQueryCalls++
	return []float32{0, 1}, nil
}

func TestEmbeddingCompatibilityGuardPreservesRoleAwareQueryEncoding(t *testing.T) {
	inner := &queryCompatibilityTestEmbedder{}
	state := &embeddingCompatibilityState{}
	state.set(EmbeddingCompatibility{State: embeddingStateCompatible, Compatible: true})
	guarded := compatibilityGuardedEmbedder{inner: inner, state: state}

	if _, err := ports.EncodeQuery(context.Background(), guarded, "query"); err != nil {
		t.Fatal(err)
	}
	if inner.encodeQueryCalls != 1 || inner.encodeCalls != 0 {
		t.Fatalf("encoder calls = passage:%d query:%d, want role-aware query encoding", inner.encodeCalls, inner.encodeQueryCalls)
	}
}

func TestEmbeddingCompatibilityBlocksZeroCoverageAndNilVectors(t *testing.T) {
	t.Run("zero coverage", func(t *testing.T) {
		status := inspectEmbeddingCompatibility(nil, 2, "target", 2)
		if status.Compatible || !strings.Contains(status.Message, "coverage") {
			t.Fatalf("compatibility = %+v, want zero-coverage migration required", status)
		}
	})

	t.Run("nil vector", func(t *testing.T) {
		id := entities.NewVerbatim("one", "test", nil).ID
		row := entities.NewEmbedding(id, "target", nil)
		status := inspectEmbeddingCompatibility([]*entities.Embedding{row}, 1, "target", 2)
		if status.Compatible || !strings.Contains(status.Message, "dimension") {
			t.Fatalf("compatibility = %+v, want nil vector rejected", status)
		}
	})
}

func TestEmbeddingCompatibilityModelUnavailableBlocksSemanticOperations(t *testing.T) {
	inner := &compatibilityTestEmbedder{}
	state := &embeddingCompatibilityState{}
	state.set(EmbeddingCompatibility{
		State:   embeddingStateModelUnavailable,
		Message: "configured model failed to load",
	})
	guarded := compatibilityGuardedEmbedder{inner: inner, state: state}

	if _, err := guarded.Encode(context.Background(), "query"); !errors.Is(err, ErrEmbeddingCompatibility) {
		t.Fatalf("guard error = %v, want embedding compatibility error", err)
	} else if strings.Contains(err.Error(), "mira reembed") {
		t.Fatalf("model-unavailable guidance should identify model loading: %v", err)
	}
	if inner.calls != 0 {
		t.Fatalf("underlying embedder calls = %d, want 0 while model is unavailable", inner.calls)
	}
}
