package graph

import (
	"reflect"
	"testing"

	"github.com/redalertbotai/red-alert-bot-cli/internal/domain"
)

type fileSpec struct {
	path, lang string
	hints      []string
	symbols    []string
}

func build(t *testing.T, opts Options, specs ...fileSpec) *Graph {
	t.Helper()
	files := make([]domain.SourceFile, 0, len(specs))
	metas := map[string]domain.FileMetadata{}
	for _, s := range specs {
		files = append(files, domain.SourceFile{Path: s.path, Language: s.lang})
		metas[s.path] = domain.FileMetadata{
			Role:                domain.RoleShared,
			InternalImportHints: s.hints,
			Symbols:             s.symbols,
		}
	}
	return Build(files, metas, opts)
}

func TestGo_InternalPackageAndExternal(t *testing.T) {
	g := build(t, Options{GoModule: "example.com/m"},
		fileSpec{path: "main.go", lang: "go", hints: []string{"example.com/m/internal/handler", "net/http"}},
		fileSpec{path: "internal/handler/handler.go", lang: "go", hints: []string{"fmt"}, symbols: []string{"Handle"}},
		fileSpec{path: "internal/handler/handler_test.go", lang: "go"},
	)

	if got, want := g.Neighbors("main.go"), []string{"internal/handler/handler.go"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Neighbors(main.go) = %v, want %v", got, want)
	}
	if got, want := g.External("main.go"), []string{"net/http"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("External(main.go) = %v, want %v", got, want)
	}
	if got := g.ImportedBy("internal/handler/handler.go"); got != 1 {
		t.Fatalf("ImportedBy(handler.go) = %d, want 1", got)
	}
	if got, want := g.Importers("internal/handler/handler.go"), []string{"main.go"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Importers = %v, want %v", got, want)
	}
	if got, want := g.Symbols("internal/handler/handler.go"), []string{"Handle"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Symbols = %v, want %v", got, want)
	}
}

func TestGo_WithoutModuleEverythingIsExternal(t *testing.T) {
	g := build(t, Options{},
		fileSpec{path: "main.go", lang: "go", hints: []string{"example.com/m/internal/handler"}},
		fileSpec{path: "internal/handler/handler.go", lang: "go"},
	)
	if got := g.Neighbors("main.go"); len(got) != 0 {
		t.Fatalf("Neighbors = %v, want none", got)
	}
	if got := g.External("main.go"); !reflect.DeepEqual(got, []string{"example.com/m/internal/handler"}) {
		t.Fatalf("External = %v", got)
	}
}

func TestPython_AbsoluteRelativeAndExternal(t *testing.T) {
	g := build(t, Options{},
		fileSpec{path: "app/routes/health.py", lang: "python", hints: []string{"app.common.utils", "fastapi"}},
		fileSpec{path: "app/services/health_service.py", lang: "python", hints: []string{"..common.utils", "."}},
		fileSpec{path: "app/common/utils.py", lang: "python", symbols: []string{"format_status"}},
		fileSpec{path: "app/services/__init__.py", lang: "python"},
	)

	if got, want := g.Neighbors("app/routes/health.py"), []string{"app/common/utils.py"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("absolute: got %v, want %v", got, want)
	}
	if got, want := g.External("app/routes/health.py"), []string{"fastapi"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("external: got %v, want %v", got, want)
	}
	if got, want := g.Neighbors("app/services/health_service.py"), []string{"app/common/utils.py", "app/services/__init__.py"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("relative: got %v, want %v", got, want)
	}
}

func TestJava_FullyQualifiedNameAcrossSourceRoots(t *testing.T) {
	g := build(t, Options{},
		fileSpec{path: "src/main/java/com/example/demo/controller/HealthController.java", lang: "java",
			hints: []string{"com.example.demo.common.ResponseUtil", "java.util.Map"}},
		fileSpec{path: "src/main/java/com/example/demo/common/ResponseUtil.java", lang: "java"},
	)
	if got, want := g.Neighbors("src/main/java/com/example/demo/controller/HealthController.java"),
		[]string{"src/main/java/com/example/demo/common/ResponseUtil.java"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Neighbors = %v, want %v", got, want)
	}
	if got, want := g.External("src/main/java/com/example/demo/controller/HealthController.java"), []string{"java.util.Map"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("External = %v, want %v", got, want)
	}
}

