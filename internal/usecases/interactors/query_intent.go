package interactors

import (
	"strings"
)

// QueryIntent is a deterministic retrieval intent inferred from query wording.
type QueryIntent string

const (
	QueryIntentLexical    QueryIntent = "lexical"
	QueryIntentNegation   QueryIntent = "negation"
	QueryIntentCause      QueryIntent = "cause"
	QueryIntentComparison QueryIntent = "comparison"
	QueryIntentObligation QueryIntent = "obligation"
	QueryIntentDecision   QueryIntent = "decision"
	QueryIntentIdentity   QueryIntent = "identity"
	QueryIntentTemporal   QueryIntent = "temporal"
)

// ClassifyQueryIntent applies a small, deterministic keyword/phrase classifier.
// Higher-risk operators are tested first so expansion cannot silently change
// their meaning.
func ClassifyQueryIntent(query string) QueryIntent {
	lower := strings.ToLower(query)
	clean := punctuationRe.ReplaceAllString(lower, " ")
	clean = whitespaceRe.ReplaceAllString(clean, " ")
	clean = " " + strings.TrimSpace(clean) + " "
	contains := func(words ...string) bool {
		for _, word := range words {
			if strings.Contains(clean, " "+word+" ") {
				return true
			}
		}
		return false
	}
	phrase := func(values ...string) bool {
		for _, value := range values {
			if strings.Contains(clean, " "+value+" ") {
				return true
			}
		}
		return false
	}

	switch {
	case contains("not", "never", "no", "without", "neither", "nor", "cannot", "cant", "didnt", "doesnt", "isnt", "wasnt"):
		return QueryIntentNegation
	case phrase("who am i", "what is my", "what's my", "who are we", "what do i prefer", "what do i like"):
		return QueryIntentIdentity
	case contains("why", "because", "cause", "reason", "result"):
		return QueryIntentCause
	case contains("compare", "versus", "vs", "difference", "differences", "better", "worse"):
		return QueryIntentComparison
	case contains("must", "should", "obligation", "responsible", "deadline", "due", "todo"):
		return QueryIntentObligation
	case contains("decide", "decided", "decision", "choose", "chose", "chosen", "selected", "agreed"):
		return QueryIntentDecision
	case contains("when", "where", "before", "after", "history", "historical", "timeline", "earlier", "later", "quand", "où"):
		return QueryIntentTemporal
	default:
		return QueryIntentLexical
	}
}

func expandQueryWithIntent(query string, numVariants int, intent QueryIntent) []string {
	if intent == QueryIntentNegation {
		return []string{strings.TrimSpace(query)}
	}
	variants := expandQuery(query, numVariants)
	if intent == QueryIntentLexical {
		return variants
	}
	preserved := make([]string, 0, len(variants))
	for _, variant := range variants {
		if variant == strings.TrimSpace(query) || ClassifyQueryIntent(variant) == intent {
			preserved = append(preserved, variant)
		}
	}
	return preserved
}
