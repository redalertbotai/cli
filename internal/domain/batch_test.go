package domain

import (
	"sort"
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
