package benchmark

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

// BuildEvaluationReport creates a text-free report from local conversation
// retrieval results. The report carries source provenance and per-language
// metrics, but never embeds the dataset or query text.
func BuildEvaluationReport(dataset Dataset, manifest DatasetManifest, lock EmbeddingModelLock, quality QualityTrack, environment RuntimeEnvironment, startedAt time.Time, warmups, repetitions int, commit string, dirty bool) (Report, error) {
	if err := ValidateDataset(dataset); err != nil {
		return Report{}, err
	}
	if manifest.MemoryCount != len(dataset.Memories) || manifest.QueryCount != len(dataset.Queries) || manifest.JudgmentCount != len(dataset.Judgments) || !isSHA256(manifest.SHA256) {
		return Report{}, fmt.Errorf("dataset manifest does not match the supplied dataset")
	}
	if warmups < 0 || repetitions < 1 {
		return Report{}, fmt.Errorf("evaluation warmups must be non-negative and repetitions positive")
	}
	if err := validateEvaluationQuality(dataset, quality); err != nil {
		return Report{}, err
	}
	if !modelIDPattern.MatchString(lock.ModelID) || lock.Dimension <= 0 || !immutableModelRevision.MatchString(lock.Revision) || len(lock.Files) == 0 {
		return Report{}, fmt.Errorf("evaluation requires an immutable model lock")
	}
	if !commitPattern.MatchString(commit) {
		return Report{}, fmt.Errorf("evaluation source commit must be a 40-character git SHA")
	}
	provenance := dataset.Provenance
	binarySHA256, err := currentBinarySHA256()
	if err != nil {
		return Report{}, fmt.Errorf("hash evaluator binary: %w", err)
	}
	identity := DatasetIdentity{
		Name: dataset.Name, Version: dataset.Version, SHA256: manifest.SHA256,
		MemoryCount: manifest.MemoryCount, QueryCount: manifest.QueryCount,
		JudgmentCount: manifest.JudgmentCount, ExcludedQueries: dataset.ExcludedQueries,
	}
	if provenance != nil {
		identity.SourceURL = provenance.SourceURL
		identity.SourceRevision = provenance.Revision
		identity.SourceLicense = provenance.License
		identity.FileSHA256 = provenance.SHA256
	}
	backend := environment.StorageBackend
	if backend == "" {
		backend = backendSQLite
		environment.StorageBackend = backend
	}
	startedAt = startedAt.UTC()
	report := Report{
		SchemaVersion: ReportSchemaVersion,
		Benchmark:     BenchmarkIdentity{Name: "mira-conversation-quality", Version: datasetVersionV1, Variant: evaluationVariantFull},
		Run:           RunIdentity{ID: startedAt.Format("20060102T150405.000000000Z"), StartedAtUTC: startedAt, Track: trackQuality},
		Source:        SourceIdentity{Commit: commit, Dirty: dirty, BinarySHA256: binarySHA256},
		Dataset:       identity,
		Environment:   environment,
		Model:         ModelIdentity{Name: lock.ModelID, Dimension: lock.Dimension, Revision: lock.Revision, SHA256: modelLockChecksum(lock)},
		Protocol:      Protocol{Warmups: warmups, Repetitions: repetitions, Concurrency: 1, SetupExcluded: true},
		Quality:       quality,
		NeedUtility: NeedUtilityTrack{
			Status:            TrackUnavailable,
			UnavailableReason: "dataset has no need-type, causal-chain, or contradiction annotations",
		},
		Performance: PerformanceTrack{Status: TrackUnavailable, UnavailableReason: "separate performance track not included in conversation quality evaluation", Backend: backend, Concurrency: 1},
	}
	if err := ValidateReport(report); err != nil {
		return Report{}, fmt.Errorf("evaluation report validation failed: %w", err)
	}
	return report, nil
}

func currentBinarySHA256() (string, error) {
	path, err := os.Executable()
	if err != nil {
		return "", err
	}
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func validateEvaluationQuality(dataset Dataset, quality QualityTrack) error {
	if quality.Status != TrackAvailable || quality.FailedQueries != 0 || quality.QueryCount != len(dataset.Queries) || len(quality.Results) != len(dataset.Queries) {
		return fmt.Errorf("evaluation quality results must cover every dataset query without failures")
	}
	queryLanguages := make(map[string]string, len(dataset.Queries))
	for _, query := range dataset.Queries {
		queryLanguages[query.ID] = query.Language
	}
	validMemoryIDs := make(map[string]struct{}, len(dataset.Memories))
	for _, memory := range dataset.Memories {
		validMemoryIDs[memory.ID] = struct{}{}
	}
	seen := make(map[string]bool, len(quality.Results))
	var total QualityMetrics
	for i := range quality.Results {
		result := &quality.Results[i]
		language, exists := queryLanguages[result.QueryID]
		if !exists || seen[result.QueryID] {
			return fmt.Errorf("evaluation result references missing or duplicate query %q", result.QueryID)
		}
		seen[result.QueryID] = true
		if result.Language != language {
			return fmt.Errorf("evaluation result %q language does not match its dataset query", result.QueryID)
		}
		if result.Error != "" {
			return fmt.Errorf("evaluation result %q failed: %s", result.QueryID, result.Error)
		}
		for _, memoryID := range result.RankedIDs {
			if _, exists := validMemoryIDs[memoryID]; !exists {
				return fmt.Errorf("evaluation result %q references unknown memory %q", result.QueryID, memoryID)
			}
		}
		want := EvaluateRanking(judgmentsForQuery(dataset, result.QueryID), result.RankedIDs)
		if !sameQualityMetrics(result.Metrics, want) {
			return fmt.Errorf("evaluation result %q metrics do not match its ranking and judgments", result.QueryID)
		}
		total = addMetrics(total, result.Metrics)
	}
	total = scaleMetrics(total, 1/float64(len(quality.Results)))
	if !sameQualityMetrics(quality.Metrics, total) {
		return fmt.Errorf("evaluation aggregate metrics do not match query results")
	}
	wantByLanguage := aggregateLanguageMetrics(quality.Results)
	if len(quality.MetricsByLanguage) != len(wantByLanguage) {
		return fmt.Errorf("evaluation language metrics do not cover the query results")
	}
	for language, want := range wantByLanguage {
		if got, exists := quality.MetricsByLanguage[language]; !exists || !sameQualityMetrics(got, want) {
			return fmt.Errorf("evaluation metrics for language %q do not match query results", language)
		}
	}
	return nil
}

func sameQualityMetrics(a, b QualityMetrics) bool {
	return sameFloat(a.RecallAt5, b.RecallAt5) && sameFloat(a.RecallAt10, b.RecallAt10) && sameFloat(a.RecallAt20, b.RecallAt20) && sameFloat(a.MRR, b.MRR) && sameFloat(a.NDCGAt10, b.NDCGAt10)
}

func aggregateLanguageMetrics(results []QueryResult) map[string]QualityMetrics {
	sums := make(map[string]QualityMetrics)
	counts := make(map[string]int)
	for i := range results {
		result := &results[i]
		if result.Error != "" || strings.TrimSpace(result.Language) == "" {
			continue
		}
		sums[result.Language] = addMetrics(sums[result.Language], result.Metrics)
		counts[result.Language]++
	}
	for language, metrics := range sums {
		sums[language] = scaleMetrics(metrics, 1/float64(counts[language]))
	}
	return sums
}
