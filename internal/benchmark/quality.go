package benchmark

import (
	"context"
	"fmt"
	"time"

	"github.com/benoitpetit/mira/internal/security"
	"github.com/benoitpetit/mira/internal/usecases/interactors"
	mira "github.com/benoitpetit/mira/pkg/mira"
	"github.com/google/uuid"
)

// qualityRecall uses the diagnostic API only when a local dump is enabled.
// Both paths execute the same recall use case with the same arguments; the
// trace flag only decides whether the optional diagnostics are captured.
func qualityRecall(ctx context.Context, app *mira.Application, query Query, room *string, tracePools bool) (*interactors.RecallMemoryOutput, error) {
	if tracePools {
		return app.RecallWithDiagnostics(ctx, query.Text, query.Budget, query.Wing, room, nil, nil, true)
	}
	return app.Recall(ctx, query.Text, query.Budget, query.Wing, room, nil, nil)
}

type qualityMemoryStore interface {
	GetStatus(context.Context) (*mira.GetStatusOutput, error)
	Store(context.Context, string, string, *string, *mira.MemoryType) (*mira.StoreMemoryOutput, error)
	StoreWithProvenance(context.Context, string, string, *string, *mira.MemoryType, *mira.MemoryProvenance) (*mira.StoreMemoryOutput, error)
}

type QualityProgressFunc func(stage string, completed, total int)

// RunQualityTrack measures the public Application recall API using a fresh
// caller-owned MIRA application. Fixture ingestion and ID mapping happen
// before query timings start.
func RunQualityTrack(ctx context.Context, app *mira.Application, dataset Dataset, repetitions int) (QualityTrack, error) {
	return RunQualityTrackWithWarmups(ctx, app, dataset, 1, repetitions)
}

func RunQualityTrackWithWarmups(ctx context.Context, app *mira.Application, dataset Dataset, warmups, repetitions int) (QualityTrack, error) {
	return RunQualityTrackWithWarmupsProgress(ctx, app, dataset, warmups, repetitions, nil)
}

