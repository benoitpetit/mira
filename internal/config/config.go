// Package config provides application configuration loading and validation.
package config

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/benoitpetit/mira/internal/domain/valueobjects"
	"github.com/benoitpetit/mira/internal/util"

	"gopkg.in/yaml.v3"
)

// Default transport constants.
const (
	TransportStdio                    = "stdio"
	TransportSSE                      = "sse"
	TransportHTTP                     = "http"
	StoragePostgres                   = "postgres"
	CurrentVersion                    = "0.9.6"
	EmbeddingProviderCybertron        = "cybertron"
	EmbeddingProviderOpenAICompatible = "openai-compatible"
	ToolProfileFull                   = "full"
)

// Config represents complete configuration
type Config struct {
	// BenchmarkAblation is set only by the isolated quality evaluation runner.
	// It is intentionally excluded from user configuration files.
	BenchmarkAblation string             `yaml:"-" json:"-"`
	System            SystemConfig       `yaml:"system"`
	Storage           StorageConfig      `yaml:"storage"`
	Embeddings        EmbeddingsConfig   `yaml:"embeddings"`
	Allocator         AllocatorConfig    `yaml:"allocator"`
	DecayRates        map[string]float64 `yaml:"decay_rates"`
	ArchiveThresholds map[string]float64 `yaml:"archive_thresholds"`
	OverlapCache      OverlapCacheConfig `yaml:"overlap_cache"`
	Extraction        ExtractionConfig   `yaml:"extraction"`
	MCP               MCPConfig          `yaml:"mcp"`
	API               APIConfig          `yaml:"api"`
	HNSW              HNSWConfig         `yaml:"hnsw"`
	Metrics           MetricsConfig      `yaml:"metrics"`
	Webhooks          WebhooksConfig     `yaml:"webhooks"`
	Recall            RecallConfig       `yaml:"recall"`
	Sharing           SharingConfig      `yaml:"sharing"`
	// AgentMemory is the built-in identity and continuity memory of the agent.
	AgentMemory AgentMemoryConfig `yaml:"agent_memory"`
	Compression CompressionConfig `yaml:"compression"`
}

type SharingConfig struct {
	Preferences bool `yaml:"preferences"`
	Soul        bool `yaml:"soul"`
}

// AgentMemoryConfig controls MIRA's built-in identity and continuity memory.
type AgentMemoryConfig struct {
	Enabled bool `yaml:"enabled"`

	// Extraction controls how identity traits are extracted from conversations.
	Extraction AgentMemoryExtractionConfig `yaml:"extraction"`

	// Recall controls the identity prompt generation budget and behavior.
	Recall AgentMemoryRecallConfig `yaml:"recall"`

	// DriftDetection configures identity drift monitoring.
	DriftDetection AgentMemoryDriftConfig `yaml:"drift_detection"`

	// ModelSwap controls automatic reinforcement after a model change.
	ModelSwap AgentMemoryModelSwapConfig `yaml:"model_swap"`

	// Evolution controls versioned identity history tracking.
	Evolution AgentMemoryEvolutionConfig `yaml:"evolution"`

	// Memory controls enrichment of agent memory with relevant MIRA memories.
	Memory AgentMemoryEnrichmentConfig `yaml:"memory"`
}

// UnmarshalYAML decodes onto existing defaults so partial configuration files
// keep the normal MIRA defaults.
func (c *Config) UnmarshalYAML(node *yaml.Node) error {
	type plainConfig Config
	// Decode onto the existing value so Load() keeps defaults for fields omitted
	// by a partial configuration file.
	decoded := plainConfig(*c)
	if err := node.Decode(&decoded); err != nil {
		return err
	}
	embeddingsNode := yamlMappingValue(node, "embeddings")
	if yamlMappingValue(embeddingsNode, "current_model") != nil && yamlMappingValue(embeddingsNode, "model_hash") == nil {
		decoded.Embeddings.ModelHash = util.ComputeModelHash(decoded.Embeddings.modelIdentity())
	}

	*c = Config(decoded)
	return nil
}

func yamlMappingValue(node *yaml.Node, key string) *yaml.Node {
	if node == nil {
		return nil
	}
	if node.Kind == yaml.DocumentNode && len(node.Content) > 0 {
		node = node.Content[0]
	}
	if node.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			return node.Content[i+1]
		}
	}
	return nil
}

type AgentMemoryExtractionConfig struct {
	MinTraitConfidence      float64 `yaml:"min_trait_confidence"`
	MinObservationsForTrait int     `yaml:"min_observations_for_trait"`
}

type AgentMemoryRecallConfig struct {
	DefaultBudgetTokens int `yaml:"default_budget_tokens"`
}

