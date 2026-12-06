// Package extraction provides embedding generation and NLP extraction adapters.
// Cybertron embedder adapter using real NLP models
package extraction

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/benoitpetit/mira/internal/usecases/ports"
	"github.com/nlpodyssey/cybertron/pkg/converter"
	"github.com/nlpodyssey/cybertron/pkg/downloader"
	"github.com/nlpodyssey/cybertron/pkg/models"
	"github.com/nlpodyssey/cybertron/pkg/models/bert"
	"github.com/nlpodyssey/cybertron/pkg/tasks"
	"github.com/nlpodyssey/cybertron/pkg/tasks/textencoding"
	"github.com/nlpodyssey/cybertron/pkg/tokenizers"
	"github.com/nlpodyssey/cybertron/pkg/tokenizers/sentencepiece"
	"github.com/nlpodyssey/cybertron/pkg/tokenizers/wordpiecetokenizer"
	"github.com/nlpodyssey/cybertron/pkg/vocabulary"
	"github.com/rs/zerolog"
)

type lowerCaseTokenizer struct {
	inner tokenizers.Tokenizer
}

func (t lowerCaseTokenizer) Tokenize(text string) []tokenizers.StringOffsetsPair {
	return t.inner.Tokenize(strings.ToLower(text))
}

type sentencePieceOffsetTokenizer struct {
	tokenizer *sentencepiece.Tokenizer
}

func (t sentencePieceOffsetTokenizer) Tokenize(text string) []tokenizers.StringOffsetsPair {
	tokens := t.tokenizer.Tokenize(text)
	result := make([]tokenizers.StringOffsetsPair, len(tokens))
	for i, token := range tokens {
		result[i].String = token
	}
	return result
}

type embeddingChunk struct {
	text   string
	weight int
}

// CybertronEmbedder uses Cybertron for real embeddings with a model pool
// to allow concurrent encoding without global serialization.
type CybertronEmbedder struct {
	modelPool         chan textencoding.Interface
	allModels         []textencoding.Interface
	modelsDir         string
	modelName         string
	dimension         int
	tokenizer         tokenizers.Tokenizer
	maxSequenceTokens int
	closeOnce         sync.Once
	closeDone         chan struct{}
	closeErr          error
	closed            bool
	lifecycleCtx      context.Context
	lifecycleCancel   context.CancelFunc
	encodeWG          sync.WaitGroup
	mu                sync.Mutex
}

// CybertronEmbedderOptions configures the embedder
type CybertronEmbedderOptions struct {
	ModelName string
	ModelsDir string
	Dimension int
	PoolSize  int
}

