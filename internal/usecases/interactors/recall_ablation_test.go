package interactors

import (
	"math"
	"testing"

	"github.com/benoitpetit/mira/internal/domain/entities"
)

func TestRecallScoreAblationRemovesOnlyTheNamedFactor(t *testing.T) {
	candidate := &entities.Candidate{
		Relevance: 0.5, Density: 0.5, Recency: 0.5,
		ExtractionConfidence: 0.5, ValidationFreshness: 0.5,
		LifecycleFactor: 1, BeliefCalibration: 0.5,
		MaxOverlap: 0.5, CausalPenalty: 1.1, SessionBoost: 1.1,
	}
	base := recallCandidateScore(candidate, "", 1.2, true, 1.1)
	if math.Abs(base-0.012478125) > 1e-12 {
		t.Fatalf("full-profile score = %.12f, want %.12f", base, 0.012478125)
	}
	want := map[string]float64{
		"relevance": 2,
		"density":   2,
		"recency":   2,
		"quality":   4,
		"belief":    2,
		"overlap":   2,
		"session":   1.0 / (1.1 * 1.2),
		"causal":    1.0 / 1.1,
		"diversity": 1.0 / 1.1,
	}
	for factor, ratio := range want {
		got := recallCandidateScore(candidate, factor, 1.2, true, 1.1)
		if math.Abs(got-base*ratio) > 1e-12 {
			t.Errorf("without-%s score = %.12f, want %.12f", factor, got, base*ratio)
		}
	}
}

func TestRecallScoreFullProfileMatchesProductionCandidateFormula(t *testing.T) {
	candidate := &entities.Candidate{
		Relevance: 0.6, Density: 0.7, Recency: 0.8,
		ExtractionConfidence: 0.9, ValidationFreshness: 0.95,
		LifecycleFactor: 1, BeliefCalibration: 1.1,
		MaxOverlap: 0.25, CausalPenalty: 1.05, SessionBoost: 1.1,
	}
	got := recallCandidateScore(candidate, "", 1.2, true, 1.05)
	want := candidate.Relevance * candidate.Density * candidate.Recency * candidate.ExtractionConfidence * candidate.ValidationFreshness * candidate.LifecycleFactor * candidate.BeliefCalibration * 1.2 * (1 - candidate.MaxOverlap) * candidate.CausalPenalty * candidate.SessionBoost * 1.05
	if want > 1 {
		want = 1
	}
	if math.Abs(got-want) > 1e-12 {
		t.Fatalf("full-profile score = %.12f, want production formula %.12f", got, want)
	}
}