func RunQualityTrackWithWarmupsProgress(ctx context.Context, app *mira.Application, dataset Dataset, warmups, repetitions int, progress QualityProgressFunc) (QualityTrack, error) {
	if app == nil {
		return QualityTrack{}, fmt.Errorf("MIRA application is required")
	}
	if err := ValidateDataset(dataset); err != nil {
		return QualityTrack{}, err
	}
	if repetitions < 1 {
		return QualityTrack{}, fmt.Errorf("quality repetitions must be positive")
	}
	if warmups < 0 {
		return QualityTrack{}, fmt.Errorf("quality warmups cannot be negative")
	}
	stableIDs, err := ingestQualityMemoriesProgress(ctx, app, dataset, progress)
	if err != nil {
		return QualityTrack{}, err
	}

	// Local-only instrumentation: disabled unless MIRA_BENCH_POOL_DUMP is set.
	// The dump is never referenced by QualityTrack or by any report.
	dump, err := newPoolDumpCollectorFromEnv()
	if err != nil {
		return QualityTrack{}, err
	}
	if dump != nil {
		defer func() { _ = dump.close() }()
	}
	tracePools := dump != nil

	track := QualityTrack{Status: TrackAvailable, QueryCount: len(dataset.Queries), Results: make([]QueryResult, 0, len(dataset.Queries))}
	successfulQueries := 0
	if progress != nil {
		progress("recall", 0, len(dataset.Queries))
	}
	for queryIndex, query := range dataset.Queries {
		result := QueryResult{QueryID: query.ID, Language: query.Language}
		var latestIDs []string
		metricTotals := QualityMetrics{}
		var room *string
		if query.Room != "" {
			room = &query.Room
		}
		for warmup := 0; warmup < warmups; warmup++ {
			if _, err := qualityRecall(ctx, app, query, room, tracePools); err != nil {
				return QualityTrack{}, fmt.Errorf("warm up quality query %q: %w", query.ID, err)
			}
		}
		for rep := 0; rep < repetitions; rep++ {
			started := time.Now()
			out, err := qualityRecall(ctx, app, query, room, tracePools)
			result.LatencySamplesMS = append(result.LatencySamplesMS, float64(time.Since(started).Nanoseconds())/1e6)
			if err != nil {
				result.Error = err.Error()
				break
			}
			latestIDs = latestIDs[:0]
			for _, selected := range out.Memories {
				id, ok := stableIDs[selected.VerbatimID.String()]
				if !ok {
					result.Error = fmt.Sprintf("recall returned memory outside the fixture: %s", selected.VerbatimID)
					break
				}
				latestIDs = append(latestIDs, id)
			}
			if result.Error != "" {
				break
			}
			result.SelectedMemoryCount = len(out.Memories)
			result.EstimatedTokens = out.TotalTokens
			queryJudgments := judgmentsForQuery(dataset, query.ID)
			metricTotals = addMetrics(metricTotals, EvaluateRanking(queryJudgments, latestIDs))
			if tracePools && rep == repetitions-1 && out.PoolDiagnostics != nil {
				dump.add(buildPoolDumpRecord(query.ID, queryJudgments,
					mapPoolIDs(out.PoolDiagnostics.DenseIDs, stableIDs),
					mapPoolIDs(out.PoolDiagnostics.LexicalIDs, stableIDs),
					mapPoolIDs(out.PoolDiagnostics.FusedIDs, stableIDs),
					mapPoolIDs(out.PoolDiagnostics.ScoredIDs, stableIDs),
					mapPoolIDs(out.PoolDiagnostics.PrunedIDs, stableIDs),
					mapPoolIDs(out.PoolDiagnostics.SelectedIDs, stableIDs),
					out.PoolDiagnostics.FallbackUsed,
				))
			}
		}
		if result.Error != "" {
			track.FailedQueries++
		} else {
			result.RankedIDs = append([]string(nil), latestIDs...)
			result.Metrics = scaleMetrics(metricTotals, 1/float64(repetitions))
			track.Metrics = addMetrics(track.Metrics, result.Metrics)
			successfulQueries++
		}
		track.Results = append(track.Results, result)
		if progress != nil {
			progress("recall", queryIndex+1, len(dataset.Queries))
		}
	}
	if successfulQueries > 0 {
		track.Metrics = scaleMetrics(track.Metrics, 1/float64(successfulQueries))
	}
	track.MetricsByLanguage = aggregateLanguageMetrics(track.Results)
	if dump != nil {
		fmt.Println(dump.summary().String())
		if err := dump.close(); err != nil {
			return QualityTrack{}, err
		}
	}
	return track, nil
}

func ingestQualityMemories(ctx context.Context, app qualityMemoryStore, dataset Dataset) (map[string]string, error) {
	return ingestQualityMemoriesProgress(ctx, app, dataset, nil)
}

func ingestQualityMemoriesProgress(ctx context.Context, app qualityMemoryStore, dataset Dataset, progress QualityProgressFunc) (map[string]string, error) {
	status, statusErr := app.GetStatus(ctx)
	if statusErr == nil && qualityImportFastPathEligible(status, dataset) {
		return ingestQualityMemoriesWithProvenanceProgress(ctx, app, dataset.Memories, progress)
	}

	stableIDs := make(map[string]string, len(dataset.Memories))
	if progress != nil {
		progress("memory", 0, len(dataset.Memories))
	}
	for index, memory := range dataset.Memories {
		room := memory.Room
		stored, err := app.Store(ctx, memory.Content, memory.Wing, &room, nil)
		if err != nil {
			return nil, fmt.Errorf("store fixture memory %q: %w", memory.ID, err)
		}
		verbatimID, err := qualityStoredVerbatimID(stored, memory.ID)
		if err != nil {
			return nil, err
		}
		stableIDs[verbatimID] = memory.ID
		if progress != nil {
			progress("memory", index+1, len(dataset.Memories))
		}
	}
	return stableIDs, nil
}

