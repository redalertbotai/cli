// Package slicer is the stable facade over the AST slicing pipeline. It turns a
// domain.ScanResult into a deterministic domain.BatchPlan by running three
// stages in order: per-file extraction (slicer/ast), import graph construction
// (slicer/graph) and budgeted batch packing (slicer/packer).
//
// This package is the only one that touches the filesystem on behalf of the
// pipeline: it reads root/tsconfig.json to load TypeScript path aliases. All
// other inputs are taken from the in-memory ScanResult. No network access
// happens here. Parsing is sequential and honours ctx between files.
//
// The exported surface (PackOptions, Build, PackBatches, Slice) is the entry
// point for the CLI dry-run and for the submission phase; internal subpackages
// are not meant to be imported directly by callers outside this module area.
package slicer

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/redalertbotai/cli/internal/domain"
	"github.com/redalertbotai/cli/internal/slicer/ast"
	"github.com/redalertbotai/cli/internal/slicer/crosscut"
	"github.com/redalertbotai/cli/internal/slicer/graph"
	"github.com/redalertbotai/cli/internal/slicer/packer"
)

const maxTSConfigBytes = 1 << 20

// PackOptions configures a slicing run.
//
// MaxPayloadChars is the per-batch character budget; values <= 0 select
// packer.DefaultMaxPayloadChars. EnvelopeChars reserves the serialized request
// envelope around the files and manifests arrays; values <= 0 select
// packer.DefaultEnvelopeChars. Parser extracts role and import hints per
// file; nil selects the Tree-sitter backed parser in slicer/ast. Logger receives
// high-level diagnostics only (counts and timings) and never file content; nil
// discards logs. Root is the workspace directory used to locate tsconfig.json;
// an empty Root skips alias loading and the fallback "@/*" -> "./src/*" applies.
type PackOptions struct {
	MaxPayloadChars int
	EnvelopeChars   int
	MaxFiles        int
	MaxManifests    int
	Parser          domain.Parser
	Logger          *slog.Logger
	Root            string
}

// Sliced is the intermediate result of Build: the import graph plus the inputs
// the packer needs to emit content-bearing batches. It is immutable after Build
// returns and can be packed more than once with different budgets.
type Sliced struct {
	graph *graph.Graph
	files []domain.SourceFile
	metas map[string]domain.FileMetadata
}

// astParser adapts the Tree-sitter extractor to domain.Parser.
type astParser struct{}

func (astParser) Extract(rel string, content []byte) (domain.FileMetadata, error) {
	return ast.Extract(rel, content)
}

