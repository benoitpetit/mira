package benchmark

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"regexp"
	"sort"
	"strings"
	"time"
)

const ReportSchemaVersion = "1"
const syntheticV1SHA256 = "2202fb02f9154531a811e227773bba5df328b7203700adbb9d7688f795c2d396"

const (
	TrackAvailable   = "available"
	TrackUnavailable = "unavailable"
)

type Report struct {
	SchemaVersion string             `json:"schema_version"`
	Benchmark     BenchmarkIdentity  `json:"benchmark"`
	Run           RunIdentity        `json:"run"`
	Source        SourceIdentity     `json:"source"`
	Dataset       DatasetIdentity    `json:"dataset"`
	Environment   RuntimeEnvironment `json:"environment"`
	Model         ModelIdentity      `json:"model"`
	Protocol      Protocol           `json:"protocol"`
	Quality       QualityTrack       `json:"quality"`
	NeedUtility   NeedUtilityTrack   `json:"need_utility"`
	Performance   PerformanceTrack   `json:"performance"`
}

type BenchmarkIdentity struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Variant string `json:"variant,omitempty"`
}
type RunIdentity struct {
	ID           string    `json:"id"`
	StartedAtUTC time.Time `json:"started_at_utc"`
	Track        string    `json:"track"`
}
type SourceIdentity struct {
	Commit       string `json:"commit"`
	Dirty        bool   `json:"dirty"`
	BinarySHA256 string `json:"binary_sha256,omitempty"`
}
type DatasetIdentity struct {
	Name            string         `json:"name"`
	Version         string         `json:"version"`
	SHA256          string         `json:"sha256"`
	SourceURL       string         `json:"source_url,omitempty"`
	SourceRevision  string         `json:"source_revision,omitempty"`
	SourceLicense   string         `json:"source_license,omitempty"`
	FileSHA256      string         `json:"file_sha256,omitempty"`
	Seed            int64          `json:"seed"`
	MemoryCount     int            `json:"memory_count"`
	QueryCount      int            `json:"query_count"`
	JudgmentCount   int            `json:"judgment_count"`
	ExcludedQueries int            `json:"excluded_queries,omitempty"`
	Sample          *DatasetSample `json:"sample,omitempty"`
}

type DatasetSample struct {
	Method                string `json:"method"`
	Seed                  int64  `json:"seed"`
	PopulationQueryCount  int    `json:"population_query_count"`
	SelectedQueryCount    int    `json:"selected_query_count"`
	PopulationMemoryCount int    `json:"population_memory_count,omitempty"`
	EvidenceMemoryCount   int    `json:"evidence_memory_count,omitempty"`
	DistractorMemoryCount int    `json:"distractor_memory_count"`
	DistractorsPerQuery   int    `json:"distractors_per_query"`
}
type RuntimeEnvironment struct {
	MiraVersion     string   `json:"mira_version"`
	GoVersion       string   `json:"go_version"`
	OS              string   `json:"os"`
	Arch            string   `json:"arch"`
	Host            string   `json:"host"`
	CPUModel        string   `json:"cpu_model"`
	LogicalCPUs     int      `json:"logical_cpus"`
	GOMAXPROCS      int      `json:"gomaxprocs"`
	BuildTags       []string `json:"build_tags,omitempty"`
	StorageBackend  string   `json:"storage_backend"`
	DatabaseVersion string   `json:"database_version"`
}
type ModelIdentity struct {
	Name      string `json:"name"`
	Dimension int    `json:"dimension,omitempty"`
	Revision  string `json:"revision"`
	SHA256    string `json:"sha256"`
}
type Protocol struct {
	Warmups       int  `json:"warmups"`
	Repetitions   int  `json:"repetitions"`
	Concurrency   int  `json:"concurrency"`
	SetupExcluded bool `json:"setup_excluded"`
}
type QualityTrack struct {
	Status            string                    `json:"status"`
	UnavailableReason string                    `json:"unavailable_reason,omitempty"`
	QueryCount        int                       `json:"query_count"`
	FailedQueries     int                       `json:"failed_queries"`
	Metrics           QualityMetrics            `json:"metrics"`
	MetricsByLanguage map[string]QualityMetrics `json:"metrics_by_language,omitempty"`
	Results           []QueryResult             `json:"results,omitempty"`
	Comparison        *PairedComparison         `json:"comparison,omitempty"`
}

