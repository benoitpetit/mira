package extraction

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nlpodyssey/cybertron/pkg/tasks/textencoding"
	"github.com/nlpodyssey/cybertron/pkg/tokenizers"
	"github.com/nlpodyssey/spago/mat"
)

type blockingTextEncoder struct {
	started            chan struct{}
	release            chan struct{}
	encodeReturned     chan struct{}
	closeCalls         atomic.Int32
	closedBeforeEncode atomic.Bool
}

type contextAwareTextEncoder struct {
	started        chan struct{}
	encodeReturned chan struct{}
	cancelObserved chan struct{}
	closeCalls     atomic.Int32
}

type recordingTextEncoder struct {
	inputs chan string
	vector []float64
}

type queuedTextEncoder struct {
	inputs  chan string
	vectors chan []float64
}

type blockingChunkTextEncoder struct {
	inputs  chan string
	release <-chan struct{}
}

type whitespaceWordPieceTokenizer struct{}

func (whitespaceWordPieceTokenizer) Tokenize(text string) []tokenizers.StringOffsetsPair {
	runes := []rune(text)
	var tokens []tokenizers.StringOffsetsPair
	start := -1
	for i, r := range runes {
		if r == ' ' || r == '\n' || r == '\t' {
			if start >= 0 {
				tokens = append(tokens, tokenizers.StringOffsetsPair{String: string(runes[start:i]), Offsets: tokenizers.OffsetsType{Start: start, End: i}})
				start = -1
			}
			continue
		}
		if start < 0 {
			start = i
		}
	}
	if start >= 0 {
		tokens = append(tokens, tokenizers.StringOffsetsPair{String: string(runes[start:]), Offsets: tokenizers.OffsetsType{Start: start, End: len(runes)}})
	}
	return tokens
}

func (m *recordingTextEncoder) Encode(_ context.Context, text string, _ int) (textencoding.Response, error) {
	m.inputs <- text
	return textencoding.Response{Vector: mat.NewVecDense[float64](m.vector)}, nil
}

func (m *recordingTextEncoder) Close() error { return nil }

func (m *queuedTextEncoder) Encode(_ context.Context, text string, _ int) (textencoding.Response, error) {
	m.inputs <- text
	return textencoding.Response{Vector: mat.NewVecDense[float64](<-m.vectors)}, nil
}

func (m *queuedTextEncoder) Close() error { return nil }

func (m *blockingChunkTextEncoder) Encode(_ context.Context, text string, _ int) (textencoding.Response, error) {
	m.inputs <- text
	<-m.release
	if strings.Contains(text, "a b c d") {
		return textencoding.Response{Vector: mat.NewVecDense[float64]([]float64{1, 0})}, nil
	}
	return textencoding.Response{Vector: mat.NewVecDense[float64]([]float64{0, 1})}, nil
}

func (m *blockingChunkTextEncoder) Close() error { return nil }

func TestCybertronEmbedderChunksLongTextAndCombinesVectors(t *testing.T) {
	model := &queuedTextEncoder{inputs: make(chan string, 2), vectors: make(chan []float64, 2)}
	model.vectors <- []float64{1, 0}
	model.vectors <- []float64{0, 1}
	embedder := &CybertronEmbedder{
		modelPool:         make(chan textencoding.Interface, 1),
		allModels:         []textencoding.Interface{model},
		modelName:         "sentence-transformers/all-MiniLM-L6-v2",
		dimension:         2,
		tokenizer:         whitespaceWordPieceTokenizer{},
		maxSequenceTokens: 6,
	}
	embedder.modelPool <- model

	vector, err := embedder.Encode(context.Background(), "a b c d e f")
	if err != nil {
		t.Fatal(err)
	}
	if got := <-model.inputs; got != "a b c d" {
		t.Fatalf("first chunk = %q, want %q", got, "a b c d")
	}
	if got := <-model.inputs; got != "d e f" {
		t.Fatalf("second chunk = %q, want %q", got, "d e f")
	}
	if vector[0] < 0.66 || vector[0] > 0.67 || vector[1] < 0.33 || vector[1] > 0.34 {
		t.Fatalf("token-weighted embedding = %v, want approximately [2/3, 1/3]", vector)
	}
}

