package domain

import (
	"sort"
	"strings"
	"testing"
)

func TestRoleConstantValues(t *testing.T) {
	tests := map[FileRole]string{
		RoleEntrypoint: "entrypoint",
		RoleService:    "service",
		RoleRepository: "repository",
		RoleConfig:     "config",
		RoleShared:     "shared",
	}
	for role, want := range tests {
		if string(role) != want {
			t.Errorf("role %v = %q, want %q", role, string(role), want)
		}
	}
	if SkipReasonBatchBudget != "batch_budget_exceeded" {
		t.Errorf("SkipReasonBatchBudget = %q", SkipReasonBatchBudget)
	}
}

func TestRolePrecedenceOrder(t *testing.T) {
	roles := []FileRole{RoleShared, RoleConfig, RoleService, RoleRepository, RoleEntrypoint, FileRole("unknown")}
	sort.SliceStable(roles, func(i, j int) bool {
		return CompareRoles(roles[i], roles[j]) < 0
	})
	want := []FileRole{RoleEntrypoint, RoleRepository, RoleService, RoleConfig, RoleShared, FileRole("unknown")}
	for i := range want {
		if roles[i] != want[i] {
			t.Fatalf("position %d = %q, want %q (full=%v)", i, roles[i], want[i], roles)
		}
	}
}

func TestCompareRolesTieIsStable(t *testing.T) {
	if got := CompareRoles(RoleService, RoleService); got != 0 {
		t.Errorf("CompareRoles equal roles = %d, want 0", got)
	}
	if CompareRoles(RoleEntrypoint, RoleShared) >= 0 {
		t.Error("entrypoint must rank before shared")
	}
	if CompareRoles(RoleShared, RoleEntrypoint) <= 0 {
		t.Error("shared must rank after entrypoint")
	}
}

func TestNormalizeBatchMetadataNilWhenEmpty(t *testing.T) {
	tests := []struct {
		name    string
		symbols []string
		imports []string
	}{
		{"both nil", nil, nil},
		{"both empty", []string{}, []string{}},
		{"only blanks and controls", []string{"  ", "\x1b[31m", "\t"}, []string{"", "a\x07b"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s, i := NormalizeBatchMetadata(tc.symbols, tc.imports)
			if s != nil || i != nil {
				t.Fatalf("NormalizeBatchMetadata = %v, %v; want nil, nil", s, i)
			}
		})
	}
}

func TestNormalizeBatchMetadataTrimsDedupesAndSorts(t *testing.T) {
	s, i := NormalizeBatchMetadata(
		[]string{"  Zeta ", "Alpha", "Alpha", "Mid"},
		[]string{"os", "fmt", " os "},
	)
	if want := []string{"Alpha", "Mid", "Zeta"}; !equalStrings(s, want) {
		t.Errorf("symbols = %v, want %v", s, want)
	}
	if want := []string{"fmt", "os"}; !equalStrings(i, want) {
		t.Errorf("imports = %v, want %v", i, want)
	}
}

func TestNormalizeBatchMetadataRejectsControlCharacters(t *testing.T) {
	s, _ := NormalizeBatchMetadata([]string{"ok", "bad\x1b[2J", "bidi\u202eEvil", "nul\x00x"}, nil)
	if want := []string{"ok"}; !equalStrings(s, want) {
		t.Fatalf("symbols = %v, want %v (control items must be omitted)", s, want)
	}
}

func TestNormalizeBatchMetadataCapsCountAndOmitsExcess(t *testing.T) {
	var syms []string
	for i := 0; i < MaxBatchSymbols+5; i++ {
		syms = append(syms, "sym"+pad2(i))
	}
	var imps []string
	for i := 0; i < MaxBatchImports+7; i++ {
		imps = append(imps, "imp"+pad2(i))
	}
	s, i := NormalizeBatchMetadata(syms, imps)
	if len(s) != MaxBatchSymbols {
		t.Fatalf("len(symbols) = %d, want %d", len(s), MaxBatchSymbols)
	}
	if len(i) != MaxBatchImports {
		t.Fatalf("len(imports) = %d, want %d", len(i), MaxBatchImports)
	}
	// Excess is dropped after sorting, so the kept items are the lexically first ones.
	if s[0] != "sym00" || s[len(s)-1] != "sym19" {
		t.Fatalf("symbols kept = %v..%v, want sym00..sym19", s[0], s[len(s)-1])
	}
}

func TestNormalizeBatchMetadataLengthCapCountsRunes(t *testing.T) {
	ok := strings.Repeat("é", MaxBatchSymbolLen)        // 64 runes, 128 bytes: kept
	tooLong := strings.Repeat("é", MaxBatchSymbolLen+1) // 65 runes: omitted, never truncated
	s, _ := NormalizeBatchMetadata([]string{ok, tooLong}, nil)
	if !equalStrings(s, []string{ok}) {
		t.Fatalf("symbols = %d items, want only the 64-rune item", len(s))
	}

	okImp := strings.Repeat("x", MaxBatchImportLen)
	_, i := NormalizeBatchMetadata(nil, []string{okImp, okImp + "y"})
	if !equalStrings(i, []string{okImp}) {
		t.Fatalf("imports = %d items, want only the 256-rune item", len(i))
	}
}

func TestNormalizeBatchMetadataDeterministic(t *testing.T) {
	in := []string{"c", "a", "b", "a", "d"}
	first, _ := NormalizeBatchMetadata(in, nil)
	for n := 0; n < 5; n++ {
		got, _ := NormalizeBatchMetadata(in, nil)
		if !equalStrings(got, first) {
			t.Fatalf("run %d = %v, first = %v", n, got, first)
		}
	}
	if in[0] != "c" {
		t.Fatal("input slice was mutated")
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func pad2(n int) string {
	if n < 10 {
		return "0" + string(rune('0'+n))
	}
	return string(rune('0'+n/10)) + string(rune('0'+n%10))
}