// PairedComparison summarizes candidate-minus-reference query metrics without
// copying any source text into the report.
type PairedComparison struct {
	ReferenceVariant string                                  `json:"reference_variant"`
	ReferenceModel   string                                  `json:"reference_model,omitempty"`
	QueryCount       int                                     `json:"query_count"`
	Seed             int64                                   `json:"seed"`
	Resamples        int                                     `json:"resamples"`
	Overall          map[string]BootstrapInterval            `json:"overall"`
	ByLanguage       map[string]map[string]BootstrapInterval `json:"by_language"`
}

type BootstrapInterval struct {
	QueryCount     int     `json:"query_count"`
	MeanDifference float64 `json:"mean_difference"`
	Lower95        float64 `json:"lower_95"`
	Upper95        float64 `json:"upper_95"`
}
type QueryResult struct {
	QueryID             string         `json:"query_id"`
	Language            string         `json:"language,omitempty"`
	RankedIDs           []string       `json:"ranked_ids"`
	Metrics             QualityMetrics `json:"metrics"`
	SelectedMemoryCount int            `json:"selected_memory_count,omitempty"`
	EstimatedTokens     int            `json:"estimated_tokens,omitempty"`
	LatencySamplesMS    []float64      `json:"latency_samples_ms,omitempty"`
	Error               string         `json:"error,omitempty"`
}
type PerformanceTrack struct {
	Status            string                    `json:"status"`
	UnavailableReason string                    `json:"unavailable_reason,omitempty"`
	Backend           string                    `json:"backend"`
	Concurrency       int                       `json:"concurrency"`
	Cases             []LatencyCase             `json:"cases,omitempty"`
	Memory            *ProcessMemoryMeasurement `json:"memory,omitempty"`
}

type ProcessMemoryMeasurement struct {
	Status            string `json:"status"`
	UnavailableReason string `json:"unavailable_reason,omitempty"`
	Source            string `json:"source,omitempty"`
	ValueBytes        uint64 `json:"value_bytes,omitempty"`
}
type LatencyCase struct {
	Name              string         `json:"name"`
	Status            string         `json:"status"`
	UnavailableReason string         `json:"unavailable_reason,omitempty"`
	Unit              string         `json:"unit"`
	Repetitions       int            `json:"repetitions"`
	Samples           []float64      `json:"samples"`
	Summary           LatencySummary `json:"summary"`
}
type LatencySummary struct {
	P50    float64 `json:"p50"`
	P95    float64 `json:"p95"`
	P99    float64 `json:"p99"`
	Median float64 `json:"median"`
	Spread float64 `json:"spread"`
}

var commitPattern = regexp.MustCompile(`^[a-fA-F0-9]{40}$`)

