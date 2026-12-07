package benchmark

import (
	"fmt"
)

// NeedUtilityTrack measures explicitly annotated need-aware recall cases.
// Existing conversation datasets without these annotations report the track as unavailable.
type NeedUtilityTrack struct {
	Status                  string              `json:"status"`
	UnavailableReason       string              `json:"unavailable_reason,omitempty"`
	ScenarioCount           int                 `json:"scenario_count"`
	Repetitions             int                 `json:"repetitions,omitempty"`
	NeedTypeAccuracy        float64             `json:"need_type_accuracy"`
	MultiHopCompleteness    float64             `json:"multi_hop_completeness"`
	ContradictionVisibility float64             `json:"contradiction_visibility"`
	RenderedModeCounts      map[string]int      `json:"rendered_mode_counts,omitempty"`
	UsefulHits              int                 `json:"useful_hits"`
	CostPerUsefulHit        float64             `json:"cost_per_useful_hit"`
	Baseline                *NeedUtilitySummary `json:"baseline,omitempty"`
}

type NeedUtilitySummary struct {
	NeedTypeAccuracy        float64        `json:"need_type_accuracy"`
	MultiHopCompleteness    float64        `json:"multi_hop_completeness"`
	ContradictionVisibility float64        `json:"contradiction_visibility"`
	RenderedModeCounts      map[string]int `json:"rendered_mode_counts,omitempty"`
	UsefulHits              int            `json:"useful_hits"`
	CostPerUsefulHit        float64        `json:"cost_per_useful_hit"`
}

// NeedUtilityObservation contains only IDs and annotations, never query or memory text.
type NeedUtilityObservation struct {
	ScenarioID           string
	Repetition           int
	ExpectedIntent       string
	ActualIntent         string
	RequiredMemoryIDs    []string
	SelectedMemoryIDs    []string
	ConflictPairs        [][2]string
	VisibleConflictIDs   []string
	RenderedModesByID    map[string]string
	TokenCostsByMemoryID map[string]int
}

func EvaluateNeedUtility(observations []NeedUtilityObservation) (NeedUtilityTrack, error) {
	if len(observations) == 0 {
		return NeedUtilityTrack{}, fmt.Errorf("need utility requires at least one observation")
	}
	track := NeedUtilityTrack{
		Status:             TrackAvailable,
		ScenarioCount:      len(observations),
		RenderedModeCounts: make(map[string]int),
	}
	needTypeCorrect := 0
	var multiHopRequired, multiHopFound int
	var conflictTotal, conflictVisible int
	var tokenTotal, usefulHits int
	for index := range observations {
		observation := &observations[index]
		if observation.ExpectedIntent == "" || observation.ActualIntent == "" {
			return NeedUtilityTrack{}, fmt.Errorf("need utility observation %d requires expected and actual intent", index)
		}
		if observation.ExpectedIntent == observation.ActualIntent {
			needTypeCorrect++
		}
		selected := make(map[string]bool, len(observation.SelectedMemoryIDs))
		for _, id := range observation.SelectedMemoryIDs {
			selected[id] = true
			if mode := observation.RenderedModesByID[id]; mode != "" {
				track.RenderedModeCounts[mode]++
			}
		}
		for _, id := range observation.RequiredMemoryIDs {
			multiHopRequired++
			if selected[id] {
				multiHopFound++
				usefulHits++
				tokenTotal += observation.TokenCostsByMemoryID[id]
			}
		}
		visible := make(map[string]bool, len(observation.VisibleConflictIDs))
		for _, id := range observation.VisibleConflictIDs {
			visible[id] = true
		}
		for _, pair := range observation.ConflictPairs {
			conflictTotal++
			if selected[pair[0]] && selected[pair[1]] && visible[pair[0]] && visible[pair[1]] {
				conflictVisible++
			}
		}
	}
	track.UsefulHits = usefulHits
	track.NeedTypeAccuracy = float64(needTypeCorrect) / float64(len(observations))
	if multiHopRequired > 0 {
		track.MultiHopCompleteness = float64(multiHopFound) / float64(multiHopRequired)
	}
	if conflictTotal > 0 {
		track.ContradictionVisibility = float64(conflictVisible) / float64(conflictTotal)
	}
	if usefulHits > 0 {
		track.CostPerUsefulHit = float64(tokenTotal) / float64(usefulHits)
	}
	return track, nil
}

