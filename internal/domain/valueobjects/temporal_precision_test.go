package valueobjects

import (
	"testing"
	"time"
)

func TestExtractedAtSecondsRoundTripsMilliseconds(t *testing.T) {
	original := time.Date(2026, 11, 30, 15, 4, 5, 123_000_000, time.UTC)

	stored := ExtractedAtSeconds(original)
	decoded := TimeFromExtractedAtSeconds(stored)

	if !decoded.Equal(original) {
		t.Fatalf("millisecond timestamp changed across storage: got %s, want %s", decoded, original)
	}
}

func TestExtractedAtSecondsKeepsLegacyWholeSeconds(t *testing.T) {
	legacy := time.Date(2026, 10, 7, 12, 0, 0, 0, time.UTC)
	stored := float64(legacy.Unix())

	if got := TimeFromExtractedAtSeconds(stored); !got.Equal(legacy) {
		t.Fatalf("legacy whole-second value changed: got %s, want %s", got, legacy)
	}
}

func TestExtractedAtSecondsQuantizesSubMillisecond(t *testing.T) {
	original := time.Date(2026, 11, 30, 15, 4, 5, 123_999_999, time.UTC)

	got := TimeFromExtractedAtSeconds(ExtractedAtSeconds(original))

	if got.Nanosecond() != 123_000_000 {
		t.Fatalf("sub-millisecond precision should be quantized: got %s", got)
	}
}

func TestTimelineBoundStoredValuePreservesFractionalLowerBound(t *testing.T) {
	bound := time.Date(2026, 11, 30, 15, 4, 5, 250_000_000, time.UTC)
	if got := TimelineBoundStoredValue(bound, false); got != ExtractedAtSeconds(bound) {
		t.Fatalf("lower bound lost fractional precision: got %v, want %v", got, ExtractedAtSeconds(bound))
	}
}

func TestTimelineBoundStoredValueRoundsSubMillisecondLowerBoundUp(t *testing.T) {
	bound := time.Date(2026, 11, 30, 15, 4, 5, 250_400_000, time.UTC)
	want := ExtractedAtSeconds(bound.Add(time.Millisecond))

	if got := TimelineBoundStoredValue(bound, false); got != want {
		t.Fatalf("inclusive lower bound must round up: got %v, want %v", got, want)
	}
}

func TestTimelineBoundStoredValueTruncatesUpperBound(t *testing.T) {
	bound := time.Date(2026, 11, 30, 15, 4, 5, 250_900_000, time.UTC)
	want := ExtractedAtSeconds(bound)

	if got := TimelineBoundStoredValue(bound, true); got != want {
		t.Fatalf("upper bound must truncate: got %v, want %v", got, want)
	}
}