type AgentMemoryDriftConfig struct {
	Threshold             float64 `yaml:"threshold"`
	WindowSize            int     `yaml:"window_size"`
	AutoCheckAfterCapture bool    `yaml:"auto_check_after_capture"`
}

type AgentMemoryModelSwapConfig struct {
	AutoReinforce bool `yaml:"auto_reinforce"`
}

type AgentMemoryEvolutionConfig struct {
	Enabled              bool `yaml:"enabled"`
	MaxHistoryVersions   int  `yaml:"max_history_versions"`
	MaxMilestoneVersions int  `yaml:"max_milestone_versions"`
}

// AgentMemoryEnrichmentConfig controls enrichment from MIRA memories.
type AgentMemoryEnrichmentConfig struct {
	// EnrichWithMiraMemories enables injecting relevant MIRA memories into
	// identity recall prompts, giving the AI richer personal history context.
	EnrichWithMiraMemories bool `yaml:"enrich_with_mira_memories"`

	// MaxMiraMemories caps the number of MIRA memories injected per identity
	// recall. Has no effect when EnrichWithMiraMemories is false. Default: 5.
	MaxMiraMemories int `yaml:"max_mira_memories"`
}

type QueryExpansionConfig struct {
	Enabled     bool    `yaml:"enabled"`
	NumVariants int     `yaml:"num_variants"`
	Temperature float64 `yaml:"temperature"`
}

type SearchTimeClusteringConfig struct {
	Enabled             bool    `yaml:"enabled"`
	SimilarityThreshold float64 `yaml:"similarity_threshold"`
}

type RerankerConfig struct {
	Enabled bool `yaml:"enabled"`
	TopK    int  `yaml:"top_k"`
}

type RecallConfig struct {
	AdaptiveThresholdMethod  string                     `yaml:"adaptive_threshold_method"`
	AdaptiveThresholdFloor   float64                    `yaml:"adaptive_threshold_floor"`
	AdaptiveThresholdCeiling float64                    `yaml:"adaptive_threshold_ceiling"`
	EnableFTS5               bool                       `yaml:"enable_fts5"`
	FTS5Limit                int                        `yaml:"fts5_limit"`
	RRFK                     int                        `yaml:"rrf_k"`
	QueryExpansion           QueryExpansionConfig       `yaml:"query_expansion"`
	SearchTimeClustering     SearchTimeClusteringConfig `yaml:"search_time_clustering"`
	Reranker                 RerankerConfig             `yaml:"reranker"`
}

type HNSWConfig struct {
	M              int     `yaml:"M"`
	Ml             float64 `yaml:"Ml"`
	EfConstruction int     `yaml:"ef_construction"`
	EfSearch       int     `yaml:"ef_search"`
	Seed           int64   `yaml:"seed"`
	// EncryptionKey is an optional passphrase used to encrypt vectors.bin at rest
	// with AES-256-GCM.  Leave empty to disable encryption.
	// Can also be set via the MIRA_HNSW_KEY environment variable (env takes precedence).
	EncryptionKey string `yaml:"encryption_key,omitempty"`
}

type SystemConfig struct {
	Version string `yaml:"version"`
}

type SQLiteSettingsConfig struct {
	JournalMode   string `yaml:"journal_mode"`
	Synchronous   string `yaml:"synchronous"`
	CacheSize     int    `yaml:"cache_size"`
	MmapSize      int    `yaml:"mmap_size"`
	TempStore     string `yaml:"temp_store"`
	EncryptionKey string `yaml:"encryption_key,omitempty"`
}

type PostgreSQLSettingsConfig struct {
	URL         string `yaml:"url"`
	MaxConns    int    `yaml:"max_conns"`
	MinConns    int    `yaml:"min_conns"`
	MaxIdleTime int    `yaml:"max_idle_time_seconds"`
	MaxConnTime int    `yaml:"max_conn_time_seconds"`
}

type StorageConfig struct {
	Type     string                   `yaml:"type"` // "sqlite" or "postgres"
	Path     string                   `yaml:"path"`
	SQLite   SQLiteSettingsConfig     `yaml:"sqlite"`
	Postgres PostgreSQLSettingsConfig `yaml:"postgres"`
}

type EmbeddingsConfig struct {
	Provider          string `yaml:"provider"`
	CurrentModel      string `yaml:"current_model"`
	ModelHash         string `yaml:"model_hash"`
	Dimension         int    `yaml:"dimension"`
	BatchSize         int    `yaml:"batch_size"`
	CacheSize         int    `yaml:"cache_size"`
	Endpoint          string `yaml:"endpoint,omitempty"`
	APIKeyEnv         string `yaml:"api_key_env,omitempty"`
	TimeoutSeconds    int    `yaml:"timeout_seconds,omitempty"`
	PassagePrefix     string `yaml:"passage_prefix,omitempty"`
	QueryPrefix       string `yaml:"query_prefix,omitempty"`
	UseSimpleEmbedder bool   `yaml:"use_simple_embedder,omitempty"` // For testing
}

