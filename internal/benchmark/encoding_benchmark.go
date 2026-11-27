package benchmark

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"github.com/benoitpetit/mira/internal/adapters/extraction"
)

type benchmarkEncoder interface {
	Encode(context.Context, string) ([]float32, error)
	EncodeQuery(context.Context, string) ([]float32, error)
}

// MeasureModelEncoding uses one fixture passage and query from the local
// dataset. Only latency samples enter the report.
func MeasureModelEncoding(ctx context.Context, storageRoot, modelDir string, lock EmbeddingModelLock, dataset Dataset, warmups, repetitions int) ([]LatencyCase, error) {
	if len(dataset.Memories) == 0 || len(dataset.Queries) == 0 {
		return nil, fmt.Errorf("encoding benchmark requires a local fixture passage and query")
	}
	if warmups < 0 || repetitions < 1 {
		return nil, fmt.Errorf("encoding warmups must be non-negative and repetitions positive")
	}
	modelsDir := filepath.Join(storageRoot, "encoding-models")
	modelPath := filepath.Join(modelsDir, lock.ModelID)
	if err := linkOrCopyModelTree(modelDir, modelPath); err != nil {
		return nil, fmt.Errorf("isolate encoding model files without directory symlinks: %w", err)
	}
	encoder, err := extraction.NewCybertronEmbedder(extraction.CybertronEmbedderOptions{
		ModelName: lock.ModelID, ModelsDir: modelsDir, Dimension: lock.Dimension, PoolSize: 1,
	})
	if err != nil {
		return nil, fmt.Errorf("load locked model for encoding measurement: %w", err)
	}
	defer encoder.Close()
	passage, err := measureEncodingCase(ctx, encoder, dataset.Memories[0].Content, false, warmups, repetitions)
	if err != nil {
		return nil, fmt.Errorf("measure passage encoding: %w", err)
	}
	query, err := measureEncodingCase(ctx, encoder, dataset.Queries[0].Text, true, warmups, repetitions)
	if err != nil {
		return nil, fmt.Errorf("measure query encoding: %w", err)
	}
	passage.Name = "model_encode_passage"
	query.Name = "model_encode_query"
	return []LatencyCase{passage, query}, nil
}

func measureEncodingCase(ctx context.Context, encoder benchmarkEncoder, text string, query bool, warmups, repetitions int) (LatencyCase, error) {
	if encoder == nil || text == "" {
		return LatencyCase{}, fmt.Errorf("encoder and non-empty input are required")
	}
	if warmups < 0 || repetitions < 1 {
		return LatencyCase{}, fmt.Errorf("encoding warmups must be non-negative and repetitions positive")
	}
	encode := encoder.Encode
	if query {
		encode = encoder.EncodeQuery
	}
	for i := 0; i < warmups; i++ {
		if _, err := encode(ctx, text); err != nil {
			return LatencyCase{}, fmt.Errorf("encoding warmup %d: %w", i+1, err)
		}
	}
	samples := make([]float64, 0, repetitions)
	for i := 0; i < repetitions; i++ {
		started := time.Now()
		if _, err := encode(ctx, text); err != nil {
			return LatencyCase{}, fmt.Errorf("encoding repetition %d: %w", i+1, err)
		}
		samples = append(samples, float64(time.Since(started).Nanoseconds())/1e6)
	}
	return makeLatencyCase("encoding", samples), nil
}
