package benchmark

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMapPoolIDsUsesFixtureIDsAndKeepsUnknowns(t *testing.T) {
	stableIDs := map[string]string{
		"aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa": "locomo-1",
		"bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb": "locomo-2",
	}
	got := mapPoolIDs([]string{
		"aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa",
		"cccccccc-cccc-4ccc-8ccc-cccccccccccc",
		"bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",
	}, stableIDs)
	want := []string{"locomo-1", "cccccccc-cccc-4ccc-8ccc-cccccccccccc", "locomo-2"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("mapPoolIDs = %v, want %v", got, want)
	}
}

func TestPoolDumpRecordComputesEvidenceFlagsAndOracles(t *testing.T) {
	judgments := []Judgment{
		{QueryID: "q1", MemoryID: "e1", Grade: 1},
		{QueryID: "q1", MemoryID: "e2", Grade: 2},
		{QueryID: "q1", MemoryID: "noise", Grade: 0},
	}
	record := buildPoolDumpRecord("q1", judgments,
		[]string{"e1", "x"},
		[]string{"x", "e2"},
		[]string{"e1", "x", "x", "x", "x", "x", "e2"},
		[]string{"e1", "x", "x", "x", "x", "x", "e2"},
		[]string{"e1", "x", "x", "x", "x", "x", "e2"},
		[]string{"e1"},
		false,
	)
	if got, want := strings.Join(record.EvidenceIDs, ","), "e1,e2"; got != want {
		t.Fatalf("EvidenceIDs = %q, want %q", got, want)
	}
	if !record.EvidenceInDense || !record.EvidenceInLexical || !record.EvidenceInFused || !record.EvidenceInScored || !record.EvidenceInPruned || !record.EvidenceSelected {
		t.Fatalf("expected every evidence flag to be true, got %+v", record)
	}
	if record.FallbackUsed {
		t.Error("FallbackUsed = true on the normal path")
	}
	if record.FirstEvidenceRankFused != 1 || record.FirstEvidenceRankFinal != 1 {
		t.Fatalf("ranks fused/final = %d/%d, want 1/1", record.FirstEvidenceRankFused, record.FirstEvidenceRankFinal)
	}
	if record.OracleAt5 != 0.5 || record.OracleAt10 != 1 || record.OracleAt20 != 1 {
		t.Fatalf("oracle@5/10/20 = %v/%v/%v, want 0.5/1/1", record.OracleAt5, record.OracleAt10, record.OracleAt20)
	}
}

func TestSummarizePoolDumpSeparatesPruningFromAllocatorMisses(t *testing.T) {
	records := []poolDumpRecord{
		// no_evidence: no relevant judgment at all.
		{QueryID: "q1"},
		// pool_miss_fused: absent from the fused pool.
		{QueryID: "q2", EvidenceIDs: []string{"e1"}},
		// fused_not_scored: in the fused pool but dropped before scoring.
		{QueryID: "q3", EvidenceIDs: []string{"e2"}, EvidenceInFused: true},
		// pruned_ejected: scored but dropped by the confidence/IQR filter.
		{QueryID: "q4", EvidenceIDs: []string{"e3"}, EvidenceInFused: true, EvidenceInScored: true, FirstEvidenceRankFused: 3},
		// allocator_ejected: survived pruning but was not selected.
		{QueryID: "q5", EvidenceIDs: []string{"e4"}, EvidenceInFused: true, EvidenceInScored: true, EvidenceInPruned: true, FirstEvidenceRankFused: 5},
		// selected_hit: selected, with a final rank in the 11-20 bucket.
		{QueryID: "q6", EvidenceIDs: []string{"e5"}, EvidenceInFused: true, EvidenceInScored: true, EvidenceInPruned: true, EvidenceSelected: true, FirstEvidenceRankFused: 7, FirstEvidenceRankFinal: 13},
		{QueryID: "q7", EvidenceIDs: []string{"e6"}, EvidenceInFused: true, EvidenceInScored: true, EvidenceInPruned: true, EvidenceSelected: true, FirstEvidenceRankFused: 4, FirstEvidenceRankFinal: 4},
	}
	summary := summarizePoolDump(records)
	if summary.SkippedNoEvidence != 1 || summary.PoolMissFused != 1 || summary.FusedNotScored != 1 ||
		summary.PrunedEjected != 1 || summary.AllocatorEjected != 1 || summary.SelectedHit != 2 {
		t.Fatalf("mutually exclusive categories are wrong: %+v", summary)
	}
	if total := summary.SkippedNoEvidence + summary.PoolMissFused + summary.FusedNotScored + summary.PrunedEjected + summary.AllocatorEjected + summary.SelectedHit; total != len(records) {
		t.Fatalf("category total = %d, want %d (must partition all queries)", total, len(records))
	}
	checks := []struct {
		hist map[string]int
		key  string
		want int
	}{
		{summary.FinalRankHistogram, "1-5", 1},
		{summary.FinalRankHistogram, "11-20", 1},
		{summary.FinalRankHistogram, "none", 4},
		{summary.FusedRankHistogram, "1-5", 3},
		{summary.FusedRankHistogram, "6-10", 1},
		{summary.FusedRankHistogram, "none", 2},
	}
	for _, check := range checks {
		if got := check.hist[check.key]; got != check.want {
			t.Errorf("histogram[%q] = %d, want %d (hist=%v)", check.key, got, check.want, check.hist)
		}
	}
	text := summary.String()
	for _, fragment := range []string{
		"pool_miss_fused=1", "fused_not_scored=1", "pruned_ejected=1",
		"allocator_ejected=1", "selected_hit=2", "first_evidence_rank histogram",
		"11-20=1", "none=4", "no_evidence=1",
	} {
		if !strings.Contains(text, fragment) {
			t.Errorf("summary text %q missing %q", text, fragment)
		}
	}
	if strings.Contains(text, "pool_hit_not_selected") {
		t.Errorf("summary text still contains the coarse counter: %q", text)
	}
}

