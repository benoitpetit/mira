package benchmark

import (
	"strings"
	"testing"
)

func TestEvaluateNeedUtilityReportsNeedAndEvidenceMetrics(t *testing.T) {
	track, err := EvaluateNeedUtility([]NeedUtilityObservation{
		{
			ExpectedIntent: "decision", ActualIntent: "decision",
			RequiredMemoryIDs: []string{"a", "b"}, SelectedMemoryIDs: []string{"a", "b"},
			ConflictPairs:      [][2]string{{"a", "b"}},
			VisibleConflictIDs: []string{"a", "b"},
			RenderedModesByID:  map[string]string{"a": "header", "b": "verbatim"},
			TokenCostsByMemoryID: map[string]int{
				"a": 20, "b": 40,
			},
		},
		{
			ExpectedIntent: "cause", ActualIntent: "decision",
			RequiredMemoryIDs: []string{"c", "d"}, SelectedMemoryIDs: []string{"c"},
			RenderedModesByID: map[string]string{"c": "compressed"},
			TokenCostsByMemoryID: map[string]int{
				"c": 30,
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if track.Status != TrackAvailable || track.ScenarioCount != 2 ||
		track.NeedTypeAccuracy != .5 || track.MultiHopCompleteness != .75 ||
		track.ContradictionVisibility != 1 || track.CostPerUsefulHit != 30 {
		t.Fatalf("need utility metrics = %+v", track)
	}
	if track.RenderedModeCounts["header"] != 1 ||
		track.RenderedModeCounts["verbatim"] != 1 ||
		track.RenderedModeCounts["compressed"] != 1 {
		t.Fatalf("rendered mode counts = %#v", track.RenderedModeCounts)
	}
}

func TestEvaluateNeedUtilityRejectsUnannotatedObservation(t *testing.T) {
	if _, err := EvaluateNeedUtility([]NeedUtilityObservation{{ActualIntent: "decision"}}); err == nil {
		t.Fatal("expected missing expected intent to be rejected")
	}
}

func TestNeedUtilityTrackMustExplainUnavailableMetrics(t *testing.T) {
	report := validReport()
	report.NeedUtility = NeedUtilityTrack{Status: TrackUnavailable}
	if err := ValidateReport(report); err == nil || !strings.Contains(err.Error(), "unavailable track requires a reason") {
		t.Fatalf("ValidateReport error = %v, want explicit unavailable reason", err)
	}
}

func TestEvaluatePairedNeedUtilityRequiresFiveRepetitionsAcrossFiveScenarios(t *testing.T) {
	baseline := make([]NeedUtilityObservation, 0, 25)
	candidate := make([]NeedUtilityObservation, 0, 25)
	for scenario := 0; scenario < 5; scenario++ {
		for repetition := 1; repetition <= 5; repetition++ {
			common := NeedUtilityObservation{
				ScenarioID: "scenario-" + string(rune('a'+scenario)),
				Repetition: repetition, ExpectedIntent: "decision",
				RequiredMemoryIDs: []string{"useful"},
				TokenCostsByMemoryID: map[string]int{
					"useful": 20,
				},
			}
			old := common
			old.ActualIntent = "lexical"
			old.SelectedMemoryIDs = nil
			baseline = append(baseline, old)
			current := common
			current.ActualIntent = "decision"
			current.SelectedMemoryIDs = []string{"useful"}
			current.RenderedModesByID = map[string]string{"useful": "HEADER"}
			candidate = append(candidate, current)
		}
	}

	got, err := EvaluatePairedNeedUtility(baseline, candidate)
	if err != nil {
		t.Fatal(err)
	}
	if got.ScenarioCount != 5 || got.Repetitions != 5 || got.NeedTypeAccuracy != 1 ||
		got.Baseline == nil || got.Baseline.NeedTypeAccuracy != 0 ||
		got.Baseline.MultiHopCompleteness != 0 || got.MultiHopCompleteness != 1 ||
		got.CostPerUsefulHit != 20 {
		t.Fatalf("paired need utility = %+v", got)
	}
}

func TestEvaluatePairedNeedUtilityRejectsUnpairedCoverage(t *testing.T) {
	observation := NeedUtilityObservation{
		ScenarioID: "same-terms", Repetition: 1,
		ExpectedIntent: "cause", ActualIntent: "cause",
		RequiredMemoryIDs: []string{"cause"}, SelectedMemoryIDs: []string{"cause"},
	}
	if _, err := EvaluatePairedNeedUtility([]NeedUtilityObservation{observation}, []NeedUtilityObservation{observation}); err == nil {
		t.Fatal("expected insufficient paired coverage to be rejected")
	}
}

func TestEvaluatePairedNeedUtilityRejectsMissingRepetitionNumber(t *testing.T) {
	baseline := make([]NeedUtilityObservation, 0, 25)
	candidate := make([]NeedUtilityObservation, 0, 25)
	for scenario := 0; scenario < 5; scenario++ {
		for repetition := 1; repetition <= 5; repetition++ {
			observation := NeedUtilityObservation{
				ScenarioID: "scenario-" + string(rune('a'+scenario)), Repetition: repetition,
				ExpectedIntent: "cause", ActualIntent: "cause",
			}
			baseline = append(baseline, observation)
			candidate = append(candidate, observation)
		}
	}
	baseline[4].Repetition = 9
	candidate[4].Repetition = 9

	if _, err := EvaluatePairedNeedUtility(baseline, candidate); err == nil {
		t.Fatal("expected a missing repetition number to be rejected")
	}
}
