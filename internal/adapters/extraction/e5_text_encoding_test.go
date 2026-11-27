package extraction

import (
	"reflect"
	"testing"
)

func TestE5InputTokensWrapSentencepiecePiecesWithModelSpecialTokens(t *testing.T) {
	got := e5InputTokens([]string{"▁Bonjour", "▁le", "▁monde"})
	want := []string{"<s>", "▁Bonjour", "▁le", "▁monde", "</s>"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("E5 model tokens = %v, want %v", got, want)
	}
}