func TestPoolDumpCollectorWritesOneJSONLinePerQuery(t *testing.T) {
	dir := t.TempDir()
	collector, err := newPoolDumpCollector(dir)
	if err != nil {
		t.Fatalf("newPoolDumpCollector: %v", err)
	}
	for _, record := range []poolDumpRecord{
		{QueryID: "q1", EvidenceIDs: []string{"e1"}, EvidenceInFused: true, EvidenceSelected: true, FirstEvidenceRankFused: 1, FirstEvidenceRankFinal: 1, OracleAt5: 1},
		{QueryID: "q2", EvidenceIDs: []string{"e2"}, FirstEvidenceRankFused: 0, FirstEvidenceRankFinal: 0, FallbackUsed: true},
	} {
		collector.add(record)
	}
	if err := collector.close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	file, err := os.Open(filepath.Join(dir, "pool-dump.jsonl"))
	if err != nil {
		t.Fatalf("open dump: %v", err)
	}
	defer file.Close()
	var lines []poolDumpRecord
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		var record poolDumpRecord
		if err := json.Unmarshal(scanner.Bytes(), &record); err != nil {
			t.Fatalf("decode dump line: %v", err)
		}
		lines = append(lines, record)
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan dump: %v", err)
	}
	if len(lines) != 2 || lines[0].QueryID != "q1" || lines[1].QueryID != "q2" {
		t.Fatalf("dump records = %+v, want q1 and q2", lines)
	}
	if !lines[0].EvidenceSelected || lines[1].EvidenceInFused || !lines[1].FallbackUsed {
		t.Fatalf("dump flags were not persisted: %+v", lines)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "pool-dump.jsonl"))
	if err != nil {
		t.Fatalf("read dump: %v", err)
	}
	if !strings.Contains(string(raw), "\"pruned_ids\"") || !strings.Contains(string(raw), "\"fallback_used\"") {
		t.Fatalf("dump is missing pruned_ids or fallback_used: %s", raw)
	}
}

func TestValidatePoolDumpOutsideReportDirectory(t *testing.T) {
	reportDir := t.TempDir()
	dumpDir := filepath.Join(t.TempDir(), "pool-dump")
	t.Setenv("MIRA_BENCH_POOL_DUMP", dumpDir)
	if err := validatePoolDumpOutsideReport(reportDir); err != nil {
		t.Fatalf("sibling dump directory rejected: %v", err)
	}
	t.Setenv("MIRA_BENCH_POOL_DUMP", filepath.Join(reportDir, "pool-dump"))
	if err := validatePoolDumpOutsideReport(reportDir); err == nil {
		t.Fatal("dump directory inside the report directory was accepted")
	}
	t.Setenv("MIRA_BENCH_POOL_DUMP", reportDir)
	if err := validatePoolDumpOutsideReport(reportDir); err == nil {
		t.Fatal("dump directory equal to the report directory was accepted")
	}
	t.Setenv("MIRA_BENCH_POOL_DUMP", "")
	if err := validatePoolDumpOutsideReport(reportDir); err != nil {
		t.Fatalf("disabled dump rejected: %v", err)
	}
}
