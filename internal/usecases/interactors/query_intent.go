package interactors

import (
	"strings"
)

// QueryIntent is a deterministic retrieval intent inferred from query wording.
type QueryIntent uint16

const (
	QueryIntentLexical  QueryIntent = 0
	QueryIntentNegation QueryIntent = 1 << (iota - 1)
	QueryIntentCause
	QueryIntentComparison
	QueryIntentObligation
	QueryIntentDecision
	QueryIntentIdentity
	QueryIntentTemporal
)

func (i QueryIntent) Has(facet QueryIntent) bool { return i&facet != 0 }

func (i QueryIntent) String() string {
	names := make([]string, 0, 7)
	for _, facet := range []struct {
		intent QueryIntent
		name   string
	}{
		{QueryIntentNegation, "negation"},
		{QueryIntentCause, "cause"},
		{QueryIntentComparison, "comparison"},
		{QueryIntentObligation, "obligation"},
		{QueryIntentDecision, "decision"},
		{QueryIntentIdentity, "identity"},
		{QueryIntentTemporal, "temporal"},
	} {
		if i.Has(facet.intent) {
			names = append(names, facet.name)
		}
	}
	if len(names) == 0 {
		return "lexical"
	}
	return strings.Join(names, "+")
}

// ClassifyQueryIntent detects independent deterministic facets of a query.
func ClassifyQueryIntent(query string) QueryIntent {
	lower := strings.ToLower(strings.NewReplacer(
		"é", "e", "è", "e", "ê", "e", "ë", "e",
		"à", "a", "â", "a", "ù", "u", "û", "u",
		"ô", "o", "î", "i", "ï", "i", "ç", "c",
		"œ", "oe", "’", "'",
	).Replace(query))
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

	var intent QueryIntent
	if contains("not", "never", "no", "without", "neither", "nor", "cannot", "cant", "didnt", "doesnt", "isnt", "wasnt",
		"pas", "jamais", "aucun", "aucune", "sans", "ni", "n") {
		intent |= QueryIntentNegation
	}
	if contains("why", "because", "cause", "reason", "result", "pourquoi", "parce", "raison", "cause") {
		intent |= QueryIntentCause
	}
	if contains("compare", "versus", "vs", "difference", "differences", "better", "worse", "compar", "contre") {
		intent |= QueryIntentComparison
	}
	//nolint:misspell // French query terms are intentional classifier vocabulary.
	if contains("must", "should", "obligation", "responsible", "deadline", "due", "todo", "doit", "doivent", "devrait", "responsable", "echeance", "delai") {
		intent |= QueryIntentObligation
	}
	if contains("decide", "decided", "decision", "choose", "chose", "chosen", "selected", "agreed", "choisi", "choisir", "convenu") {
		intent |= QueryIntentDecision
	}
	//nolint:misspell // French query terms are intentional classifier vocabulary.
	if phrase("who am i", "what is my", "what's my", "who are we", "what do i prefer", "what do i like", "qui suis je", "qui sommes nous") ||
		contains("prefere", "aime", "identite") {
		intent |= QueryIntentIdentity
	}
	if contains("when", "where", "before", "after", "history", "historical", "timeline", "earlier", "later", "quand", "ou", "avant", "apres", "hier", "aujourd'hui", "date", "historique") {
		intent |= QueryIntentTemporal
	}
	return intent
}

func expandQueryWithIntent(query string, numVariants int, intent QueryIntent) []string {
	if intent.Has(QueryIntentNegation) {
		return []string{strings.TrimSpace(query)}
	}
	variants := expandQuery(query, numVariants)
	if intent == QueryIntentLexical {
		return variants
	}
	preserved := make([]string, 0, len(variants))
	for _, variant := range variants {
		if variant == strings.TrimSpace(query) || ClassifyQueryIntent(variant)&intent == intent {
			preserved = append(preserved, variant)
		}
	}
	return preserved
}