func TestCybertronEmbedderEncodesLongTextChunksInParallel(t *testing.T) {
	inputs := make(chan string, 2)
	release := make(chan struct{})
	embedder := &CybertronEmbedder{
		modelPool: make(chan textencoding.Interface, 2),
		allModels: []textencoding.Interface{
			&blockingChunkTextEncoder{inputs: inputs, release: release},
			&blockingChunkTextEncoder{inputs: inputs, release: release},
		},
		modelName:         "sentence-transformers/all-MiniLM-L6-v2",
		dimension:         2,
		tokenizer:         whitespaceWordPieceTokenizer{},
		maxSequenceTokens: 6,
	}
	for _, model := range embedder.allModels {
		embedder.modelPool <- model
	}
	encodeDone := make(chan struct {
		vector []float32
		err    error
	}, 1)
	go func() {
		vector, err := embedder.Encode(context.Background(), "a b c d e f")
		encodeDone <- struct {
			vector []float32
			err    error
		}{vector: vector, err: err}
	}()

	first := <-inputs
	select {
	case second := <-inputs:
		if first == second {
			t.Fatalf("parallel workers received the same chunk %q", first)
		}
	case <-time.After(time.Second):
		close(release)
		t.Fatal("long-text chunks were not encoded concurrently")
	}
	close(release)
	result := <-encodeDone
	if result.err != nil {
		t.Fatal(result.err)
	}
	if result.vector[0] < 0.66 || result.vector[0] > 0.67 || result.vector[1] < 0.33 || result.vector[1] > 0.34 {
		t.Fatalf("token-weighted embedding = %v, want approximately [2/3, 1/3]", result.vector)
	}
}

func TestCybertronEmbedderKeepsE5ChunksWithinLimitAndPrefixesEveryChunk(t *testing.T) {
	model := &recordingTextEncoder{inputs: make(chan string, 8), vector: []float64{0.5, 0.5}}
	embedder := &CybertronEmbedder{
		modelPool:         make(chan textencoding.Interface, 1),
		allModels:         []textencoding.Interface{model},
		modelName:         "intfloat/multilingual-e5-small",
		dimension:         2,
		tokenizer:         whitespaceWordPieceTokenizer{},
		maxSequenceTokens: 8,
	}
	embedder.modelPool <- model

	for _, input := range []struct {
		role string
		text string
	}{
		{role: "passage", text: "a b c d e f g h"},
		{role: "query", text: "one two three four five six seven eight"},
	} {
		var encode func(context.Context, string) ([]float32, error)
		if input.role == "query" {
			encode = embedder.EncodeQuery
		} else {
			encode = embedder.Encode
		}
		if _, err := encode(context.Background(), input.text); err != nil {
			t.Fatalf("encode %s: %v", input.role, err)
		}
		first, second := <-model.inputs, <-model.inputs
		for _, chunk := range []string{first, second} {
			if !strings.HasPrefix(chunk, input.role+": ") {
				t.Errorf("%s chunk is missing its role prefix: %q", input.role, chunk)
			}
			if got := len(whitespaceWordPieceTokenizer{}.Tokenize(chunk)); got > 6 {
				t.Errorf("%s chunk has %d content tokens, maximum is 6: %q", input.role, got, chunk)
			}
		}
	}
}

func TestCybertronEmbedderUsesE5QueryAndPassagePrefixes(t *testing.T) {
	model := &recordingTextEncoder{inputs: make(chan string, 2), vector: []float64{0.2, 0.8}}
	embedder := &CybertronEmbedder{
		modelPool: make(chan textencoding.Interface, 1),
		allModels: []textencoding.Interface{model},
		modelName: "intfloat/multilingual-e5-small",
		dimension: 2,
	}
	embedder.modelPool <- model

	if _, err := embedder.Encode(context.Background(), "La politique est conservée."); err != nil {
		t.Fatalf("Encode passage: %v", err)
	}
	if got := <-model.inputs; got != "passage: La politique est conservée." {
		t.Fatalf("passage input = %q", got)
	}
	queryEmbedder, ok := any(embedder).(interface {
		EncodeQuery(context.Context, string) ([]float32, error)
	})
	if !ok {
		t.Fatal("CybertronEmbedder does not support role-aware query encoding")
	}
	if _, err := queryEmbedder.EncodeQuery(context.Background(), "Quelle politique est conservée ?"); err != nil {
		t.Fatalf("EncodeQuery: %v", err)
	}
	if got := <-model.inputs; got != "query: Quelle politique est conservée ?" {
		t.Fatalf("query input = %q", got)
	}
}

