package interactors

import "testing"

func TestClassifyQueryIntent(t *testing.T) {
	tests := []struct {
		query string
		want  QueryIntent
	}{
		{"What did Mira not approve?", QueryIntentNegation},
		{"Why did Mira choose SQLite?", QueryIntentCause},
		{"Compare SQLite versus PostgreSQL", QueryIntentComparison},
		{"What must Mira deliver by Friday?", QueryIntentObligation},
		{"What did Mira decide about storage?", QueryIntentDecision},
		{"Who am I?", QueryIntentIdentity},
		{"When was the migration completed?", QueryIntentTemporal},
		{"SQLite migration", QueryIntentLexical},
	}
	for _, tt := range tests {
		t.Run(tt.query, func(t *testing.T) {
			if got := ClassifyQueryIntent(tt.query); got != tt.want {
				t.Fatalf("ClassifyQueryIntent(%q) = %q, want %q", tt.query, got, tt.want)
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
