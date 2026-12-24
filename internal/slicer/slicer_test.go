package slicer

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/redalertbotai/cli/internal/domain"
	"github.com/redalertbotai/cli/internal/scanner"
	"github.com/redalertbotai/cli/internal/testutil"
)

func scanFixture(t *testing.T, name string) (domain.ScanResult, string) {
	t.Helper()
	base, err := testutil.FixtureDir()
	if err != nil {
		t.Fatalf("fixture dir: %v", err)
	}
	root := filepath.Join(base, name)
	res, err := scanner.Scan(context.Background(), scanner.ScanOptions{Root: root, Scope: domain.ScopeFull})
	if err != nil {
		t.Fatalf("scan %s: %v", name, err)
	}
	return res, root
}

func TestSliceRespectsBudgetAndIsDeterministic(t *testing.T) {
	for _, name := range []string{"java-spring", "python-fastapi", "node-express", "node-nextjs", "go"} {
		t.Run(name, func(t *testing.T) {
			res, root := scanFixture(t, name)
			opts := PackOptions{MaxPayloadChars: 4000, Root: root}
			a, err := Slice(context.Background(), res, opts)
			if err != nil {
				t.Fatalf("slice: %v", err)
			}
			b, err := Slice(context.Background(), res, opts)
			if err != nil {
				t.Fatalf("slice again: %v", err)
			}
			if !reflect.DeepEqual(a, b) {
				t.Fatalf("non-deterministic plan")
			}
			for _, batch := range a.Batches {
				if batch.TotalChars > opts.MaxPayloadChars {
					t.Fatalf("batch exceeds budget: %d > %d", batch.TotalChars, opts.MaxPayloadChars)
				}
			}
		})
	}
}

func TestSliceTruncatesOversizedSourceFilesWithWarning(t *testing.T) {
	res, root := scanFixture(t, "go")
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	const budget = 700
	plan, err := Slice(context.Background(), res, PackOptions{MaxPayloadChars: budget, Root: root, Logger: logger})
	if err != nil {
		t.Fatalf("slice: %v", err)
	}
	if !strings.Contains(buf.String(), "file truncated to fit batch budget") {
		t.Fatalf("missing truncation warning in logs: %s", buf.String())
	}
	for _, b := range plan.Batches {
		if b.TotalChars > budget {
			t.Fatalf("batch %d exceeds budget: %d > %d", b.Index, b.TotalChars, budget)
		}
	}
	for _, s := range plan.Skipped {
		if s.Reason != domain.SkipReasonBatchBudget {
			t.Fatalf("unexpected skip reason %q for %s", s.Reason, s.Path)
		}
	}
}

func TestSliceCancelledContext(t *testing.T) {
	res, root := scanFixture(t, "go")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Slice(ctx, res, PackOptions{Root: root}); err == nil {
		t.Fatal("expected cancellation error")
	}
}

func TestPackBatchesRequiresBuiltGraph(t *testing.T) {
	if _, err := PackBatches(Sliced{}, nil, PackOptions{}); err == nil {
		t.Fatal("expected error for unbuilt graph")
	}
}

func TestSliceLogsNoContent(t *testing.T) {
	res, root := scanFixture(t, "node-nextjs")
	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	if _, err := Slice(context.Background(), res, PackOptions{Root: root, Logger: logger}); err != nil {
		t.Fatalf("slice: %v", err)
	}
	out := buf.String()
	for _, f := range res.Files {
		if len(f.Content) > 0 && strings.Contains(out, string(f.Content)) {
			t.Fatalf("log output leaks file content for %s", f.Path)
		}
	}
	var sink map[string]any
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if line == "" {
			continue
		}
		if err := json.Unmarshal([]byte(line), &sink); err != nil {
			t.Fatalf("log line is not JSON: %v", err)
		}
	}
}

func TestSliceAppliesTSAliases(t *testing.T) {
	res, root := scanFixture(t, "node-nextjs")
	sl, err := Build(context.Background(), res, PackOptions{Root: root})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	g := sl.graph
	if g == nil || len(g.Paths()) == 0 {
		t.Fatal("expected non-empty graph")
	}

	route := filepath.ToSlash("app/api/health/route.ts")
	neighbors := map[string]bool{}
	for _, n := range g.Neighbors(route) {
		neighbors[filepath.ToSlash(n)] = true
	}
	for _, want := range []string{"src/services/healthService.ts", "src/lib/format.ts"} {
		if !neighbors[want] {
			t.Fatalf("alias import %q not resolved as internal neighbor of %q; neighbors=%v", want, route, g.Neighbors(route))
		}
	}
	for _, ext := range g.External(route) {
		if strings.HasPrefix(ext, "@/") {
			t.Fatalf("alias import %q leaked as external instead of resolving internally", ext)
		}
	}
}
