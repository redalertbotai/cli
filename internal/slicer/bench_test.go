package slicer

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/redalertbotai/red-alert-bot-cli/internal/domain"
)

// Performance benchmark for the slicer pipeline (AST extraction, import graph
// resolution and budgeted batch packing).
//
// How to run (fully offline, no network access):
//
//	go test -bench BenchmarkSlice500Files -benchmem -run '^$' ./internal/slicer/
//
// Targets (techspec §9/§11):
//   - Slicing ~500 source files must complete in < 2 s per operation.
//   - Peak resident memory must stay < 150 MB.
//
// The dataset is synthesized deterministically in memory, with a go.mod and a
// tsconfig.json written into t.TempDir / b.TempDir, so nothing is committed to
// the repository and no real codebase is read. The dataset is a set of 100
// cohesive import chains (entrypoint -> service -> repository -> util -> model),
// distributed across Go, Java, Python, TypeScript and JavaScript, so both the
// BFS packer and the per-language resolvers are exercised.
//
// TestPerformanceBudget checks the same targets with a generous margin and is
// skipped under `go test -short`.

const (
	benchChains       = 100 // number of import chains
	benchChainDepth   = 5   // roles per chain
	benchFileCount    = benchChains * benchChainDepth
	benchBudgetChars  = 50_000 // forces several batches so packing is measured
	benchTargetTime   = 2 * time.Second
	benchTargetMemory = 150 << 20 // 150 MB
	benchModule       = "example.com/bench"
)

var benchRoles = []string{"entrypoint", "service", "repository", "util", "model"}

// benchLanguages cycles the language of each chain so the dataset is multi-stack.
var benchLanguages = []string{"go", "java", "python", "typescript", "javascript"}

// writeBenchWorkspace creates go.mod and tsconfig.json in a temporary root and
// returns it. Only these two small metadata files touch the filesystem.
func writeBenchWorkspace(tb testing.TB) string {
	tb.Helper()
	root := tb.TempDir()
	goMod := fmt.Sprintf("module %s\n\ngo 1.23\n", benchModule)
	tsconfig := `{"compilerOptions": {"baseUrl": ".", "paths": {"@/*": ["./src/*"]}}}`
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte(goMod), 0o600); err != nil {
		tb.Fatalf("write go.mod: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "tsconfig.json"), []byte(tsconfig), 0o600); err != nil {
		tb.Fatalf("write tsconfig.json: %v", err)
	}
	return root
}

// benchDataset builds the deterministic ScanResult. It performs no I/O apart
// from the metadata files written by writeBenchWorkspace.
func benchDataset() domain.ScanResult {
	files := make([]domain.SourceFile, 0, benchFileCount)
	for c := 0; c < benchChains; c++ {
		lang := benchLanguages[c%len(benchLanguages)]
		for r := 0; r < benchChainDepth; r++ {
			rel, content := benchFile(c, r, lang)
			files = append(files, domain.SourceFile{
				Path:      rel,
				Language:  lang,
				SizeBytes: int64(len(content)),
				Content:   content,
			})
		}
	}
	return domain.ScanResult{
		Scope: domain.ScopeFull,
		Files: files,
		Manifests: []domain.ManifestFile{{
			Path:      "go.mod",
			Ecosystem: "go",
			SizeBytes: int64(len(fmt.Sprintf("module %s\n", benchModule))),
			Content:   []byte(fmt.Sprintf("module %s\n", benchModule)),
		}},
	}
}