// EvaluatePairedNeedUtility requires five paired repetitions for each of five
// or more scenarios and reports candidate metrics alongside the baseline.
func EvaluatePairedNeedUtility(baseline, candidate []NeedUtilityObservation) (NeedUtilityTrack, error) {
	if len(baseline) == 0 || len(baseline) != len(candidate) {
		return NeedUtilityTrack{}, fmt.Errorf("paired need utility requires equally sized baseline and candidate observations")
	}
	index := func(observations []NeedUtilityObservation) (map[string]*NeedUtilityObservation, map[string]int, error) {
		byKey := make(map[string]*NeedUtilityObservation, len(observations))
		counts := make(map[string]int)
		for i := range observations {
			observation := &observations[i]
			if observation.ScenarioID == "" || observation.Repetition < 1 {
				return nil, nil, fmt.Errorf("paired observation %d requires scenario ID and positive repetition", i)
			}
			key := fmt.Sprintf("%s:%d", observation.ScenarioID, observation.Repetition)
			if _, duplicate := byKey[key]; duplicate {
				return nil, nil, fmt.Errorf("duplicate paired observation %q", key)
			}
			byKey[key] = observation
			counts[observation.ScenarioID]++
		}
		return byKey, counts, nil
	}
	baselineByKey, baselineCounts, err := index(baseline)
	if err != nil {
		return NeedUtilityTrack{}, err
	}
	candidateByKey, candidateCounts, err := index(candidate)
	if err != nil {
		return NeedUtilityTrack{}, err
	}
	if len(baselineCounts) < 5 || len(candidateCounts) != len(baselineCounts) {
		return NeedUtilityTrack{}, fmt.Errorf("paired need utility requires at least five scenarios")
	}
	for scenario, count := range baselineCounts {
		if count < 5 || candidateCounts[scenario] != count {
			return NeedUtilityTrack{}, fmt.Errorf("scenario %q requires at least five paired repetitions", scenario)
		}
		for repetition := 1; repetition <= count; repetition++ {
			key := fmt.Sprintf("%s:%d", scenario, repetition)
			if _, exists := baselineByKey[key]; !exists {
				return NeedUtilityTrack{}, fmt.Errorf("scenario %q is missing repetition %d", scenario, repetition)
			}
		}
	}
	for key, baselineObservation := range baselineByKey {
		candidateObservation, exists := candidateByKey[key]
		if !exists {
			return NeedUtilityTrack{}, fmt.Errorf("candidate is missing paired observation %q", key)
		}
		if candidateObservation.ExpectedIntent != baselineObservation.ExpectedIntent ||
			!sameStrings(candidateObservation.RequiredMemoryIDs, baselineObservation.RequiredMemoryIDs) ||
			!sameConflictPairs(candidateObservation.ConflictPairs, baselineObservation.ConflictPairs) {
			return NeedUtilityTrack{}, fmt.Errorf("paired observation %q has mismatched ground truth", key)
		}
	}
	baselineTrack, err := EvaluateNeedUtility(baseline)
	if err != nil {
		return NeedUtilityTrack{}, fmt.Errorf("evaluate baseline need utility: %w", err)
	}
	candidateTrack, err := EvaluateNeedUtility(candidate)
	if err != nil {
		return NeedUtilityTrack{}, fmt.Errorf("evaluate candidate need utility: %w", err)
	}
	candidateTrack.ScenarioCount = len(candidateCounts)
	candidateTrack.Repetitions = len(candidate) / len(candidateCounts)
	candidateTrack.Baseline = &NeedUtilitySummary{
		NeedTypeAccuracy:        baselineTrack.NeedTypeAccuracy,
		MultiHopCompleteness:    baselineTrack.MultiHopCompleteness,
		ContradictionVisibility: baselineTrack.ContradictionVisibility,
		RenderedModeCounts:      baselineTrack.RenderedModeCounts,
		UsefulHits:              baselineTrack.UsefulHits,
		CostPerUsefulHit:        baselineTrack.CostPerUsefulHit,
	}
	return candidateTrack, nil
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func sameConflictPairs(a, b [][2]string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
