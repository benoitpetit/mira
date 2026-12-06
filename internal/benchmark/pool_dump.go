package benchmark

// Local-only pool instrumentation. Nothing written here is included in a
// benchmark report, and the trace flag never changes the recall algorithm.

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	poolDumpEnv      = "MIRA_BENCH_POOL_DUMP"
	poolDumpFilename = "pool-dump.jsonl"
)

// poolDumpRecord is one line of the local diagnostic dump. All ID lists use
// dataset (fixture) IDs, not MIRA UUIDs, so evidence and pool entries are
// directly comparable. A zero rank means "no evidence at this stage".
type poolDumpRecord struct {
	QueryID                string   `json:"query_id"`
	EvidenceIDs            []string `json:"evidence_ids"`
	DenseIDs               []string `json:"dense_ids"`
	LexicalIDs             []string `json:"lexical_ids"`
	FusedIDs               []string `json:"fused_ids"`
	ScoredIDs              []string `json:"scored_ids"`
	PrunedIDs              []string `json:"pruned_ids"`
	SelectedIDs            []string `json:"selected_ids"`
	FallbackUsed           bool     `json:"fallback_used"`
	EvidenceInDense        bool     `json:"evidence_in_dense"`
	EvidenceInLexical      bool     `json:"evidence_in_lexical"`
	EvidenceInFused        bool     `json:"evidence_in_fused"`
	EvidenceInScored       bool     `json:"evidence_in_scored"`
	EvidenceInPruned       bool     `json:"evidence_in_pruned"`
	EvidenceSelected       bool     `json:"evidence_selected"`
	FirstEvidenceRankFused int      `json:"first_evidence_rank_fused"`
	FirstEvidenceRankFinal int      `json:"first_evidence_rank_final"`
	OracleAt5              float64  `json:"oracle_at_5"`
	OracleAt10             float64  `json:"oracle_at_10"`
	OracleAt20             float64  `json:"oracle_at_20"`
}

// poolDumpSummary is the stdout aggregate printed only when the local dump is
// enabled. It answers whether a missing hit is a pool miss or a selection miss.
type poolDumpSummary struct {
	QueryCount         int
	PoolMissFused      int
	FusedNotScored     int
	PrunedEjected      int
	AllocatorEjected   int
	SelectedHit        int
	SkippedNoEvidence  int
	FinalRankHistogram map[string]int
	FusedRankHistogram map[string]int
}

var rankBuckets = []string{"1-5", "6-10", "11-20", ">20", "none"}

func emptyRankHistogram() map[string]int {
	histogram := make(map[string]int, len(rankBuckets))
	for _, bucket := range rankBuckets {
		histogram[bucket] = 0
	}
	return histogram
}

func rankBucket(rank int) string {
	switch {
	case rank <= 0:
		return "none"
	case rank <= 5:
		return "1-5"
	case rank <= 10:
		return "6-10"
	case rank <= 20:
		return "11-20"
	default:
		return ">20"
	}
}

func formatRankHistogram(histogram map[string]int) string {
	parts := make([]string, 0, len(rankBuckets))
	for _, bucket := range rankBuckets {
		parts = append(parts, fmt.Sprintf("%s=%d", bucket, histogram[bucket]))
	}
	return strings.Join(parts, " ")
}

func (s poolDumpSummary) String() string {
	return fmt.Sprintf("pool_miss_fused=%d ; fused_not_scored=%d ; pruned_ejected=%d ; allocator_ejected=%d ; selected_hit=%d ; first_evidence_rank histogram: %s ; first_evidence_rank_fused histogram: %s (queries=%d, no_evidence=%d)",
		s.PoolMissFused, s.FusedNotScored, s.PrunedEjected, s.AllocatorEjected, s.SelectedHit,
		formatRankHistogram(s.FinalRankHistogram), formatRankHistogram(s.FusedRankHistogram),
		s.QueryCount, s.SkippedNoEvidence)
}

// mapPoolIDs translates MIRA verbatim UUIDs into fixture IDs using the same
// map used for ranked results. Unknown IDs are preserved verbatim so a dump
// never hides an unexpected candidate.
func mapPoolIDs(ids []string, stableIDs map[string]string) []string {
	mapped := make([]string, 0, len(ids))
	for _, id := range ids {
		if fixtureID, ok := stableIDs[id]; ok {
			mapped = append(mapped, fixtureID)
			continue
		}
		mapped = append(mapped, id)
	}
	return mapped
}

func relevantEvidenceIDs(judgments []Judgment) []string {
	ids := make([]string, 0, len(judgments))
	seen := make(map[string]bool, len(judgments))
	for _, judgment := range judgments {
		if judgment.Grade < 1 || seen[judgment.MemoryID] {
			continue
		}
		seen[judgment.MemoryID] = true
		ids = append(ids, judgment.MemoryID)
	}
	return ids
}

func containsEvidence(ids []string, evidence map[string]bool) bool {
	for _, id := range ids {
		if evidence[id] {
			return true
		}
	}
	return false
}

func firstEvidenceRank(ids []string, evidence map[string]bool) int {
	for i, id := range ids {
		if evidence[id] {
			return i + 1
		}
	}
	return 0
}

func oracleRecallAt(pool []string, evidence map[string]bool, relevant, k int) float64 {
	if relevant == 0 {
		return 0
	}
	if k > len(pool) {
		k = len(pool)
	}
	hits := 0
	for _, id := range pool[:k] {
		if evidence[id] {
			hits++
		}
	}
	return float64(hits) / float64(relevant)
}

