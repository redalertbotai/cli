package domain

import (
	"reflect"
	"sort"
	"strings"
	"testing"
)

func TestContextKindValues(t *testing.T) {
	tests := map[ContextKind]string{
		ContextKindNone:          "",
		ContextKindGlobalControl: "global_control",
		ContextKindRouteControl:  "route_control",
		ContextKindConfig:        "config",
		ContextKindDocs:          "docs",
	}
	for k, want := range tests {
		if string(k) != want {
			t.Errorf("ContextKind %q, want %q", string(k), want)
		}
	}
}

func TestContextKindIsContext(t *testing.T) {
	if ContextKindNone.IsContext() {
		t.Error("ContextKindNone.IsContext() = true, want false")
	}
	for _, k := range []ContextKind{ContextKindGlobalControl, ContextKindRouteControl, ContextKindConfig, ContextKindDocs} {
		if !k.IsContext() {
			t.Errorf("%q.IsContext() = false, want true", k)
		}
	}
	if !ContextKind("unexpected").IsContext() {
		t.Error("unknown non-empty kind must be treated as context")
	}
}

func TestContextKindPriorityOrder(t *testing.T) {
	kinds := []ContextKind{ContextKindNone, ContextKindDocs, ContextKindConfig, ContextKindRouteControl, ContextKindGlobalControl}
	sort.SliceStable(kinds, func(i, j int) bool {
		return kinds[i].Priority() < kinds[j].Priority()
	})
	want := []ContextKind{ContextKindGlobalControl, ContextKindRouteControl, ContextKindConfig, ContextKindDocs, ContextKindNone}
	for i := range want {
		if kinds[i] != want[i] {
			t.Fatalf("position %d = %q, want %q (full=%v)", i, kinds[i], want[i], kinds)
		}
	}
}

func TestContextKindPriorityUnknownRanksAsNone(t *testing.T) {
	if got, want := ContextKind("weird").Priority(), ContextKindNone.Priority(); got != want {
		t.Fatalf("unknown Priority = %d, want %d (none)", got, want)
	}
	if ContextKindDocs.Priority() >= ContextKindNone.Priority() {
		t.Fatal("docs must rank before none")
	}
}

func TestNormalizeAnnotationsNilWhenEmpty(t *testing.T) {
	if got := NormalizeAnnotations(nil); got != nil {
		t.Fatalf("nil input = %v, want nil", got)
	}
	if got := NormalizeAnnotations([]string{"  ", "\x1b[31m", ""}); got != nil {
		t.Fatalf("blank/control input = %v, want nil", got)
	}
	if got := NormalizeRouteHints([]string{"\t"}); got != nil {
		t.Fatalf("blank route hints = %v, want nil", got)
	}
}

func TestNormalizeAnnotationsTrimsDedupsSorts(t *testing.T) {
	got := NormalizeAnnotations([]string{" ControllerAdvice ", "ExceptionHandler", "ControllerAdvice", "Bean"})
	want := []string{"Bean", "ControllerAdvice", "ExceptionHandler"}
	if !equalStrings(got, want) {
		t.Fatalf("NormalizeAnnotations = %v, want %v", got, want)
	}
}

func TestNormalizeAnnotationsDeterministicAcrossOrder(t *testing.T) {
	a := NormalizeAnnotations([]string{"b", "a", "c", "a"})
	b := NormalizeAnnotations([]string{"c", "a", "b"})
	if !equalStrings(a, b) {
		t.Fatalf("order-dependent output: %v vs %v", a, b)
	}
}

func TestNormalizeAnnotationsRejectsControlCharacters(t *testing.T) {
	got := NormalizeAnnotations([]string{"Good", "Ba\x07d", "Bi\u202eDi", "Esc\x1b[0m"})
	if !equalStrings(got, []string{"Good"}) {
		t.Fatalf("control-char items must be omitted, got %v", got)
	}
}

func TestNormalizeAnnotationsOmitsOverlongAndCapsCount(t *testing.T) {
	long := strings.Repeat("a", MaxAnnotationLen+1)
	exact := strings.Repeat("b", MaxAnnotationLen)
	got := NormalizeAnnotations([]string{long, exact})
	if !equalStrings(got, []string{exact}) {
		t.Fatalf("overlong item must be omitted whole, got %d items", len(got))
	}

	many := make([]string, 0, MaxAnnotations+5)
	for i := 0; i < MaxAnnotations+5; i++ {
		many = append(many, "ann"+string(rune('a'+i)))
	}
	capped := NormalizeAnnotations(many)
	if len(capped) != MaxAnnotations {
		t.Fatalf("len = %d, want %d", len(capped), MaxAnnotations)
	}
	for _, v := range capped {
		if strings.Contains(v, "...") {
			t.Fatalf("item must never be truncated: %q", v)
		}
	}
}

