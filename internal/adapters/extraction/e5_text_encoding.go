package extraction

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/nlpodyssey/cybertron/pkg/converter"
	"github.com/nlpodyssey/cybertron/pkg/models/bert"
	"github.com/nlpodyssey/cybertron/pkg/tasks/textencoding"
	"github.com/nlpodyssey/cybertron/pkg/tokenizers/sentencepiece"
	"github.com/nlpodyssey/spago/embeddings/store/diskstore"
	"github.com/nlpodyssey/spago/mat"
	"github.com/nlpodyssey/spago/nn"
)

type e5TextEncoding struct {
	model         *bert.ModelForSequenceEncoding
	tokenizer     *sentencepiece.Tokenizer
	embeddings    *diskstore.Repository
	temporaryRepo string
}

func loadE5TextEncoding(modelPath string) (textencoding.Interface, error) {
	if err := prepareE5ModelFiles(modelPath); err != nil {
		return nil, err
	}
	modelFile := filepath.Join(modelPath, "spago_model.bin")
	repoPath := filepath.Join(modelPath, "repo")
	_, modelErr := os.Stat(modelFile)
	_, repoErr := os.Stat(repoPath)
	if modelErr != nil || repoErr != nil {
		overwrite := modelErr == nil
		if err := converter.Convert[float32](modelPath, overwrite); err != nil {
			return nil, fmt.Errorf("convert multilingual E5 weights: %w", err)
		}
	}
	repo, temporaryRepo, err := openEmbeddingRepository(repoPath)
	if err != nil {
		return nil, fmt.Errorf("load multilingual E5 embedding repository: %w", err)
	}
	model, err := nn.LoadFromFile[*bert.ModelForSequenceEncoding](modelFile)
	if err != nil {
		_ = closeEmbeddingRepository(repo, temporaryRepo)
		return nil, fmt.Errorf("load multilingual E5 model: %w", err)
	}
	if err := model.Bert.SetEmbeddings(repo); err != nil {
		_ = closeEmbeddingRepository(repo, temporaryRepo)
		return nil, fmt.Errorf("attach multilingual E5 embeddings: %w", err)
	}
	tokenizer, err := sentencepiece.NewFromModelFolder(modelPath, false)
	if err != nil {
		_ = closeEmbeddingRepository(repo, temporaryRepo)
		return nil, fmt.Errorf("load multilingual E5 SentencePiece tokenizer: %w", err)
	}
	return &e5TextEncoding{
		model:         model,
		tokenizer:     tokenizer,
		embeddings:    repo,
		temporaryRepo: temporaryRepo,
	}, nil
}

func (e *e5TextEncoding) Close() error {
	err := closeEmbeddingRepository(e.embeddings, e.temporaryRepo)
	e.embeddings = nil
	e.temporaryRepo = ""
	return err
}

func prepareE5ModelFiles(modelPath string) error {
	spiecePath := filepath.Join(modelPath, "spiece.model")
	if _, err := os.Stat(spiecePath); os.IsNotExist(err) {
		source := filepath.Join(modelPath, "sentencepiece.bpe.model")
		if _, err := os.Stat(source); err != nil {
			return fmt.Errorf("multilingual E5 requires sentencepiece.bpe.model: %w", err)
		}
		if err := copyModelFile(source, spiecePath); err != nil {
			return fmt.Errorf("prepare multilingual E5 SentencePiece file: %w", err)
		}
	}
	vocabPath := filepath.Join(modelPath, "vocab.txt")
	if _, err := os.Stat(vocabPath); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	var config struct {
		VocabSize int `json:"vocab_size"`
	}
	configFile, err := os.Open(filepath.Join(modelPath, "config.json"))
	if err != nil {
		return fmt.Errorf("read multilingual E5 config: %w", err)
	}
	decodeErr := json.NewDecoder(configFile).Decode(&config)
	closeErr := configFile.Close()
	if decodeErr != nil {
		return fmt.Errorf("decode multilingual E5 config: %w", decodeErr)
	}
	if closeErr != nil {
		return closeErr
	}
	if config.VocabSize < 1 || config.VocabSize > 1000000 {
		return fmt.Errorf("multilingual E5 config has invalid vocab_size %d", config.VocabSize)
	}
	tokenizer, err := sentencepiece.NewFromModelFolder(modelPath, false)
	if err != nil {
		return fmt.Errorf("read multilingual E5 vocabulary: %w", err)
	}
	ids := make([]int, config.VocabSize)
	for i := range ids {
		ids[i] = i
	}
	words := tokenizer.IDsToTokens(ids)
	temporary, err := os.CreateTemp(modelPath, "vocab-*.tmp")
	if err != nil {
		return fmt.Errorf("create multilingual E5 vocabulary: %w", err)
	}
	temporaryPath := temporary.Name()
	keep := false
	defer func() {
		if !keep {
			_ = os.Remove(temporaryPath)
		}
	}()
	for _, word := range words {
		if strings.ContainsAny(word, "\r\n") {
			_ = temporary.Close()
			return fmt.Errorf("multilingual E5 vocabulary token contains a newline")
		}
		if _, err := fmt.Fprintln(temporary, word); err != nil {
			_ = temporary.Close()
			return err
		}
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	if err := os.Rename(temporaryPath, vocabPath); err != nil {
		return fmt.Errorf("install multilingual E5 vocabulary: %w", err)
	}
	keep = true
	return nil
}

func copyModelFile(source, target string) error {
	data, err := os.ReadFile(source)
	if err != nil {
		return err
	}
	temporary, err := os.CreateTemp(filepath.Dir(target), "model-*.tmp")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	if _, err := temporary.Write(data); err != nil {
		_ = temporary.Close()
		_ = os.Remove(temporaryPath)
		return err
	}
	if err := temporary.Close(); err != nil {
		_ = os.Remove(temporaryPath)
		return err
	}
	if err := os.Rename(temporaryPath, target); err != nil {
		_ = os.Remove(temporaryPath)
		return err
	}
	return nil
}

func e5InputTokens(pieces []string) []string {
	tokens := make([]string, 0, len(pieces)+2)
	tokens = append(tokens, "<s>")
	tokens = append(tokens, pieces...)
	tokens = append(tokens, "</s>")
	return tokens
}

func (e *e5TextEncoding) Encode(ctx context.Context, text string, poolingStrategy int) (textencoding.Response, error) {
	if err := ctx.Err(); err != nil {
		return textencoding.Response{}, err
	}
	if strings.TrimSpace(text) == "" {
		return textencoding.Response{}, fmt.Errorf("multilingual E5 cannot encode empty text")
	}
	pieces := e.tokenizer.Tokenize(text)
	encoded, err := e.model.Encode(e5InputTokens(pieces), bert.PoolingStrategyType(poolingStrategy))
	if err != nil {
		return textencoding.Response{}, err
	}
	// Spago publishes Value before its forward goroutine has finished; leave
	// inference graph matrices to the GC rather than releasing them early.
	vector := append([]float64(nil), encoded.Value().Data().F64()...)
	return textencoding.Response{Vector: mat.NewVecDense[float64](vector)}, nil
}