// NewCybertronEmbedder creates a new Cybertron embedder with a model pool.
func NewCybertronEmbedder(opts CybertronEmbedderOptions) (*CybertronEmbedder, error) {
	if opts.PoolSize <= 0 {
		opts.PoolSize = 2
	}

	// Ensure models directory exists
	if err := os.MkdirAll(opts.ModelsDir, 0o755); err != nil {
		return nil, fmt.Errorf("failed to create models directory: %w", err)
	}

	// Suppress Cybertron's JSON logs by disabling zerolog output
	zerolog.SetGlobalLevel(zerolog.Disabled)

	// Check if model already exists locally
	modelPath := filepath.Join(opts.ModelsDir, opts.ModelName)
	modelExists := validModelConfig(filepath.Join(modelPath, "config.json"))
	modelDownloaded := false
	e5Model := strings.Contains(strings.ToLower(opts.ModelName), "multilingual-e5-")
	if e5Model && !modelExists {
		return nil, fmt.Errorf("multilingual E5 must be installed from a pinned local model directory before loading")
	}
	if !modelExists {
		// Cybertron may leave partial files behind when a download is interrupted.
		// Remove that unusable cache so the next load performs a clean download.
		if err := os.RemoveAll(modelPath); err != nil && !os.IsNotExist(err) {
			return nil, fmt.Errorf("failed to clear incomplete model cache: %w", err)
		}
	}

	// If model doesn't exist, show download message and start progress indicator
	var progressStop chan struct{}
	if !modelExists {
		log.Printf("[Embedder] Model not found locally, downloading: %s", opts.ModelName)
		log.Printf("[Embedder] This may take several minutes depending on your connection...")

		progressStop = make(chan struct{})
		go func() {
			ticker := time.NewTicker(5 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-ticker.C:
					log.Printf("[Embedder] Download in progress... please wait")
				case <-progressStop:
					return
				}
			}
		}()
	}

	loadModel := func() (textencoding.Interface, error) {
		if e5Model {
			return loadE5TextEncoding(modelPath)
		}
		if runtime.GOOS == "windows" && hasConvertedBertModel(modelPath) {
			return loadBertTextEncoding(modelPath)
		}
		// Match tasks.Load's default download and conversion policies without
		// using its asynchronous graph-releasing BERT encoder.
		if err := downloader.Download(opts.ModelsDir, opts.ModelName, false, ""); err != nil {
			return nil, err
		}
		if err := converter.Convert[float32](modelPath, false); err != nil {
			return nil, fmt.Errorf("failed to convert model: %w", err)
		}
		cfg, err := models.ReadCommonModelConfig(modelPath, "")
		if err != nil {
			return nil, err
		}
		if cfg.ModelType != "bert" {
			return nil, fmt.Errorf("model type %q doesn't support the text encoding task", cfg.ModelType)
		}
		modelDownloaded = !modelExists
		return loadBertTextEncoding(modelPath)
	}

	// Load the first model instance (triggers download if needed for standard models)
	modelPool := make([]textencoding.Interface, 0, opts.PoolSize)
	m, err := loadModel()
	if progressStop != nil {
		close(progressStop)
	}
	if err != nil {
		if !modelExists {
			// Do not let a failed download poison all subsequent starts.
			_ = os.RemoveAll(modelPath)
		}
		return nil, fmt.Errorf("failed to load cybertron model %s: %w", opts.ModelName, err)
	}
	modelPool = append(modelPool, m)

	// Load additional model instances for the pool
	for i := 1; i < opts.PoolSize; i++ {
		mi, err := loadModel()
		if err != nil {
			// Finalize already loaded models on error
			var cleanupErr error
			for _, loaded := range modelPool {
				cleanupErr = errors.Join(cleanupErr, finalizeTextEncoding(loaded))
			}
			if cleanupErr != nil {
				err = fmt.Errorf("%w (model cleanup failed: %v)", err, cleanupErr)
			}
			return nil, fmt.Errorf("failed to load cybertron model instance %d: %w", i+1, err)
		}
		modelPool = append(modelPool, mi)
	}
	tokenizer, maxSequenceTokens, err := loadTokenizer(modelPath, e5Model)
	if err != nil {
		var cleanupErr error
		for _, loaded := range modelPool {
			cleanupErr = errors.Join(cleanupErr, finalizeTextEncoding(loaded))
		}
		if cleanupErr != nil {
			err = fmt.Errorf("%w (model cleanup failed: %v)", err, cleanupErr)
		}
		return nil, fmt.Errorf("load tokenizer for model %s: %w", opts.ModelName, err)
	}

	if !modelExists || modelDownloaded {
		log.Printf("[Embedder] Model downloaded and loaded successfully (%d instances)", opts.PoolSize)
	} else {
		log.Printf("[Embedder] Model loaded from cache (%d instances)", opts.PoolSize)
	}

	pool := make(chan textencoding.Interface, opts.PoolSize)
	for _, mi := range modelPool {
		pool <- mi
	}
	lifecycleCtx, lifecycleCancel := context.WithCancel(context.Background())

	return &CybertronEmbedder{
		modelPool:         pool,
		allModels:         modelPool,
		modelsDir:         opts.ModelsDir,
		modelName:         opts.ModelName,
		dimension:         opts.Dimension,
		tokenizer:         tokenizer,
		maxSequenceTokens: maxSequenceTokens,
		lifecycleCtx:      lifecycleCtx,
		lifecycleCancel:   lifecycleCancel,
	}, nil
}

