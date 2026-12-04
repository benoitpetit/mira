package benchmark

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBenchmarkCommand(t *testing.T) {
	t.Run("help", func(t *testing.T) {
		var out bytes.Buffer
		if err := RunBenchmarkCommand(context.Background(), []string{"--help"}, &out, &out); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), "mira-benchmark run") || !strings.Contains(out.String(), "mira-benchmark evaluate") || !strings.Contains(out.String(), "mira-benchmark compare") {
			t.Fatalf("help output = %q", out.String())
		}
	})
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"missing config", []string{"run", "--track", "quality", "--output", "x.json"}, "--config is required"},
		{"unknown track", []string{"run", "--track", "rank", "--config", "x", "--output", "x.json"}, "unknown track"},
		{"invalid repetitions", []string{"run", "--track", "quality", "--config", "x", "--output", "x.json", "--repetitions", "0"}, "repetitions must be positive"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			err := RunBenchmarkCommand(context.Background(), tt.args, &out, &errOut)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want contains %q", err, tt.want)
			}
		})
	}
}

func TestConversationEvaluationCommandValidatesLocalInputs(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"missing dataset", []string{"evaluate", "--data-dir", t.TempDir()}, "--dataset is required"},
		{"missing data dir", []string{"evaluate", "--dataset", "locomo"}, "--data-dir is required"},
		{"unknown dataset", []string{"evaluate", "--dataset", "remote", "--data-dir", t.TempDir()}, "unsupported conversation dataset"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			err := RunBenchmarkCommand(context.Background(), tt.args, &out, &errOut)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want contains %q", err, tt.want)
			}
		})
	}
}

func TestSmokeProfileAcceptsAblation(t *testing.T) {
	var out, errOut bytes.Buffer
	err := RunBenchmarkCommand(context.Background(), []string{
		"evaluate", "--dataset", "locomo", "--data-dir", t.TempDir(), "--out-dir", t.TempDir(),
		"--profile", "smoke", "--ablation", "without-relevance",
	}, &out, &errOut)
	if err == nil {
		t.Fatal("expected validation to stop at the missing model directory")
	}
	if strings.Contains(err.Error(), "smoke profile requires --ablation full") {
		t.Fatalf("smoke profile rejected the ablation before model validation: %v", err)
	}
	if !strings.Contains(err.Error(), "--model-dir or MIRA_BENCH_MODEL_DIR is required") {
		t.Fatalf("error = %v, want to reach model-dir validation", err)
	}
}

func TestSmokeProfileDisclosesPopulationCorpus(t *testing.T) {
	modelDir := os.Getenv("MIRA_BENCH_MODEL_DIR")
	if modelDir == "" {
		t.Skip("set MIRA_BENCH_MODEL_DIR to the locked local model directory to check smoke corpus disclosure")
	}
	dataDir := filepath.Join("..", "..", "benchmarks", "data", "locomo")
	outDir := t.TempDir()
	var out, errOut bytes.Buffer
	err := RunBenchmarkCommand(context.Background(), []string{
		"evaluate", "--dataset", "locomo", "--data-dir", dataDir, "--out-dir", outDir,
		"--model", "sentence-transformers/all-MiniLM-L6-v2", "--model-dir", modelDir,
		"--revision", "3eb6f2c585f5e1699204e3c3bdf7adc5c28cb376", "--license", "CC BY-NC 4.0",
		"--profile", "smoke", "--sample-queries", "2", "--ablation", "full",
	}, &out, &errOut)
	if err != nil {
		t.Fatalf("smoke evaluate: %v", err)
	}
	// The startup line must never read as if the sampled corpus were the whole one.
	if !strings.Contains(out.String(), "population=5882") {
		t.Fatalf("smoke startup line does not disclose the population corpus: %s", out.String())
	}
	reports, err := filepath.Glob(filepath.Join(outDir, "*.json"))
	if err != nil || len(reports) != 1 {
		t.Fatalf("expected one smoke report, got %v err=%v", reports, err)
	}
	reportBytes, err := os.ReadFile(reports[0])
	if err != nil {
		t.Fatal(err)
	}
	var report struct {
		Dataset struct {
			MemoryCount int `json:"memory_count"`
			Sample      *struct {
				PopulationMemoryCount int `json:"population_memory_count"`
				PopulationQueryCount  int `json:"population_query_count"`
			} `json:"sample"`
		} `json:"dataset"`
	}
	if err := json.Unmarshal(reportBytes, &report); err != nil {
		t.Fatal(err)
	}
	if report.Dataset.Sample == nil {
		t.Fatal("smoke report has no dataset.sample disclosure")
	}
	if report.Dataset.Sample.PopulationMemoryCount <= report.Dataset.MemoryCount {
		t.Fatalf("population_memory_count = %d, want greater than the sampled corpus %d", report.Dataset.Sample.PopulationMemoryCount, report.Dataset.MemoryCount)
	}
	if report.Dataset.Sample.PopulationQueryCount != 1976 {
		t.Fatalf("population_query_count = %d, want 1976", report.Dataset.Sample.PopulationQueryCount)
	}
}

