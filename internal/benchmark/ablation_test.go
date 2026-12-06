package benchmark

import (
	"reflect"
	"strings"
	"testing"
)

func TestEvaluationVariantsCoversFullTenFactorsAndExpansion(t *testing.T) {
	variants, err := EvaluationVariants("all")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"full",
		"without-relevance",
		"without-density",
		"without-recency",
		"without-quality",
		"without-belief",
		"without-overlap",
		"without-session",
		"without-causal",
		"without-diversity",
		"without-need",
		"without-query-expansion",
	}
	got := make([]string, len(variants))
	for i, variant := range variants {
		got[i] = variant.Name
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("evaluation variants = %v, want %v", got, want)
	}
	if variants[0].Factor != "" || variants[0].DisableQueryExpansion {
		t.Fatalf("full variant changes product behavior: %+v", variants[0])
	}
	for _, variant := range variants[1:] {
		if variant.Name == "without-query-expansion" {
			if !variant.DisableQueryExpansion || variant.Factor != "" {
				t.Fatalf("query expansion variant = %+v", variant)
			}
			continue
		}
		if variant.Factor == "" || variant.DisableQueryExpansion {
			t.Fatalf("factor variant changes more than one feature: %+v", variant)
		}
	}
}

func TestEvaluationVariantsRejectUnknownAndWhitespaceInput(t *testing.T) {
	for _, selection := range []string{"", "all ", "without-hnsw", "full,without-relevance"} {
		if _, err := EvaluationVariants(selection); err == nil {
			t.Errorf("selection %q was accepted", selection)
		}
	}
}

func TestPairedBootstrapIsDeterministicAndPairedByQueryAndLanguage(t *testing.T) {
	baseline := QualityTrack{Status: TrackAvailable, QueryCount: 4, Results: []QueryResult{
		{QueryID: "q1", Language: "fr", Metrics: QualityMetrics{MRR: 0.1}},
		{QueryID: "q2", Language: "fr", Metrics: QualityMetrics{MRR: 0.3}},
		{QueryID: "q3", Language: "en", Metrics: QualityMetrics{MRR: 0.5}},
		{QueryID: "q4", Language: "en", Metrics: QualityMetrics{MRR: 0.7}},
	}}
	candidate := QualityTrack{Status: TrackAvailable, QueryCount: 4, Results: []QueryResult{
		{QueryID: "q4", Language: "en", Metrics: QualityMetrics{MRR: 0.8}},
		{QueryID: "q2", Language: "fr", Metrics: QualityMetrics{MRR: 0.4}},
		{QueryID: "q1", Language: "fr", Metrics: QualityMetrics{MRR: 0.2}},
		{QueryID: "q3", Language: "en", Metrics: QualityMetrics{MRR: 0.6}},
	}}
	first, err := PairedBootstrap(baseline, candidate, "full", "", 42, 1000)
	if err != nil {
		t.Fatal(err)
	}
	second, err := PairedBootstrap(baseline, candidate, "full", "", 42, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(first, second) {
		t.Fatal("same seed did not produce the same paired bootstrap")
	}
	if first.QueryCount != 4 || first.Resamples != 1000 || first.Seed != 42 {
		t.Fatalf("bootstrap protocol = %+v", first)
	}
	if got := first.Overall["mrr"].MeanDifference; got < 0.099999 || got > 0.100001 {
		t.Fatalf("overall paired MRR difference = %.6f, want 0.1", got)
	}
	if got := first.ByLanguage["fr"]["mrr"].MeanDifference; got < 0.099999 || got > 0.100001 {
		t.Fatalf("French paired MRR difference = %.6f, want 0.1", got)
	}
	if first.ReferenceVariant != "full" {
		t.Fatalf("reference variant = %q, want full", first.ReferenceVariant)
	}
}

func TestPairedBootstrapRejectsUnpairedQueriesAndInvalidProtocol(t *testing.T) {
	base := QualityTrack{Status: TrackAvailable, QueryCount: 1, Results: []QueryResult{{QueryID: "q1", Language: "fr"}}}
	variant := QualityTrack{Status: TrackAvailable, QueryCount: 1, Results: []QueryResult{{QueryID: "q2", Language: "fr"}}}
	if _, err := PairedBootstrap(base, variant, "full", "", 1, 1000); err == nil || !strings.Contains(err.Error(), "same query IDs") {
		t.Fatalf("unpaired results error = %v", err)
	}
	if _, err := PairedBootstrap(base, base, "full", "", 1, 0); err == nil {
		t.Fatal("zero bootstrap resamples were accepted")
	}
}