func hasConvertedBertModel(modelPath string) bool {
	for _, name := range []string{"config.json", "tokenizer_config.json", "vocab.txt", "spago_model.bin"} {
		info, err := os.Stat(filepath.Join(modelPath, name))
		if err != nil || !info.Mode().IsRegular() {
			return false
		}
	}
	repoPath := filepath.Join(modelPath, "repo")
	for _, store := range []string{
		"store_cG9zaXRpb25z",
		"store_dG9rZW5fdHlwZXM",
		"store_dG9rZW5z",
	} {
		storePath := filepath.Join(repoPath, store)
		info, err := os.Stat(storePath)
		if err != nil || !info.IsDir() {
			return false
		}
		entries, err := os.ReadDir(storePath)
		if err != nil || len(entries) == 0 {
			return false
		}
	}
	return true
}

func finalizeTextEncoding(model textencoding.Interface) error {
	if closer, ok := model.(interface{ Close() error }); ok {
		return closer.Close()
	}
	tasks.Finalize(model)
	return nil
}

func loadTokenizer(modelPath string, e5Model bool) (tokenizers.Tokenizer, int, error) {
	config, err := bert.ConfigFromFile[bert.Config](filepath.Join(modelPath, "config.json"))
	if err != nil {
		return nil, 0, err
	}
	if config.MaxPositionEmbeddings <= 2 {
		return nil, 0, fmt.Errorf("invalid max_position_embeddings %d", config.MaxPositionEmbeddings)
	}
	if e5Model {
		tokenizer, err := sentencepiece.NewFromModelFolder(modelPath, false)
		if err != nil {
			return nil, 0, err
		}
		return sentencePieceOffsetTokenizer{tokenizer: tokenizer}, config.MaxPositionEmbeddings, nil
	}

	tokenizerConfig, err := bert.ConfigFromFile[bert.TokenizerConfig](filepath.Join(modelPath, "tokenizer_config.json"))
	if err != nil {
		return nil, 0, err
	}
	vocab, err := vocabulary.NewFromFile(filepath.Join(modelPath, "vocab.txt"))
	if err != nil {
		return nil, 0, err
	}
	tokenizer := wordpiecetokenizer.New(vocab)
	if tokenizerConfig.DoLowerCase {
		return lowerCaseTokenizer{inner: tokenizer}, config.MaxPositionEmbeddings, nil
	}
	return tokenizer, config.MaxPositionEmbeddings, nil
}

func validModelConfig(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()

	var cfg map[string]any
	if err := json.NewDecoder(f).Decode(&cfg); err != nil {
		return false
	}
	return len(cfg) > 0
}

// Encode implements Embedder
func (c *CybertronEmbedder) Encode(ctx context.Context, text string) ([]float32, error) {
	return c.encode(ctx, "passage", text)
}

// EncodeQuery uses the query role required by retrieval models such as E5.
// Other configured models keep the existing input contract.
func (c *CybertronEmbedder) EncodeQuery(ctx context.Context, text string) ([]float32, error) {
	return c.encode(ctx, "query", text)
}

func (c *CybertronEmbedder) roleInput(role, text string) string {
	if !strings.Contains(strings.ToLower(c.modelName), "multilingual-e5-") || strings.TrimSpace(text) == "" {
		return text
	}
	return role + ": " + text
}

