package extraction

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/benoitpetit/mira/internal/usecases/ports"
)

const maxEmbeddingResponseBytes = 16 << 20

// OpenAICompatibleEmbedder calls a local or remote service that implements
// the OpenAI embeddings request and response shape.
type OpenAICompatibleEmbedder struct {
	endpoint      string
	modelName     string
	dimension     int
	passagePrefix string
	queryPrefix   string
	apiKey        string
	client        *http.Client
}

// OpenAICompatibleEmbedderOptions configures an OpenAI-compatible embedding
// endpoint. APIKeyEnv names an environment variable; the key itself is never
// read from or written to the Mira configuration file.
type OpenAICompatibleEmbedderOptions struct {
	Endpoint      string
	ModelName     string
	Dimension     int
	APIKeyEnv     string
	Timeout       time.Duration
	PassagePrefix string
	QueryPrefix   string
}

func NewOpenAICompatibleEmbedder(opts OpenAICompatibleEmbedderOptions) (*OpenAICompatibleEmbedder, error) {
	if strings.TrimSpace(opts.ModelName) == "" {
		return nil, fmt.Errorf("embedding model is required for the openai-compatible provider")
	}
	if opts.Dimension <= 0 {
		return nil, fmt.Errorf("embedding dimension must be positive")
	}
	endpoint, err := embeddingsEndpoint(opts.Endpoint)
	if err != nil {
		return nil, err
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 30 * time.Second
	}
	return &OpenAICompatibleEmbedder{
		endpoint:      endpoint,
		modelName:     strings.TrimSpace(opts.ModelName),
		dimension:     opts.Dimension,
		passagePrefix: opts.PassagePrefix,
		queryPrefix:   opts.QueryPrefix,
		apiKey:        os.Getenv(opts.APIKeyEnv),
		client:        &http.Client{Timeout: opts.Timeout},
	}, nil
}

func embeddingsEndpoint(base string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(base))
	if err != nil || parsed == nil || parsed.Host == "" || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return "", fmt.Errorf("embedding endpoint must be an absolute HTTP(S) URL")
	}
	if parsed.User != nil || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
		return "", fmt.Errorf("embedding endpoint must not contain credentials, a query string, or a fragment")
	}
	if parsed.Scheme == "http" && !isLocalEndpointHost(parsed.Hostname()) {
		return "", fmt.Errorf("embedding endpoint must use HTTPS unless it points to localhost")
	}

	path := strings.TrimRight(parsed.Path, "/")
	if !strings.HasSuffix(path, "/embeddings") {
		path += "/embeddings"
	}
	parsed.Path = path
	return parsed.String(), nil
}

func isLocalEndpointHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (e *OpenAICompatibleEmbedder) Encode(ctx context.Context, text string) ([]float32, error) {
	return e.encode(ctx, e.passagePrefix+text)
}

func (e *OpenAICompatibleEmbedder) EncodeQuery(ctx context.Context, text string) ([]float32, error) {
	return e.encode(ctx, e.queryPrefix+text)
}

func (e *OpenAICompatibleEmbedder) encode(ctx context.Context, text string) ([]float32, error) {
	if e == nil || e.client == nil {
		return nil, fmt.Errorf("embedding provider is not initialized")
	}
	if strings.TrimSpace(text) == "" {
		return nil, fmt.Errorf("embedding input must not be empty")
	}
	requestBody := struct {
		Model          string `json:"model"`
		Input          string `json:"input"`
		EncodingFormat string `json:"encoding_format"`
		Dimensions     int    `json:"dimensions,omitempty"`
	}{
		Model:          e.modelName,
		Input:          text,
		EncodingFormat: "float",
	}
	// OpenAI's text-embedding-3 models support a requested output dimension.
	// Other compatible providers keep their model's native dimension.
	if strings.HasPrefix(strings.ToLower(e.modelName), "text-embedding-3-") {
		requestBody.Dimensions = e.dimension
	}
	body, err := json.Marshal(requestBody)
	if err != nil {
		return nil, fmt.Errorf("encode embedding request: %w", err)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, e.endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("create embedding request: %w", err)
	}
	request.Header.Set("Content-Type", "application/json")
	if e.apiKey != "" {
		request.Header.Set("Authorization", "Bearer "+e.apiKey)
	}
	response, err := e.client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("call embedding provider: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return nil, fmt.Errorf("embedding provider returned HTTP %d", response.StatusCode)
	}
	var decoded struct {
		Data []struct {
			Index     int       `json:"index"`
			Embedding []float64 `json:"embedding"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, maxEmbeddingResponseBytes)).Decode(&decoded); err != nil {
		return nil, fmt.Errorf("decode embedding response: %w", err)
	}
	if len(decoded.Data) != 1 || decoded.Data[0].Index != 0 {
		return nil, fmt.Errorf("embedding provider returned %d vectors; exactly one was expected", len(decoded.Data))
	}
	values := decoded.Data[0].Embedding
	if len(values) != e.dimension {
		return nil, fmt.Errorf("embedding provider returned dimension %d; configured dimension is %d", len(values), e.dimension)
	}
	vector := make([]float32, len(values))
	for i, value := range values {
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return nil, fmt.Errorf("embedding provider returned a non-finite value at index %d", i)
		}
		vector[i] = float32(value)
	}
	return vector, nil
}

func (e *OpenAICompatibleEmbedder) Close() error {
	if e != nil && e.client != nil {
		e.client.CloseIdleConnections()
	}
	return nil
}

var _ ports.Embedder = (*OpenAICompatibleEmbedder)(nil)
var _ ports.QueryEmbedder = (*OpenAICompatibleEmbedder)(nil)
var _ ports.Closer = (*OpenAICompatibleEmbedder)(nil)