func (c EmbeddingsConfig) modelIdentity() string {
	provider := strings.ToLower(strings.TrimSpace(c.Provider))
	if provider == "" || provider == EmbeddingProviderCybertron {
		return c.CurrentModel
	}
	return strings.Join([]string{
		provider,
		strings.TrimRight(strings.TrimSpace(c.Endpoint), "/"),
		c.CurrentModel,
		strconv.Itoa(c.Dimension),
		c.PassagePrefix,
		c.QueryPrefix,
	}, "\x00")
}

type AllocatorConfig struct {
	DefaultBudget int `yaml:"default_budget"`
	MaxCandidates int `yaml:"max_candidates"`
	// EarlyPruningThreshold is retained for configuration compatibility; current
	// recall eligibility is based on adaptive extraction confidence instead.
	EarlyPruningThreshold  float64              `yaml:"early_pruning_threshold"`
	SessionWindowSeconds   int                  `yaml:"session_window_seconds"`
	SessionBoostBeta       float64              `yaml:"session_boost_beta"`
	SessionBoostMax        float64              `yaml:"session_boost_max"`
	SessionMemoryBoost     float64              `yaml:"session_memory_boost"`
	SessionCacheTTLSeconds int                  `yaml:"session_cache_ttl_seconds"`
	CausalPenaltyAlpha     float64              `yaml:"causal_penalty_alpha"`
	DiversityBoostAlpha    float64              `yaml:"diversity_boost_alpha"`
	DensitySigmoid         DensitySigmoidConfig `yaml:"density_sigmoid"`
}

type DensitySigmoidConfig struct {
	K  float64 `yaml:"k"`
	Mu float64 `yaml:"mu"`
}

// LLMExtractionConfig configures the optional Ollama-backed LLM fingerprint extractor.
// When Enabled is true, MIRA calls the Ollama HTTP API to extract structured fingerprints.
// On any error (timeout, parse failure, etc.) it falls back to NativeExtractor
// if FallbackOnError is true (the default).
type LLMExtractionConfig struct {
	Enabled         bool   `yaml:"enabled"`
	Endpoint        string `yaml:"endpoint"`          // default: "http://localhost:11434"
	Model           string `yaml:"model"`             // default: "llama3.2:3b"
	TimeoutSeconds  int    `yaml:"timeout_seconds"`   // default: 30
	FallbackOnError bool   `yaml:"fallback_on_error"` // default: true
}

type ExtractionConfig struct {
	MinEntityLength int                 `yaml:"min_entity_length"`
	CausalLookback  int                 `yaml:"causal_lookback"`
	CausalMaxDays   int                 `yaml:"causal_max_days"`
	LLM             LLMExtractionConfig `yaml:"llm"`
}

// OverlapCacheConfig configures the overlap cache for CBA
type OverlapCacheConfig struct {
	TTLDays    int `yaml:"ttl_days"`
	MaxEntries int `yaml:"max_entries"`
}

type MCPConfig struct {
	Name           string `yaml:"name"`
	Version        string `yaml:"version"`
	Transport      string `yaml:"transport"`
	ToolProfile    string `yaml:"tool_profile"`
	TimeoutSeconds int    `yaml:"timeout_seconds"`
	Address        string `yaml:"address"`
	AuthToken      string `yaml:"auth_token,omitempty"`

	// Validation limits (configurable; MaxContentLength is shared across store and update transports).
	MaxContentLength int `yaml:"max_content_length,omitempty"`
	MaxWingLength    int `yaml:"max_wing_length,omitempty"`
	MaxRoomLength    int `yaml:"max_room_length,omitempty"`
	MaxQueryLength   int `yaml:"max_query_length,omitempty"`
}

// CompressionConfig controls rule-based context compression for session_notes.
type CompressionConfig struct {
	// AutoCompress enables automatic compression of session_notes at store time.
	// Defaults to false.
	AutoCompress bool `yaml:"auto_compress"`

	// MinTokens is the minimum token count a verbatim must have before it is a
	// candidate for auto-compression. Defaults to 100.
	MinTokens int `yaml:"min_tokens"`
}

// APIConfig configures the optional REST API server.
type APIConfig struct {
	Enabled      bool   `yaml:"enabled"`
	Address      string `yaml:"address"`               // listen address, default ":8080"
	AuthToken    string `yaml:"auth_token"`            // optional bearer token; empty = no auth
	ReadTimeout  int    `yaml:"read_timeout_seconds"`  // default 30
	WriteTimeout int    `yaml:"write_timeout_seconds"` // default 30

	// WingTokens maps bearer tokens to the list of wings they are allowed to access.
	// Defined wings: "read", "write", "delete", "admin".
	// The master AuthToken (above) bypasses wing checks and allows everything.
	// Example:
	//   wing_tokens:
	//     "ro-token-abc": ["read"]
	//     "rw-token-xyz": ["read", "write"]
	WingTokens map[string][]string `yaml:"wing_tokens"`
}