func TestCybertronEmbedderRejectsModelDimensionMismatch(t *testing.T) {
	model := &recordingTextEncoder{inputs: make(chan string, 1), vector: []float64{0.1, 0.2, 0.3}}
	embedder := &CybertronEmbedder{
		modelPool: make(chan textencoding.Interface, 1),
		allModels: []textencoding.Interface{model},
		modelName: "intfloat/multilingual-e5-small",
		dimension: 2,
	}
	embedder.modelPool <- model
	if _, err := embedder.Encode(context.Background(), "a document"); err == nil || !strings.Contains(err.Error(), "dimension mismatch") {
		t.Fatalf("Encode error = %v, want dimension mismatch", err)
	}
}

func (m *contextAwareTextEncoder) Encode(ctx context.Context, _ string, _ int) (textencoding.Response, error) {
	close(m.started)
	<-ctx.Done()
	close(m.cancelObserved)
	close(m.encodeReturned)
	return textencoding.Response{}, ctx.Err()
}

func (m *contextAwareTextEncoder) Close() error {
	select {
	case <-m.encodeReturned:
	default:
		return errors.New("finalized before Encode returned")
	}
	m.closeCalls.Add(1)
	return nil
}

func (m *blockingTextEncoder) Encode(context.Context, string, int) (textencoding.Response, error) {
	close(m.started)
	<-m.release
	close(m.encodeReturned)
	return textencoding.Response{}, errors.New("fake encode complete")
}

func (m *blockingTextEncoder) Close() error {
	if m.encodeReturned == nil {
		m.closedBeforeEncode.Store(true)
	} else {
		select {
		case <-m.encodeReturned:
		default:
			m.closedBeforeEncode.Store(true)
		}
	}
	m.closeCalls.Add(1)
	return nil
}

func TestCybertronEmbedderCloseWaitsForActiveEncodeAndRejectsNew(t *testing.T) {
	model := &blockingTextEncoder{
		started:        make(chan struct{}),
		release:        make(chan struct{}),
		encodeReturned: make(chan struct{}),
	}
	embedder := &CybertronEmbedder{
		modelPool: make(chan textencoding.Interface, 1),
		allModels: []textencoding.Interface{model},
		dimension: 2,
	}
	embedder.modelPool <- model

	type encodeOutcome struct {
		err   error
		panic any
	}
	encodeDone := make(chan encodeOutcome, 1)
	go func() {
		outcome := encodeOutcome{}
		defer func() {
			outcome.panic = recover()
			encodeDone <- outcome
		}()
		_, outcome.err = embedder.Encode(context.Background(), "in flight")
	}()

	select {
	case <-model.started:
	case <-time.After(time.Second):
		t.Fatal("Encode did not acquire and call the fake model")
	}

	closeDone := make(chan error, 1)
	go func() { closeDone <- embedder.Close() }()
	closedDeadline := time.Now().Add(time.Second)
	for {
		embedder.mu.Lock()
		closed := embedder.closed
		embedder.mu.Unlock()
		if closed {
			break
		}
		if time.Now().After(closedDeadline) {
			t.Fatal("Close did not mark the embedder closed")
		}
		time.Sleep(time.Millisecond)
	}

	if _, err := embedder.Encode(context.Background(), "after close"); err == nil || !strings.Contains(err.Error(), "closed") {
		t.Errorf("Encode after Close error = %v, want closed error", err)
	}
	if _, err := embedder.Encode(context.Background(), ""); err == nil || !strings.Contains(err.Error(), "closed") {
		t.Errorf("empty Encode after Close error = %v, want closed error", err)
	}

	closeReturnedEarly := false
	select {
	case err := <-closeDone:
		closeReturnedEarly = true
		t.Errorf("Close returned before the active Encode completed: %v", err)
	case <-time.After(2500 * time.Millisecond):
	}

	close(model.release)
	select {
	case outcome := <-encodeDone:
		if outcome.panic != nil {
			t.Errorf("Encode panicked while returning its model: %v", outcome.panic)
		}
		if outcome.err == nil || !strings.Contains(outcome.err.Error(), "encoding failed") {
			t.Errorf("Encode error = %v, want wrapped fake model error", outcome.err)
		}
	case <-time.After(time.Second):
		t.Fatal("active Encode did not finish after release")
	}

	if !closeReturnedEarly {
		select {
		case err := <-closeDone:
			if err != nil {
				t.Errorf("Close returned error: %v", err)
			}
		case <-time.After(time.Second):
			t.Fatal("Close did not finish after active Encode completed")
		}
	}
	if model.closedBeforeEncode.Load() {
		t.Error("Close finalized the model before the active Encode returned")
	}
	if got := model.closeCalls.Load(); got != 1 {
		t.Errorf("model Close calls = %d, want 1", got)
	}
}

