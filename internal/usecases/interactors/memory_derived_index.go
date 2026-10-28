package interactors

import (
	"context"
	"log/slog"
	"strings"

	"github.com/benoitpetit/mira/internal/domain/entities"
	"github.com/benoitpetit/mira/internal/usecases/ports"
)

// reindexMemoryDerivedData rebuilds tags and causal data after the
// authoritative T0/T1/T2 records have been committed. Store, update, and
// consolidation all use this path so their derived indexes stay consistent.
func reindexMemoryDerivedData(ctx context.Context, repository ports.Repository, fp *entities.Fingerprint, verbatim *entities.Verbatim, content string, causalDetector ports.CausalRelationDetector, logger ports.Logger) {
	_, edges := prepareCausalRelations(ctx, repository, fp, verbatim, content, causalDetector, logger)
	reindexMemoryDerivedDataWithEdges(ctx, repository, fp, verbatim, content, edges, logger)
}

func reindexMemoryDerivedDataWithEdges(ctx context.Context, repository ports.Repository, fp *entities.Fingerprint, verbatim *entities.Verbatim, content string, edges []*entities.CausalEdge, logger ports.Logger) {
	if err := storeMemoryTags(ctx, repository, verbatim.ID, fp, content); err != nil {
		warnDerivedIndex(logger, "failed to store memory tags", "error", err, "verbatim_id", verbatim.ID.String())
	}

	if err := repository.AddNode(ctx, causalNode(fp, verbatim)); err != nil {
		warnDerivedIndex(logger, "failed to create causal node", "error", err, "fingerprint_id", fp.ID.String())
		return
	}
	for _, edge := range edges {
		if edge == nil {
			continue
		}
		if err := repository.AddEdge(ctx, edge); err != nil {
			warnDerivedIndex(logger, "failed to add causal edge", "error", err, "from_id", edge.FromID.String(), "to_id", edge.ToID.String(), "relation", string(edge.Relation))
		}
	}
}

func prepareCausalRelations(ctx context.Context, repository ports.Repository, fp *entities.Fingerprint, verbatim *entities.Verbatim, content string, causalDetector ports.CausalRelationDetector, logger ports.Logger) ([]*entities.Fingerprint, []*entities.CausalEdge) {
	if causalDetector == nil {
		return nil, nil
	}
	lookback := 50
	if configured, ok := causalDetector.(interface{ CausalLookback() int }); ok && configured.CausalLookback() > 0 {
		lookback = configured.CausalLookback()
	}
	recentFps, err := repository.GetRecentFingerprintsByWing(ctx, verbatim.Wing, fp.ID, lookback)
	if err != nil {
		warnDerivedIndex(logger, "failed to get recent fingerprints for causal detection", "error", err, "wing", verbatim.Wing)
		return nil, nil
	}
	if len(recentFps) == 0 {
		return recentFps, nil
	}
	edges, err := causalDetector.DetectCausalRelations(ctx, fp, recentFps, content)
	if err != nil {
		warnDerivedIndex(logger, "failed to detect causal relations", "error", err, "fingerprint_id", fp.ID.String())
		return recentFps, nil
	}
	return recentFps, edges
}

func warnDerivedIndex(logger ports.Logger, msg string, keyValues ...interface{}) {
	if logger != nil {
		logger.Warn(msg, keyValues...)
		return
	}
	args := make([]any, len(keyValues))
	copy(args, keyValues)
	slog.Warn(msg, args...)
}

func normalizeMemoryTag(tag string) string {
	return strings.ToLower(strings.TrimSpace(tag))
}
