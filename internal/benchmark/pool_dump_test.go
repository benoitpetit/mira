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
		[]string{"e1"},
	)
	if got, want := strings.Join(record.EvidenceIDs, ","), "e1,e2"; got != want {
		t.Fatalf("EvidenceIDs = %q, want %q", got, want)
	}
	if !record.EvidenceInDense || !record.EvidenceInLexical || !record.EvidenceInFused || !record.EvidenceInScored || !record.EvidenceSelected {
		t.Fatalf("expected every evidence flag to be true, got %+v", record)
	}
	if record.FirstEvidenceRankFused != 1 || record.FirstEvidenceRankFinal != 1 {
		t.Fatalf("ranks fused/final = %d/%d, want 1/1", record.FirstEvidenceRankFused, record.FirstEvidenceRankFinal)
	}
	if record.OracleAt5 != 0.5 || record.OracleAt10 != 1 || record.OracleAt20 != 1 {
		t.Fatalf("oracle@5/10/20 = %v/%v/%v, want 0.5/1/1", record.OracleAt5, record.OracleAt10, record.OracleAt20)
	}
}

func TestSummarizePoolDumpSeparatesPoolMissFromSelectionMiss(t *testing.T) {
	records := []poolDumpRecord{
		{QueryID: "q1", EvidenceIDs: []string{"e1", "e2"}, EvidenceInFused: true, EvidenceSelected: true, FirstEvidenceRankFused: 1, FirstEvidenceRankFinal: 1},
		{QueryID: "q2", EvidenceIDs: []string{"e3"}, FirstEvidenceRankFused: 0, FirstEvidenceRankFinal: 0},
		{QueryID: "q3", EvidenceIDs: []string{"e4"}, EvidenceInFused: true, FirstEvidenceRankFused: 2, FirstEvidenceRankFinal: 0},
		{QueryID: "q4", EvidenceIDs: []string{"e5"}, EvidenceInFused: true, EvidenceSelected: true, FirstEvidenceRankFused: 7, FirstEvidenceRankFinal: 13},
		{QueryID: "q5"},
	}
	summary := summarizePoolDump(records)
	if summary.PoolMissFused != 1 || summary.PoolHitNotSelected != 1 || summary.SelectedHit != 2 {
		t.Fatalf("summary counters = %+v, want miss=1 hit_not_selected=1 selected_hit=2", summary)
	}
	if summary.SkippedNoEvidence != 1 {
		t.Errorf("SkippedNoEvidence = %d, want 1", summary.SkippedNoEvidence)
	}
	checks := []struct {
		hist map[string]int
		key  string
		want int
	}{
		{summary.FinalRankHistogram, "1-5", 1},
		{summary.FinalRankHistogram, "11-20", 1},
		{summary.FinalRankHistogram, "none", 2},
		{summary.FusedRankHistogram, "1-5", 2},
		{summary.FusedRankHistogram, "6-10", 1},
		{summary.FusedRankHistogram, "none", 1},
	}
	for _, check := range checks {
		if got := check.hist[check.key]; got != check.want {
			t.Errorf("histogram[%q] = %d, want %d (hist=%v)", check.key, got, check.want, check.hist)
		}
	}
	text := summary.String()
	for _, fragment := range []string{"pool_miss_fused=1", "pool_hit_not_selected=1", "selected_hit=2", "first_evidence_rank histogram", "1-5=1", "none=2"} {
		if !strings.Contains(text, fragment) {
			t.Errorf("summary text %q missing %q", text, fragment)
		}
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
		{QueryID: "q2", EvidenceIDs: []string{"e2"}, FirstEvidenceRankFused: 0, FirstEvidenceRankFinal: 0},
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
	if !lines[0].EvidenceSelected || lines[1].EvidenceInFused {
		t.Fatalf("dump flags were not persisted: %+v", lines)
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
