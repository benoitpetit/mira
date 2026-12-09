package interactors

import (
	"testing"

	"github.com/benoitpetit/mira/internal/domain/valueobjects"
	"github.com/google/uuid"
)

func TestFilterSelectedMemoriesDefaultThresholdKeepsObservedConfidence(t *testing.T) {
	// A real project memory can have a confidence around 0.165 while being
	// highly relevant. The default floor must keep it instead of filtering
	// the whole recall result.
	observed := uuid.New()
	selected := []*valueobjects.SelectedMemory{
		{CandidateID: observed, Rendered: "Projet skillgraph: graphe de connaissances pré-indexé de skills", Confidence: 0.165},
	}
	got := filterSelectedMemories(selected, 0.05, 0)
	if len(got) != 1 || got[0].CandidateID != observed {
		t.Fatalf("filter kept %d memories, want the 0.165-confidence memory with the default floor", len(got))
	}
}

func TestFilterSelectedMemoriesScoreAndChars(t *testing.T) {
	keep := uuid.New()
	lowScore := uuid.New()
	short := uuid.New()
	selected := []*valueobjects.SelectedMemory{
		{CandidateID: keep, Rendered: "a sufficiently long relevant memory", Confidence: 0.9},
		{CandidateID: lowScore, Rendered: "a sufficiently long low relevance memory", Confidence: 0.1},
		{CandidateID: short, Rendered: "short", Confidence: 0.9},
		nil,
	}

	got := filterSelectedMemories(selected, 0.5, 24)
	if len(got) != 1 || got[0].CandidateID != keep {
		t.Fatalf("filter kept %d memories, want only the high-score long memory", len(got))
	}

	got = filterSelectedMemories(selected, 0, 0)
	if len(got) != 3 {
		t.Fatalf("zero filters should keep all non-nil memories, got %d", len(got))
	}

	got = filterSelectedMemories(selected, 0, 100)
	if len(got) != 0 {
		t.Fatalf("length filter should reject everything, got %d", len(got))
	}
}
