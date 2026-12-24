package domain

import "testing"

func TestSkipReasonNotEvaluatedValue(t *testing.T) {
	if SkipReasonNotEvaluated != "not_evaluated" {
		t.Fatalf("SkipReasonNotEvaluated = %q, want not_evaluated", SkipReasonNotEvaluated)
	}
}

func TestScanResultCarriesNotEvaluated(t *testing.T) {
	var r ScanResult
	if len(r.NotEvaluated) != 0 {
		t.Fatalf("zero ScanResult.NotEvaluated = %v, want empty", r.NotEvaluated)
	}
	r.NotEvaluated = []SkippedFile{{Path: "Dockerfile", Reason: SkipReasonNotEvaluated}}
	if r.NotEvaluated[0].Reason != SkipReasonNotEvaluated {
		t.Fatal("NotEvaluated entries must keep their reason")
	}
}
