package interactors

import (
	"testing"
	"time"

	"github.com/benoitpetit/mira/internal/domain/entities"
)

func TestBeliefRegistryUsesRecencyOnlyToBreakConfidenceTies(t *testing.T) {
	registry := NewBeliefRegistry()
	old := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	newer := old.Add(time.Hour)
	registry.Upsert(entities.Belief{Subject: "Mira", Predicate: "style", Value: "careful", Confidence: .9, UpdatedAt: old})
	registry.Upsert(entities.Belief{Subject: "Mira", Predicate: "style", Value: "brief", Confidence: .6, UpdatedAt: newer})

	got, err := registry.Resolve("Mira", "style")
	if err != nil {
		t.Fatal(err)
	}
	if got.Value != "careful" {
		t.Fatalf("resolved belief = %q, want higher-confidence assertion despite older update time", got.Value)
	}

	registry.Upsert(entities.Belief{Subject: "Mira", Predicate: "tone", Value: "neutral", Confidence: .8, UpdatedAt: old})
	registry.Upsert(entities.Belief{Subject: "Mira", Predicate: "tone", Value: "warm", Confidence: .8, UpdatedAt: newer})
	got, err = registry.Resolve("Mira", "tone")
	if err != nil {
		t.Fatal(err)
	}
	if got.Value != "warm" {
		t.Fatalf("resolved tied-confidence belief = %q, want the more recently updated assertion", got.Value)
	}
}

func TestBeliefRegistryResolvesAndBoundsFeedbackCalibration(t *testing.T) {
	registry := NewBeliefRegistry()
	id := registry.Upsert(entities.Belief{Subject: "Mira", Predicate: "style", Value: "direct", Confidence: .8})
	if _, err := registry.Resolve("Mira", "style"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 10; i++ {
		if err := registry.RecordFeedback(id, entities.FeedbackContradictory); err != nil {
			t.Fatal(err)
		}
	}
	if got := registry.Calibration(id); got < .75 || got > 1.2 {
		t.Fatalf("calibration escaped bounds: %.3f", got)
	}
	if err := registry.Retract(id, true); err != nil {
		t.Fatal(err)
	}
	if _, err := registry.Resolve("Mira", "style"); err == nil {
		t.Fatal("contested belief was still resolved")
	}
}