func ValidateReport(r Report) error {
	if r.SchemaVersion != ReportSchemaVersion {
		return fmt.Errorf("schema_version must be %q", ReportSchemaVersion)
	}
	if strings.TrimSpace(r.Benchmark.Name) == "" || strings.TrimSpace(r.Benchmark.Version) == "" {
		return fmt.Errorf("benchmark name and version are required")
	}
	if strings.TrimSpace(r.Run.ID) == "" || r.Run.StartedAtUTC.IsZero() {
		return fmt.Errorf("run id and started_at_utc are required")
	}
	if r.Run.Track != trackAll && r.Run.Track != trackQuality && r.Run.Track != trackPerformance {
		return fmt.Errorf("run.track must be all, quality, or performance")
	}
	if !commitPattern.MatchString(r.Source.Commit) {
		return fmt.Errorf("source.commit must be a 40-character git SHA")
	}
	if r.Source.BinarySHA256 != "" && !isSHA256(r.Source.BinarySHA256) {
		return fmt.Errorf("source.binary_sha256 must be a SHA-256 checksum")
	}
	if strings.TrimSpace(r.Dataset.Name) == "" || strings.TrimSpace(r.Dataset.Version) == "" || !isSHA256(r.Dataset.SHA256) {
		return fmt.Errorf("dataset name, version, and sha256 are required")
	}
	if r.Dataset.FileSHA256 != "" && !isSHA256(r.Dataset.FileSHA256) {
		return fmt.Errorf("dataset file_sha256 must be a SHA-256 checksum")
	}
	if r.Dataset.ExcludedQueries < 0 {
		return fmt.Errorf("dataset excluded_queries cannot be negative")
	}
	if sample := r.Dataset.Sample; sample != nil {
		if strings.TrimSpace(sample.Method) == "" || sample.Seed < 0 || sample.PopulationQueryCount < 1 || sample.SelectedQueryCount < 1 || sample.SelectedQueryCount > sample.PopulationQueryCount {
			return fmt.Errorf("dataset sample metadata is invalid")
		}
		if sample.SelectedQueryCount != r.Dataset.QueryCount {
			return fmt.Errorf("dataset sample selected query count must match dataset query_count")
		}
		if sample.PopulationMemoryCount < 0 || sample.EvidenceMemoryCount < 0 || sample.DistractorMemoryCount < 0 || sample.DistractorsPerQuery < 0 {
			return fmt.Errorf("dataset sample memory counts cannot be negative")
		}
		if sample.Method == miniDiagnosticSampleMethod {
			tooManyDistractors := false
			maxInt := int(^uint(0) >> 1)
			if sample.DistractorsPerQuery > 0 && sample.SelectedQueryCount <= maxInt/sample.DistractorsPerQuery {
				tooManyDistractors = sample.DistractorMemoryCount > sample.SelectedQueryCount*sample.DistractorsPerQuery
			} else if sample.DistractorsPerQuery == 0 {
				tooManyDistractors = sample.DistractorMemoryCount > 0
			}
			memoryCountsMismatch := r.Dataset.MemoryCount < 1 ||
				sample.EvidenceMemoryCount > r.Dataset.MemoryCount ||
				sample.DistractorMemoryCount != r.Dataset.MemoryCount-sample.EvidenceMemoryCount
			if sample.PopulationMemoryCount < r.Dataset.MemoryCount || sample.EvidenceMemoryCount < 1 || memoryCountsMismatch || tooManyDistractors {
				return fmt.Errorf("mini diagnostic sample memory counts are inconsistent")
			}
		}
	}
	if r.Dataset.SourceURL != "" && (strings.TrimSpace(r.Dataset.SourceRevision) == "" || strings.TrimSpace(r.Dataset.SourceLicense) == "") {
		return fmt.Errorf("dataset source URL requires revision and license provenance")
	}
	if r.Dataset.MemoryCount < 1 || r.Dataset.QueryCount < 1 || r.Dataset.JudgmentCount < 1 {
		return fmt.Errorf("dataset counts must be positive")
	}
	if strings.TrimSpace(r.Environment.MiraVersion) == "" || strings.TrimSpace(r.Environment.GoVersion) == "" || strings.TrimSpace(r.Environment.OS) == "" || strings.TrimSpace(r.Environment.Arch) == "" {
		return fmt.Errorf("runtime version and platform provenance are required")
	}
	if r.Environment.LogicalCPUs < 1 || r.Environment.GOMAXPROCS < 1 {
		return fmt.Errorf("logical_cpus and gomaxprocs must be positive")
	}
	if r.Protocol.Warmups < 0 || r.Protocol.Repetitions < 0 || r.Protocol.Concurrency < 1 {
		return fmt.Errorf("protocol warmups/repetitions must be non-negative and concurrency positive")
	}
	if err := validateQualityTrack(r.Quality); err != nil {
		return fmt.Errorf("quality: %w", err)
	}
	if err := validateNeedUtilityTrack(r.NeedUtility); err != nil {
		return fmt.Errorf("need_utility: %w", err)
	}
	if err := validatePerformanceTrack(r.Performance); err != nil {
		return fmt.Errorf("performance: %w", err)
	}
	return nil
}