// Build extracts metadata for every source file in res, resolves the import
// graph and returns it as a Sliced value. Extraction errors for individual
// files are not fatal: the file is kept as a shared leaf and a warning is
// logged with its path only. Cancellation is observed between files.
func Build(ctx context.Context, res domain.ScanResult, opts PackOptions) (Sliced, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	logger := loggerOrDiscard(opts.Logger)
	parser := opts.Parser
	if parser == nil {
		parser = astParser{}
	}

	start := time.Now()
	metas := make(map[string]domain.FileMetadata, len(res.Files))
	for _, f := range res.Files {
		if err := ctx.Err(); err != nil {
			return Sliced{}, fmt.Errorf("slice workspace: %w", err)
		}
		if f.ContextOnly {
			// Project documentation is transversal context only: it has no
			// symbols or imports and is never part of the import graph.
			metas[f.Path] = domain.FileMetadata{Role: domain.RoleConfig, ContextKind: domain.ContextKindDocs}
			continue
		}
		if f.ContextConfig {
			// Curated configuration is primary (analyzed in its own batch) and
			// also a context candidate. It keeps symbols/imports when its language
			// has a parser; otherwise its metadata stays empty.
			var meta domain.FileMetadata
			if parser != nil && hasParser(f.Language) {
				if m, err := parser.Extract(f.Path, f.Content); err == nil {
					meta = m
				} else {
					logger.Warn("config extraction failed; using empty metadata", "path", f.Path, "language", f.Language)
				}
			}
			meta.Role = domain.RoleConfig
			meta.ContextKind = domain.ContextKindConfig
			metas[f.Path] = meta
			continue
		}
		if isInfraLanguage(f.Language) {
			// Infrastructure files are configuration: they get a fixed config
			// role and no metadata, and are never parsed by Tree-sitter.
			metas[f.Path] = domain.FileMetadata{Role: domain.RoleConfig}
			continue
		}
		meta, err := parser.Extract(f.Path, f.Content)
		if err != nil {
			logger.Warn("file extraction failed; using shared fallback", "path", f.Path, "language", f.Language)
			meta = domain.FileMetadata{Role: domain.RoleShared}
		}
		meta.ContextKind = crosscut.Classify(f.Path, f.Language, meta)
		metas[f.Path] = meta
	}
	parseMS := time.Since(start).Milliseconds()

	opt, err := resolveGraphOptions(opts.Root, res.Manifests)
	if err != nil {
		return Sliced{}, fmt.Errorf("resolve repository options: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return Sliced{}, fmt.Errorf("slice workspace: %w", err)
	}

	// Only primary files enter the import graph; documentation is context only.
	primaries := make([]domain.SourceFile, 0, len(res.Files))
	for _, f := range res.Files {
		if !f.ContextOnly {
			primaries = append(primaries, f)
		}
	}
	g := graph.Build(primaries, metas, opt)
	logger.Debug("slicer graph built",
		"files", len(g.Paths()),
		"parse_ms", parseMS,
	)
	return Sliced{graph: g, files: res.Files, metas: metas}, nil
}

// PackBatches packs an already built Sliced graph into budgeted batches. It is
// deterministic for identical inputs. A source file whose cost alone exceeds the
// budget is truncated to fit and a warning is logged with path and byte counts;
// curated infrastructure files and manifests whose cost alone exceeds the budget
// are listed in Skipped with domain.SkipReasonBatchBudget and are never
// truncated.
func PackBatches(sl Sliced, manifests []domain.ManifestFile, opts PackOptions) (domain.BatchPlan, error) {
	if sl.graph == nil {
		return domain.BatchPlan{}, fmt.Errorf("pack batches: sliced graph is not built")
	}
	logger := loggerOrDiscard(opts.Logger)
	budget := opts.MaxPayloadChars
	if budget <= 0 {
		budget = packer.DefaultMaxPayloadChars
	}

	start := time.Now()
	plan, err := packer.PackBatches(sl.graph, sl.files, sl.metas, manifests, packer.Options{
		MaxPayloadChars: budget,
		EnvelopeChars:   opts.EnvelopeChars,
		MaxFiles:        opts.MaxFiles,
		MaxManifests:    opts.MaxManifests,
	})
	if err != nil {
		return domain.BatchPlan{}, fmt.Errorf("pack batches: %w", err)
	}
	originalLen := make(map[string]int, len(sl.files))
	for _, f := range sl.files {
		originalLen[f.Path] = len(f.Content)
	}
	warnedTruncated := map[string]bool{}
	for _, batch := range plan.Batches {
		for _, f := range batch.Files {
			if orig, ok := originalLen[f.Path]; ok && len(f.Content) < orig && !warnedTruncated[f.Path] {
				warnedTruncated[f.Path] = true
				logger.Warn("file truncated to fit batch budget",
					"path", f.Path,
					"original_bytes", orig,
					"kept_bytes", len(f.Content),
				)
			}
		}
	}
	for _, s := range plan.Skipped {
		logger.Warn("file skipped by batch budget", "path", s.Path, "reason", string(s.Reason))
	}
	logger.Debug("slicer batches packed",
		"batches", len(plan.Batches),
		"chars", plan.TotalChars,
		"skipped", len(plan.Skipped),
		"pack_ms", time.Since(start).Milliseconds(),
	)
	return plan, nil
}

// Slice runs the full pipeline: Build followed by PackBatches. It returns the
// deterministic batch plan for res under opts.
func Slice(ctx context.Context, res domain.ScanResult, opts PackOptions) (domain.BatchPlan, error) {
	sl, err := Build(ctx, res, opts)
	if err != nil {
		return domain.BatchPlan{}, err
	}
	return PackBatches(sl, res.Manifests, opts)
}

// resolveGraphOptions derives repository-level resolution inputs. The Go module
// path comes from the go.mod manifest already held in memory. TypeScript aliases
// come from root/tsconfig.json when a root is given and the file exists; a
// missing tsconfig is not an error and falls back to the default alias map.
func resolveGraphOptions(root string, manifests []domain.ManifestFile) (graph.Options, error) {
	var opt graph.Options
	for _, m := range manifests {
		if filepath.ToSlash(m.Path) == "go.mod" {
			opt.GoModule = graph.ParseGoModule(m.Content)
			break
		}
	}
	if root == "" {
		return opt, nil
	}
	root = filepath.Clean(root)
	tsconfig := filepath.Join(root, "tsconfig.json")
	rel, err := filepath.Rel(root, tsconfig)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return opt, nil
	}
	info, err := os.Lstat(tsconfig)
	if err != nil {
		if os.IsNotExist(err) {
			return opt, nil
		}
		return graph.Options{}, fmt.Errorf("read tsconfig.json: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return opt, nil
	}
	f, err := os.Open(tsconfig)
	if err != nil {
		if os.IsNotExist(err) {
			return opt, nil
		}
		return graph.Options{}, fmt.Errorf("read tsconfig.json: %w", err)
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxTSConfigBytes))
	if err != nil {
		return graph.Options{}, fmt.Errorf("read tsconfig.json: %w", err)
	}
	opt.BaseURL, opt.Paths = ast.LoadTSAliases(raw)
	return opt, nil
}

// hasParser reports whether language has a Tree-sitter grammar in the AST layer.
// Languages without a grammar still receive a config role and empty metadata.
func hasParser(language string) bool {
	switch strings.ToLower(language) {
	case "go", "java", "python", "typescript", "javascript", "tsx", "jsx":
		return true
	default:
		return false
	}
}

// isInfraLanguage reports whether language is an infrastructure/configuration
// language whose files are classified as RoleConfig without AST parsing.
func isInfraLanguage(language string) bool {
	switch language {
	case "yaml", "dockerfile", "shell", "powershell":
		return true
	default:
		return false
	}
}

func loggerOrDiscard(l *slog.Logger) *slog.Logger {
	if l != nil {
		return l
	}
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}
