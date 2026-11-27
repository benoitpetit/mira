package benchmark

import (
	"context"
	"fmt"
	"testing"
)

type benchmarkTestEncoder struct{ calls []string }

func (e *benchmarkTestEncoder) Encode(_ context.Context, text string) ([]float32, error) {
	e.calls = append(e.calls, "passage:"+text)
	return []float32{1}, nil
}

func (e *benchmarkTestEncoder) EncodeQuery(_ context.Context, text string) ([]float32, error) {
	e.calls = append(e.calls, "query:"+text)
	return []float32{1}, nil
}

func TestMeasureEncodingCaseSeparatesWarmupsAndSamples(t *testing.T) {
	encoder := &benchmarkTestEncoder{}
	caseResult, err := measureEncodingCase(context.Background(), encoder, "private test text", false, 2, 3)
	if err != nil {
		t.Fatal(err)
	}
	if caseResult.Repetitions != 3 || len(caseResult.Samples) != 3 || caseResult.Status != TrackAvailable {
		t.Fatalf("encoding measurement = %+v", caseResult)
	}
	if len(encoder.calls) != 5 {
		t.Fatalf("encoder calls = %d, want 2 warmups + 3 measured calls", len(encoder.calls))
	}
	for _, sample := range caseResult.Samples {
		if sample < 0 {
			t.Fatalf("negative encoding latency: %f", sample)
		}
	}
	if fmt.Sprint(caseResult) == "" {
		t.Fatal("encoding case should have a stable printable summary")
	}
}
