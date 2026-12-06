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
	startedAt := time.Now().UTC()
	fs := flag.NewFlagSet("evaluate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	datasetName := fs.String("dataset", "", "dataset: locomo, longmemeval, or mira-targeted")
	dataDir := fs.String("data-dir", "", "local directory containing the dataset file")
	profile := fs.String("profile", profileSmoke, "evaluation profile: smoke (default), mini (LongMemEval diagnostic), or full")
	sampleQueries := fs.Int("sample-queries", 1, "queries in the deterministic smoke/mini sample")
	distractorsPerQuery := fs.Int("distractors-per-query", 8, "non-evidence sessions per query in the mini diagnostic profile")
	fileName := fs.String("file", "", "dataset filename within data-dir")
	revision := fs.String("revision", "", "upstream dataset revision or commit")
	license := fs.String("license", "", "license identifier for this local dataset copy")
	modelName := fs.String("model", DefaultEmbeddingModelID, "model id matching the pinned model lock")
	modelDir := fs.String("model-dir", "", "directory containing the locally pinned model")
	modelLockPath := fs.String("model-lock", "", "model lock JSON path")
	outputDir := fs.String("out-dir", "", "directory for the text-free evaluation report")
	ablation := fs.String("ablation", evaluationVariantFull, "evaluation profile (currently: full)")
	warmups := fs.Int("warmups", 1, "untimed recall warmups per query")
	repetitions := fs.Int("repetitions", 3, "measured recall repetitions per query")
	if err := fs.Parse(args); err != nil {
		return err
	}
	provided := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) { provided[f.Name] = true })
	if *datasetName == "" {
		return fmt.Errorf("--dataset is required")
	}
	name := strings.ToLower(strings.TrimSpace(*datasetName))
	profileName := strings.ToLower(strings.TrimSpace(*profile))
	if profileName != evaluationVariantFull && profileName != profileSmoke && profileName != profileMini {
		return fmt.Errorf("unsupported evaluation profile %q", *profile)
	}
	if name != datasetLoCoMo && name != datasetLongMemEval && name != datasetMiraTargeted {
		return fmt.Errorf("unsupported conversation dataset %q", *datasetName)
	}
	if strings.TrimSpace(*dataDir) == "" {
		return fmt.Errorf("--data-dir is required")
	}
	if strings.TrimSpace(*outputDir) == "" {
		return fmt.Errorf("--out-dir is required")
	}
	if err := validatePoolDumpOutsideReport(*outputDir); err != nil {
		return err
	}
	if profileName == profileMini && name != datasetLongMemEval {
		return fmt.Errorf("the mini diagnostic profile currently supports only LongMemEval")
	}
	if profileName != profileMini && provided["distractors-per-query"] {
		return fmt.Errorf("--distractors-per-query is supported only with --profile mini")
	}
	if profileName == profileSmoke || profileName == profileMini {
		if profileName == profileMini && !strings.EqualFold(strings.TrimSpace(*ablation), evaluationVariantFull) {
			return fmt.Errorf("the %s profile requires --ablation full", profileName)
		}
		if profileName == profileMini && !provided["sample-queries"] {
			*sampleQueries = 10
		}
		if *sampleQueries < 1 {
			return fmt.Errorf("--sample-queries must be positive")
		}
		if profileName == profileMini && *distractorsPerQuery < 0 {
			return fmt.Errorf("--distractors-per-query cannot be negative")
		}
		if !provided["warmups"] {
			*warmups = 0
		}
		if !provided["repetitions"] {
			*repetitions = 1
		}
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
		case datasetLoCoMo:
			*fileName = "locomo10.json"
		case datasetLongMemEval:
			*fileName = "longmemeval_s_cleaned.json"
		case datasetMiraTargeted:
			*fileName = "mira-targeted-v1.json"
		}
	}
	dataPath, err := evaluationInputPath(*dataDir, *fileName)
	if err != nil {
		return err
	}
	if name == datasetMiraTargeted {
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
	if name != datasetMiraTargeted {
		dataset.Version = *revision
	}
	sourceQueryCount := len(dataset.Queries)
	populationMemoryCount := len(dataset.Memories)
	manifestSeed := int64(0)
	manifestGenerator := "conversation-adapter-v1"
	var datasetSample *DatasetSample
	switch profileName {
	case profileSmoke:
		const sampleSeed int64 = 42
		dataset, err = sampleDatasetQueries(dataset, *sampleQueries, sampleSeed)
		if err != nil {
			return fmt.Errorf("select conversation smoke sample: %w", err)
		}
		manifestSeed = sampleSeed
		manifestGenerator += "-sha256-query-sample-v1"
		datasetSample = &DatasetSample{
			Method:                "sha256-query-id-v1",
			Seed:                  sampleSeed,
			PopulationQueryCount:  sourceQueryCount,
			SelectedQueryCount:    len(dataset.Queries),
			PopulationMemoryCount: populationMemoryCount,
		}
		fmt.Fprintf(stdout, "Smoke profile: selected %d of %d eligible queries; memories=%d/population=%d; warmups=%d; repetitions=%d; use --profile full for the full corpus\n", len(dataset.Queries), sourceQueryCount, len(dataset.Memories), populationMemoryCount, *warmups, *repetitions)
	case profileMini:
		const sampleSeed int64 = 42
		var sample DatasetSample
		dataset, sample, err = sampleLongMemEvalMini(dataset, *sampleQueries, *distractorsPerQuery, sampleSeed)
		if err != nil {
			return fmt.Errorf("select LongMemEval mini diagnostic sample: %w", err)
		}
		manifestSeed = sampleSeed
		manifestGenerator += "-" + miniDiagnosticSampleMethod
		datasetSample = &sample
		fmt.Fprintf(stdout, "Mini diagnostic profile: queries=%d/%d; evidence=%d; distractors=%d (up to %d/query); memories=%d/%d; warmups=%d; repetitions=%d; diagnostic only\n", sample.SelectedQueryCount, sample.PopulationQueryCount, sample.EvidenceMemoryCount, sample.DistractorMemoryCount, sample.DistractorsPerQuery, len(dataset.Memories), sample.PopulationMemoryCount, *warmups, *repetitions)
	}
	manifest, err := BuildManifest(dataset, manifestSeed, manifestGenerator)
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
	if *ablation != trackAll && *ablation != evaluationVariantFull && variants[0].Name != evaluationVariantFull {
		runVariants = append([]EvaluationVariant{{Name: evaluationVariantFull}}, variants...)
	}
	commit, dirty := sourceState(ctx, repoRoot)
	if commit == "" {
		return fmt.Errorf("cannot determine source commit for evaluation report")
	}
	var fullQuality *QualityTrack
	for _, variant := range runVariants {
		variantRoot := filepath.Join(workRoot, variant.Name)
		started := time.Now()
		application, appErr := newBenchmarkApplicationVariant(variantRoot, evaluationModelDir, lock, backendSQLite, "", variant)
		if appErr != nil {
			return fmt.Errorf("initialize %s benchmark application: %w", variant.Name, appErr)
		}
		startupMS := float64(time.Since(started).Nanoseconds()) / 1e6
		progressStarted := make(map[string]time.Time)
		quality, runErr := RunQualityTrackWithWarmupsProgress(ctx, application, dataset, *warmups, *repetitions, func(stage string, completed, total int) {
			if _, exists := progressStarted[stage]; !exists {
				progressStarted[stage] = time.Now()
			}
			if stage == "memory" && completed > 0 && completed%10 != 0 && completed != total {
				return
			}
			if stage == "recall" && completed > 0 && completed%5 != 0 && completed != total {
				return
			}
			elapsed := time.Since(progressStarted[stage]).Round(time.Second)
			eta := "unknown"
			if completed > 0 && total >= completed {
				rate := float64(completed) / time.Since(progressStarted[stage]).Seconds()
				if rate > 0 {
					eta = (time.Duration(float64(total-completed) / rate * float64(time.Second))).Round(time.Second).String()
				}
			}
			fmt.Fprintf(stdout, "Progress %s %d/%d elapsed=%s eta~%s\n", stage, completed, total, elapsed, eta)
		})
		memoryBytes, memorySource, memoryErr := readProcessMemory()
		closeErr = application.Close()
		if runErr != nil {
			return fmt.Errorf("run %s quality evaluation: %w", variant.Name, runErr)
		}
		if closeErr != nil {
			return fmt.Errorf("close %s benchmark application: %w", variant.Name, closeErr)
		}
		if quality.FailedQueries != 0 {
			for i := range quality.Results {
				result := &quality.Results[i]
				if result.Error != "" {
					return fmt.Errorf("quality query %q failed: %s", result.QueryID, result.Error)
				}
			}
			return fmt.Errorf("quality evaluation had %d failed queries", quality.FailedQueries)
		}
		report, buildErr := BuildEvaluationReport(dataset, manifest, lock, quality, collectEnvironment(backendSQLite, ""), startedAt, *warmups, *repetitions, commit, dirty)
		if buildErr != nil {
			return buildErr
		}
		report.Benchmark.Variant = variant.Name
		switch profileName {
		case profileSmoke:
			report.Benchmark.Variant += "-smoke"
			report.Dataset.Sample = datasetSample
		case profileMini:
			report.Benchmark.Variant += "-mini-diagnostic"
			report.Dataset.Sample = datasetSample
		}
		report.Run.Track = trackAll
		report.Performance = PerformanceTrack{
			Status: TrackAvailable, Backend: backendSQLite, Concurrency: 1,
			Cases: append([]LatencyCase{makeLatencyCase("application_startup", []float64{startupMS})}, encodingCases...),
		}
		if memoryErr != nil {
			report.Performance.Memory = &ProcessMemoryMeasurement{Status: TrackUnavailable, UnavailableReason: memoryErr.Error()}
		} else {
			report.Performance.Memory = &ProcessMemoryMeasurement{Status: TrackAvailable, Source: memorySource, ValueBytes: memoryBytes}
		}
		if variant.Name == evaluationVariantFull {
			fullQualityCopy := quality
			fullQuality = &fullQualityCopy
		} else {
			if fullQuality == nil {
				return fmt.Errorf("full-profile results are required before ablation %s", variant.Name)
			}
			comparison, compareErr := PairedBootstrap(*fullQuality, quality, evaluationVariantFull, "", 42, 10000)
			if compareErr != nil {
				return fmt.Errorf("compare %s with full profile: %w", variant.Name, compareErr)
			}
			report.Quality.Comparison = &comparison
		}
		if err := ValidateReport(report); err != nil {
			return fmt.Errorf("validate %s evaluation report: %w", variant.Name, err)
		}
		outputPath := filepath.Join(*outputDir, fmt.Sprintf("%s-%s-%s.json", dataset.Name, report.Benchmark.Variant, time.Now().UTC().Format("20060102T150405Z")))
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
		fmt.Fprintf(stdout, "Wrote %s conversation quality report to %s (queries=%d excluded=%d dirty=%t)\n", report.Benchmark.Variant, outputPath, len(dataset.Queries), dataset.ExcludedQueries, dirty)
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
