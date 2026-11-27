// GetStatus use case
package interactors

import (
	"context"
	"fmt"
	"time"

	"github.com/benoitpetit/mira/internal/domain/valueobjects"
	"github.com/benoitpetit/mira/internal/usecases/ports"
)

// AgentMemoryAgentSummary is a brief identity snapshot for one agent.
type AgentMemoryAgentSummary struct {
	AgentID         string  `json:"agent_id"`
	Version         int     `json:"version"`
	ConfidenceScore float64 `json:"confidence_score"`
	TraitCount      int     `json:"trait_count"`
	LastCapture     string  `json:"last_capture"`
	DriftScore      float64 `json:"drift_score"`
}

// AgentMemoryStatusSummary is included in GetStatusOutput when agent memory
// continuity is available.
type AgentMemoryStatusSummary struct {
	Enabled    bool                      `json:"enabled"`
	AgentCount int                       `json:"agent_count"`
	Agents     []AgentMemoryAgentSummary `json:"agents"`
}

// EmbeddingCompatibilitySummary reports whether semantic operations may use
// the persisted vectors with the configured embedding model.
type EmbeddingCompatibilitySummary struct {
	State          string `json:"state"`
	Compatible     bool   `json:"compatible"`
	ModelHash      string `json:"model_hash"`
	Dimension      int    `json:"dimension"`
	MemoryCount    int    `json:"memory_count"`
	EmbeddingCount int    `json:"embedding_count"`
	Message        string `json:"message,omitempty"`
}

// GetStatusOutput contains the output of getting status
type GetStatusOutput struct {
	Stats                  *valueobjects.Stats            `json:"stats"`
	Models                 []string                       `json:"models"`
	Version                string                         `json:"version"`
	Uptime                 string                         `json:"uptime"`
	AgentMemory            *AgentMemoryStatusSummary      `json:"agent_memory,omitempty"`
	EmbeddingCompatibility *EmbeddingCompatibilitySummary `json:"embedding_compatibility,omitempty"`
}

// GetStatus implements the get status use case
type GetStatus struct {
	statsRepo                ports.StatsRepository
	modelRepo                ports.ModelRepository
	startTime                time.Time
	version                  string
	embeddingCompatibilityFn func() *EmbeddingCompatibilitySummary
}

// WithEmbeddingCompatibilityProvider adds runtime embedding health to status
// responses without coupling this use case to the application composition root.
func (uc *GetStatus) WithEmbeddingCompatibilityProvider(provider func() *EmbeddingCompatibilitySummary) *GetStatus {
	uc.embeddingCompatibilityFn = provider
	return uc
}

// NewGetStatus creates a new get status interactor
func NewGetStatus(statsRepo ports.StatsRepository, modelRepo ports.ModelRepository, startTime time.Time, version string) *GetStatus {
	return &GetStatus{
		statsRepo: statsRepo,
		modelRepo: modelRepo,
		startTime: startTime,
		version:   version,
	}
}

// Execute retrieves the system status
func (uc *GetStatus) Execute(ctx context.Context) (*GetStatusOutput, error) {
	stats, err := uc.statsRepo.GetStats(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to get stats: %w", err)
	}

	models, err := uc.modelRepo.GetAllModels(ctx)
	if err != nil {
		models = []string{"unknown"}
	}

	uptime := time.Since(uc.startTime).Round(time.Second)

	output := &GetStatusOutput{
		Stats:   stats,
		Models:  models,
		Version: uc.version,
		Uptime:  uptime.String(),
	}
	if uc.embeddingCompatibilityFn != nil {
		output.EmbeddingCompatibility = uc.embeddingCompatibilityFn()
	}
	return output, nil
}
