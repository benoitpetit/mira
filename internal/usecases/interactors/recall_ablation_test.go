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
	// The extraction-confidence factor is soft-bounded (0.5+0.5·confidence,
	// recall precision analysis §5.2/K1), so the full-profile literal and the
	// quality ratio (×4/3 for the confidence factor 0.75→1 × ×2 for the
	// freshness factor 0.5→1) differ from the raw-multiply era.
	if math.Abs(base-0.0187171875) > 1e-12 {
		t.Fatalf("full-profile score = %.12f, want %.12f", base, 0.0187171875)
	}
	want := map[string]float64{
		"relevance": 2,
		"density":   2,
		"recency":   2,
		"quality":   8.0 / 3.0,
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
	// Soft-bounded confidence factor (0.5+0.5·confidence, recall precision
	// analysis §5.2/K1) replaces the raw multiplicative confidence.
	want := candidate.Relevance * candidate.Density * candidate.Recency * (0.5 + 0.5*candidate.ExtractionConfidence) * candidate.ValidationFreshness * candidate.LifecycleFactor * candidate.BeliefCalibration * 1.2 * (1 - candidate.MaxOverlap) * candidate.CausalPenalty * candidate.SessionBoost * 1.05
	if want > 1 {
		want = 1
	}
	if math.Abs(got-want) > 1e-12 {
		t.Fatalf("full-profile score = %.12f, want production formula %.12f", got, want)
	}
}

// TestRecallExtractionConfidenceFactorIsSoftBounded pins the soft bound on
// the extraction-confidence factor (recall precision analysis §3 K1/§5.2):
// the heuristic confidence ∈ [0.35, 0.95] used to multiply the score raw, so
// an entity-poor proof turn (0.35) was penalised ~×2.7 against a rich one
// (0.95) on this factor alone — enough to eject a relevant proof from the
// top-5. The remapped factor 0.5+0.5·confidence keeps the ordering signal
// but caps the spread at ×2, leaving the other factors untouched.
func TestRecallExtractionConfidenceFactorIsSoftBounded(t *testing.T) {
	scoreFor := func(confidence float64) float64 {
		candidate := &entities.Candidate{
			Relevance:            0.8,
			Density:              1,
			Recency:              1,
			ExtractionConfidence: confidence,
			ValidationFreshness:  1,
			LifecycleFactor:      1,
			BeliefCalibration:    1,
		}
		return recallCandidateBaseScore(candidate, "")
	}

	low, high := scoreFor(0.35), scoreFor(0.95)
	if want := 0.8 * (0.5 + 0.5*0.35); math.Abs(low-want) > 1e-12 {
		t.Errorf("confidence 0.35 base score = %.12f, want %.12f", low, want)
	}
	if want := 0.8 * (0.5 + 0.5*0.95); math.Abs(high-want) > 1e-12 {
		t.Errorf("confidence 0.95 base score = %.12f, want %.12f", high, want)
	}
	if spread := high / low; spread > 2+1e-9 {
		t.Errorf("confidence spread = ×%.3f, want ≤ ×2 (raw factor spread was ×%.3f)", spread, 0.95/0.35)
	}
}
