package mira

import (
	"context"

	"github.com/benoitpetit/mira/internal/agentmemory"
	"github.com/benoitpetit/mira/internal/app"
	"github.com/benoitpetit/mira/internal/config"
	"github.com/benoitpetit/mira/internal/domain/entities"
	"github.com/benoitpetit/mira/internal/domain/valueobjects"
	"github.com/benoitpetit/mira/internal/usecases/interactors"
	"github.com/google/uuid"
)

// Application exposes MIRA capabilities to external modules.
type Application struct {
	inner *app.Application
}

// NewApplication creates a MIRA application from config.
func NewApplication(cfg *config.Config) (*Application, error) {
	a, err := app.NewApplication(cfg)
	if err != nil {
		return nil, err
	}
	return &Application{inner: a}, nil
}

// Config is a public alias.
type Config = config.Config

// MemoryType is a public alias.
type MemoryType = valueobjects.MemoryType

// MemoryProvenance records where stored evidence originated.
type MemoryProvenance = entities.MemoryProvenance

// SearchResult is a public alias for semantic search results.
type SearchResult = interactors.SearchSemanticResult

// StoreMemoryOutput is a public alias.
type StoreMemoryOutput = interactors.StoreMemoryOutput

// RecallMemoryOutput is a public alias.
type RecallMemoryOutput = interactors.RecallMemoryOutput

// LoadMemoryOutput is a public alias.
type LoadMemoryOutput = interactors.LoadMemoryOutput

// GetTimelineOutput is a public alias.
type GetTimelineOutput = interactors.GetTimelineOutput

// GetStatusOutput is a public alias.
type GetStatusOutput = interactors.GetStatusOutput

// GetCausalChainOutput is a public alias.
type GetCausalChainOutput = interactors.GetCausalChainOutput

// ArchiveMemoriesOutput is a public alias.
type ArchiveMemoriesOutput = interactors.ArchiveMemoriesOutput

// ClearMemoryOutput is a public alias.
type ClearMemoryOutput = interactors.ClearMemoryOutput

// UpdateMemoryOutput is a public alias.
type UpdateMemoryOutput = interactors.UpdateMemoryOutput

// LoadConfig loads a configuration from a YAML file.
func LoadConfig(path string) (*Config, error) {
	return config.LoadOrDefault(path)
}

// DefaultConfig returns default MIRA configuration.
func DefaultConfig() *Config {
	return config.Default()
}

// Close cleans up resources.
func (a *Application) Close() error {
	return a.inner.Close()
}

// RebuildVectorIndex rebuilds the derived vector index from stored embeddings.
func (a *Application) RebuildVectorIndex(ctx context.Context) error {
	return a.inner.RebuildVectorIndex(ctx)
}

// ReembedAll regenerates all stored embeddings with the configured model.
func (a *Application) ReembedAll(ctx context.Context) (int, error) {
	return a.inner.ReembedAll(ctx)
}

// Store stores a memory.
func (a *Application) Store(ctx context.Context, content, wing string, room *string, forcedType *valueobjects.MemoryType) (*interactors.StoreMemoryOutput, error) {
	return a.inner.StoreMemoryUC().Execute(ctx, interactors.StoreMemoryInput{
		Content: content,
		Wing:    wing,
		Room:    room,
		Type:    forcedType,
	})
}

// StoreWithProvenance stores a memory with explicit source metadata. A non-nil
// provenance value opts out of exact-content deduplication so repeated evidence
// can be retained when the caller has already checked its intended scope.
func (a *Application) StoreWithProvenance(ctx context.Context, content, wing string, room *string, forcedType *MemoryType, provenance *MemoryProvenance) (*interactors.StoreMemoryOutput, error) {
	return a.inner.StoreMemoryUC().Execute(ctx, interactors.StoreMemoryInput{
		Content:    content,
		Provenance: provenance,
		Wing:       wing,
		Room:       room,
		Type:       forcedType,
	})
}

// Recall retrieves context. Normal callers never request pool diagnostics, so
// their wire response stays byte-compatible with previous versions.
func (a *Application) Recall(ctx context.Context, query string, budget int, wing string, room, fallbackWings *string, sessionID *string) (*interactors.RecallMemoryOutput, error) {
	return a.RecallWithDiagnostics(ctx, query, budget, wing, room, fallbackWings, sessionID, false)
}

// RecallWithDiagnostics retrieves context and, when tracePools is true, adds a
// local-only trace of the ordered pool IDs to the output. It is additive: the
// recall algorithm, scoring and budget are exactly the same as Recall. Do not
// publish diagnostics derived from dataset-backed benchmark runs.
func (a *Application) RecallWithDiagnostics(ctx context.Context, query string, budget int, wing string, room, fallbackWings *string, sessionID *string, tracePools bool) (*interactors.RecallMemoryOutput, error) {
	var fw []string
	if fallbackWings != nil {
		fw = append(fw, *fallbackWings)
	}
	return a.inner.RecallMemoryUC().Execute(ctx, interactors.RecallMemoryInput{
		Query:         query,
		Budget:        budget,
		Wing:          &wing,
		Room:          room,
		FallbackWings: fw,
		SessionID:     sessionID,
		TracePools:    tracePools,
	})
}

