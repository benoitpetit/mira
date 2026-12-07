package extraction

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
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
	// Full vector captured from the pre-change backend and locked model.
	data, err := os.ReadFile("testdata/minilm-v091-reference.json")
	if err != nil {
		t.Fatal(err)
	}
	var want []float32
	if err := json.Unmarshal(data, &want); err != nil {
		t.Fatal(err)
	}
	if len(want) != len(reference) {
		t.Fatalf("reference dimension %d", len(want))
	}
	for i, v := range reference {
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) || math.IsNaN(float64(want[i])) || math.IsInf(float64(want[i]), 0) {
			t.Fatalf("non-finite coordinate %d", i)
		}
		if math.Abs(float64(v-want[i])) > 1e-5 {
			t.Fatalf("coordinate %d: got %v, want %v", i, v, want[i])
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

// Exercise actual model inference on a text exceeding its native sequence
// limit. A smaller effective limit bounds per-chunk memory in the race test.
func TestMiniLMRealLongTextChunks(t *testing.T) {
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
	text := strings.Repeat("memory ", e.maxSequenceTokens+1)
	if n := len(e.tokenizer.Tokenize(text)); n <= e.maxSequenceTokens-2 {
		t.Fatalf("input has only %d tokens", n)
	}
	e.maxSequenceTokens = 32
	chunks, err := e.splitForEncoding("passage", text)
	if err != nil {
		t.Fatal(err)
	}
	if len(chunks) < 2 {
		t.Fatalf("expected multiple chunks, got %d", len(chunks))
	}
	for _, c := range chunks {
		if n := len(e.tokenizer.Tokenize(c.text)); n > 30 {
			t.Fatalf("chunk has %d tokens", n)
		}
	}
	got, err := e.Encode(context.Background(), text)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 384 {
		t.Fatalf("dimension %d", len(got))
	}
	for i, v := range got {
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
			t.Fatalf("non-finite coordinate %d", i)
		}
	}
}
