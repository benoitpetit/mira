package interactors

import (
	"context"
	"testing"
	"time"

	"github.com/benoitpetit/mira/internal/domain/entities"
	"github.com/benoitpetit/mira/internal/domain/valueobjects"
)

func TestNeedMatchUsesIntentSpecificStructuredFields(t *testing.T) {
	tests := []struct {
		name     string
		intent   QueryIntent
		matching *entities.Candidate
		generic  *entities.Candidate
	}{
		{
			name: "negation", intent: QueryIntentNegation,
			matching: &entities.Candidate{Memory: &entities.Fingerprint{Data: valueobjects.FingerprintData{Negated: true}}},
			generic:  &entities.Candidate{Memory: &entities.Fingerprint{Data: valueobjects.FingerprintData{Decision: "approved"}}},
		},
		{
			name: "decision", intent: QueryIntentDecision,
			matching: &entities.Candidate{Memory: &entities.Fingerprint{Data: valueobjects.FingerprintData{Decision: "Use SQLite"}}},
			generic:  &entities.Candidate{Memory: &entities.Fingerprint{Data: valueobjects.FingerprintData{Subject: []string{"SQLite"}}}},
		},
		{
			name: "obligation", intent: QueryIntentObligation,
			matching: &entities.Candidate{Memory: &entities.Fingerprint{Data: valueobjects.FingerprintData{Assignee: "Mira", Deadline: "Friday"}}},
			generic:  &entities.Candidate{Memory: &entities.Fingerprint{Data: valueobjects.FingerprintData{Decision: "Use SQLite"}}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			match := NeedMatch(tt.intent, tt.matching)
			generic := NeedMatch(tt.intent, tt.generic)
			if match <= generic {
				t.Fatalf("NeedMatch matching=%v generic=%v, want matching > generic", match, generic)
			}
		})
	}
}

func TestNeedMatchComposesFacetsAndPrioritizesCausalEvidence(t *testing.T) {
	intent := QueryIntentCause | QueryIntentNegation | QueryIntentDecision
	cause := &entities.Candidate{Memory: &entities.Fingerprint{Data: valueobjects.FingerprintData{Reason: []string{"because"}}}}
	negation := &entities.Candidate{Memory: &entities.Fingerprint{Data: valueobjects.FingerprintData{Negated: true}}}
	if gotCause, gotNegation := NeedMatch(intent, cause), NeedMatch(intent, negation); gotCause <= gotNegation {
		t.Fatalf("cause facet score=%v negation facet score=%v, want causal evidence prioritized", gotCause, gotNegation)
	}
	if got := NeedMatch(intent, cause); got <= intentMismatchScale || got >= intentMatchBoost {
		t.Fatalf("partial facet score=%v, want a positive bounded signal", got)
	}
}

func TestDecisionRecallRanksStructuredDecisionAboveGenericMemory(t *testing.T) {
	decision := createTestCandidateWithScore("decision", time.Now(), .8, 20)
	decision.Memory.Data.Decision = "Use SQLite"
	generic := createTestCandidateWithScore("generic", time.Now(), .8, 20)
	generic.Memory.Data.Subject = []string{"SQLite"}
	uc := createTestInteractor([]*entities.Candidate{generic, decision})

	out, err := uc.Execute(context.Background(), RecallMemoryInput{Query: "What did Mira decide about SQLite?", Budget: 200})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Memories) < 2 || out.Memories[0].CandidateID != decision.ID() {
		t.Fatalf("decision recall order = %#v, want structured decision before generic mention", out.Memories)
	}
}

func TestSameTermsRankCauseOrDecisionEvidenceByQuestionIntent(t *testing.T) {
	decision := createTestCandidateWithScore("decision", time.Now(), .8, 20)
	decision.Memory.Data.Decision = "Use SQLite"
	cause := createTestCandidateWithScore("cause", time.Now(), .8, 20)
	cause.Memory.Data.Reason = []string{"SQLite is durable"}

	for _, tt := range []struct {
		query string
		want  *entities.Candidate
	}{
		{query: "Why did Mira choose SQLite?", want: cause},
		{query: "What decision did Mira make about SQLite?", want: decision},
	} {
		t.Run(tt.query, func(t *testing.T) {
			uc := createTestInteractor([]*entities.Candidate{decision, cause})
			out, err := uc.Execute(context.Background(), RecallMemoryInput{Query: tt.query, Budget: 200})
			if err != nil {
				t.Fatal(err)
			}
			if len(out.Memories) == 0 || out.Memories[0].CandidateID != tt.want.ID() {
				t.Fatalf("recall order = %#v, want %s first", out.Memories, tt.want.ID())
			}
		})
	}
}

func TestNeedMatchCanBeDisabledForPairedBenchmarkVariant(t *testing.T) {
	candidate := &entities.Candidate{
		Relevance: 0.5, Density: 0.5, Recency: 0.5,
		ExtractionConfidence: 1, ValidationFreshness: 1,
		LifecycleFactor: 1, BeliefCalibration: 1, NeedMatchFactor: 1.15,
	}
	full := recallCandidateBaseScore(candidate, "")
	withoutNeed := recallCandidateBaseScore(candidate, "need")
	if full <= withoutNeed || withoutNeed != 0.125 {
		t.Fatalf("full score=%v without-need=%v, want need boost only in full", full, withoutNeed)
	}
}

func TestParaphrasedCauseQueryBeatsLexicalTrap(t *testing.T) {
	cause := createTestCandidateWithScore("cause-evidence", time.Now(), .8, 20)
	cause.Memory.Data.Reason = []string{"SQLite was easier to operate"}
	trap := createTestCandidateWithScore("lexical-trap", time.Now(), .8, 20)
	trap.Memory.Data.Subject = []string{"SQLite", "Redis"}
	uc := createTestInteractor([]*entities.Candidate{trap, cause})

	out, err := uc.Execute(context.Background(), RecallMemoryInput{
		Query:  "Why did we adopt SQLite instead of Redis?",
		Budget: 200,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Memories) == 0 || out.Memories[0].CandidateID != cause.ID() {
		t.Fatalf("paraphrase recall = %#v, want causal evidence ahead of lexical trap", out.Memories)
	}
}
