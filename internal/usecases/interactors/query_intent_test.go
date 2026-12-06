package interactors

import "testing"

func TestClassifyQueryIntent(t *testing.T) {
	tests := []struct {
		query string
		want  QueryIntent
	}{
		{"What did Mira not approve?", QueryIntentNegation},
		{"Why did Mira choose SQLite?", QueryIntentCause | QueryIntentDecision},
		{"Compare SQLite versus PostgreSQL", QueryIntentComparison},
		{"What must Mira deliver by Friday?", QueryIntentObligation},
		{"What did Mira decide about storage?", QueryIntentDecision},
		{"Who am I?", QueryIntentIdentity},
		{"When was the migration completed?", QueryIntentTemporal},
		{"SQLite migration", QueryIntentLexical},
		{"Pourquoi Mira n’a-t-elle pas choisi SQLite ?", QueryIntentCause | QueryIntentNegation | QueryIntentDecision},
		{"Pourquoi Mira a-t-elle choisi SQLite ?", QueryIntentCause | QueryIntentDecision},
		{"Qui suis-je et que préfère-je ?", QueryIntentIdentity},
		{"Compare SQLite et PostgreSQL", QueryIntentComparison},
		{"Quelle est la différence entre SQLite et PostgreSQL ?", QueryIntentComparison},
		//nolint:misspell // French-language classifier case.
		{"Qui est responsable de l’échéance ?", QueryIntentObligation},
		{"Quand Mira a-t-elle décidé ?", QueryIntentTemporal | QueryIntentDecision},
	}
	for _, tt := range tests {
		t.Run(tt.query, func(t *testing.T) {
			if got := ClassifyQueryIntent(tt.query); got != tt.want {
				t.Fatalf("ClassifyQueryIntent(%q) = %s, want %s", tt.query, got, tt.want)
			}
		})
	}
}

func TestIntentAwareExpansionPreservesNegation(t *testing.T) {
	variants := expandQueryWithIntent("Mira did not approve the deploy today", 3, QueryIntentNegation)
	if len(variants) != 1 || variants[0] != "Mira did not approve the deploy today" {
		t.Fatalf("negation expansion = %#v, want the unchanged query only", variants)
	}
}

func TestIntentAwareExpansionPreservesAllRequestedFacets(t *testing.T) {
	query := "Pourquoi Mira n’a-t-elle pas choisi SQLite ?"
	variants := expandQueryWithIntent(query, 3, QueryIntentCause|QueryIntentNegation)
	if len(variants) != 1 || variants[0] != query {
		t.Fatalf("combined-intent expansion = %#v, want the unchanged query only", variants)
	}
}
