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

func TestSourceFileCarriesContextFlags(t *testing.T) {
	cfg := SourceFile{Path: "application.yaml", ContextConfig: true}
	docs := SourceFile{Path: "README.md", ContextOnly: true}
	if !cfg.ContextConfig || cfg.ContextOnly {
		t.Fatalf("config flags wrong: %+v", cfg)
	}
	if !docs.ContextOnly || docs.ContextConfig {
		t.Fatalf("docs flags wrong: %+v", docs)
	}
}
