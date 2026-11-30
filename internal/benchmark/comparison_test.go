package benchmark

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCompareEvaluationReportsPairsSameFullRunByQuery(t *testing.T) {
	baseline, candidate := comparisonFixtureReports(t)
	compared, err := CompareEvaluationReports(baseline, candidate, 7, 1000)
	if err != nil {
		t.Fatal(err)
	}
	comparison := compared.Quality.Comparison
	if comparison == nil || comparison.ReferenceVariant != "full" || comparison.ReferenceModel != baseline.Model.Name {
		t.Fatalf("model comparison provenance = %+v", comparison)
	}
	if got := comparison.Overall["mrr"].MeanDifference; got < 0.249999 || got > 0.250001 {
		t.Fatalf("paired MRR difference = %.6f, want 0.25", got)
	}
	if compared.Model.Name != candidate.Model.Name || compared.Dataset.SHA256 != baseline.Dataset.SHA256 {
		t.Fatalf("comparison changed candidate identity: %+v", compared)
	}
	if err := ValidateReport(compared); err != nil {
		t.Fatalf("comparison report invalid: %v", err)
	}
}

func TestCompareCommandWritesValidatedTextFreeReport(t *testing.T) {
	baseline, candidate := comparisonFixtureReports(t)
	dir := t.TempDir()
	baselinePath := filepath.Join(dir, "baseline.json")
	candidatePath := filepath.Join(dir, "candidate.json")
	outputPath := filepath.Join(dir, "compared.json")
	for path, report := range map[string]Report{baselinePath: baseline, candidatePath: candidate} {
		file, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := WriteReport(file, report); err != nil {
			t.Fatal(err)
		}
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}
	}
	var stdout, stderr bytes.Buffer
	err := RunBenchmarkCommand(context.Background(), []string{"compare", "--baseline", baselinePath, "--candidate", candidatePath, "--out", outputPath, "--seed", "9", "--resamples", "1000"}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("compare command: %v; stderr=%s", err, stderr.String())
	}
	output, err := readEvaluationReport(outputPath)
	if err != nil {
		t.Fatal(err)
	}
	if output.Quality.Comparison == nil || output.Quality.Comparison.Seed != 9 || !strings.Contains(stdout.String(), "Wrote paired model comparison") {
		t.Fatalf("compare output/protocol = %+v / %q", output.Quality.Comparison, stdout.String())
	}
}

func TestCompareEvaluationReportsRejectsDifferentDatasets(t *testing.T) {
	baseline, candidate := comparisonFixtureReports(t)
	candidate.Dataset.SHA256 = strings.Repeat("e", 64)
	if _, err := CompareEvaluationReports(baseline, candidate, 7, 1000); err == nil {
		t.Fatal("reports from different datasets were compared")
	}
}

func TestCompareEvaluationReportsAllowsDifferentContainerHostIDs(t *testing.T) {
	baseline, candidate := comparisonFixtureReports(t)
	baseline.Environment.Host = "container-minilm"
	candidate.Environment.Host = "container-e5"
	compared, err := CompareEvaluationReports(baseline, candidate, 7, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if compared.Environment.Host != "container-e5" {
		t.Fatalf("candidate host provenance = %q, want container-e5", compared.Environment.Host)
	}
}

func TestCompareEvaluationReportsRejectsDifferentHardwareEnvironments(t *testing.T) {
	baseline, candidate := comparisonFixtureReports(t)
	candidate.Environment.CPUModel = "different CPU"
	if _, err := CompareEvaluationReports(baseline, candidate, 7, 1000); err == nil {
		t.Fatal("reports from different hardware environments were compared")
	}
}

func comparisonFixtureReports(t *testing.T) (Report, Report) {
	t.Helper()
	dataset := Dataset{
		SchemaVersion: DatasetSchemaVersion, Name: "mira-targeted", Version: "fixture-v1",
		Provenance: &DatasetProvenance{SourceURL: "internal", Revision: "fixture-v1", License: "MIRA project", SHA256: strings.Repeat("a", 64), InternalDiagnostic: true},
		Memories:   []Memory{{ID: "m1", Content: "private memory"}, {ID: "m2", Content: "private memory two"}},
		Queries:    []Query{{ID: "q1", Text: "private query one", Language: "fr"}, {ID: "q2", Text: "private query two", Language: "en"}},
		Judgments:  []Judgment{{QueryID: "q1", MemoryID: "m1", Grade: 2}, {QueryID: "q2", MemoryID: "m2", Grade: 2}},
	}
	manifest, err := BuildManifest(dataset, 0, "fixture-v1")
	if err != nil {
		t.Fatal(err)
	}
	full := comparisonQuality(dataset, []string{"m2", "m1"}, []string{"m2"})
	degraded := comparisonQuality(dataset, []string{"m1"}, []string{"m2"})
	environment := RuntimeEnvironment{MiraVersion: "test", GoVersion: "go-test", OS: "test", Arch: "test", LogicalCPUs: 1, GOMAXPROCS: 1, StorageBackend: "sqlite"}
	baselineLock := EmbeddingModelLock{ModelID: DefaultEmbeddingModelID, Dimension: 384, Revision: strings.Repeat("b", 40), Files: []ModelArtifact{{Path: "model.bin", SHA256: strings.Repeat("c", 64)}}}
	candidateLock := baselineLock
	candidateLock.ModelID = "intfloat/multilingual-e5-small"
	baseline, err := BuildEvaluationReport(dataset, manifest, baselineLock, full, environment, time.Unix(1, 0).UTC(), 0, 1, strings.Repeat("d", 40), false)
	if err != nil {
		t.Fatal(err)
	}
	candidate, err := BuildEvaluationReport(dataset, manifest, candidateLock, degraded, environment, time.Unix(2, 0).UTC(), 0, 1, strings.Repeat("d", 40), false)
	if err != nil {
		t.Fatal(err)
	}
	baseline.Benchmark.Variant = "full"
	candidate.Benchmark.Variant = "full"
	baseline.Run.StartedAtUTC = time.Unix(1, 0).UTC()
	candidate.Run.StartedAtUTC = time.Unix(2, 0).UTC()
	return baseline, candidate
}

func comparisonQuality(dataset Dataset, q1, q2 []string) QualityTrack {
	results := []QueryResult{
		{QueryID: "q1", Language: "fr", RankedIDs: q1, Metrics: EvaluateRanking(judgmentsForQuery(dataset, "q1"), q1)},
		{QueryID: "q2", Language: "en", RankedIDs: q2, Metrics: EvaluateRanking(judgmentsForQuery(dataset, "q2"), q2)},
	}
	return QualityTrack{
		Status: TrackAvailable, QueryCount: len(results), Results: results,
		Metrics:           scaleMetrics(addMetrics(results[0].Metrics, results[1].Metrics), 0.5),
		MetricsByLanguage: aggregateLanguageMetrics(results),
	}
}