func (c *CybertronEmbedder) encode(ctx context.Context, role, text string) ([]float32, error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, fmt.Errorf("embedder is closed")
	}
	if text == "" {
		c.mu.Unlock()
		return make([]float32, c.dimension), nil
	}
	chunks, err := c.splitForEncoding(role, text)
	if err != nil {
		c.mu.Unlock()
		return nil, err
	}
	if c.lifecycleCtx == nil {
		c.lifecycleCtx, c.lifecycleCancel = context.WithCancel(context.Background())
	}
	encodeCtx, encodeCancel := context.WithCancel(ctx)
	stopLifecycleCancel := context.AfterFunc(c.lifecycleCtx, encodeCancel)
	c.encodeWG.Add(1)
	c.mu.Unlock()
	defer c.encodeWG.Done()
	defer encodeCancel()
	defer stopLifecycleCancel()

	chunkVectors, err := c.encodeChunks(encodeCtx, chunks)
	if err != nil {
		return nil, err
	}
	vector := make([]float64, c.dimension)
	totalWeight := 0
	for index, chunk := range chunks {
		values := chunkVectors[index]
		for i, value := range values {
			vector[i] += value * float64(chunk.weight)
		}
		totalWeight += chunk.weight
	}

	if totalWeight == 0 {
		return make([]float32, c.dimension), nil
	}
	vec32 := make([]float32, c.dimension)
	for i, value := range vector {
		vec32[i] = float32(value / float64(totalWeight))
	}
	return vec32, nil
}

