package benchmark

import (
	"fmt"
	"strings"
)

// EvaluationVariant changes only one ranking factor or query expansion for a
// single isolated benchmark application. The empty factor is the production
// profile and must remain behaviorally identical to normal MIRA.
type EvaluationVariant struct {
	Name                  string
	Factor                string
	DisableQueryExpansion bool
}

var evaluationFactors = []string{
	"relevance",
	"density",
	"recency",
	trackQuality,
	"belief",
	"overlap",
	"session",
	"causal",
	"diversity",
	"need",
}

// EvaluationVariants expands a CLI selection into isolated benchmark runs.
func EvaluationVariants(selection string) ([]EvaluationVariant, error) {
	if strings.TrimSpace(selection) != selection || selection == "" {
		return nil, fmt.Errorf("ablation selection must be full, all, or without-<factor>")
	}
	full := EvaluationVariant{Name: evaluationVariantFull}
	switch selection {
	case evaluationVariantFull:
		return []EvaluationVariant{full}, nil
	case trackAll:
		variants := []EvaluationVariant{full}
		for _, factor := range evaluationFactors {
			variants = append(variants, EvaluationVariant{Name: "without-" + factor, Factor: factor})
		}
		variants = append(variants, EvaluationVariant{Name: "without-query-expansion", DisableQueryExpansion: true})
		return variants, nil
	}
	if !strings.HasPrefix(selection, "without-") {
		return nil, fmt.Errorf("unknown ablation %q", selection)
	}
	factor := strings.TrimPrefix(selection, "without-")
	if factor == "query-expansion" {
		return []EvaluationVariant{{Name: selection, DisableQueryExpansion: true}}, nil
	}
	for _, known := range evaluationFactors {
		if factor == known {
			return []EvaluationVariant{{Name: selection, Factor: factor}}, nil
		}
	}
	return nil, fmt.Errorf("unknown ablation %q", selection)
}
