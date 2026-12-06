package interactors

import (
	"strings"

	"github.com/benoitpetit/mira/internal/domain/entities"
)

const (
	intentMatchBoost    = 1.15
	intentMismatchScale = 0.85
)

// NeedMatch scores whether structured memory fields satisfy the query's
// inferred information need. It is a bounded ranking signal, not a filter.
func NeedMatch(intent QueryIntent, candidate *entities.Candidate) float64 {
	if intent == QueryIntentLexical {
		return 1
	}
	if candidate == nil || candidate.Memory == nil {
		return intentMismatchScale
	}
	data := candidate.Memory.Data
	matched, total := 0.0, 0.0
	check := func(facet QueryIntent, weight float64, ok bool) {
		if intent.Has(facet) {
			total += weight
			if ok {
				matched += weight
			}
		}
	}
	check(QueryIntentNegation, 1, data.Negated || len(data.Rejected) > 0)
	check(QueryIntentCause, 2, len(data.Reason) > 0)
	check(QueryIntentComparison, 1, len(data.Rejected) > 0 || len(data.Subject) > 1)
	check(QueryIntentObligation, 1, data.Assignee != "" || data.Deadline != "")
	check(QueryIntentDecision, 1, strings.TrimSpace(data.Decision) != "" || len(data.Rejected) > 0)
	check(QueryIntentIdentity, 1, candidate.Verbatim != nil &&
		(candidate.Verbatim.Kind == "user" || candidate.Verbatim.Kind == "identity"))
	check(QueryIntentTemporal, 1, data.Date != "" || candidate.Verbatim != nil &&
		(candidate.Verbatim.ValidFrom != nil || candidate.Verbatim.ValidUntil != nil))
	return intentMismatchScale + (intentMatchBoost-intentMismatchScale)*matched/total
}

func applyNeedMatch(candidates []*entities.Candidate, intent QueryIntent) {
	for _, candidate := range candidates {
		if candidate != nil {
			candidate.NeedMatchFactor = NeedMatch(intent, candidate)
		}
	}
}