func (c *CybertronEmbedder) encodeChunks(ctx context.Context, chunks []embeddingChunk) ([][]float64, error) {
	workerCount := min(len(chunks), cap(c.modelPool))
	if workerCount == 0 {
		workerCount = 1
	}
	results := make([][]float64, len(chunks))
	errorsByChunk := make([]error, len(chunks))
	jobs := make(chan int)
	var workers sync.WaitGroup
	workers.Add(workerCount)
	for range workerCount {
		go func() {
			defer workers.Done()
			for index := range jobs {
				var model textencoding.Interface
				select {
				case model = <-c.modelPool:
				case <-ctx.Done():
					errorsByChunk[index] = ctx.Err()
					continue
				}

				result, err := model.Encode(ctx, chunks[index].text, int(bert.MeanPooling))
				// The pool has a slot for every loaded model. Return the instance
				// before checking the result so Close can drain it after this call.
				c.modelPool <- model
				if err == nil && ctx.Err() != nil {
					err = ctx.Err()
				}
				if err != nil {
					errorsByChunk[index] = fmt.Errorf("encoding failed: %w", err)
					continue
				}
				values := append([]float64(nil), result.Vector.Data().F64()...)
				if len(values) != c.dimension {
					errorsByChunk[index] = fmt.Errorf("embedding dimension mismatch for model %s: got %d, expected %d", c.modelName, len(values), c.dimension)
					continue
				}
				results[index] = values
			}
		}()
	}
	for index := range chunks {
		jobs <- index
	}
	close(jobs)
	workers.Wait()
	for _, err := range errorsByChunk {
		if err != nil {
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return results, nil
}

func (c *CybertronEmbedder) splitForEncoding(role, text string) ([]embeddingChunk, error) {
	prefix := ""
	if strings.Contains(strings.ToLower(c.modelName), "multilingual-e5-") && strings.TrimSpace(text) != "" {
		prefix = role + ": "
	}
	input := prefix + text
	if c.tokenizer == nil {
		return []embeddingChunk{{text: c.roleInput(role, text), weight: 1}}, nil
	}
	if c.maxSequenceTokens <= 2 {
		return nil, fmt.Errorf("model %s has invalid maximum sequence length %d", c.modelName, c.maxSequenceTokens)
	}
	if len(c.tokenizer.Tokenize(input)) <= c.maxSequenceTokens-2 {
		return []embeddingChunk{{text: c.roleInput(role, text), weight: max(1, len(c.tokenizer.Tokenize(input)))}}, nil
	}
	contentLimit := c.maxSequenceTokens - 2
	if len(c.tokenizer.Tokenize(prefix)) >= contentLimit {
		return nil, fmt.Errorf("model %s sequence limit %d leaves no room for content", c.modelName, c.maxSequenceTokens)
	}

	runes := []rune(text)
	if len(runes) == 0 {
		return []embeddingChunk{{text: c.roleInput(role, text), weight: 1}}, nil
	}
	prefixTokens := len(c.tokenizer.Tokenize(prefix))
	countContent := func(content string) int {
		count := len(c.tokenizer.Tokenize(prefix+content)) - prefixTokens
		if count < 0 {
			return 0
		}
		return count
	}
	overlapTarget := min(32, max(1, contentLimit/8))
	chunks := make([]embeddingChunk, 0, len(c.tokenizer.Tokenize(input))/contentLimit+1)
	start := 0
	newContentStart := 0
	for start < len(runes) {
		for start < len(runes) && unicode.IsSpace(runes[start]) {
			start++
		}
		if start == len(runes) {
			break
		}

		low, high := start+1, len(runes)
		for low < high {
			mid := low + (high-low+1)/2
			if len(c.tokenizer.Tokenize(prefix+string(runes[start:mid]))) <= contentLimit {
				low = mid
			} else {
				high = mid - 1
			}
		}
		end := low
		if len(c.tokenizer.Tokenize(prefix+string(runes[start:end]))) > contentLimit {
			return nil, fmt.Errorf("model %s cannot encode a single rune within sequence limit %d", c.modelName, c.maxSequenceTokens)
		}
		if end < len(runes) {
			boundary := end
			for boundary > start && !unicode.IsSpace(runes[boundary-1]) && !unicode.IsSpace(runes[boundary]) {
				boundary--
			}
			if boundary > start {
				if unicode.IsSpace(runes[boundary]) {
					end = boundary + 1
				} else {
					end = boundary
				}
			}
		}
		content := strings.TrimSpace(string(runes[start:end]))
		contentTokens := countContent(content)
		if contentTokens == 0 {
			return nil, fmt.Errorf("model %s tokenizer produced no content tokens for a non-empty chunk", c.modelName)
		}

		weight := countContent(string(runes[newContentStart:end]))
		if weight < 1 {
			weight = 1
		}
		chunks = append(chunks, embeddingChunk{text: prefix + content, weight: weight})
		if end == len(runes) {
			break
		}

		// Backtrack from the next boundary to retain a small context overlap.
		nextStart := end
		for nextStart > start {
			candidate := nextStart - 1
			if countContent(string(runes[candidate:end])) > overlapTarget {
				break
			}
			nextStart = candidate
		}
		for nextStart > start && !unicode.IsSpace(runes[nextStart]) && !unicode.IsSpace(runes[nextStart-1]) {
			nextStart--
		}
		if nextStart <= start {
			nextStart = end
		}
		newContentStart = end
		start = nextStart
	}
	if len(chunks) == 0 {
		return []embeddingChunk{{text: c.roleInput(role, text), weight: 1}}, nil
	}
	return chunks, nil
}

// Close releases all model instances
func (c *CybertronEmbedder) Close() error {
	return c.CloseContext(context.Background())
}

// CloseContext prevents new encodes and waits for active encodes to finish
// before finalizing models. If ctx expires, model cleanup continues in the
// background and no active model is finalized early.
func (c *CybertronEmbedder) CloseContext(ctx context.Context) error {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.closed = true
		if c.lifecycleCancel != nil {
			c.lifecycleCancel()
		}
		c.mu.Unlock()
		c.closeDone = make(chan struct{})

		go func() {
			c.encodeWG.Wait()

			// All encoders have returned their models before the pool is drained.
			drained := make([]textencoding.Interface, 0, len(c.allModels))
			for i := 0; i < len(c.allModels); i++ {
				drained = append(drained, <-c.modelPool)
			}
			for _, m := range drained {
				c.closeErr = errors.Join(c.closeErr, finalizeTextEncoding(m))
			}
			close(c.modelPool)
			close(c.closeDone)
		}()
	})

	select {
	case <-c.closeDone:
		return c.closeErr
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ModelName returns the model name
func (c *CybertronEmbedder) ModelName() string {
	return c.modelName
}

// Ensure CybertronEmbedder implements Embedder
var _ ports.Embedder = (*CybertronEmbedder)(nil)