// buildPoolDumpRecord computes all derived fields from one query's judgments
// and already fixture-mapped pool lists.
func buildPoolDumpRecord(queryID string, judgments []Judgment, dense, lexical, fused, scored, pruned, selected []string, fallbackUsed bool) poolDumpRecord {
	evidenceIDs := relevantEvidenceIDs(judgments)
	evidence := make(map[string]bool, len(evidenceIDs))
	for _, id := range evidenceIDs {
		evidence[id] = true
	}
	return poolDumpRecord{
		QueryID:                queryID,
		EvidenceIDs:            evidenceIDs,
		DenseIDs:               dense,
		LexicalIDs:             lexical,
		FusedIDs:               fused,
		ScoredIDs:              scored,
		PrunedIDs:              pruned,
		SelectedIDs:            selected,
		FallbackUsed:           fallbackUsed,
		EvidenceInDense:        containsEvidence(dense, evidence),
		EvidenceInLexical:      containsEvidence(lexical, evidence),
		EvidenceInFused:        containsEvidence(fused, evidence),
		EvidenceInScored:       containsEvidence(scored, evidence),
		EvidenceInPruned:       containsEvidence(pruned, evidence),
		EvidenceSelected:       containsEvidence(selected, evidence),
		FirstEvidenceRankFused: firstEvidenceRank(fused, evidence),
		FirstEvidenceRankFinal: firstEvidenceRank(selected, evidence),
		OracleAt5:              oracleRecallAt(fused, evidence, len(evidenceIDs), 5),
		OracleAt10:             oracleRecallAt(fused, evidence, len(evidenceIDs), 10),
		OracleAt20:             oracleRecallAt(fused, evidence, len(evidenceIDs), 20),
	}
}

func summarizePoolDump(records []poolDumpRecord) poolDumpSummary {
	summary := poolDumpSummary{
		QueryCount:         len(records),
		FinalRankHistogram: emptyRankHistogram(),
		FusedRankHistogram: emptyRankHistogram(),
	}
	for i := range records {
		record := &records[i]
		if len(record.EvidenceIDs) == 0 {
			summary.SkippedNoEvidence++
			continue
		}
		switch {
		case !record.EvidenceInFused:
			summary.PoolMissFused++
		case !record.EvidenceInScored:
			// Dropped by exclusion/validity/kind filters or clustering, before
			// the confidence filter. Kept as a guard so the five headline
			// categories stay mutually exclusive on any dataset.
			summary.FusedNotScored++
		case !record.EvidenceInPruned:
			summary.PrunedEjected++
		case !record.EvidenceSelected:
			summary.AllocatorEjected++
		default:
			summary.SelectedHit++
		}
		summary.FinalRankHistogram[rankBucket(record.FirstEvidenceRankFinal)]++
		summary.FusedRankHistogram[rankBucket(record.FirstEvidenceRankFused)]++
	}
	return summary
}

type poolDumpCollector struct {
	file    *os.File
	writer  *bufio.Writer
	records []poolDumpRecord
	err     error
	closed  bool
}

func newPoolDumpCollectorFromEnv() (*poolDumpCollector, error) {
	dir := strings.TrimSpace(os.Getenv(poolDumpEnv))
	if dir == "" {
		return nil, nil
	}
	return newPoolDumpCollector(dir)
}

func newPoolDumpCollector(dir string) (*poolDumpCollector, error) {
	if dir == "" {
		return nil, fmt.Errorf("%s must be a local directory path", poolDumpEnv)
	}
	//nolint:gosec // G703: the user explicitly configures this local diagnostic output directory via environment.
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("create %s directory: %w", poolDumpEnv, err)
	}
	//nolint:gosec // G703: filename is a fixed constant under the explicitly configured local directory.
	file, err := os.OpenFile(filepath.Join(dir, poolDumpFilename), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open %s dump: %w", poolDumpEnv, err)
	}
	return &poolDumpCollector{file: file, writer: bufio.NewWriter(file)}, nil
}

func (c *poolDumpCollector) add(record poolDumpRecord) {
	if c == nil || c.err != nil {
		return
	}
	c.records = append(c.records, record)
	line, err := json.Marshal(record)
	if err != nil {
		c.err = fmt.Errorf("encode pool dump record: %w", err)
		return
	}
	if _, err := c.writer.Write(append(line, '\n')); err != nil {
		c.err = fmt.Errorf("write pool dump record: %w", err)
	}
}

func (c *poolDumpCollector) summary() poolDumpSummary {
	return summarizePoolDump(c.records)
}

func (c *poolDumpCollector) close() error {
	if c == nil || c.closed {
		return c.err
	}
	c.closed = true
	if err := c.writer.Flush(); err != nil && c.err == nil {
		c.err = fmt.Errorf("flush pool dump: %w", err)
	}
	if err := c.file.Close(); err != nil && c.err == nil {
		c.err = fmt.Errorf("close pool dump: %w", err)
	}
	return c.err
}

// validatePoolDumpOutsideReport keeps local diagnostics out of published
// report directories. It is called by both benchmark commands before any
// report path is created.
func validatePoolDumpOutsideReport(reportDir string) error {
	dir := strings.TrimSpace(os.Getenv(poolDumpEnv))
	if dir == "" {
		return nil
	}
	dump, err := filepath.Abs(dir)
	if err != nil {
		return fmt.Errorf("resolve %s: %w", poolDumpEnv, err)
	}
	report, err := filepath.Abs(reportDir)
	if err != nil {
		return fmt.Errorf("resolve report directory: %w", err)
	}
	dump, report = filepath.Clean(dump), filepath.Clean(report)
	if pathOverlaps(report, dump) || pathOverlaps(dump, report) {
		return fmt.Errorf("%s=%s must be outside the report directory %s", poolDumpEnv, dump, report)
	}
	return nil
}

func pathOverlaps(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}