// Default returns default configuration
func Default() *Config {
	return &Config{
		System: SystemConfig{
			Version: CurrentVersion,
		},
		Storage: StorageConfig{
			Type: "sqlite",
			Path: ".mira",
			SQLite: SQLiteSettingsConfig{
				JournalMode: "WAL",
				Synchronous: "NORMAL",
				CacheSize:   -64000,
				MmapSize:    268435456,
				TempStore:   "MEMORY",
			},
			Postgres: PostgreSQLSettingsConfig{
				URL:         "postgres://postgres@localhost:5432/mira?sslmode=disable",
				MaxConns:    10,
				MinConns:    2,
				MaxIdleTime: 300,
				MaxConnTime: 1800,
			},
		},
		Embeddings: EmbeddingsConfig{
			Provider:     EmbeddingProviderCybertron,
			CurrentModel: "sentence-transformers/all-MiniLM-L6-v2",
			ModelHash:    util.ComputeModelHash("sentence-transformers/all-MiniLM-L6-v2"),
			Dimension:    384,
			BatchSize:    32,
			CacheSize:    1000,
		},
		Allocator: AllocatorConfig{
			DefaultBudget:          4000,
			MaxCandidates:          200,
			EarlyPruningThreshold:  0.6,
			SessionWindowSeconds:   7200,
			SessionBoostBeta:       0.2,
			SessionBoostMax:        1.2,
			SessionMemoryBoost:     1.3,
			SessionCacheTTLSeconds: 1800,
			CausalPenaltyAlpha:     0.15,
			DiversityBoostAlpha:    0.1,
			DensitySigmoid: DensitySigmoidConfig{
				K:  2.0,
				Mu: 0.3,
			},
		},
		DecayRates: map[string]float64{
			"decision":                           0.001,
			"fact":                               0.005,
			"preference":                         0.01,
			string(valueobjects.TypeSessionNote): 0.1,
			string(valueobjects.TypeDebugLog):    0.5,
		},
		ArchiveThresholds: map[string]float64{
			string(valueobjects.TypeSessionNote): 30,
			string(valueobjects.TypeDebugLog):    7,
		},
		Extraction: ExtractionConfig{
			MinEntityLength: 2,
			CausalLookback:  50,
			CausalMaxDays:   30,
			LLM: LLMExtractionConfig{
				Enabled:         false,
				Endpoint:        "http://localhost:11434",
				Model:           "llama3.2:3b",
				TimeoutSeconds:  30,
				FallbackOnError: true,
			},
		},
		OverlapCache: OverlapCacheConfig{
			TTLDays:    30,
			MaxEntries: 1000000,
		},
		MCP: MCPConfig{
			Name:             "mira",
			Version:          CurrentVersion,
			Transport:        TransportStdio,
			ToolProfile:      ToolProfileFull,
			TimeoutSeconds:   30,
			Address:          "localhost:3001",
			AuthToken:        "",
			MaxContentLength: valueobjects.DefaultMaxContentLength,
			MaxWingLength:    100,
			MaxRoomLength:    100,
			MaxQueryLength:   10000,
		},
		// HNSW configuration - vector search index
		// Note: EfConstruction is not supported by the underlying hnsw library (coder/hnsw v0.4.0).
		// Only M, Ml and EfSearch are effective.
		HNSW: HNSWConfig{
			M:              32,
			Ml:             0.25,
			EfConstruction: 0,
			EfSearch:       100,
			Seed:           42,
		},
		// Metrics configuration - monitoring
		Metrics: MetricsConfig{
			Enabled:        true,
			PrometheusAddr: "127.0.0.1:9090",
			ReportInterval: 60,
		},
		// Webhooks configuration - external notifications
		Webhooks: WebhooksConfig{
			Enabled:   false,
			Workers:   3,
			QueueSize: 1000,
			Timeout:   30,
		},
		// API configuration - optional REST API
		API: APIConfig{
			Enabled:      false,
			Address:      ":8080",
			ReadTimeout:  30,
			WriteTimeout: 30,
		},
		Recall: RecallConfig{
			AdaptiveThresholdMethod:  "iqr",
			AdaptiveThresholdFloor:   0.15,
			AdaptiveThresholdCeiling: 0.75,
			EnableFTS5:               true,
			FTS5Limit:                200,
			RRFK:                     60,
			QueryExpansion: QueryExpansionConfig{
				Enabled:     true,
				NumVariants: 3,
				Temperature: 0.3,
			},
			SearchTimeClustering: SearchTimeClusteringConfig{
				Enabled:             true,
				SimilarityThreshold: 0.88,
			},
			Reranker: RerankerConfig{
				Enabled: false,
				TopK:    30,
			},
		},
		AgentMemory: AgentMemoryConfig{
			Enabled: true,
			Extraction: AgentMemoryExtractionConfig{
				MinTraitConfidence:      0.3,
				MinObservationsForTrait: 5,
			},
			Recall: AgentMemoryRecallConfig{
				DefaultBudgetTokens: 1000,
			},
			DriftDetection: AgentMemoryDriftConfig{
				Threshold:             0.3,
				WindowSize:            10,
				AutoCheckAfterCapture: true,
			},
			ModelSwap: AgentMemoryModelSwapConfig{
				AutoReinforce: true,
			},
			Evolution: AgentMemoryEvolutionConfig{
				Enabled:              true,
				MaxHistoryVersions:   100,
				MaxMilestoneVersions: 8,
			},
		},
	}
}

