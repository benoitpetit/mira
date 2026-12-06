package benchmark

import (
	"fmt"
	"hash/fnv"
	"math/rand"
	"sort"
)

// PairedBootstrap builds deterministic 95% intervals for candidate minus
// reference metrics, pairing the same queries and languages by stable ID.
func PairedBootstrap(reference, candidate QualityTrack, referenceVariant, referenceModel string, seed int64, resamples int) (PairedComparison, error) {
	if resamples < 1 {
		return PairedComparison{}, fmt.Errorf("bootstrap resamples must be positive")
	}
	if reference.Status != TrackAvailable || candidate.Status != TrackAvailable || reference.FailedQueries != 0 || candidate.FailedQueries != 0 {
		return PairedComparison{}, fmt.Errorf("paired bootstrap requires complete available quality tracks")
	}
	if referenceVariant == "" || len(reference.Results) == 0 || len(reference.Results) != len(candidate.Results) {
		return PairedComparison{}, fmt.Errorf("paired bootstrap requires the same query IDs in both quality tracks")
	}
	refByID := make(map[string]*QueryResult, len(reference.Results))
	for i := range reference.Results {
		result := &reference.Results[i]
		if result.QueryID == "" || result.Error != "" {
			return PairedComparison{}, fmt.Errorf("reference quality results contain a missing query ID or error")
		}
		if _, exists := refByID[result.QueryID]; exists {
			return PairedComparison{}, fmt.Errorf("reference quality results contain duplicate query ID %q", result.QueryID)
		}
		refByID[result.QueryID] = result
	}

	byLanguage := make(map[string][]pairedMetricRow)
	all := make([]pairedMetricRow, 0, len(candidate.Results))
	for i := range candidate.Results {
		result := &candidate.Results[i]
		ref, exists := refByID[result.QueryID]
		if !exists || result.Error != "" || ref.Language != result.Language {
			return PairedComparison{}, fmt.Errorf("paired bootstrap requires the same query IDs and languages in both quality tracks")
		}
		row := pairedMetricRow{queryID: result.QueryID, diff: metricDifference(ref.Metrics, result.Metrics)}
		all = append(all, row)
		byLanguage[result.Language] = append(byLanguage[result.Language], row)
		delete(refByID, result.QueryID)
	}
	if len(refByID) != 0 {
		return PairedComparison{}, fmt.Errorf("paired bootstrap requires the same query IDs in both quality tracks")
	}

	comparison := PairedComparison{
		ReferenceVariant: referenceVariant,
		ReferenceModel:   referenceModel,
		QueryCount:       len(all),
		Seed:             seed,
		Resamples:        resamples,
		Overall:          bootstrapMetrics(all, "overall", seed, resamples),
		ByLanguage:       make(map[string]map[string]BootstrapInterval, len(byLanguage)),
	}
	languages := make([]string, 0, len(byLanguage))
	for language := range byLanguage {
		languages = append(languages, language)
	}
	sort.Strings(languages)
	for _, language := range languages {
		comparison.ByLanguage[language] = bootstrapMetrics(byLanguage[language], language, seed, resamples)
	}
	return comparison, nil
}

type pairedMetricRow struct {
	queryID string
	diff    QualityMetrics
}

func metricDifference(reference, candidate QualityMetrics) QualityMetrics {
	return QualityMetrics{
		RecallAt5:  candidate.RecallAt5 - reference.RecallAt5,
		RecallAt10: candidate.RecallAt10 - reference.RecallAt10,
		RecallAt20: candidate.RecallAt20 - reference.RecallAt20,
		MRR:        candidate.MRR - reference.MRR,
		NDCGAt10:   candidate.NDCGAt10 - reference.NDCGAt10,
	}
}

var bootstrapMetricNames = []string{"recall_at_5", "recall_at_10", "recall_at_20", "mrr", "ndcg_at_10"}

func bootstrapMetrics(rows []pairedMetricRow, scope string, seed int64, resamples int) map[string]BootstrapInterval {
	values := make(map[string][]float64, len(bootstrapMetricNames))
	for _, name := range bootstrapMetricNames {
		values[name] = make([]float64, 0, len(rows))
	}
	for _, row := range rows {
		values["recall_at_5"] = append(values["recall_at_5"], row.diff.RecallAt5)
		values["recall_at_10"] = append(values["recall_at_10"], row.diff.RecallAt10)
		values["recall_at_20"] = append(values["recall_at_20"], row.diff.RecallAt20)
		values["mrr"] = append(values["mrr"], row.diff.MRR)
		values["ndcg_at_10"] = append(values["ndcg_at_10"], row.diff.NDCGAt10)
	}
	intervals := make(map[string]BootstrapInterval, len(values))
	for _, name := range bootstrapMetricNames {
		intervals[name] = bootstrapInterval(values[name], seedFor(seed, scope+"/"+name), resamples)
	}
	return intervals
}

func seedFor(seed int64, label string) int64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(label))
	return int64(uint64(seed) ^ h.Sum64()) //nolint:gosec // G115: intentional bit-preserving seed mixing.
}

func bootstrapInterval(values []float64, seed int64, resamples int) BootstrapInterval {
	if len(values) == 0 {
		return BootstrapInterval{}
	}
	mean := 0.0
	for _, value := range values {
		mean += value
	}
	mean /= float64(len(values))
	rng := rand.New(rand.NewSource(seed)) //nolint:gosec // G404: deterministic resampling is required for reproducible benchmark intervals.
	samples := make([]float64, resamples)
	for i := range samples {
		sum := 0.0
		for range values {
			sum += values[rng.Intn(len(values))]
		}
		samples[i] = sum / float64(len(values))
	}
	sort.Float64s(samples)
	return BootstrapInterval{
		QueryCount:     len(values),
		MeanDifference: mean,
		Lower95:        samples[int(float64(resamples-1)*0.025)],
		Upper95:        samples[int(float64(resamples-1)*0.975)],
	}
}