func TestNormalizeRouteHintsLimits(t *testing.T) {
	exact := "/" + strings.Repeat("r", MaxRouteHintLen-1)
	over := "/" + strings.Repeat("r", MaxRouteHintLen)
	got := NormalizeRouteHints([]string{over, exact, "/v1/backoffice"})
	want := []string{"/v1/backoffice", exact}
	sort.Strings(want)
	if !equalStrings(got, want) {
		t.Fatalf("NormalizeRouteHints = %v, want %v", got, want)
	}

	many := make([]string, 0, MaxRouteHints+3)
	for i := 0; i < MaxRouteHints+3; i++ {
		many = append(many, "/p"+string(rune('a'+i)))
	}
	if n := len(NormalizeRouteHints(many)); n != MaxRouteHints {
		t.Fatalf("route hints len = %d, want %d", n, MaxRouteHints)
	}
}

func TestNormalizeRouteHintsRuneCountNotBytes(t *testing.T) {
	// 128 multi-byte runes is within the rune cap even though it exceeds 128 bytes.
	v := strings.Repeat("é", MaxRouteHintLen)
	if got := NormalizeRouteHints([]string{v}); !equalStrings(got, []string{v}) {
		t.Fatalf("128-rune hint must be kept, got %v", got)
	}
}

func TestNormalizationDoesNotMutateInput(t *testing.T) {
	in := []string{" b ", "a", "a"}
	orig := append([]string(nil), in...)
	_ = NormalizeAnnotations(in)
	_ = NormalizeRouteHints(in)
	if !equalStrings(in, orig) {
		t.Fatalf("input mutated: %v -> %v", orig, in)
	}
}

func TestFileMetadataZeroValueIsNone(t *testing.T) {
	var m FileMetadata
	if m.ContextKind != ContextKindNone || m.Annotations != nil || m.RouteHints != nil || m.RouteDefining {
		t.Fatalf("zero FileMetadata = %+v, want no context or route definer", m)
	}
}

func TestBatchFileContextDefaultsFalse(t *testing.T) {
	var f BatchFile
	if f.Context {
		t.Fatal("zero BatchFile.Context must be false (primary)")
	}
}

func TestDomainContextFieldsHaveNoJSONTags(t *testing.T) {
	// The domain has no wire contract: the new context fields carry no json tags.
	// The client wire layer (internal/client) owns the JSON shape of files[].context.
	fields := map[string]reflect.Type{
		"BatchPlan.ContextOmitted":             reflect.TypeOf(BatchPlan{}),
		"Coverage.ContextOmitted":              reflect.TypeOf(Coverage{}),
		"BatchFile.Context":                    reflect.TypeOf(BatchFile{}),
		"FileMetadata.ContextKind":             reflect.TypeOf(FileMetadata{}),
		"FileMetadata.RouteDefining":           reflect.TypeOf(FileMetadata{}),
		"ContextOmission.Path":                 reflect.TypeOf(ContextOmission{}),
		"ContextOmission.BatchIndexes":         reflect.TypeOf(ContextOmission{}),
		"ContextOmission.IncludedBatchIndexes": reflect.TypeOf(ContextOmission{}),
	}
	for name, typ := range fields {
		field := name[strings.Index(name, ".")+1:]
		sf, ok := typ.FieldByName(field)
		if !ok {
			t.Fatalf("%s: field not found", name)
		}
		if tag := sf.Tag.Get("json"); tag != "" {
			t.Errorf("%s must not carry a json tag, got %q", name, tag)
		}
	}
}

func TestSkipReasonContextBudgetValue(t *testing.T) {
	if SkipReasonContextBudget != "context_budget_exceeded" {
		t.Fatalf("SkipReasonContextBudget = %q", SkipReasonContextBudget)
	}
}

func TestSourceFileContextFlagsDefaultFalse(t *testing.T) {
	var s SourceFile
	if s.ContextConfig || s.ContextOnly {
		t.Fatal("zero SourceFile must not be config or docs context")
	}
}
