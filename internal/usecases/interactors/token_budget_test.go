package interactors

import (
	"strings"
	"testing"
)

func TestEstimateBudgetCostForFrenchAndCode(t *testing.T) {
	tests := []struct {
		name string
		text string
		want int
	}{
		{name: "French", text: "La mémoire partagée conserve les décisions de l’équipe.", want: 16},
		{name: "code", text: `{"user_id":"abc","refresh_token":"xyz"}`, want: 12},
		{name: "path", text: `C:\workspace\mira\internal\usecases\interactors\recall_memory.go`, want: 19},
		{name: "empty", text: "", want: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := EstimateBudgetCost(tt.text); got != tt.want {
				t.Fatalf("EstimateBudgetCost(%q) = %d, want %d", tt.text, got, tt.want)
			}
		})
	}
	if got := EstimateBudgetCost(strings.Repeat("x", 350)); got != 100 {
		t.Fatalf("350-character compact payload cost = %d, want 100", got)
	}
}