// Load retrieves a verbatim by ID.
func (a *Application) Load(ctx context.Context, id uuid.UUID) (*interactors.LoadMemoryOutput, error) {
	return a.inner.LoadMemoryUC().Execute(ctx, interactors.LoadMemoryInput{ID: id})
}

// GetTimeline returns a chronological timeline.
func (a *Application) GetTimeline(ctx context.Context, wing string, room *string, memType *valueobjects.MemoryType, since, until *string, limit int, cursor *string) (*interactors.GetTimelineOutput, error) {
	return a.inner.GetTimelineUC().Execute(ctx, interactors.GetTimelineInput{
		Wing:   wing,
		Room:   room,
		Type:   memType,
		Since:  since,
		Until:  until,
		Limit:  limit,
		Cursor: cursor,
	})
}

// GetStatus returns system statistics.
func (a *Application) GetStatus(ctx context.Context) (*interactors.GetStatusOutput, error) {
	return a.inner.GetStatusUC().Execute(ctx)
}

// GetCausalChain traces confirmed causal relations. maxDepth defaults to 5 when
// zero and accepts values through 10. The returned chain and optional
// consequences share a 500-node cap; Truncated reports when more nodes exist.
func (a *Application) GetCausalChain(ctx context.Context, id uuid.UUID, maxDepth int, includeConsequences bool) (*interactors.GetCausalChainOutput, error) {
	return a.inner.GetCausalChainUC().Execute(ctx, interactors.GetCausalChainInput{
		ID:                  id,
		MaxDepth:            maxDepth,
		IncludeConsequences: includeConsequences,
	})
}

// Archive archives old memories.
func (a *Application) Archive(ctx context.Context) (*interactors.ArchiveMemoriesOutput, error) {
	return a.inner.ArchiveMemoriesUC().Execute(ctx)
}

// Clear removes memories globally or by room.
func (a *Application) Clear(ctx context.Context, wing string, room *string) (*interactors.ClearMemoryOutput, error) {
	mode := "room"
	if wing == "" && room == nil {
		mode = "global"
	}
	return a.inner.ClearMemoryUC().Execute(ctx, interactors.ClearMemoryInput{
		Mode: mode,
		Wing: wing,
		Room: room,
	})
}

// Delete removes a memory by ID.
func (a *Application) Delete(ctx context.Context, id uuid.UUID) error {
	return a.inner.DeleteMemoryUC().Execute(ctx, interactors.DeleteMemoryInput{ID: id})
}

// Search is deprecated because its original unscoped behavior could search
// across every wing. It now fails closed until a caller chooses SearchInWing
// or SearchGlobal explicitly.
//
// Deprecated: use SearchInWing or SearchGlobal.
func (a *Application) Search(ctx context.Context, query string, topK int, threshold float64) ([]*SearchResult, error) {
	return a.inner.SearchSemanticUC().Execute(ctx, interactors.SearchSemanticInput{
		Query:     query,
		TopK:      topK,
		Threshold: threshold,
	})
}

// SearchInWing performs semantic search within one wing and optional room.
func (a *Application) SearchInWing(ctx context.Context, query string, topK int, threshold float64, wing string, room *string) ([]*SearchResult, error) {
	return a.inner.SearchSemanticUC().Execute(ctx, interactors.SearchSemanticInput{
		Query:     query,
		TopK:      topK,
		Threshold: threshold,
		Wing:      wing,
		Room:      room,
	})
}

// SearchGlobal explicitly searches all wings. Callers should prefer
// SearchInWing when they know the relevant project or namespace.
func (a *Application) SearchGlobal(ctx context.Context, query string, topK int, threshold float64) ([]*SearchResult, error) {
	return a.inner.SearchSemanticUC().Execute(ctx, interactors.SearchSemanticInput{
		Query:     query,
		TopK:      topK,
		Threshold: threshold,
		Global:    true,
	})
}

// Update updates a memory's content and regenerates its fingerprint and embedding.
func (a *Application) Update(ctx context.Context, id uuid.UUID, content string) error {
	_, err := a.inner.UpdateMemoryUC().Execute(ctx, interactors.UpdateMemoryInput{
		ID:      id,
		Content: content,
	})
	return err
}

// Consolidate merges redundant session notes into synthesized facts.
func (a *Application) Consolidate(ctx context.Context, wing string, threshold float64) error {
	_, err := a.inner.ConsolidateMemoriesUC().Execute(ctx, interactors.ConsolidateMemoriesInput{
		Wing:                wing,
		SimilarityThreshold: threshold,
	})
	return err
}

// AgentMemory returns the embedded agent-memory continuity engine.
func (a *Application) AgentMemory() *agentmemory.Runtime {
	return a.inner.AgentMemoryApplication()
}