func TestMiniProfileStillRejectsAblation(t *testing.T) {
	var out, errOut bytes.Buffer
	err := RunBenchmarkCommand(context.Background(), []string{
		"evaluate", "--dataset", "longmemeval", "--data-dir", t.TempDir(), "--out-dir", t.TempDir(),
		"--profile", "mini", "--ablation", "without-relevance",
	}, &out, &errOut)
	if err == nil || !strings.Contains(err.Error(), "mini profile requires --ablation full") {
		t.Fatalf("error = %v, want mini profile ablation rejection", err)
	}
}

func TestEvaluationInputPathCannotEscapeDataDirectory(t *testing.T) {
	root := t.TempDir()
	if _, err := evaluationInputPath(root, "../outside.json"); err == nil {
		t.Fatal("evaluation input path escaped its local data directory")
	}
	if _, err := evaluationInputPath(root, filepath.Join(root, "absolute.json")); err == nil {
		t.Fatal("absolute --file path was accepted")
	}
	path, err := evaluationInputPath(root, "nested/corpus.json")
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(root, "nested", "corpus.json")
	if path != want {
		t.Fatalf("evaluation path = %q, want %q", path, want)
	}
}

func TestBenchmarkCommandWritesExplicitUnavailableQualityTrack(t *testing.T) {
	t.Setenv("MIRA_BENCH_MODEL_DIR", "")
	dir := t.TempDir()
	tempRoot := filepath.Join(dir, "temp-root")
	t.Setenv("MIRA_BENCH_TMP_DIR", tempRoot)
	configPath := filepath.Join(dir, "benchmark.json")
	if err := os.WriteFile(configPath, []byte(`{"corpus_sizes":[100],"backend":"sqlite"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	outputPath := filepath.Join(dir, "report.json")
	var out, errOut bytes.Buffer
	err := RunBenchmarkCommand(context.Background(), []string{"run", "--track", "quality", "--config", configPath, "--output", outputPath, "--warmups", "0", "--repetitions", "1"}, &out, &errOut)
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(outputPath)
	if err != nil {
		t.Fatal(err)
	}
	report, readErr := LoadReport(file)
	closeErr := file.Close()
	if readErr != nil {
		t.Fatal(readErr)
	}
	if closeErr != nil {
		t.Fatal(closeErr)
	}
	if report.Quality.Status != TrackUnavailable || report.Quality.UnavailableReason == "" {
		t.Fatalf("missing-model state is not explicit: %+v", report.Quality)
	}
	if err := ValidateReport(report); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(tempRoot)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("benchmark workspace was not cleaned up: %v", entries)
	}
}

func TestBenchmarkCommandRequiresDisposablePostgresURL(t *testing.T) {
	dir := t.TempDir()
	configPath := filepath.Join(dir, "benchmark.json")
	if err := os.WriteFile(configPath, []byte(`{"backend":"postgres"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	err := RunBenchmarkCommand(context.Background(), []string{"run", "--track", "quality", "--config", configPath, "--output", filepath.Join(dir, "report.json")}, &out, &errOut)
	if err == nil || !strings.Contains(err.Error(), "database-url is required") {
		t.Fatalf("error = %v, want disposable PostgreSQL URL validation", err)
	}
}

func TestValidateDisposableDatabase(t *testing.T) {
	for _, raw := range []string{"postgres://user:pass@localhost:5432/mira_test", "postgresql://localhost/mira_test?sslmode=disable"} {
		if err := ValidateDisposableDatabase(raw); err != nil {
			t.Errorf("valid disposable URL %q rejected: %v", raw, err)
		}
	}
	for _, raw := range []string{"", "postgres://localhost/mira", "sqlite:///tmp/mira_test", "postgres://localhost/"} {
		if err := ValidateDisposableDatabase(raw); err == nil {
			t.Errorf("unsafe database URL %q accepted", raw)
		}
	}
}

func TestExportSiteSnapshotChecksumProvenance(t *testing.T) {
	report := validReport()
	var reportBytes bytes.Buffer
	if err := WriteReport(&reportBytes, report); err != nil {
		t.Fatal(err)
	}
	var first, second bytes.Buffer
	if err := ExportSiteSnapshot(bytes.NewReader(reportBytes.Bytes()), "https://github.com/example/mira/blob/0123456789abcdef0123456789abcdef01234567/benchmarks/results/run-1.json", &first); err != nil {
		t.Fatal(err)
	}
	if err := ExportSiteSnapshot(bytes.NewReader(reportBytes.Bytes()), "https://github.com/example/mira/blob/0123456789abcdef0123456789abcdef01234567/benchmarks/results/run-1.json", &second); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first.Bytes(), second.Bytes()) {
		t.Fatal("site export is not deterministic")
	}
	var snapshot SiteSnapshot
	if err := json.Unmarshal(first.Bytes(), &snapshot); err != nil {
		t.Fatal(err)
	}
	if snapshot.SourceReportSHA256 == "" || snapshot.SourceCommit != report.Source.Commit || snapshot.SourceURL == "" {
		t.Fatalf("missing snapshot provenance: %+v", snapshot)
	}
	sum := sha256.Sum256(reportBytes.Bytes())
	if snapshot.SourceReportSHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("source checksum = %s, want %x", snapshot.SourceReportSHA256, sum)
	}
	bad := bytes.NewReader([]byte(strings.Replace(reportBytes.String(), `"dirty": false`, `"dirty": true`, 1)))
	var rejected bytes.Buffer
	if err := ExportSiteSnapshot(bad, "https://example.com/report.json", &rejected); err == nil {
		t.Fatal("dirty/mismatched official report exported")
	}
}
