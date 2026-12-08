package scanner

import (
	"context"
	"testing"

	"github.com/redalertbotai/red-alert-bot-cli/internal/domain"
	"github.com/redalertbotai/red-alert-bot-cli/internal/testutil"
)

// TestFixtureLayerChainsDiscovered guards that the Phase 02 fixtures still
// expose the controller -> service -> repository chains (plus a shared
// helper) that the AST slicer relies on. It asserts presence, never exact
// counts, so unrelated fixture growth does not break it.
func TestFixtureLayerChainsDiscovered(t *testing.T) {
	dir, err := testutil.FixtureDir()
	if err != nil {
		t.Fatalf("FixtureDir: %v", err)
	}
	got, err := Scan(context.Background(), ScanOptions{Root: dir, Scope: domain.ScopeFull})
	if err != nil {
		t.Fatalf("Scan fixtures: %v", err)
	}

	present := make(map[string]struct{}, len(got.Files))
	for _, f := range got.Files {
		present[f.Path] = struct{}{}
	}

	wantFiles := []string{
		"java-spring/src/main/java/com/example/demo/controller/HealthController.java",
		"java-spring/src/main/java/com/example/demo/service/HealthService.java",
		"java-spring/src/main/java/com/example/demo/repository/HealthRepository.java",
		"java-spring/src/main/java/com/example/demo/common/ResponseUtil.java",
		"go/internal/service/health.go",
		"go/internal/store/store.go",
		"go/internal/util/format.go",
		"node-nextjs/src/services/healthService.ts",
		"node-nextjs/src/repositories/healthRepo.ts",
		"python-fastapi/app/routes/health.py",
		"python-fastapi/app/services/health_service.py",
		"python-fastapi/app/repositories/health_repo.py",
	}
	for _, path := range wantFiles {
		if _, ok := present[path]; !ok {
			t.Errorf("expected fixture file %q to be scanned", path)
		}
	}

	stacks := make(map[domain.Stack]struct{}, len(got.Stacks))
	for _, s := range got.Stacks {
		stacks[s] = struct{}{}
	}
	wantStacks := []domain.Stack{
		domain.Stack("java-spring"),
		domain.Stack("go"),
		domain.Stack("node-nextjs"),
		domain.Stack("typescript"),
		domain.Stack("python-fastapi"),
	}
	for _, s := range wantStacks {
		if _, ok := stacks[s]; !ok {
			t.Errorf("expected stack %q to be detected", s)
		}
	}

	for _, f := range got.Files {
		if IsSensitive(f.Path) {
			t.Errorf("sensitive file leaked into Files: %s", f.Path)
		}
	}
}
