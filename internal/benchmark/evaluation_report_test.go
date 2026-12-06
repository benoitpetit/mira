package benchmark

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"strings"
	"testing"
	"time"
)

func TestEvaluationReportOmitsConversationText(t *testing.T) {
	const secret = "private conversation phrase should never enter the report"
	dataset := Dataset{
		SchemaVersion: DatasetSchemaVersion,
		Name:          "mira-targeted",
		Version:       "1.0.0",
		Provenance:    &DatasetProvenance{SourceURL: "internal", Revision: "fixture-v1", License: "MIRA project", SHA256: strings.Repeat("a", 64), InternalDiagnostic: true},
		Memories:      []Memory{{ID: "memory-1", Content: secret}},
		Queries:       []Query{{ID: "query-1", Text: secret, Language: "fr", Wing: "fixture", Room: "test", Budget: 128}},
		Judgments:     []Judgment{{QueryID: "query-1", MemoryID: "memory-1", Grade: 2}},
	}
	manifest, err := BuildManifest(dataset, 0, "adapter-v1")
	if err != nil {
		t.Fatal(err)
	}
	quality := QualityTrack{
		Status: TrackAvailable, QueryCount: 1,
		MetricsByLanguage: map[string]QualityMetrics{"fr": {RecallAt5: 1, RecallAt10: 1, RecallAt20: 1, MRR: 1, NDCGAt10: 1}},
		Metrics:           QualityMetrics{RecallAt5: 1, RecallAt10: 1, RecallAt20: 1, MRR: 1, NDCGAt10: 1},
		Results:           []QueryResult{{QueryID: "query-1", Language: "fr", RankedIDs: []string{"memory-1"}, Metrics: QualityMetrics{RecallAt5: 1, RecallAt10: 1, RecallAt20: 1, MRR: 1, NDCGAt10: 1}}},
	}
	lock := EmbeddingModelLock{ModelID: DefaultEmbeddingModelID, Dimension: DefaultEmbeddingDimension, Revision: strings.Repeat("b", 40), Files: []ModelArtifact{{Path: "model.bin", SHA256: strings.Repeat("c", 64)}}}
	environment := RuntimeEnvironment{MiraVersion: "test", GoVersion: "go-test", OS: "test", Arch: "test", LogicalCPUs: 1, GOMAXPROCS: 1, StorageBackend: "sqlite"}
	report, err := BuildEvaluationReport(dataset, manifest, lock, quality, environment, time.Now().UTC(), 0, 1, strings.Repeat("d", 40), true)
	if err != nil {
		t.Fatal(err)
	}
	if report.Benchmark.Variant != "full" {
		t.Fatalf("evaluation variant = %q, want full", report.Benchmark.Variant)
	}
	var output bytes.Buffer
	if err := WriteReport(&output, report); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(output.String(), secret) {
		t.Fatal("evaluation report contains conversation/query text")
	}
	if !strings.Contains(output.String(), `"binary_sha256"`) || !strings.Contains(output.String(), `"need_utility"`) {
		t.Fatal("evaluation report is missing binary provenance or need-utility fields")
	}
	if report.Dataset.SourceRevision != "fixture-v1" || report.Dataset.FileSHA256 != strings.Repeat("a", 64) || report.Dataset.ExcludedQueries != 0 {
		t.Fatalf("dataset provenance missing from report: %+v", report.Dataset)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	binary, err := os.ReadFile(executable)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(binary)
	if report.Source.BinarySHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("binary sha256 = %q, want hash of running evaluator", report.Source.BinarySHA256)
	}
	if report.Quality.Results[0].Language != "fr" || report.Quality.MetricsByLanguage["fr"].MRR != 1 {
		t.Fatalf("language metrics missing from report: %+v", report.Quality)
	}
}