func validateNeedUtilityTrack(track NeedUtilityTrack) error {
	if track.Status == "" && track.ScenarioCount == 0 && track.UnavailableReason == "" &&
		track.NeedTypeAccuracy == 0 && track.MultiHopCompleteness == 0 &&
		track.ContradictionVisibility == 0 && track.CostPerUsefulHit == 0 &&
		len(track.RenderedModeCounts) == 0 && track.Repetitions == 0 &&
		track.UsefulHits == 0 && track.Baseline == nil {
		return nil // legacy v1 report without the optional need-utility extension
	}
	if track.Status != TrackAvailable && track.Status != TrackUnavailable {
		return fmt.Errorf("status must be available or unavailable")
	}
	if track.Status == TrackUnavailable {
		if strings.TrimSpace(track.UnavailableReason) == "" || track.ScenarioCount != 0 ||
			track.Baseline != nil || track.Repetitions != 0 || track.UsefulHits != 0 {
			return fmt.Errorf("unavailable track requires a reason and no scenarios")
		}
		return nil
	}
	if strings.TrimSpace(track.UnavailableReason) != "" || track.ScenarioCount < 1 || track.Repetitions < 0 || track.UsefulHits < 0 {
		return fmt.Errorf("available track requires scenarios and no unavailable reason")
	}
	for name, value := range map[string]float64{
		"need_type_accuracy":       track.NeedTypeAccuracy,
		"multi_hop_completeness":   track.MultiHopCompleteness,
		"contradiction_visibility": track.ContradictionVisibility,
	} {
		if math.IsNaN(value) || math.IsInf(value, 0) || value < 0 || value > 1 {
			return fmt.Errorf("%s must be between 0 and 1", name)
		}
	}
	if math.IsNaN(track.CostPerUsefulHit) || math.IsInf(track.CostPerUsefulHit, 0) || track.CostPerUsefulHit < 0 {
		return fmt.Errorf("cost_per_useful_hit must be non-negative")
	}
	if track.Baseline != nil {
		for name, value := range map[string]float64{
			"baseline.need_type_accuracy":       track.Baseline.NeedTypeAccuracy,
			"baseline.multi_hop_completeness":   track.Baseline.MultiHopCompleteness,
			"baseline.contradiction_visibility": track.Baseline.ContradictionVisibility,
		} {
			if math.IsNaN(value) || math.IsInf(value, 0) || value < 0 || value > 1 {
				return fmt.Errorf("%s must be between 0 and 1", name)
			}
		}
		if track.Baseline.UsefulHits < 0 || math.IsNaN(track.Baseline.CostPerUsefulHit) ||
			math.IsInf(track.Baseline.CostPerUsefulHit, 0) || track.Baseline.CostPerUsefulHit < 0 {
			return fmt.Errorf("baseline useful-hit metrics are invalid")
		}
	}
	for mode, count := range track.RenderedModeCounts {
		if strings.TrimSpace(mode) == "" || count < 0 {
			return fmt.Errorf("rendered mode counts are invalid")
		}
	}
	return nil
}

func ValidateOfficialRun(r Report) error {
	if err := ValidateReport(r); err != nil {
		return err
	}
	if r.Dataset.Sample != nil {
		return fmt.Errorf("official run cannot use a sampled dataset")
	}
	if r.Source.Dirty {
		return fmt.Errorf("official run requires a clean source tree")
	}
	if r.Dataset.Name != "mira-synthetic" || r.Dataset.Version != datasetVersionV1 || r.Dataset.SHA256 != syntheticV1SHA256 {
		return fmt.Errorf("official run dataset identity does not match checked-in synthetic-v1 fixture")
	}
	if r.Environment.Host == "" || r.Environment.CPUModel == "" {
		return fmt.Errorf("official run requires host and CPU model identity")
	}
	if r.Environment.StorageBackend == "" || r.Environment.DatabaseVersion == "" {
		return fmt.Errorf("official run requires storage backend and database version")
	}
	if r.Model.Name != "sentence-transformers/all-MiniLM-L6-v2" || !commitPattern.MatchString(r.Model.Revision) || !isSHA256(r.Model.SHA256) {
		return fmt.Errorf("official run requires pinned model revision and artifact checksum")
	}
	if r.Quality.Status != TrackAvailable {
		return fmt.Errorf("official run requires available quality track")
	}
	if r.Quality.FailedQueries != 0 || r.Quality.QueryCount != r.Dataset.QueryCount || len(r.Quality.Results) != r.Dataset.QueryCount {
		return fmt.Errorf("official run requires complete successful quality query coverage")
	}
	if r.Performance.Status == TrackAvailable {
		if len(r.Performance.Cases) == 0 {
			return fmt.Errorf("official performance track requires measured cases")
		}
		for i := range r.Performance.Cases {
			c := &r.Performance.Cases[i]
			if c.Status == TrackUnavailable {
				continue
			}
			if strings.Contains(c.Name, "_fixture_setup_") {
				if c.Repetitions != 1 || len(c.Samples) != 1 {
					return fmt.Errorf("official setup case %q requires exactly one sample because setup is excluded from repeated latency measurements", c.Name)
				}
				continue
			}
			if c.Repetitions < 5 || len(c.Samples) < 5 {
				return fmt.Errorf("official case %q requires at least five measured repetitions", c.Name)
			}
		}
	}
	return nil
}