func TestTS_DefaultAtAliasAndRelative(t *testing.T) {
	g := build(t, Options{},
		fileSpec{path: "app/api/health/route.ts", lang: "typescript", hints: []string{"@/lib/format", "@/services/healthService", "react"}},
		fileSpec{path: "src/lib/format.ts", lang: "typescript"},
		fileSpec{path: "src/services/healthService.ts", lang: "typescript", hints: []string{"./util", "../lib/format.js"}},
		fileSpec{path: "src/services/util/index.ts", lang: "typescript"},
		fileSpec{path: "src/services/util.ts", lang: "typescript"},
	)

	if got, want := g.Neighbors("app/api/health/route.ts"), []string{"src/lib/format.ts", "src/services/healthService.ts"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("alias: got %v, want %v", got, want)
	}
	if got, want := g.External("app/api/health/route.ts"), []string{"react"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("external: got %v, want %v", got, want)
	}
	if got, want := g.Neighbors("src/services/healthService.ts"), []string{"src/lib/format.ts", "src/services/util.ts"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("relative: got %v, want %v", got, want)
	}
}

func TestTS_CustomPathsWithBaseURL(t *testing.T) {
	g := build(t, Options{BaseURL: ".", Paths: map[string][]string{"~/*": {"src/*"}}},
		fileSpec{path: "pages/index.tsx", lang: "typescript", hints: []string{"~/lib/format", "@/lib/format"}},
		fileSpec{path: "src/lib/format.ts", lang: "typescript"},
	)
	// With explicit paths the "@/*" fallback must not apply.
	if got, want := g.Neighbors("pages/index.tsx"), []string{"src/lib/format.ts"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Neighbors = %v, want %v", got, want)
	}
	if got, want := g.External("pages/index.tsx"), []string{"@/lib/format"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("External = %v, want %v", got, want)
	}
}

func TestDeterministicAcrossInputOrder(t *testing.T) {
	specs := []fileSpec{
		{path: "a.py", lang: "python", hints: []string{"b", "c", "os"}},
		{path: "b.py", lang: "python", hints: []string{"c"}},
		{path: "c.py", lang: "python", hints: []string{"a"}},
	}
	forward := build(t, Options{}, specs...)
	reversed := build(t, Options{}, specs[2], specs[1], specs[0])

	if !reflect.DeepEqual(forward.Paths(), reversed.Paths()) {
		t.Fatalf("Paths differ: %v vs %v", forward.Paths(), reversed.Paths())
	}
	for _, p := range forward.Paths() {
		if !reflect.DeepEqual(forward.Neighbors(p), reversed.Neighbors(p)) ||
			!reflect.DeepEqual(forward.Importers(p), reversed.Importers(p)) ||
			!reflect.DeepEqual(forward.External(p), reversed.External(p)) {
			t.Fatalf("edges for %s differ between input orders", p)
		}
	}
	if got, want := forward.Paths(), []string{"a.py", "b.py", "c.py"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Paths = %v, want %v", got, want)
	}
	if got := forward.ImportedBy("c.py"); got != 2 {
		t.Fatalf("ImportedBy(c.py) = %d, want 2", got)
	}
}

func TestSelfImportAndUnknownPathAreSafe(t *testing.T) {
	g := build(t, Options{},
		fileSpec{path: "a.py", lang: "python", hints: []string{"a"}},
	)
	if got := g.Neighbors("a.py"); len(got) != 0 {
		t.Fatalf("self import must not create an edge, got %v", got)
	}
	if g.Neighbors("missing.py") != nil || g.ImportedBy("missing.py") != 0 {
		t.Fatal("unknown path must yield empty results")
	}
}

func TestParseGoModule(t *testing.T) {
	raw := []byte("// header\nmodule \"example.com/fixture/go\" // trailing\n\ngo 1.23\n")
	if got, want := ParseGoModule(raw), "example.com/fixture/go"; got != want {
		t.Fatalf("ParseGoModule = %q, want %q", got, want)
	}
	if got := ParseGoModule([]byte("go 1.23\n")); got != "" {
		t.Fatalf("ParseGoModule without module = %q, want empty", got)
	}
}

func TestDuplicatePathsCollapse(t *testing.T) {
	files := []domain.SourceFile{
		{Path: "a.py", Language: "python"},
		{Path: "a.py", Language: "python"},
	}
	g := Build(files, map[string]domain.FileMetadata{}, Options{})
	if got, want := g.Paths(), []string{"a.py"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Paths = %v, want %v", got, want)
	}
}