func TestEvaluationReportUsesProvidedStartTime(t *testing.T) {
	startedAt := time.Date(2026, 11, 30, 21, 28, 15, 123456789, time.UTC)
	dataset := Dataset{
		SchemaVersion: DatasetSchemaVersion,
		Name:          "mira-targeted",
		Version:       "1.0.0",
		Provenance:    &DatasetProvenance{SourceURL: "internal", Revision: "fixture", License: "MIRA project", SHA256: strings.Repeat("a", 64), InternalDiagnostic: true},
		Memories:      []Memory{{ID: "m1", Content: "x"}},
		Queries:       []Query{{ID: "q1", Text: "q", Language: "en", Wing: "w", Budget: 128}},
		Judgments:     []Judgment{{QueryID: "q1", MemoryID: "m1", Grade: 2}},
	}
	manifest, err := BuildManifest(dataset, 0, "adapter-v1")
	if err != nil {
		t.Fatal(err)
	}
	quality := QualityTrack{
		Status: TrackAvailable, QueryCount: 1,
		Metrics:           QualityMetrics{RecallAt5: 1, RecallAt10: 1, RecallAt20: 1, MRR: 1, NDCGAt10: 1},
		MetricsByLanguage: map[string]QualityMetrics{"en": {RecallAt5: 1, RecallAt10: 1, RecallAt20: 1, MRR: 1, NDCGAt10: 1}},
		Results:           []QueryResult{{QueryID: "q1", Language: "en", RankedIDs: []string{"m1"}, Metrics: QualityMetrics{RecallAt5: 1, RecallAt10: 1, RecallAt20: 1, MRR: 1, NDCGAt10: 1}}},
	}
	lock := EmbeddingModelLock{ModelID: DefaultEmbeddingModelID, Dimension: DefaultEmbeddingDimension, Revision: strings.Repeat("b", 40), Files: []ModelArtifact{{Path: "model.bin", SHA256: strings.Repeat("c", 64)}}}
	environment := RuntimeEnvironment{MiraVersion: "test", GoVersion: "go-test", OS: "test", Arch: "test", LogicalCPUs: 1, GOMAXPROCS: 1, StorageBackend: "sqlite"}

	report, err := BuildEvaluationReport(dataset, manifest, lock, quality, environment, startedAt, 0, 1, strings.Repeat("d", 40), false)
	if err != nil {
		t.Fatal(err)
	}
	if !report.Run.StartedAtUTC.Equal(startedAt) {
		t.Fatalf("StartedAtUTC = %v, want %v", report.Run.StartedAtUTC, startedAt)
	}
	if want := startedAt.Format("20060102T150405.000000000Z"); report.Run.ID != want {
		t.Fatalf("run ID = %q, want %q", report.Run.ID, want)
	}

	offset := time.Date(2026, 11, 30, 22, 28, 15, 0, time.FixedZone("CET", 3600))
	offsetReport, err := BuildEvaluationReport(dataset, manifest, lock, quality, environment, offset, 0, 1, strings.Repeat("d", 40), false)
	if err != nil {
		t.Fatal(err)
	}
	if offsetReport.Run.StartedAtUTC.Location() != time.UTC || offsetReport.Run.StartedAtUTC != offset.UTC() {
		t.Fatalf("StartedAtUTC = %v, want UTC-normalized %v", offsetReport.Run.StartedAtUTC, offset.UTC())
	}
	if want := offset.UTC().Format("20060102T150405.000000000Z"); offsetReport.Run.ID != want {
		t.Fatalf("run ID = %q, want UTC-normalized %q", offsetReport.Run.ID, want)
	}
}

func TestQualityMetricsByLanguageAggregatesPerQuery(t *testing.T) {
	metrics := aggregateLanguageMetrics([]QueryResult{
		{Language: "fr", Metrics: QualityMetrics{MRR: 1}},
		{Language: "fr", Metrics: QualityMetrics{MRR: 0}},
		{Language: "en", Metrics: QualityMetrics{MRR: 0.5}},
	})
	if metrics["fr"].MRR != 0.5 || metrics["en"].MRR != 0.5 {
		t.Fatalf("language metrics = %+v, want independent query averages", metrics)
	}
}
