package benchmark

import (
	"flag"
	"fmt"
	"io"
	"os"
)

func compareEvaluationCommand(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("compare", flag.ContinueOnError)
	fs.SetOutput(stderr)
	baselinePath := fs.String("baseline", "", "full-profile baseline report JSON")
	candidatePath := fs.String("candidate", "", "full-profile candidate report JSON")
	outputPath := fs.String("out", "", "new report path for the paired comparison")
	seed := fs.Int64("seed", 42, "deterministic paired-bootstrap seed")
	resamples := fs.Int("resamples", 10000, "paired-bootstrap resamples")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *baselinePath == "" || *candidatePath == "" || *outputPath == "" {
		return fmt.Errorf("--baseline, --candidate, and --out are required")
	}
	if *resamples < 1 {
		return fmt.Errorf("--resamples must be positive")
	}
	baseline, err := readEvaluationReport(*baselinePath)
	if err != nil {
		return fmt.Errorf("read baseline report: %w", err)
	}
	candidate, err := readEvaluationReport(*candidatePath)
	if err != nil {
		return fmt.Errorf("read candidate report: %w", err)
	}
	compared, err := CompareEvaluationReports(baseline, candidate, *seed, *resamples)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(*outputPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("create comparison report: %w", err)
	}
	writeErr := WriteReport(file, compared)
	closeErr := file.Close()
	if writeErr != nil {
		_ = os.Remove(*outputPath)
		return writeErr
	}
	if closeErr != nil {
		_ = os.Remove(*outputPath)
		return closeErr
	}
	fmt.Fprintf(stdout, "Wrote paired model comparison report to %s (queries=%d resamples=%d seed=%d)\n", *outputPath, compared.Quality.Comparison.QueryCount, *resamples, *seed)
	return nil
}

func readEvaluationReport(path string) (Report, error) {
	file, err := os.Open(path)
	if err != nil {
		return Report{}, err
	}
	report, readErr := LoadReport(file)
	closeErr := file.Close()
	if readErr != nil {
		return Report{}, readErr
	}
	if closeErr != nil {
		return Report{}, closeErr
	}
	return report, nil
}
