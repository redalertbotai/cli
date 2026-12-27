package domain

import (
	"reflect"
	"testing"
)

func TestNormalizeWorktreeStatusInvalidStateBecomesUnknown(t *testing.T) {
	tests := []struct {
		name string
		in   WorktreeStatus
	}{
		{"empty state", WorktreeStatus{}},
		{"unsupported state", WorktreeStatus{State: "dirtyish", Files: []string{"a"}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := NormalizeWorktreeStatus(tc.in)
			if got.State != WorktreeUnknown {
				t.Fatalf("state = %q, want %q", got.State, WorktreeUnknown)
			}
			if got.Files == nil || len(got.Files) != 0 {
				t.Fatalf("files = %v, want non-nil empty", got.Files)
			}
		})
	}
}

func TestNormalizeWorktreeStatusDirtySortsAndDeduplicates(t *testing.T) {
	in := WorktreeStatus{State: WorktreeDirty, Files: []string{"b.go", "", "a.go", "b.go", "a.go"}}
	got := NormalizeWorktreeStatus(in)
	if got.State != WorktreeDirty {
		t.Fatalf("state = %q, want %q", got.State, WorktreeDirty)
	}
	want := []string{"a.go", "b.go"}
	if !reflect.DeepEqual(got.Files, want) {
		t.Fatalf("files = %v, want %v", got.Files, want)
	}
}

func TestNormalizeWorktreeStatusDirtyDoesNotMutateInput(t *testing.T) {
	inFiles := []string{"b.go", "a.go"}
	in := WorktreeStatus{State: WorktreeDirty, Files: inFiles}
	_ = NormalizeWorktreeStatus(in)
	if !reflect.DeepEqual(inFiles, []string{"b.go", "a.go"}) {
		t.Fatalf("input slice was mutated: %v", inFiles)
	}
}

func TestNormalizeWorktreeStatusCleanAndUnknownAlwaysEmptyNonNil(t *testing.T) {
	tests := []struct {
		name string
		in   WorktreeStatus
	}{
		{"clean ignores files", WorktreeStatus{State: WorktreeClean, Files: []string{"x"}}},
		{"unknown ignores files", WorktreeStatus{State: WorktreeUnknown, Files: []string{"x"}}},
		{"clean with no files", WorktreeStatus{State: WorktreeClean}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := NormalizeWorktreeStatus(tc.in)
			if got.State != tc.in.State {
				t.Fatalf("state = %q, want %q", got.State, tc.in.State)
			}
			if got.Files == nil {
				t.Fatal("files = nil, want non-nil empty")
			}
			if len(got.Files) != 0 {
				t.Fatalf("files = %v, want empty", got.Files)
			}
		})
	}
}