func TestCybertronEmbedderCloseContextReturnsOnDeadlineAndFinalizesAfterEncode(t *testing.T) {
	model := &blockingTextEncoder{
		started:        make(chan struct{}),
		release:        make(chan struct{}),
		encodeReturned: make(chan struct{}),
	}
	embedder := &CybertronEmbedder{
		modelPool: make(chan textencoding.Interface, 1),
		allModels: []textencoding.Interface{model},
		dimension: 2,
	}
	embedder.modelPool <- model

	encodeDone := make(chan struct{})
	go func() {
		defer close(encodeDone)
		_, _ = embedder.Encode(context.Background(), "in flight")
	}()
	select {
	case <-model.started:
	case <-time.After(time.Second):
		t.Fatal("Encode did not start")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancel()
	if err := embedder.CloseContext(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("CloseContext error = %v, want deadline exceeded", err)
	}
	if got := model.closeCalls.Load(); got != 0 {
		t.Fatalf("model finalized %d times before Encode returned", got)
	}

	close(model.release)
	select {
	case <-encodeDone:
	case <-time.After(time.Second):
		t.Fatal("Encode did not finish after release")
	}
	deadline := time.Now().Add(time.Second)
	for model.closeCalls.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if model.closedBeforeEncode.Load() {
		t.Fatal("model finalized before Encode returned")
	}
	if got := model.closeCalls.Load(); got != 1 {
		t.Fatalf("model Close calls = %d, want 1", got)
	}
}

func TestCybertronEmbedderConcurrentCloseContextAndCloseShareCleanup(t *testing.T) {
	model := &blockingTextEncoder{
		started:        make(chan struct{}),
		release:        make(chan struct{}),
		encodeReturned: make(chan struct{}),
	}
	embedder := &CybertronEmbedder{
		modelPool: make(chan textencoding.Interface, 1),
		allModels: []textencoding.Interface{model},
		dimension: 2,
	}
	embedder.modelPool <- model

	go func() { _, _ = embedder.Encode(context.Background(), "in flight") }()
	select {
	case <-model.started:
	case <-time.After(time.Second):
		t.Fatal("Encode did not start")
	}

	closeReturned := make(chan error, 1)
	go func() { closeReturned <- embedder.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := embedder.CloseContext(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("CloseContext error = %v, want deadline exceeded", err)
	}
	close(model.release)
	select {
	case err := <-closeReturned:
		if err != nil {
			t.Fatalf("Close error = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("Close did not finish after Encode returned")
	}
	if got := model.closeCalls.Load(); got != 1 {
		t.Fatalf("model Close calls = %d, want 1", got)
	}
}

func TestCybertronEmbedderCloseCancelsActiveEncodeBeforeFinalizing(t *testing.T) {
	model := &contextAwareTextEncoder{
		started:        make(chan struct{}),
		encodeReturned: make(chan struct{}),
		cancelObserved: make(chan struct{}),
	}
	embedder := &CybertronEmbedder{
		modelPool: make(chan textencoding.Interface, 1),
		allModels: []textencoding.Interface{model},
		dimension: 2,
	}
	embedder.modelPool <- model

	encodeDone := make(chan error, 1)
	go func() {
		_, err := embedder.Encode(context.Background(), "cancellable")
		encodeDone <- err
	}()
	select {
	case <-model.started:
	case <-time.After(time.Second):
		t.Fatal("Encode did not start")
	}

	if err := embedder.Close(); err != nil {
		t.Fatalf("Close error = %v", err)
	}
	select {
	case <-model.cancelObserved:
	default:
		t.Fatal("Close did not cancel the active Encode context")
	}
	if err := <-encodeDone; !errors.Is(err, context.Canceled) {
		t.Fatalf("Encode error = %v, want context canceled", err)
	}
	if got := model.closeCalls.Load(); got != 1 {
		t.Fatalf("model Close calls = %d, want 1", got)
	}
}