// Load loads configuration from file and validates it
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	cfg := Default()
	if err := yaml.Unmarshal(data, cfg); err != nil {
		return nil, err
	}

	// Validate and apply defaults
	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	return cfg, nil
}

// Save saves configuration to file
func (c *Config) Save(path string) error {
	data, err := yaml.Marshal(c)
	if err != nil {
		return err
	}

	return os.WriteFile(path, data, 0o600)
}

// MetricsConfig configures metrics export
type MetricsConfig struct {
	Enabled        bool   `yaml:"enabled"`
	PrometheusAddr string `yaml:"prometheus_addr"`
	AuthToken      string `yaml:"auth_token,omitempty"`
	ReportInterval int    `yaml:"report_interval_seconds"`
}

// WebhooksConfig configures webhook notifications
type WebhooksConfig struct {
	Enabled   bool     `yaml:"enabled"`
	Workers   int      `yaml:"workers"`
	QueueSize int      `yaml:"queue_size"`
	Timeout   int      `yaml:"timeout_seconds"`
	Endpoints []string `yaml:"endpoints,omitempty"`
}

// Validate checks if the configuration is valid and applies defaults for invalid values
func (c *Config) Validate() error {
	// Version is a property of the running binary, not a deployment setting.
	// Keeping it configuration-driven caused stale local config.yaml files to
	// advertise an older MCP server version after an upgrade.
	c.System.Version = CurrentVersion
	c.MCP.Version = CurrentVersion

	// Storage validation
	if storageType := os.Getenv("MIRA_STORAGE_TYPE"); storageType != "" {
		c.Storage.Type = storageType
	}
	if c.Storage.Type == "" {
		c.Storage.Type = "sqlite"
	}

	if dataPath := os.Getenv("MIRA_DATA_PATH"); dataPath != "" {
		c.Storage.Path = dataPath
	}
	if c.Storage.Path == "" {
		c.Storage.Path = ".mira"
	}

	// SQLite validation
	if c.Storage.SQLite.JournalMode == "" {
		c.Storage.SQLite.JournalMode = "WAL"
	}
	if c.Storage.SQLite.Synchronous == "" {
		c.Storage.SQLite.Synchronous = "NORMAL"
	}
	if c.Storage.SQLite.CacheSize == 0 {
		c.Storage.SQLite.CacheSize = -64000
	}
	if c.Storage.SQLite.MmapSize <= 0 {
		c.Storage.SQLite.MmapSize = 268435456
	}
	if c.Storage.SQLite.TempStore == "" {
		c.Storage.SQLite.TempStore = "MEMORY"
	}

	// MIRA_SQLITE_KEY env var overrides config encryption key
	if envKey := os.Getenv("MIRA_SQLITE_KEY"); envKey != "" {
		c.Storage.SQLite.EncryptionKey = envKey
	}

	// PostgreSQL validation
	if pgURL := os.Getenv("MIRA_POSTGRES_URL"); pgURL != "" {
		c.Storage.Postgres.URL = pgURL
	}
	if c.Storage.Postgres.MaxConns <= 0 {
		c.Storage.Postgres.MaxConns = 10
	}
	if c.Storage.Postgres.MinConns <= 0 {
		c.Storage.Postgres.MinConns = 2
	}
	if c.Storage.Postgres.MaxIdleTime <= 0 {
		c.Storage.Postgres.MaxIdleTime = 300
	}
	if c.Storage.Postgres.MaxConnTime <= 0 {
		c.Storage.Postgres.MaxConnTime = 1800
	}

	// Embeddings validation
	if c.Embeddings.Dimension <= 0 {
		c.Embeddings.Dimension = 384
	}
	if c.Embeddings.BatchSize <= 0 {
		c.Embeddings.BatchSize = 32
	}
	if c.Embeddings.CacheSize <= 0 {
		c.Embeddings.CacheSize = 1000
	}
	if c.Embeddings.CurrentModel == "" {
		c.Embeddings.CurrentModel = "sentence-transformers/all-MiniLM-L6-v2"
	}
	c.Embeddings.Provider = strings.ToLower(strings.TrimSpace(c.Embeddings.Provider))
	if c.Embeddings.Provider == "" {
		c.Embeddings.Provider = EmbeddingProviderCybertron
	}
	switch c.Embeddings.Provider {
	case EmbeddingProviderCybertron:
	case EmbeddingProviderOpenAICompatible:
		endpoint := strings.TrimSpace(c.Embeddings.Endpoint)
		parsed, err := url.Parse(endpoint)
		if err != nil || parsed == nil || parsed.Host == "" || (parsed.Scheme != "https" && parsed.Scheme != "http") {
			return fmt.Errorf("embeddings.endpoint must be an absolute HTTP(S) URL for the openai-compatible provider")
		}
		if parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
			return fmt.Errorf("embeddings.endpoint must not contain credentials, a query string, or a fragment")
		}
		if parsed.Scheme == "http" && !isLoopbackHost(parsed.Hostname()) {
			return fmt.Errorf("embeddings.endpoint must use HTTPS unless it points to localhost")
		}
		c.Embeddings.Endpoint = strings.TrimRight(endpoint, "/")
		if c.Embeddings.TimeoutSeconds <= 0 {
			c.Embeddings.TimeoutSeconds = 30
		}
		c.Embeddings.APIKeyEnv = strings.TrimSpace(c.Embeddings.APIKeyEnv)
	default:
		return fmt.Errorf("embeddings.provider must be %q or %q", EmbeddingProviderCybertron, EmbeddingProviderOpenAICompatible)
	}

	// Allocator validation
	if c.Allocator.DefaultBudget <= 0 {
		c.Allocator.DefaultBudget = 4000
	}
	if c.Allocator.DefaultBudget > valueobjects.MaxRecallBudget {
		return fmt.Errorf("allocator default budget exceeds maximum of %d", valueobjects.MaxRecallBudget)
	}
	if c.Allocator.MaxCandidates <= 0 {
		c.Allocator.MaxCandidates = 200
	}
	if c.Allocator.EarlyPruningThreshold < 0 || c.Allocator.EarlyPruningThreshold > 1 {
		c.Allocator.EarlyPruningThreshold = 0.6
	}
	if c.Allocator.SessionWindowSeconds <= 0 {
		c.Allocator.SessionWindowSeconds = 7200
	}
	if c.Allocator.SessionBoostBeta < 0 {
		c.Allocator.SessionBoostBeta = 0.2
	}
	if c.Allocator.SessionBoostMax <= 1.0 {
		c.Allocator.SessionBoostMax = 1.2
	}
	if c.Allocator.SessionBoostMax > 1.5 {
		c.Allocator.SessionBoostMax = 1.5
	}
	if c.Allocator.CausalPenaltyAlpha < 0 {
		c.Allocator.CausalPenaltyAlpha = 0.15
	}
	if c.Allocator.SessionMemoryBoost <= 0 {
		c.Allocator.SessionMemoryBoost = 1.3
	}
	if c.Allocator.SessionMemoryBoost > 2.0 {
		c.Allocator.SessionMemoryBoost = 2.0
	}
	if c.Allocator.SessionCacheTTLSeconds <= 0 {
		c.Allocator.SessionCacheTTLSeconds = 1800
	}
	if c.Allocator.DiversityBoostAlpha < 0 {
		c.Allocator.DiversityBoostAlpha = 0.1
	}
	// Decay rates defaults
	if c.DecayRates == nil {
		c.DecayRates = map[string]float64{
			"decision":     0.001,
			"fact":         0.005,
			"preference":   0.01,
			"session_note": 0.1,
			"debug_log":    0.5,
		}
	}
	if c.Allocator.DensitySigmoid.K <= 0 {
		c.Allocator.DensitySigmoid.K = 2.0
	}
	if c.Allocator.DensitySigmoid.Mu < 0 {
		c.Allocator.DensitySigmoid.Mu = 0.3
	}

	// HNSW validation
	if c.HNSW.M <= 0 {
		c.HNSW.M = 16
	}
	if c.HNSW.Ml <= 0 {
		c.HNSW.Ml = 0.25
	}
	// EfConstruction is ignored by the hnsw library, kept for backward compatibility only.
	if c.HNSW.EfConstruction < 0 {
		c.HNSW.EfConstruction = 0
	}
	if c.HNSW.EfSearch <= 0 {
		c.HNSW.EfSearch = 50
	}
	// MIRA_HNSW_KEY env var overrides config encryption key
	if envKey := os.Getenv("MIRA_HNSW_KEY"); envKey != "" {
		c.HNSW.EncryptionKey = envKey
	}

	// Metrics validation
	if c.Metrics.Enabled {
		if envAddr := os.Getenv("MIRA_PROMETHEUS_ADDR"); envAddr != "" {
			c.Metrics.PrometheusAddr = envAddr
		}
		if c.Metrics.PrometheusAddr == "" {
			c.Metrics.PrometheusAddr = "127.0.0.1:9090"
		}
		if !isLoopbackListenAddress(c.Metrics.PrometheusAddr) && strings.TrimSpace(c.Metrics.AuthToken) == "" {
			return fmt.Errorf("metrics.auth_token is required when metrics.prometheus_addr is not loopback")
		}
		if c.Metrics.ReportInterval <= 0 {
			c.Metrics.ReportInterval = 60
		}
	}

	// Webhooks validation
	if c.Webhooks.Enabled {
		if c.Webhooks.Workers <= 0 {
			c.Webhooks.Workers = 3
		}
		if c.Webhooks.QueueSize <= 0 {
			c.Webhooks.QueueSize = 1000
		}
		if c.Webhooks.Timeout <= 0 {
			c.Webhooks.Timeout = 30
		}
	}

	// API validation
	if c.API.Enabled {
		if c.API.Address == "" {
			c.API.Address = ":8080"
		}
		if c.API.ReadTimeout <= 0 {
			c.API.ReadTimeout = 30
		}
		if c.API.WriteTimeout <= 0 {
			c.API.WriteTimeout = 30
		}
		if !isLoopbackListenAddress(c.API.Address) && strings.TrimSpace(c.API.AuthToken) == "" && len(c.API.WingTokens) == 0 {
			return fmt.Errorf("api.auth_token or api.wing_tokens is required when api.address is not loopback")
		}
	}

	// Extraction validation
	if c.Extraction.MinEntityLength <= 0 {
		c.Extraction.MinEntityLength = 2
	}
	if c.Extraction.CausalLookback <= 0 {
		c.Extraction.CausalLookback = 50
	}
	if c.Extraction.CausalMaxDays <= 0 {
		c.Extraction.CausalMaxDays = 30
	}
	// LLM extractor defaults
	if c.Extraction.LLM.Endpoint == "" {
		c.Extraction.LLM.Endpoint = "http://localhost:11434"
	}
	if c.Extraction.LLM.Model == "" {
		c.Extraction.LLM.Model = "llama3.2:3b"
	}
	if c.Extraction.LLM.TimeoutSeconds <= 0 {
		c.Extraction.LLM.TimeoutSeconds = 30
	}

	// Recall validation
	if c.Recall.AdaptiveThresholdMethod == "" {
		c.Recall.AdaptiveThresholdMethod = "iqr"
	}
	if c.Recall.AdaptiveThresholdFloor < 0 {
		c.Recall.AdaptiveThresholdFloor = 0.15
	}
	if c.Recall.AdaptiveThresholdCeiling <= 0 {
		c.Recall.AdaptiveThresholdCeiling = 0.75
	}
	if c.Recall.FTS5Limit <= 0 {
		c.Recall.FTS5Limit = 200
	}
	if c.Recall.RRFK <= 0 {
		c.Recall.RRFK = 60
	}
	if c.Recall.QueryExpansion.NumVariants <= 0 {
		c.Recall.QueryExpansion.NumVariants = 3
	}
	if c.Recall.SearchTimeClustering.SimilarityThreshold <= 0 {
		c.Recall.SearchTimeClustering.SimilarityThreshold = 0.88
	}
	if c.Recall.Reranker.TopK <= 0 {
		c.Recall.Reranker.TopK = 30
	}

	// Overlap cache validation
	if c.OverlapCache.TTLDays <= 0 {
		c.OverlapCache.TTLDays = 30
	}
	if c.OverlapCache.MaxEntries <= 0 {
		c.OverlapCache.MaxEntries = 1000000
	}

	// Archive thresholds validation
	if c.ArchiveThresholds == nil {
		c.ArchiveThresholds = map[string]float64{
			"session_note": 30,
			"debug_log":    7,
		}
	}

	// MCP validation
	if c.MCP.Name == "" {
		c.MCP.Name = "mira"
	}
	if c.MCP.Transport == "" {
		c.MCP.Transport = TransportStdio
	}
	if c.MCP.ToolProfile == "" {
		c.MCP.ToolProfile = ToolProfileFull
	}
	switch c.MCP.ToolProfile {
	case ToolProfileFull, "minimal":
	default:
		return fmt.Errorf("mcp.tool_profile must be full or minimal, got %q", c.MCP.ToolProfile)
	}
	// Validate transport
	switch c.MCP.Transport {
	case TransportStdio, TransportSSE, TransportHTTP:
		// valid
	default:
		c.MCP.Transport = TransportStdio
	}
	if c.MCP.TimeoutSeconds <= 0 {
		c.MCP.TimeoutSeconds = 30
	}
	if c.MCP.Address == "" {
		c.MCP.Address = "localhost:3001"
	}
	if envToken := os.Getenv("MIRA_MCP_TOKEN"); envToken != "" {
		c.MCP.AuthToken = envToken
	}
	if (c.MCP.Transport == TransportHTTP || c.MCP.Transport == TransportSSE) && !isLoopbackListenAddress(c.MCP.Address) && strings.TrimSpace(c.MCP.AuthToken) == "" {
		return fmt.Errorf("mcp.auth_token is required when mcp.address is not loopback")
	}
	// Validation limits defaults
	if c.MCP.MaxContentLength <= 0 {
		c.MCP.MaxContentLength = valueobjects.DefaultMaxContentLength
	}
	if c.MCP.MaxWingLength <= 0 {
		c.MCP.MaxWingLength = 100
	}
	if c.MCP.MaxRoomLength <= 0 {
		c.MCP.MaxRoomLength = 100
	}
	if c.MCP.MaxQueryLength <= 0 {
		c.MCP.MaxQueryLength = 10000
	}

	// ModelHash is derived from the selected model everywhere in the embedder
	// pipeline; normalize stale hand-written values to that same identity.
	c.Embeddings.ModelHash = util.ComputeModelHash(c.Embeddings.modelIdentity())

	// Agent memory is built into MIRA. The former enabled switch is retained in
	// the Go shape only for configuration compatibility and cannot disable it.
	c.AgentMemory.Enabled = true
	if c.AgentMemory.Extraction.MinTraitConfidence <= 0 {
		c.AgentMemory.Extraction.MinTraitConfidence = 0.3
	}
	if c.AgentMemory.Extraction.MinObservationsForTrait <= 0 {
		c.AgentMemory.Extraction.MinObservationsForTrait = 5
	}
	if c.AgentMemory.Recall.DefaultBudgetTokens <= 0 {
		c.AgentMemory.Recall.DefaultBudgetTokens = 1000
	}
	// Identity context and factual memory share the same model context window.
	// The identity budget may have its own lower default, but can never exceed
	// MIRA's global allocator budget.
	if c.Allocator.DefaultBudget > 0 && c.AgentMemory.Recall.DefaultBudgetTokens > c.Allocator.DefaultBudget {
		c.AgentMemory.Recall.DefaultBudgetTokens = c.Allocator.DefaultBudget
	}
	if c.AgentMemory.DriftDetection.Threshold <= 0 {
		c.AgentMemory.DriftDetection.Threshold = 0.3
	}
	if c.AgentMemory.DriftDetection.WindowSize <= 0 {
		c.AgentMemory.DriftDetection.WindowSize = 10
	}
	if c.AgentMemory.Evolution.MaxHistoryVersions <= 0 {
		c.AgentMemory.Evolution.MaxHistoryVersions = 100
	}
	if c.AgentMemory.Evolution.MaxMilestoneVersions <= 0 {
		c.AgentMemory.Evolution.MaxMilestoneVersions = 8
	}
	if c.AgentMemory.Memory.MaxMiraMemories <= 0 {
		c.AgentMemory.Memory.MaxMiraMemories = 5
	}

	return nil
}

