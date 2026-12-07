package extraction

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/nlpodyssey/cybertron/pkg/models/bert"
	"github.com/nlpodyssey/cybertron/pkg/tasks/textencoding"
	"github.com/nlpodyssey/cybertron/pkg/tokenizers"
	"github.com/nlpodyssey/cybertron/pkg/tokenizers/wordpiecetokenizer"
	"github.com/nlpodyssey/spago/embeddings/store/diskstore"
	"github.com/nlpodyssey/spago/mat"
	"github.com/nlpodyssey/spago/nn"
)

type bertTextEncoding struct {
	model         *bert.ModelForSequenceEncoding
	tokenizer     tokenizers.Tokenizer
	embeddings    *diskstore.Repository
	temporaryRepo string
}

func loadBertTextEncoding(modelPath string) (textencoding.Interface, error) {
	tokenizer, _, err := loadTokenizer(modelPath, false)
	if err != nil {
		return nil, fmt.Errorf("load BERT tokenizer: %w", err)
	}
	repo, temporaryRepo, err := openEmbeddingRepository(filepath.Join(modelPath, "repo"))
	if err != nil {
		return nil, fmt.Errorf("load BERT embedding repository: %w", err)
	}
	model, err := nn.LoadFromFile[*bert.ModelForSequenceEncoding](filepath.Join(modelPath, "spago_model.bin"))
	if err != nil {
		_ = closeEmbeddingRepository(repo, temporaryRepo)
		return nil, fmt.Errorf("load BERT model: %w", err)
	}
	if err := model.Bert.SetEmbeddings(repo); err != nil {
		_ = closeEmbeddingRepository(repo, temporaryRepo)
		return nil, fmt.Errorf("attach BERT embeddings: %w", err)
	}
	return &bertTextEncoding{
		model:         model,
		tokenizer:     tokenizer,
		embeddings:    repo,
		temporaryRepo: temporaryRepo,
	}, nil
}

func (e *bertTextEncoding) Encode(ctx context.Context, text string, poolingStrategy int) (textencoding.Response, error) {
	if err := ctx.Err(); err != nil {
		return textencoding.Response{}, err
	}
	tokens := []string{wordpiecetokenizer.DefaultClassToken}
	tokens = append(tokens, tokenizers.GetStrings(e.tokenizer.Tokenize(text))...)
	tokens = append(tokens, wordpiecetokenizer.DefaultSequenceSeparator)
	encoded, err := e.model.Encode(tokens, bert.PoolingStrategyType(poolingStrategy))
	if err != nil {
		return textencoding.Response{}, err
	}
	// Value is published before Spago's forward goroutine has finished using
	// the graph. ReleaseGraph is therefore unsafe even after Value returns.
	// Do not return graph matrices to the workspace; let Go collect them.
	vector := append([]float64(nil), encoded.Value().Data().F64()...)
	return textencoding.Response{Vector: mat.NewVecDense[float64](vector)}, nil
}

func (e *bertTextEncoding) Close() error {
	err := closeEmbeddingRepository(e.embeddings, e.temporaryRepo)
	e.embeddings = nil
	e.temporaryRepo = ""
	return err
}