func WriteReport(w io.Writer, r Report) error {
	if err := ValidateReport(r); err != nil {
		return err
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(r)
}

func LoadReport(rd io.Reader) (Report, error) {
	var r Report
	dec := json.NewDecoder(rd)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil {
		return Report{}, err
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return Report{}, fmt.Errorf("trailing report data")
	}
	return r, nil
}

func validateQualityTrack(t QualityTrack) error {
	if err := validateStatus(t.Status, t.UnavailableReason); err != nil {
		return err
	}
	if t.Status == TrackUnavailable {
		if len(t.Results) > 0 || t.Comparison != nil {
			return fmt.Errorf("unavailable track must not contain results")
		}
		return nil
	}
	if t.QueryCount < 1 || t.FailedQueries < 0 || t.FailedQueries > t.QueryCount {
		return fmt.Errorf("query_count/failed_queries are invalid")
	}
	if len(t.Results) != t.QueryCount {
		return fmt.Errorf("results count %d does not match query_count %d", len(t.Results), t.QueryCount)
	}
	if err := validateMetrics(t.Metrics); err != nil {
		return err
	}
	for language, metrics := range t.MetricsByLanguage {
		if strings.TrimSpace(language) == "" {
			return fmt.Errorf("language metric key cannot be empty")
		}
		if err := validateMetrics(metrics); err != nil {
			return fmt.Errorf("language %s: %w", language, err)
		}
	}
	seen := map[string]bool{}
	for i := range t.Results {
		result := &t.Results[i]
		if result.QueryID == "" || seen[result.QueryID] {
			return fmt.Errorf("query result IDs must be non-empty and unique")
		}
		seen[result.QueryID] = true
		if result.Error == "" {
			if err := validateMetrics(result.Metrics); err != nil {
				return fmt.Errorf("query %s: %w", result.QueryID, err)
			}
		}
		for _, sample := range result.LatencySamplesMS {
			if !finite(sample) || sample < 0 {
				return fmt.Errorf("query %s has invalid latency sample", result.QueryID)
			}
		}
	}
	if t.Comparison != nil {
		if err := validatePairedComparison(*t.Comparison, t); err != nil {
			return fmt.Errorf("comparison: %w", err)
		}
	}
	return nil
}

func validatePairedComparison(comparison PairedComparison, track QualityTrack) error {
	if strings.TrimSpace(comparison.ReferenceVariant) == "" || comparison.QueryCount != track.QueryCount || comparison.Resamples < 1 {
		return fmt.Errorf("reference variant, matching query count, and positive resample count are required")
	}
	if err := validateBootstrapIntervals(comparison.Overall, comparison.QueryCount); err != nil {
		return fmt.Errorf("overall intervals: %w", err)
	}
	if len(comparison.ByLanguage) != len(track.MetricsByLanguage) {
		return fmt.Errorf("language intervals do not cover the quality results")
	}
	for language, metrics := range comparison.ByLanguage {
		queryCount := 0
		for i := range track.Results {
			result := &track.Results[i]
			if result.Language == language && result.Error == "" {
				queryCount++
			}
		}
		if queryCount == 0 {
			return fmt.Errorf("language %q has no paired query results", language)
		}
		if err := validateBootstrapIntervals(metrics, queryCount); err != nil {
			return fmt.Errorf("language %q intervals: %w", language, err)
		}
	}
	return nil
}

func validateBootstrapIntervals(intervals map[string]BootstrapInterval, queryCount int) error {
	if len(intervals) != len(bootstrapMetricNames) {
		return fmt.Errorf("all five ranking metrics are required")
	}
	for _, name := range bootstrapMetricNames {
		interval, exists := intervals[name]
		if !exists || interval.QueryCount != queryCount || !finite(interval.MeanDifference) || !finite(interval.Lower95) || !finite(interval.Upper95) || interval.MeanDifference < -1 || interval.MeanDifference > 1 || interval.Lower95 < -1 || interval.Upper95 > 1 || interval.Lower95 > interval.Upper95 {
			return fmt.Errorf("invalid interval for %s", name)
		}
	}
	return nil
}

func validatePerformanceTrack(t PerformanceTrack) error {
	if err := validateStatus(t.Status, t.UnavailableReason); err != nil {
		return err
	}
	if t.Status == TrackUnavailable {
		if len(t.Cases) > 0 || t.Memory != nil {
			return fmt.Errorf("unavailable track must not contain cases")
		}
		return nil
	}
	if strings.TrimSpace(t.Backend) == "" || t.Concurrency < 1 {
		return fmt.Errorf("available track requires backend and positive concurrency")
	}
	if len(t.Cases) == 0 {
		return fmt.Errorf("available track requires at least one case")
	}
	if t.Memory != nil {
		if err := validateStatus(t.Memory.Status, t.Memory.UnavailableReason); err != nil {
			return fmt.Errorf("memory: %w", err)
		}
		if t.Memory.Status == TrackAvailable && (t.Memory.Source == "" || t.Memory.ValueBytes == 0 || t.Memory.UnavailableReason != "") {
			return fmt.Errorf("available process memory requires a source and positive byte count")
		}
		if t.Memory.Status == TrackUnavailable && (t.Memory.Source != "" || t.Memory.ValueBytes != 0) {
			return fmt.Errorf("unavailable process memory cannot contain a value")
		}
	}
	seen := map[string]bool{}
	for i := range t.Cases {
		c := &t.Cases[i]
		if c.Name == "" || seen[c.Name] {
			return fmt.Errorf("case names must be non-empty and unique")
		}
		seen[c.Name] = true
		if c.Status != TrackAvailable && c.Status != TrackUnavailable {
			return fmt.Errorf("case %s status must be available or unavailable", c.Name)
		}
		if c.Status == TrackUnavailable {
			if strings.TrimSpace(c.UnavailableReason) == "" || c.Repetitions != 0 || len(c.Samples) != 0 {
				return fmt.Errorf("unavailable case %s requires a reason and no samples", c.Name)
			}
			continue
		}
		if c.UnavailableReason != "" || c.Unit != "ms" || c.Repetitions < 1 || len(c.Samples) != c.Repetitions {
			return fmt.Errorf("case %s repetitions, samples, or unit are invalid", c.Name)
		}
		for _, sample := range c.Samples {
			if !finite(sample) || sample < 0 {
				return fmt.Errorf("case %s has invalid sample", c.Name)
			}
		}
		want := summarizeLatency(c.Samples)
		if !sameFloat(c.Summary.P50, want.P50) || !sameFloat(c.Summary.P95, want.P95) || !sameFloat(c.Summary.P99, want.P99) || !sameFloat(c.Summary.Median, want.Median) || !sameFloat(c.Summary.Spread, want.Spread) {
			return fmt.Errorf("case %s summary does not match samples", c.Name)
		}
	}
	return nil
}

func validateStatus(status, reason string) error {
	if status != TrackAvailable && status != TrackUnavailable {
		return fmt.Errorf("status must be available or unavailable")
	}
	if status == TrackUnavailable && strings.TrimSpace(reason) == "" {
		return fmt.Errorf("unavailable track requires a reason")
	}
	if status == TrackAvailable && reason != "" {
		return fmt.Errorf("available track cannot have unavailable_reason")
	}
	return nil
}

func validateMetrics(m QualityMetrics) error {
	for label, value := range map[string]float64{"recall_at_5": m.RecallAt5, "recall_at_10": m.RecallAt10, "recall_at_20": m.RecallAt20, "mrr": m.MRR, "ndcg_at_10": m.NDCGAt10} {
		if !finite(value) || value < 0 || value > 1 {
			return fmt.Errorf("%s must be finite and between 0 and 1", label)
		}
	}
	return nil
}

func summarizeLatency(samples []float64) LatencySummary {
	if len(samples) == 0 {
		return LatencySummary{}
	}
	ordered := append([]float64(nil), samples...)
	sort.Float64s(ordered)
	mean := func(p float64) float64 {
		if len(ordered) == 1 {
			return ordered[0]
		}
		index := p * float64(len(ordered)-1)
		lo := int(math.Floor(index))
		hi := int(math.Ceil(index))
		if lo == hi {
			return ordered[lo]
		}
		return ordered[lo] + (ordered[hi]-ordered[lo])*(index-float64(lo))
	}
	return LatencySummary{P50: mean(.5), P95: mean(.95), P99: mean(.99), Median: mean(.5), Spread: ordered[len(ordered)-1] - ordered[0]}
}

func sameFloat(a, b float64) bool { return finite(a) && math.Abs(a-b) < 1e-9 }
func finite(v float64) bool       { return !math.IsNaN(v) && !math.IsInf(v, 0) }
func isSHA256(s string) bool      { return regexp.MustCompile(`^[a-fA-F0-9]{64}$`).MatchString(s) }
