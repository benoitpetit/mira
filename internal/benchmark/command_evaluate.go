package benchmark

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func evaluateConversationCommand(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("evaluate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	datasetName := fs.String("dataset", "", "dataset: locomo, longmemeval, or mira-targeted")
	dataDir := fs.String("data-dir", "", "local directory containing the dataset file")
	fileName := fs.String("file", "", "dataset filename within data-dir")
	revision := fs.String("revision", "", "upstream dataset revision or commit")
	license := fs.String("license", "", "license identifier for this local dataset copy")
	modelName := fs.String("model", DefaultEmbeddingModelID, "model id matching the pinned model lock")
	modelDir := fs.String("model-dir", "", "directory containing the locally pinned model")
	modelLockPath := fs.String("model-lock", "", "model lock JSON path")
	outputDir := fs.String("out-dir", "", "directory for the text-free evaluation report")
	ablation := fs.String("ablation", "full", "evaluation profile (currently: full)")
	warmups := fs.Int("warmups", 1, "untimed recall warmups per query")
	repetitions := fs.Int("repetitions", 3, "measured recall repetitions per query")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *datasetName == "" {
		return fmt.Errorf("--dataset is required")
	}
	name := strings.ToLower(strings.TrimSpace(*datasetName))
	if name != "locomo" && name != "longmemeval" && name != "mira-targeted" {
		return fmt.Errorf("unsupported conversation dataset %q", *datasetName)
	}
	if strings.TrimSpace(*dataDir) == "" {
		return fmt.Errorf("--data-dir is required")
	}
	if strings.TrimSpace(*outputDir) == "" {
		return fmt.Errorf("--out-dir is required")
	}
	variants, err := EvaluationVariants(*ablation)
	if err != nil {
		return err
	}
	if *warmups < 0 || *repetitions < 1 {
		return fmt.Errorf("warmups must be non-negative and repetitions positive")
	}
	if *modelDir == "" {
		*modelDir = os.Getenv("MIRA_BENCH_MODEL_DIR")
	}
	if *modelDir == "" {
		return fmt.Errorf("--model-dir or MIRA_BENCH_MODEL_DIR is required")
	}
	if !filepath.IsAbs(*modelDir) {
		abs, err := filepath.Abs(*modelDir)
		if err != nil {
			return fmt.Errorf("resolve model directory: %w", err)
		}
		*modelDir = abs
	}
	if *fileName == "" {
		switch name {
		case "locomo":
			*fileName = "locomo10.json"
		case "longmemeval":
			*fileName = "longmemeval_s_cleaned.json"
		case "mira-targeted":
			*fileName = "mira-targeted-v1.json"
		}
	}
	dataPath, err := evaluationInputPath(*dataDir, *fileName)
	if err != nil {
		return err
	}
	if name == "mira-targeted" {
		if *revision == "" {
			*revision = "mira-targeted-v1"
		}
		if *license == "" {
			*license = "MIRA project"
		}
	} else if strings.TrimSpace(*revision) == "" || strings.TrimSpace(*license) == "" {
		return fmt.Errorf("--revision and --license are required for upstream datasets")
	}
	dataset, err := LoadConversationFile(name, dataPath, *revision, *license)
	if err != nil {
		return err
	}
	if name != "mira-targeted" {
		dataset.Version = *revision
	}
	manifest, err := BuildManifest(dataset, 0, "conversation-adapter-v1")
	if err != nil {
		return err
	}
	repoRoot, err := repositoryRoot()
	if err != nil {
		return err
	}
	lockPath := *modelLockPath
	if lockPath == "" {
		lockPath = filepath.Join(repoRoot, "benchmarks", "models", "all-MiniLM-L6-v2.lock.json")
	} else if !filepath.IsAbs(lockPath) {
		lockPath = filepath.Join(repoRoot, lockPath)
	}
	lockFile, err := os.Open(lockPath)
	if err != nil {
		return fmt.Errorf("open model lock: %w", err)
	}
	lock, readErr := LoadEmbeddingModelLock(lockFile)
	closeErr := lockFile.Close()
	if readErr != nil {
		return fmt.Errorf("read model lock: %w", readErr)
	}
	if closeErr != nil {
		return closeErr
	}
	if lock.ModelID != *modelName {
		return fmt.Errorf("--model %q does not match model lock %q", *modelName, lock.ModelID)
	}
	if err := VerifyEmbeddingModel(*modelDir, lock); err != nil {
		return err
	}
	if err := os.MkdirAll(*outputDir, 0o755); err != nil {
		return fmt.Errorf("create evaluation output directory: %w", err)
	}
	tempRoot := os.Getenv("MIRA_BENCH_TMP_DIR")
	if tempRoot == "" {
		tempRoot = repoRoot
	}
	workRoot, err := newBenchmarkWorkspace(tempRoot)
	if err != nil {
		return err
	}
	defer os.RemoveAll(workRoot)
	evaluationModelDir, err := PrepareEvaluationModel(workRoot, *modelDir, lock)
	if err != nil {
		return fmt.Errorf("prepare pinned evaluation model: %w", err)
	}
	encodingCases, err := MeasureModelEncoding(ctx, workRoot, evaluationModelDir, lock, dataset, *warmups, *repetitions)
	if err != nil {
		return fmt.Errorf("measure locked model encoding: %w", err)
	}
	runVariants := variants
	if *ablation != "all" && *ablation != "full" && variants[0].Name != "full" {
		runVariants = append([]EvaluationVariant{{Name: "full"}}, variants...)
	}
	commit, dirty := sourceState(ctx, repoRoot)
	if commit == "" {
		return fmt.Errorf("cannot determine source commit for evaluation report")
	}
	var fullQuality *QualityTrack
	for _, variant := range runVariants {
		variantRoot := filepath.Join(workRoot, variant.Name)
		started := time.Now()
		application, appErr := newBenchmarkApplicationVariant(variantRoot, evaluationModelDir, lock, "sqlite", "", variant)
		if appErr != nil {
			return fmt.Errorf("initialize %s benchmark application: %w", variant.Name, appErr)
		}
		startupMS := float64(time.Since(started).Nanoseconds()) / 1e6
		quality, runErr := RunQualityTrackWithWarmups(ctx, application, dataset, *warmups, *repetitions)
		memoryBytes, memorySource, memoryErr := readProcessMemory()
		closeErr = application.Close()
		if runErr != nil {
			return fmt.Errorf("run %s quality evaluation: %w", variant.Name, runErr)
		}
		if closeErr != nil {
			return fmt.Errorf("close %s benchmark application: %w", variant.Name, closeErr)
		}
		if quality.FailedQueries != 0 {
			for _, result := range quality.Results {
				if result.Error != "" {
					return fmt.Errorf("quality query %q failed: %s", result.QueryID, result.Error)
				}
			}
			return fmt.Errorf("quality evaluation had %d failed queries", quality.FailedQueries)
		}
		report, buildErr := BuildEvaluationReport(dataset, manifest, lock, quality, collectEnvironment("sqlite", ""), *warmups, *repetitions, commit, dirty)
		if buildErr != nil {
			return buildErr
		}
		report.Benchmark.Variant = variant.Name
		report.Run.Track = "all"
		report.Performance = PerformanceTrack{
			Status: TrackAvailable, Backend: "sqlite", Concurrency: 1,
			Cases: append([]LatencyCase{makeLatencyCase("application_startup", []float64{startupMS})}, encodingCases...),
		}
		if memoryErr != nil {
			report.Performance.Memory = &ProcessMemoryMeasurement{Status: TrackUnavailable, UnavailableReason: memoryErr.Error()}
		} else {
			report.Performance.Memory = &ProcessMemoryMeasurement{Status: TrackAvailable, Source: memorySource, ValueBytes: memoryBytes}
		}
		if variant.Name == "full" {
			copy := quality
			fullQuality = &copy
		} else {
			if fullQuality == nil {
				return fmt.Errorf("full-profile results are required before ablation %s", variant.Name)
			}
			comparison, compareErr := PairedBootstrap(*fullQuality, quality, "full", "", 42, 10000)
			if compareErr != nil {
				return fmt.Errorf("compare %s with full profile: %w", variant.Name, compareErr)
			}
			report.Quality.Comparison = &comparison
		}
		if err := ValidateReport(report); err != nil {
			return fmt.Errorf("validate %s evaluation report: %w", variant.Name, err)
		}
		outputPath := filepath.Join(*outputDir, fmt.Sprintf("%s-%s-%s.json", dataset.Name, variant.Name, time.Now().UTC().Format("20060102T150405Z")))
		output, createErr := os.OpenFile(outputPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if createErr != nil {
			return fmt.Errorf("create evaluation report: %w", createErr)
		}
		writeErr := WriteReport(output, report)
		closeErr = output.Close()
		if writeErr != nil {
			_ = os.Remove(outputPath)
			return writeErr
		}
		if closeErr != nil {
			_ = os.Remove(outputPath)
			return closeErr
		}
		fmt.Fprintf(stdout, "Wrote %s conversation quality report to %s (queries=%d excluded=%d dirty=%t)\n", variant.Name, outputPath, len(dataset.Queries), dataset.ExcludedQueries, dirty)
	}
	return nil
}

func evaluationInputPath(dataDir, fileName string) (string, error) {
	if filepath.IsAbs(fileName) {
		return "", fmt.Errorf("--file must be relative to --data-dir")
	}
	cleanName := filepath.Clean(fileName)
	if cleanName == "." || cleanName == ".." || strings.HasPrefix(cleanName, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("--file must stay within --data-dir")
	}
	root, err := filepath.Abs(dataDir)
	if err != nil {
		return "", fmt.Errorf("resolve data directory: %w", err)
	}
	path, err := filepath.Abs(filepath.Join(root, cleanName))
	if err != nil {
		return "", fmt.Errorf("resolve dataset file: %w", err)
	}
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("--file must stay within --data-dir")
	}
	return path, nil
}