// benchFile returns the relative path and content of role r of chain c.
// Each role imports the next role of the same chain, forming the cohesive chain.
func benchFile(c, r int, lang string) (string, []byte) {
	role := benchRoles[r]
	next := ""
	if r+1 < benchChainDepth {
		next = benchRoles[r+1]
	}
	switch lang {
	case "go":
		rel := fmt.Sprintf("go/c%03d/%s/%s.go", c, role, role)
		body := fmt.Sprintf("package %s\n\nimport \"%s/go/c%03d/%s\"\n\n// %s handles chain %d.\nfunc %s() {}\n",
			role, benchModule, c, next, role, c, role)
		if next == "" {
			body = fmt.Sprintf("package %s\n\n// %s terminal sink for chain %d.\nfunc %s() {}\n", role, role, c, role)
		}
		return rel, []byte(body)
	case "java":
		cls := capitalize(role)
		rel := fmt.Sprintf("src/main/java/com/bench/c%03d/%s/%s.java", c, role, cls)
		body := fmt.Sprintf("package com.bench.c%03d.%s;\n\n", c, role)
		if next != "" {
			body += fmt.Sprintf("import com.bench.c%03d.%s.%s;\n\n", c, next, capitalize(next))
		}
		body += fmt.Sprintf("public class %s {\n    public void run() {}\n}\n", cls)
		return rel, []byte(body)
	case "python":
		rel := fmt.Sprintf("py/c%03d/%s.py", c, role)
		body := fmt.Sprintf("# %s chain %d\n", role, c)
		if next != "" {
			body += fmt.Sprintf("from py.c%03d.%s import run as next_run\n", c, next)
		}
		body += "\n\ndef run():\n    return None\n"
		return rel, []byte(body)
	case "typescript":
		rel := fmt.Sprintf("src/ts/c%03d/%s.ts", c, role)
		body := fmt.Sprintf("// %s chain %d\n", role, c)
		if next != "" {
			body += fmt.Sprintf("import { run as nextRun } from './%s';\n", next)
		}
		body += "\nexport function run(): void {}\n"
		return rel, []byte(body)
	default: // javascript
		rel := fmt.Sprintf("src/js/c%03d/%s.js", c, role)
		body := fmt.Sprintf("// %s chain %d\n", role, c)
		if next != "" {
			body += fmt.Sprintf("const nextRun = require('./%s');\n", next)
		}
		body += "\nmodule.exports = { run() {} };\n"
		return rel, []byte(body)
	}
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// runBenchPipeline executes the full pipeline (extraction, graph, packing) once.
func runBenchPipeline(ctx context.Context, res domain.ScanResult, root string) (domain.BatchPlan, error) {
	return Slice(ctx, res, PackOptions{MaxPayloadChars: benchBudgetChars, Root: root})
}

// verifyBenchPlan asserts the invariants that must hold for the benchmark
// dataset: every file is placed, and no batch exceeds the budget.
func verifyBenchPlan(tb testing.TB, plan domain.BatchPlan) {
	tb.Helper()
	if plan.TotalFiles != benchFileCount {
		tb.Fatalf("planned files = %d, want %d (skipped=%d)", plan.TotalFiles, benchFileCount, len(plan.Skipped))
	}
	for _, b := range plan.Batches {
		if b.TotalChars > benchBudgetChars {
			tb.Fatalf("batch %d has %d chars, exceeds budget %d", b.Index, b.TotalChars, benchBudgetChars)
		}
	}
}

// BenchmarkSlice500Files measures the full slicer pipeline over 500 synthetic
// multi-stack files with cross-file import chains. Offline; see package notes above.
func BenchmarkSlice500Files(b *testing.B) {
	root := writeBenchWorkspace(b)
	res := benchDataset()
	ctx := context.Background()

	// Validate the dataset once, outside the timed region.
	plan, err := runBenchPipeline(ctx, res, root)
	if err != nil {
		b.Fatalf("warm-up slice: %v", err)
	}
	verifyBenchPlan(b, plan)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := runBenchPipeline(ctx, res, root); err != nil {
			b.Fatalf("slice: %v", err)
		}
	}
}

// TestPerformanceBudget asserts the techspec targets with a generous margin
// (3x the time target) so it stays stable on shared CI runners. It is skipped
// under -short. It also reports the peak heap observed during the run.
func TestPerformanceBudget(t *testing.T) {
	if testing.Short() {
		t.Skip("performance budget skipped in -short mode")
	}
	root := writeBenchWorkspace(t)
	res := benchDataset()
	ctx := context.Background()

	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)

	start := time.Now()
	plan, err := runBenchPipeline(ctx, res, root)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("slice: %v", err)
	}
	runtime.ReadMemStats(&after)

	verifyBenchPlan(t, plan)

	allocated := after.TotalAlloc - before.TotalAlloc
	t.Logf("500-file slice: elapsed=%s batches=%d alloc=%d KiB heap_sys=%d KiB",
		elapsed, len(plan.Batches), allocated/1024, after.HeapSys/1024)

	if limit := 3 * benchTargetTime; elapsed > limit {
		t.Errorf("elapsed %s exceeds margin %s (target %s)", elapsed, limit, benchTargetTime)
	}
	if after.HeapSys > 3*benchTargetMemory {
		t.Errorf("heap_sys %d bytes exceeds margin %d bytes (target %d)", after.HeapSys, 3*benchTargetMemory, benchTargetMemory)
	}
}
