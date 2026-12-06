package benchmark

import (
	"fmt"
	"reflect"
)

// CompareEvaluationReports attaches paired query-level intervals to a
// candidate full-profile run after verifying that the protocol and dataset
// match the baseline.
func CompareEvaluationReports(baseline, candidate Report, seed int64, resamples int) (Report, error) {
	if err := ValidateReport(baseline); err != nil {
		return Report{}, fmt.Errorf("validate baseline report: %w", err)
	}
	if err := ValidateReport(candidate); err != nil {
		return Report{}, fmt.Errorf("validate candidate report: %w", err)
	}
	if baseline.Benchmark.Name != "mira-conversation-quality" || candidate.Benchmark.Name != baseline.Benchmark.Name || baseline.Benchmark.Variant != evaluationVariantFull || candidate.Benchmark.Variant != evaluationVariantFull {
		return Report{}, fmt.Errorf("model comparison requires full-profile conversation-quality reports")
	}
	if baseline.Dataset != candidate.Dataset {
		return Report{}, fmt.Errorf("model comparison reports must use the exact same dataset identity and checksum")
	}
	if baseline.Source.Commit != candidate.Source.Commit || baseline.Source.Dirty != candidate.Source.Dirty {
		return Report{}, fmt.Errorf("model comparison reports must use the same source revision and dirty state")
	}
	if !sameRuntimeEnvironment(baseline.Environment, candidate.Environment) {
		return Report{}, fmt.Errorf("model comparison reports must use the same runtime environment")
	}
	if baseline.Protocol != candidate.Protocol {
		return Report{}, fmt.Errorf("model comparison reports must use the same warmups and repetition protocol")
	}
	if baseline.Model.Name == candidate.Model.Name && baseline.Model.SHA256 == candidate.Model.SHA256 {
		return Report{}, fmt.Errorf("model comparison requires distinct model artifacts")
	}
	comparison, err := PairedBootstrap(baseline.Quality, candidate.Quality, evaluationVariantFull, baseline.Model.Name, seed, resamples)
	if err != nil {
		return Report{}, fmt.Errorf("bootstrap paired model comparison: %w", err)
	}
	candidate.Quality.Comparison = &comparison
	if err := ValidateReport(candidate); err != nil {
		return Report{}, fmt.Errorf("validate compared report: %w", err)
	}
	return candidate, nil
}

// Host is retained as provenance but may be a per-container identifier. The
// hardware and runtime fields determine whether reports can be compared.
func sameRuntimeEnvironment(a, b RuntimeEnvironment) bool {
	a.Host = ""
	b.Host = ""
	return reflect.DeepEqual(a, b)
}