func ingestQualityMemoriesWithProvenance(ctx context.Context, app qualityMemoryStore, memories []Memory) (map[string]string, error) {
	return ingestQualityMemoriesWithProvenanceProgress(ctx, app, memories, nil)
}

func ingestQualityMemoriesWithProvenanceProgress(ctx context.Context, app qualityMemoryStore, memories []Memory, progress QualityProgressFunc) (map[string]string, error) {
	stableIDs := make(map[string]string, len(memories))
	if progress != nil {
		progress("memory", 0, len(memories))
	}
	for index, memory := range memories {
		room := memory.Room
		sessionID := memory.SessionID
		if sessionID == "" {
			sessionID = memory.ID
		}
		provenance := &mira.MemoryProvenance{Source: "benchmark", Role: "conversation", Client: "mira-benchmark", SessionID: sessionID}
		stored, err := app.StoreWithProvenance(ctx, memory.Content, memory.Wing, &room, nil, provenance)
		if err != nil {
			return nil, fmt.Errorf("store fixture memory %q: %w", memory.ID, err)
		}
		verbatimID, err := qualityStoredVerbatimID(stored, memory.ID)
		if err != nil {
			return nil, err
		}
		stableIDs[verbatimID] = memory.ID
		if progress != nil {
			progress("memory", index+1, len(memories))
		}
	}
	return stableIDs, nil
}

func qualityImportFastPathEligible(status *mira.GetStatusOutput, dataset Dataset) bool {
	if status == nil || status.Stats == nil || status.Stats.VerbatimCount != 0 || status.Stats.FingerprintCount != 0 || status.Stats.EmbeddingCount != 0 {
		return false
	}
	type scopedContent struct {
		wing    string
		room    string
		content string
	}
	seen := make(map[scopedContent]struct{}, len(dataset.Memories))
	for _, memory := range dataset.Memories {
		content, _ := security.RedactSecrets(memory.Content)
		key := scopedContent{wing: memory.Wing, room: memory.Room, content: content}
		if _, duplicate := seen[key]; duplicate {
			return false
		}
		seen[key] = struct{}{}
	}
	return true
}

func qualityStoredVerbatimID(stored *mira.StoreMemoryOutput, memoryID string) (string, error) {
	if stored == nil {
		return "", fmt.Errorf("MIRA returned empty store result for %q", memoryID)
	}
	if _, err := uuid.Parse(stored.FingerprintID); err != nil {
		return "", fmt.Errorf("MIRA returned invalid fingerprint ID for %q: %w", memoryID, err)
	}
	verbatimID, err := uuid.Parse(stored.VerbatimID)
	if err != nil {
		return "", fmt.Errorf("MIRA returned invalid verbatim ID for %q: %w", memoryID, err)
	}
	return verbatimID.String(), nil
}

func judgmentsForQuery(dataset Dataset, queryID string) []Judgment {
	var out []Judgment
	for _, judgment := range dataset.Judgments {
		if judgment.QueryID == queryID {
			out = append(out, judgment)
		}
	}
	return out
}

func addMetrics(a, b QualityMetrics) QualityMetrics {
	return QualityMetrics{RecallAt5: a.RecallAt5 + b.RecallAt5, RecallAt10: a.RecallAt10 + b.RecallAt10, RecallAt20: a.RecallAt20 + b.RecallAt20, MRR: a.MRR + b.MRR, NDCGAt10: a.NDCGAt10 + b.NDCGAt10}
}

func scaleMetrics(a QualityMetrics, factor float64) QualityMetrics {
	return QualityMetrics{RecallAt5: a.RecallAt5 * factor, RecallAt10: a.RecallAt10 * factor, RecallAt20: a.RecallAt20 * factor, MRR: a.MRR * factor, NDCGAt10: a.NDCGAt10 * factor}
}
