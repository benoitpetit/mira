package agentbridge

import "testing"

func TestCaptureEvalFixturesPass(t *testing.T) {
	result := RunCaptureEval(DefaultCapturePolicy())
	if result.Correct != result.Total {
		t.Fatalf("capture eval failures: %s\ncases: %+v", result.EvalFailures(), result.Cases)
	}
	if result.FalsePositives != 0 || result.FalseNegatives != 0 {
		t.Fatalf("unexpected false positives/negatives: %+v", result)
	}
}

func TestCaptureEvalJSONIsStable(t *testing.T) {
	result := RunCaptureEval(DefaultCapturePolicy())
	if result.Total != len(CaptureEvalFixtures) {
		t.Fatalf("eval total=%d fixtures=%d", result.Total, len(CaptureEvalFixtures))
	}
	if result.AverageConfidence < 0 || result.AverageConfidence > 1 {
		t.Fatalf("average confidence out of range: %v", result.AverageConfidence)
	}
}
