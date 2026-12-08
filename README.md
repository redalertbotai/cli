# redalert — Red Alert Bot CLI

`redalert` is the official cross-platform command-line client for
[Red Alert Bot](https://redalertbot.ai). It runs locally as a stateless client:
it walks a workspace, detects the stacks and dependency manifests in use, and
prepares code slices for analysis. Source code is never written to disk by the
client and never logged.

Status: the offline inventory (`scan --dry-run`), the offline code slicing that
groups files into analysis batches, credential management (`auth`), and the
online scan flow — auth-status handshake, batch submission with a bounded worker
pool, polling to a terminal state, progress on stderr, the `>5`-batch `--yes`
guard, and the consolidated report with the `--fail-on` gate — in `terminal`,
`markdown`, `json` and `sarif` formats — are implemented.

## Requirements

- Go 1.23 or newer.
- CGO enabled (`CGO_ENABLED=1`, the Go default on most hosts). The AST parser
  uses Tree-sitter through its C bindings, so the build fails without a C
  toolchain when CGO is disabled.
- `git` on `PATH` is optional; it is only needed for `--diff` and `--staged`.

## Build

```sh
CGO_ENABLED=1 go build -o bin/redalert ./cmd/redalert
```

Build with version metadata (see [Version](#version)):

```sh
go build -ldflags "-X github.com/redalertbotai/cli/internal/cli.Version=1.0.0 \
  -X github.com/redalertbotai/cli/internal/cli.Commit=$(git rev-parse --short HEAD) \
  -X github.com/redalertbotai/cli/internal/cli.Date=$(date -u +%Y-%m-%dT%H:%M:%SZ)" \
  -o bin/redalert ./cmd/redalert
```

## Test, vet and lint

The test suite is fully offline: HTTP behaviour is exercised with
`net/http/httptest` and fixtures under `testdata/`. Git-dependent tests skip
when `git` is not installed.

```sh
go test -race ./...
go vet ./...
golangci-lint run
```

The same checks run in `.github/workflows/ci.yml` (build, test, vet and lint),
without secrets and without any network call to the Red Alert Bot API or to LLM
providers.

## Usage

```sh
./bin/redalert --help
./bin/redalert version
./bin/redalert scan --help
```

Global flags: `--verbose` (debug logs on stderr) and `--quiet` (warnings and
errors only). If both are set, `--verbose` takes precedence.

### Authentication

| Command | Purpose |
|---------|---------|
| `redalert auth login [--api-key <key>] [--api-url <url>]` | Store the API key in `~/.redalert/config.yaml` (mode `0600`). Without `--api-key`, a hidden terminal prompt asks for it. |
| `redalert auth logout` | Remove the stored API key from the config file. |
| `redalert auth status` | Show whether a key is configured and its source: flag, env, file or none. |

No `auth` subcommand contacts the network. The config directory can be moved
with `REDALERT_HOME`. The `REDALERT_API_KEY` environment variable takes
precedence over the stored key; prefer it or the hidden prompt over
`--api-key` so the key does not end up in shell history.

### `scan`

```sh
./bin/redalert scan --path . --dry-run
./bin/redalert scan --diff origin/main --dry-run
./bin/redalert scan --staged --dry-run --out inventory.txt
./bin/redalert scan --fail-on high --concurrency 5 --yes
./bin/redalert scan --format json --fail-on high --yes > report.json
```

| Flag | Default | Description |
|------|---------|-------------|
| `--path` | `.` | Workspace directory to scan. |
| `--diff <base-ref>` | — | Scan only files changed between `<base-ref>` and HEAD. Mutually exclusive with `--staged`. |
| `--staged` | `false` | Scan only files staged in the git index. Mutually exclusive with `--diff`. |
| `--fail-on` | `high` | Lowest severity that makes the command fail: `critical`, `high`, `medium`, `low` or `none`. Exit code `2` when findings meet or exceed it. |
| `--format` | `terminal` | Report format: `terminal`, `markdown`, `json` or `sarif`. With `--dry-run` only `terminal` is rendered. See [Report formats](#report-formats). |
| `--out <file>` | — | Write the report to a file instead of stdout. The file is created with mode `0600` (owner read/write only) and its parent directories are created when missing; a confirmation line `Report saved to <file>` goes to stderr and stdout stays empty. Works for dry-run and online scans. |
| `--no-color` | `false` | Disable ANSI colors in terminal reports. The `NO_COLOR` environment variable has the same effect. Colors are also off when stdout is not a terminal and whenever `--out` is set. |
| `--api-url` | unset | API base URL. HTTPS is required; plain HTTP is accepted only for `localhost` and `127.0.0.1`. |
| `--max-payload-chars` | `500000` | Maximum serialized characters per analysis batch, counting file contents, manifests and a fixed per-item JSON overhead. The effective budget is the smaller of this value and the server-reported ceiling. Files that exceed the budget on their own are skipped with reason `batch_budget_exceeded`. Must be positive. |
| `--concurrency` | `3` | Number of analysis batches submitted in parallel, from `1` to `10`. |
| `--poll-timeout` | `305s` | Maximum time to wait for each batch analysis to reach a terminal state. Must be positive. |
| `--yes`, `-y` | `false` | Submit without the confirmation prompt. Without it, a plan with more than 5 batches requires an interactive terminal and an explicit confirmation; a non-interactive run fails before submitting anything. |
| `--llm-base-url` | — | BYOK: base URL of your own LLM endpoint. |
| `--llm-api-key` | — | BYOK: API key for your LLM endpoint. Kept in memory for the invocation; never persisted or logged. |
| `--llm-model` | — | BYOK: model name for your LLM endpoint. |
| `--dry-run` | `false` | Render the offline batch plan (scope, stacks, batches with their files, roles and sizes, attached manifests, coverage, and skipped entries by reason). Makes no network request. |

BYOK flags are all-or-none: `--llm-base-url`, `--llm-api-key` and `--llm-model`
must be provided together, otherwise the command fails before any work starts.

Dry runs never print file contents.

#### Report formats

Online scans produce one consolidated report that merges code findings and
software composition analysis (SCA) dependency vulnerabilities, deduplicated by
fingerprint, with a coverage summary (files and manifests scanned, batches
executed and completed, skipped entries). The report is the same for every
format:

- `terminal` (default): human-readable summary; ANSI colors only on a TTY.
- `markdown`: Markdown report with the same sections and coverage summary.
- `json`: versioned machine-readable report (`schemaVersion` `1.0`); empty
  collections are `[]`, never `null`.
- `sarif`: SARIF v2.1.0 log for code-scanning tools.

The `--fail-on` gate is applied after the report is written, so an `--out` file
is available even when the command exits with code `2`.

### Code slicing and batches

Before a dry run is printed, `scan` slices the scanned source files into
analysis batches. The pipeline runs offline in three stages:

1. **Extraction** (`internal/slicer/ast`): Tree-sitter parses each supported
   file (`.go`, `.java`, `.py`, `.ts`, `.tsx`, `.js`, `.jsx`, `.mjs` and
   `.cjs`) and collects its imports, symbols and a role: `entrypoint`,
   `service`, `repository`, `config` or `shared`. Files without a supported
   grammar, or whose role cannot be inferred, get the role `shared`.
2. **Import graph** (`internal/slicer/graph`): import hints are resolved to
   in-repo files. Go imports resolve through the module path in `go.mod`, Java
   through dotted package paths, Python through relative and package imports,
   and JS/TS through relative paths and `tsconfig.json` aliases. Only
   `tsconfig.json` at the workspace root is read; without it the default alias
   `@/*` maps to `./src/*`. No network access is involved.
3. **Packing** (`internal/slicer/packer`): files are grouped so that an
   entrypoint stays with the services and repositories it imports whenever the
   budget allows. Manifests are attached only to batches whose languages match
   their ecosystem (for example `go.mod` to Go, `package.json` to npm).

Each batch's size is the sum of file contents plus manifest contents, plus a
fixed overhead of 128 characters per item to cover JSON keys and escaping. The
budget is set by `--max-payload-chars`. A file that cannot fit in any batch on
its own is not truncated; it is listed as skipped with reason
`batch_budget_exceeded` and appears in the coverage line of the dry-run report.

The dry-run report lists the batch count, the budget, and for each batch its
file and manifest counts, character total and roles, followed by a coverage
summary (`source files X/Y in batches; manifests X/Y attached`).

Submission to the API is not part of this stage; the batch plan is only
computed and printed.

### Version

```sh
./bin/redalert version
# redalert dev (commit none, built unknown)
```

The version, commit SHA and build date are set at link time with `-ldflags "-X"`
on these variables in `internal/cli`:

- `github.com/redalertbotai/cli/internal/cli.Version`
- `github.com/redalertbotai/cli/internal/cli.Commit`
- `github.com/redalertbotai/cli/internal/cli.Date`

Unreleased builds default to `dev`, `none` and `unknown`.

## Exit codes

| Code | Meaning |
|------|---------|
| `0` | Success. |
| `1` | Error: invalid usage or flags, configuration or I/O failure, or runtime error. |
| `2` | Findings meet or exceed the `--fail-on` severity. |

## Environment variables

| Variable | Purpose |
|----------|---------|
| `REDALERT_API_KEY` | API key; overrides the key stored by `auth login`. |
| `REDALERT_HOME` | Alternative configuration directory (default `~/.redalert`). |

## Known limitations

- **Ignore rules are partial.** The walker honours `.gitignore` and
  `.redalertignore` files and a built-in sensitive-file blocklist, but it is not
  a full reimplementation of git's ignore semantics. Review the `--dry-run`
  inventory before relying on the scope of a scan, and add a `.redalertignore`
  entry for any path that must never be included.
- **Sensitive-file blocklist is unconditional.** `.env`, `.env.*`, `*.pem`,
  `*.key`, `*.p12`, `*.pfx`, `id_rsa*`, `id_ed25519*` and `*.credentials` are
  always skipped, and this cannot be disabled by ignore files.

## Security

- Credentials and source snippets are never written to logs, including under
  `--verbose`.
- The config file is written with `0600` permissions inside a `0700` directory.
- The BYOK key is never written to disk.