// ValidateHTTPBindings rejects unauthenticated listeners outside loopback.
func (c *Config) ValidateHTTPBindings() error {
	if c.Metrics.Enabled && c.Metrics.PrometheusAddr != "" && !isLoopbackListenAddress(c.Metrics.PrometheusAddr) && strings.TrimSpace(c.Metrics.AuthToken) == "" {
		return fmt.Errorf("metrics.auth_token is required when metrics.prometheus_addr is not loopback")
	}
	if c.API.Enabled && !isLoopbackListenAddress(c.API.Address) && strings.TrimSpace(c.API.AuthToken) == "" && len(c.API.WingTokens) == 0 {
		return fmt.Errorf("api.auth_token or api.wing_tokens is required when api.address is not loopback")
	}
	if (c.MCP.Transport == TransportHTTP || c.MCP.Transport == TransportSSE) && !isLoopbackListenAddress(c.MCP.Address) && strings.TrimSpace(c.MCP.AuthToken) == "" {
		return fmt.Errorf("mcp.auth_token is required when mcp.address is not loopback")
	}
	return nil
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// isLoopbackListenAddress reports whether an address binds only to the local
// machine. An empty host (":8080") means all interfaces and is not loopback.
func isLoopbackListenAddress(address string) bool {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		host = address
	}
	host = strings.Trim(host, "[]")
	if host == "localhost" {
		return true
	}
	if host == "" {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
