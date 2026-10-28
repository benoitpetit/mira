package interactors

import (
	"math"
	"strings"
	"unicode/utf8"
)

// EstimateBudgetCost returns a conservative token-budget estimate for text.
// It is not a model tokenizer: it takes the larger of a whitespace estimate
// with 30% overhead and one token per 3.5 Unicode characters.
func EstimateBudgetCost(text string) int {
	if text == "" {
		return 0
	}
	wordEstimate := int(math.Ceil(float64(len(strings.Fields(text))) * 1.3))
	characterEstimate := int(math.Ceil(float64(utf8.RuneCountInString(text)) / 3.5))
	if characterEstimate > wordEstimate {
		return characterEstimate
	}
	return wordEstimate
}
