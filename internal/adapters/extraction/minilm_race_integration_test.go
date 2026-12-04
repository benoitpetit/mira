package extraction

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// TestMiniLMConcurrentInference exercises the real model and tokenizer with
// simultaneous pooled inference; run with -race and MIRA_BENCH_MODEL_DIR.
func TestMiniLMConcurrentInference(t *testing.T) {
	model := os.Getenv("MIRA_BENCH_MODEL_DIR")
	if model == "" {
		t.Skip("set MIRA_BENCH_MODEL_DIR to the pinned MiniLM model")
	}
	e, err := NewCybertronEmbedder(CybertronEmbedderOptions{ModelsDir: filepath.Dir(model), ModelName: filepath.Base(model), Dimension: 384, PoolSize: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := e.Close(); err != nil {
			t.Error(err)
		}
	}()
	ctx := context.Background()
	reference, err := e.Encode(ctx, "A small real model checks graph lifetime.")
	if err != nil {
		t.Fatal(err)
	}
	if len(reference) != 384 {
		t.Fatalf("dimension %d", len(reference))
	}
	// Captured from the pre-change MiniLM path with the locked model.
	want := []float32{-0.48613474, -0.05398766, -0.36268586, 0.19308491, 0.4704747, -0.5812232}
	for i, v := range want {
		if math.Abs(float64(reference[i]-v)) > 1e-5 {
			t.Fatalf("reference coordinate %d: got %v, want %v", i, reference[i], v)
		}
	}
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 5; j++ {
				got, err := e.Encode(ctx, "A small real model checks graph lifetime.")
				if err != nil {
					t.Error(err)
					return
				}
				if len(got) != 384 {
					t.Errorf("dimension %d", len(got))
					return
				}
				for k, x := range got {
					if math.IsNaN(float64(x)) || math.IsInf(float64(x), 0) || math.Abs(float64(x-reference[k])) > 1e-5 {
						t.Errorf("coordinate %d: %v vs %v", k, x, reference[k])
						return
					}
				}
			}
		}()
	}
	wg.Wait()
}
