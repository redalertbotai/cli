# redalert — Red Alert Bot CLI

[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)
[![Release](https://img.shields.io/github/v/release/redalertbotai/cli)](https://github.com/redalertbotai/cli/releases)
[![CI](https://github.com/redalertbotai/cli/actions/workflows/ci.yml/badge.svg)](https://github.com/redalertbotai/cli/actions/workflows/ci.yml)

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

## Overview

Red Alert Bot analyses code for application-security issues. The CLI is the
local half of that flow: it prepares what to send and renders what comes back,
and it keeps no state of its own beyond the API key you choose to store.

- **Local scanning:** walks a workspace or a git diff, applying `.gitignore`,
  `.redalertignore` and a built-in sensitive-file blocklist.
- **Offline preparation:** detects stacks and dependency manifests, slices the
  source into cohesive analysis batches, and can print that plan without any
  network request (`--dry-run`).
- **Online analysis:** submits batches to the Red Alert Bot API through a bounded
  worker pool, polls each analysis to a terminal state, and consolidates the
  findings and dependency (SCA) results into one report.
- **CI-friendly output:** terminal, Markdown, JSON and SARIF v2.1.0 reports, and
  a `--fail-on` severity gate with a dedicated exit code.

## Architecture

`redalert` is a stateless, zero-retention client. Each `scan` runs as a single
pipeline and then exits:

```text
workspace / git diff
  └─► scanner   walk files, apply ignore rules and the sensitive blocklist,
                detect stacks and manifests
  └─► slicer    extract imports and symbols (Tree-sitter), assign roles,
                detect transversal controls, resolve in-repo imports, pack
                cohesive batches and inject budget-aware context
  └─► client    authenticate, submit batches (bounded concurrency, then
                single-flight pacing after an HTTP 429, Retry-After aware),
                retry unaccepted submissions, poll to terminal state
  └─► report    deduplicate by fingerprint, merge code and SCA findings,
                render the report, apply the --fail-on gate
```

Guarantees that follow from this design:

- Source code is read from disk only to build batches and is sent only to the
  Red Alert Bot API. It is not written to any local file or log, including under
  `--verbose`.
- Sensitive files (`.env`, `.env.*`, `*.pem`, `*.key`, `*.p12`, `*.pfx`,
  `id_rsa*`, `id_ed25519*`, `*.credentials`) are never opened.
- The only local state is the optional configuration file
  `~/.redalert/config.yaml`, written with mode `0600`.
- The API endpoint must use HTTPS. Plain HTTP is accepted only for `localhost`
  and `127.0.0.1`, for local testing.

## Installation

Pick one channel. Every release is published with a `checksums.txt` file
containing SHA-256 digests of its archives.

### Install script (Linux and macOS)

```sh
curl -fsSL https://raw.githubusercontent.com/redalertbotai/cli/main/scripts/install.sh | sh
```

The script detects your OS and architecture, downloads the matching archive
and `checksums.txt`, verifies the digest, and only then installs the binary. It
installs to `INSTALL_DIR` when set, otherwise to `~/.local/bin`. Set `VERSION`
to pin a release; the default is the latest one. If the destination is not on
your `PATH`, the script prints the exact `export PATH` line and the shell
configuration file to add it to.

### Install script (Windows PowerShell)

```powershell
irm https://raw.githubusercontent.com/redalertbotai/cli/main/scripts/install.ps1 | iex
```

The script downloads the Windows archive and `checksums.txt`, compares the
SHA-256 hash with `Get-FileHash`, and aborts on any mismatch. It installs to
`%LOCALAPPDATA%\Programs\redalert\bin` and adds that directory to your user
`PATH` when it is missing.

### GitHub Releases

Download the archive for your platform from the
[Releases page](https://github.com/redalertbotai/cli/releases),
check it against `checksums.txt`, extract it and put `redalert` on your `PATH`.
Archives include the `LICENSE` and this `README.md`.

### Docker (GHCR)

The image is published to GitHub Container Registry. It runs `redalert` as a
non-root user with the workspace at `/workspace`:

```sh
docker run --rm -v "$PWD:/workspace" \
  -e REDALERT_API_KEY \
  ghcr.io/redalertbotai/cli:latest scan --dry-run
```

Pass the API key through the environment (`-e REDALERT_API_KEY`) rather than as
a command-line flag. The image is based on Debian (glibc); Alpine-based images
are not supported.

### Go toolchain

```sh
go install github.com/redalertbotai/cli/cmd/redalert@latest
```

This requires Go 1.23+ and `CGO_ENABLED=1` with a C toolchain, because the AST
parser links Tree-sitter. Binaries built this way report the `dev` version (see
[Version](#version)).

## Quick start

```sh
# 1. Store your API key (hidden prompt; the key is written with mode 0600).
redalert auth login

# 2. Confirm the key source without contacting the network.
redalert auth status --offline

# 3. Inspect what would be scanned, offline.
redalert scan --dry-run

# 4. Run the scan. Fails with exit code 2 on high or critical findings.
redalert scan --fail-on high

# 5. Write a SARIF report for code-scanning tools.
redalert scan --format sarif --out redalert.sarif
```

Use `--yes` in CI to skip the confirmation prompt that appears when a plan has
more than 5 batches. A non-interactive run without `--yes` fails before
submitting anything in that case.

## Online analysis 

Before any batch is submitted, `scan` calls `GET /v1/cli/auth/status` and
`GET /v1/analysis/ingress-limits` (both authenticated with the same Bearer API
key) and applies these guards:

- **`.git/` is always ignored.** The `.git` directory is skipped during the
  walk, in any depth, for full, `--diff` and `--staged` scans. Its files are not
  opened and do not appear in the *Skipped Files* section of the report.
  Built-in defaults also ignore dependency and environment directories such as
  `node_modules`, `vendor`, `target`, `.venv`, `__pycache__`, `dist` and
  `build`, plus test files (`*_test.go`, `*_test.py`, `*.test.*`, `*.spec.*`,
  `__tests__/`) and fixture trees (`testdata/`, `fixtures/`) at any depth, so
  tests and fixtures do not consume the analysis budget; use `.redalertignore`
  to re-include a path if needed.
- **`TRIAL` plan.** If the plan is `TRIAL` and `--concurrency` was not set, the
  concurrency is reduced to `1` and a warning is printed on stderr. If you set
  `--concurrency` above `1` explicitly, the value is kept and a warning is
  printed that it may trigger `429` responses.
- **Quota check.** If `quotaRemaining` is known and lower than the number of
  batches the scan needs, the command aborts with `insufficient quota` before
  submitting any batch, so no quota is consumed partially. Exit code `1`.
- **Dynamic batch sizing (no hardcoded ceiling).** The per-batch character
  budget comes from `maxDiffChars` returned by
  `GET /v1/analysis/ingress-limits`, with a 15% safety margin under
  `maxPayloadChars`: `min(maxDiffChars, floor(maxPayloadChars * 0.85))`. The
  budget is never above the API's 2,000,000-byte uncompressed payload ceiling.
  `250,000` characters is used **only as a fallback** when the ingress endpoint
  is unavailable or omits `maxDiffChars`. `--max-batch-chars` /
  `REDALERT_MAX_BATCH_CHARS` can lower the budget explicitly and is clamped to
  the API value when the API reports one. Every batch also obeys the API guard
  ceilings of at most **200 files** and **50 manifests**.
- **Oversized single files.** If one source file alone exceeds the batch budget,
  its content is truncated to fit the remaining budget and a clear warning is
  logged; it is never silently discarded. Curated infrastructure files
  (`--include-infra`) and manifests that cannot fit are never truncated: they
  are listed as skipped with reason `batch_budget_exceeded`.
- **Gzip request compression.** Every batch payload is gzip-compressed in
  memory (`Content-Encoding: gzip`) before upload; `--no-compression` sends
  plain JSON for troubleshooting. The compressed buffer is reused on retries.
  The character budget and the API's 2,000,000-byte ceiling are always measured
  on the **uncompressed** JSON, and a batch still consumes one quota unit once
  accepted.
- **Rate limits are an expected flow.** HTTP `429` responses are part of the
  normal flow of a plan with more analysis batches than the tenant burst: they
  are returned before queueing and quota, so they do not consume quota. Once a
  non-quota `429` is seen, the client switches to a **single-flight pacing**
  mode that submits at most one batch per learned window — computed from
  `retryAfterSeconds` (body), then `Retry-After` (seconds or HTTP-date), with a
  `1s` fallback — so workers do not stampede the server. `X-RateLimit-Limit`
  does **not** lower the configured concurrency. A quota `429`
  (`PR_ANALYSIS_QUOTA_EXCEEDED_EXCEPTION`) is terminal and is never retried.
- **Own wait budget.** `--max-rate-wait` (default `5m`) limits the wait each
  batch accumulates from `429` responses **it received itself**; time spent in
  the pacing queue or in a cooldown opened by another batch is not charged to
  it. A batch that exhausts its own budget fails with `RATE_LIMITED` and may be
  retried by `--retry-failed-batches`. A batch that was accepted (returned an
  `analysisUuid`) is never resubmitted, so quota is not charged twice.
- **Retries with backoff.** HTTP `503` responses and transport failures are
  retried with exponential backoff, honoring the `Retry-After` header (seconds
  or HTTP-date) up to the configured cap. Other terminal `4xx` responses are
  never retried.
- **Source handling.** Compression happens only in RAM. No `.gz` or other
  temporary file is written to disk, source code is sent only to the Red Alert
  Bot API, and nothing is retained locally after the run.

### Scan progress and logs

During an online scan, `scan` writes a friendly progress line to **stderr**
(never stdout, which carries the report; `--out` is unaffected). It covers the
whole run by phase, then the batch analysis:

- **Phases:** `Preparing analysis...`, `Scanning workspace...`,
  `Planning batches...`, `Analyzing batches ...`, `Rendering report...`.
- **Analysis counters:** completed/total batches, a percentage, and completed,
  failed and pending counts. Example (`en`):
  `Analyzing batches 7/15 (46%) · 7 completed · 0 failed · 8 pending`;
  with `--lang pt-br`:
  `Analisando lotes 7/15 (46%) · 7 concluídos · 0 falhas · 8 pendentes`.
  "Completed" counts batches that finished successfully; failures are counted
  separately so they never mask progress.
- **Rate-limit wait:** while the client is waiting for a token, the line shows a
  friendly countdown instead, for example
  `Waiting for API rate limit: next submission in ~01:57 · 8 pending`
  (`Aguardando liberação da API (rate limit): próximo envio em ~01:57 · 8 pendentes`).
  Technical fields such as batch index, `rate_limit_wait_ms` or error codes are
  never shown here; they are diagnostics.
- **Retry rounds:** an extra round is announced, for example
  `Retrying unaccepted batches (round 1/1): 1 pending`.
- **TTY vs non-TTY:** on an interactive terminal the line is updated in place
  (single line, no residue); on a non-TTY stream (CI, redirected file) complete
  lines are emitted at phase/milestone transitions, without carriage returns or
  ANSI escapes. The progress ends with a complete line before the report or a
  final error, so it never overlaps either.
- **Final report line:** when `--out` is set, the progress ends with
  `Report created at: <file>` (or `Relatório criado em: <file>` with
  `--lang pt-BR`), including under `--quiet` as a single confirmation line.
  When stdout is redirected to a regular file (for example
  `redalert scan ... > report.md`), the CLI detects that file path on Unix and
  shows it the same way; for terminals, pipes or an undetectable destination
  the generic `Rendering report...` line remains.
- **Language:** `--lang` selects both the report and the progress labels (`en`
  default, `pt-BR`; `pt` is normalized to `pt-BR`). Any other value falls back
  to English for the report, the progress and the API `lang` field.
- **`--quiet`:** disables the progress entirely and suppresses `INFO`/`DEBUG`
  logs, leaving only warnings and errors on stderr.

Log levels:

- **Default:** only the friendly progress. Internal rate-limit messages such as
  `rate limited; retrying submission` and fields like `rate_limit_wait_ms` are
  **not** printed.
- **`--verbose`:** shows structured `DEBUG` diagnostics on stderr, including the
  rate-limit and ingress-limit messages, always passed through the same secret
  redactor. No `Authorization`, API key, `llm-api-key`, headers, payload or
  source code is ever logged.
- **`--quiet`:** level `Warn`; the client logs are silenced too. Final errors
  are still reported (redacted).

No secret, header, payload or source snippet is written to the progress line or
the logs, in any level.

### Operational note: `--no-compression`

Until the Red Alert Bot API accepts `Content-Encoding: gzip` on every
environment, homologation smoke tests should run with `--no-compression`, for
example `redalert scan --no-compression --yes`. Use the default gzip path only
after the target environment has been confirmed to accept it.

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

## Verification

Run these checks from the repository root. The test suite is fully offline:
HTTP behaviour is exercised with `net/http/httptest` and fixtures under
`testdata/`. Git-dependent tests skip when `git` is not installed.

```sh
CGO_ENABLED=1 go build -o bin/redalert ./cmd/redalert
./bin/redalert scan --help        # must list --no-compression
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
errors only, and no scan progress). If both are set, Cobra rejects the
combination as mutually exclusive.

### Authentication

| Command | Purpose |
|---------|---------|
| `redalert auth login [--api-key <key>] [--api-url <url>]` | Store the API key in `~/.redalert/config.yaml` (mode `0600`). Without `--api-key`, a hidden terminal prompt asks for it. |
| `redalert auth logout` | Remove the stored API key from the config file. |
| `redalert auth status` | Check the key against the API (`GET /v1/cli/auth/status`) and show tenant, plan, quota and the maximum payload size. |
| `redalert auth status --offline` | Skip the network call and only report whether a key is configured and its source: flag, env, file or none. |

`auth login` and `auth logout` never contact the network; `auth status` does
unless `--offline` is given. The config directory can be moved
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
| `--lang` | `en` | Report **and progress** language (`en` or `pt-BR`; `pt` is normalized to `pt-BR`; any other value falls back to `en`). Also sent to the API as `lang`. Precedence: flag > `REDALERT_LANG` > `lang` in `config.yaml` > `en`. |
| `--out <file>` | — | Write the report to a file instead of stdout. The file is created with mode `0600` (owner read/write only) and its parent directories are created when missing; the final status line `<file>` is shown (`Report created at: <file>` / `Relatório criado em: <file>`) on stderr and stdout stays empty. Works for dry-run and online scans. |
| `--no-color` | `false` | Disable ANSI colors in terminal reports. The `NO_COLOR` environment variable has the same effect. Colors are also off when stdout is not a terminal and whenever `--out` is set. |
| `--api-url` | unset | API base URL. HTTPS is required; plain HTTP is accepted only for `localhost` and `127.0.0.1`. |
| `--max-payload-chars` | `250000` | Legacy explicit cap on serialized characters per analysis batch, counting the request envelope, file and manifest items including JSON escaping. When set explicitly it caps the dynamic budget from `GET /v1/analysis/ingress-limits`. Must be positive. |
| `--max-batch-chars` | dynamic API limit (`250000` fallback) | Explicit per-batch character budget. Overrides the dynamic `maxDiffChars` / 85% `maxPayloadChars` limit when lower, and is clamped to the API value when the API reports one. Falls back to `REDALERT_MAX_BATCH_CHARS`; must be positive. |
| `--concurrency` | `3` | Number of analysis batches submitted in parallel, from `1` to `10`, before any rate limit. On a `TRIAL` plan the default is reduced to `1` with a warning; an explicit value above `1` is kept but triggers a warning that it may be rate limited (HTTP `429`). After the first non-quota `429` the client paces submissions single-flight (one per learned window), independent of this value. |
| `--no-compression` | `false` | Send analysis batches as plain JSON, without `Content-Encoding: gzip`. Useful for troubleshooting, and for staging smokes until the API accepts gzip (see [Operational note](#operational-note-no-compression)). |
| `--poll-timeout` | `360s` | Maximum time to wait for each batch analysis per phase: once while it is queued and, separately, once while it is processing (each phase starts its own deadline). The default is a 30-second margin over the server's 330-second job timeout. Must be positive. |
| `--max-rate-wait` | `5m` | Maximum **own** wait a batch accumulates from HTTP `429` responses it received itself, before that batch fails with `RATE_LIMITED`. Time spent in the pacing queue or in a cooldown opened by another batch is not charged to it. Honors the `retryAfterSeconds` body field, then `Retry-After` (seconds or HTTP-date), falling back to `1s`. Quota exhaustion (`PR_ANALYSIS_QUOTA_EXCEEDED_EXCEPTION`) is terminal and is never retried. Must be positive. |
| `--include-infra` | `false` | Analyze curated infrastructure files: GitHub Actions workflows (`.github/workflows/**/*.yml|yaml`), Dockerfiles (`Dockerfile`, `Dockerfile.*` and `*.Dockerfile`, at any depth), anything under `dockerfiles/**`, `docker-compose*.yml|yaml`, `.goreleaser.yaml|yml`, `scripts/**/*.sh|ps1`, and `*.sh|*.ps1` directly at the scan root. Files under `dockerfiles/` without a strong marker fall back to the Dockerfile language so the directory is never invisible. Without the flag they are not read and are listed as *not evaluated* in the coverage; with it they are sent as primary files of role `config` (no AST, never truncated). The flag still obeys ignore rules, the sensitive-file blocklist, size limits and the batch budget. |
| `--no-context-config` | `false` | Do not send curated configuration and wiring files (Spring `application*.y*ml`/`application*.properties`, `logback*.xml`, `next.config.*`, Python `settings*.py`/`config*.py`, and similar). Without the flag they are sent as primary files of role `config` and also offered as transversal context to other batches. With the flag they are listed as *not evaluated* and are never read. |
| `--include-project-docs` | `false` | Send `README.md` and top-level `docs/*.md` as context-only files (`context: true`). They never produce findings and are capped at 32 KiB in total; files beyond the cap are skipped and reported with reason `context_budget_exceeded`. |
| `--retry-failed-batches` | `1` | Extra submission rounds for batches whose submission failed transiently (`RATE_LIMITED`, `5xx`, transport timeout) before an analysis was accepted. Range `0`..`3`; any other value fails before any network request. `0` disables the retry. The shared pacing/cooldown is kept across rounds, and a batch that already returned an `analysisUuid` is never resubmitted. |
| `--yes`, `-y` | `false` | Submit without the confirmation prompt. Without it, a plan with more than 5 batches requires an interactive terminal and an explicit confirmation; a non-interactive run fails before submitting anything. |
| `--llm-base-url` | — | BYOK: base URL of your own LLM endpoint. |
| `--llm-api-key` | — | BYOK: API key for your LLM endpoint. Kept in memory for the invocation; never persisted or logged. |
| `--llm-model` | — | BYOK: model name for your LLM endpoint. |
| `--dry-run` | `false` | Render the offline batch plan (scope, stacks, batches with their files, roles and sizes, attached manifests, coverage, and skipped entries by reason). Makes no network request. |

BYOK flags are all-or-none: `--llm-base-url`, `--llm-api-key` and `--llm-model`
must be provided together, otherwise the command fails before any work starts.

Dry runs never print file contents.

#### Coverage and not-evaluated files

Coverage is reported honestly. Two lists are separate:

- **Skipped** (`coverage.skipped`): files or manifests omitted for a reason
  such as `batch_budget_exceeded`, `oversized`, `binary`, `context_budget_exceeded`,
  `ignored`, `sensitive` or `not_source`. `not_source` marks a regular, non-empty
  text file that is not source code, a manifest, curated infrastructure or
  project documentation (for example `README.md`, `LICENSE`, `HELP.md` or a
  `*.txt` file); only its path is recorded, never its content. Project
  documentation is also reported as `not_source` when `--include-project-docs`
  is not set.
- **Not evaluated** (`coverage.notEvaluated`): curated infrastructure files that
  were left out because `--include-infra` was not set. They were never read or
  sent.

No regular, non-empty text file in scope is dropped in silence: every one is
classified into files, manifests, not evaluated or skipped with a deterministic
reason. Empty files (0 bytes) are not inventoried.

The Markdown and terminal reports group skipped entries by reason (capping each
group at 10 paths followed by `... and N more`) and list the not-evaluated files,
so a clean result is never mistaken for full coverage.

When skipped entries include **ignored** or **sensitive** files, the Markdown and
terminal reports add an explicit warning that those files were **not inspected**
and may contain secrets; nothing from them is read. The JSON report exposes the
additive boolean `coverage.ignoredNotInspected` (`true` whenever such entries
exist, never `null`).

#### Worktree state

The report records whether the working tree was `clean`, `dirty` or `unknown`
when the scan ran, so a commit SHA is never presented as the exact analyzed
content when it is not:

- **Markdown and terminal** show a `Worktree:` line next to the commit SHA. When
  `dirty`, the modified and untracked paths are listed (display capped at 10
  files followed by `... and N more`). When `unknown` (not a git repository, or
  `git` unavailable), the report states that the state could not be determined.
- **JSON** exposes `metadata.worktree` (`clean`|`dirty`|`unknown`) and
  `metadata.worktreeFiles` (always an array, never `null`, sorted, complete, and
  empty unless `dirty`).
- **SARIF** exposes the state in `runs[0].properties.redalertCoverage.worktree`
  (state only; the full list stays in the JSON and Markdown reports).

Worktree paths are redacted like every other report field and are local-only:
they are never sent to the API, and the analysis request is unchanged. The
`git status` call is best-effort, runs only for online scans (not `--dry-run`),
and never makes the scan fail.

The server's `analysisCoverage` block, when present, describes what the engine
evaluated: knowledge sources and checklists (`knowledge`), SCA status with
covered, observed and uncovered ecosystems and the advisory database ingestion
time (`sca`), and parser diagnostics (`diagnostics`).

The Markdown and terminal reports stay focused on the scan result. Engine
knowledge telemetry (queries, chunks, surface categories and checklists) and the
advisory database ingestion time are not printed there; they are available only
in the `--verbose` diagnostic logs. The SCA section shows a friendly status
(`Completed`, `Partial` or `Unavailable`), the distinct manifest count, the
extracted and verified-dependency counts, and — when some dependencies could not
be resolved or a discovered ecosystem has no advisory coverage — the affected
counts and a note naming those ecosystems.

#### SCA aggregation and honest status

SCA counters are aggregated **per manifest**, not per batch, so the same manifest
reported by several batches is counted once. The engine returns, per manifest, a
`manifestCoverage` entry keyed by `(path, ecosystem)`, for any ecosystem
(`maven`, `npm`, `pip`, `go`, `gradle`, ...):

```json
"sca": {
  "status": "degraded",
  "manifests": 1,
  "dependenciesExtracted": 13,
  "dependenciesQueried": 5,
  "dependenciesUnresolved": 8,
  "manifestCoverage": [
    {
      "path": "pom.xml",
      "ecosystem": "maven",
      "dependenciesExtracted": 13,
      "dependenciesQueried": 5,
      "dependenciesUnresolved": 8
    }
  ]
}
```

- **Distinct counts.** `manifests` is the number of distinct `(path, ecosystem)`
  entries; `dependenciesExtracted`, `dependenciesQueried` and
  `dependenciesUnresolved` are the sums over those distinct entries.
- **Line items.** Besides the verified count, the report shows
  `Dependencies extracted: N`, and — when present — `Unresolved dependencies: N`
  and `Not queried dependencies: N` (`extracted - queried - unresolved`). These
  counters are never attributed to a single ecosystem in the summary; the
  per-manifest breakdown is available in the JSON output.
- **Honest status.** An engine status of `ok` is downgraded to `degraded` when
  dependencies remain unresolved, when not every extracted dependency was
  queried, or when a discovered ecosystem has no advisory coverage. In that state
  the report never says "SCA ok" or "no vulnerabilities"; it states that
  dependencies could not be resolved or queried, and/or that some ecosystems were
  not evaluated. Each uncovered ecosystem draws no conclusion of its own.
- **Clean result.** Only when every observed ecosystem is covered, no dependency
  is unresolved or unqueried and there are no dependency findings does the report
  say that no known vulnerabilities were found in the covered manifests.
- **Legacy fallback.** When the server omits `manifestCoverage` (older API or
  engine), the counters fall back to the historical per-batch sums and the report
  adds a note that per-manifest counts are unavailable for that multi-batch
  scan. The block still renders without error.

The `analysisCoverage` block is still published in full in the JSON and SARIF
outputs, so machine consumers keep the complete engine metadata.

#### JSON report fields

The JSON report keeps `schemaVersion` `1.0`. The following fields are additive:

| Field | Description |
|-------|-------------|
| `dependencies[].ecosystem` | Package ecosystem reported for the SCA entry (for example `maven`). |
| `dependencies[].summary` | Kept for compatibility; populated from the advisory description. |
| `findings[].impact` | Real-world impact text supplied by the engine, when present. |
| `coverage.notEvaluated` | Curated infrastructure files left out by default. Always an array. |
| `coverage.skipped[]` | Skipped paths with `path` and `reason` (`ignored`, `sensitive`, `binary`, `oversized`, `context_budget_exceeded`, `batch_budget_exceeded`, `not_source`). `not_source` carries the path only, never content. |
| `coverage.ignoredNotInspected` | Boolean; `true` when ignored or sensitive files were skipped without inspection. Always present, never `null`. |
| `coverage.contextOmitted[]` | Context candidates omitted in at least one eligible batch: `path`, `reason`, `batchIndexes` and `includedBatchIndexes` (batch indexes 1-based, sorted, never null). |
| `metadata.worktree` | Working tree state at scan time: `clean`, `dirty` or `unknown`. Always a string. |
| `metadata.worktreeFiles` | Changed/untracked paths relative to the scan root, sorted, redacted; always an array, never `null`, empty unless `dirty`. |
| `analysisCoverage.sca.dependenciesUnresolved` | Dependencies found but not resolved/queried; `0` when the server omits it. |
| `analysisCoverage.sca.manifestCoverage[]` | Per-manifest `{path, ecosystem, dependenciesExtracted, dependenciesQueried, dependenciesUnresolved}`; always an array (empty for legacy responses). |
| `analysisCoverage` | Engine coverage block (omitted when the server does not send it). |

Consumers must ignore fields they do not recognize.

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

Terminal and Markdown labels, table headers and posture messages are localized
for `en` and `pt-BR`; the selected language is also sent to the API in the
optional `lang` field of each analysis request.

The `--fail-on` gate is applied after the report is written, so an `--out` file
is available even when the command exits with code `2`.

### Transversal context, retry and honest coverage

Each batch is reviewed independently, so a control that protects a file (an
authentication filter, an exception advice, a request middleware, a logging or
server configuration) is often in a different batch from the file it protects.
To reduce false "unprotected" findings, the scanner sends such controls as
**context** to the other batches:

1. **Role correction.** The `entrypoint` role is assigned from path segments
   such as `/entrypoint/`, `/controller`, `/route` and `/handler`. The Java base
   package (`.../api/...`) no longer makes every file an entrypoint, and a
   file named like a filter, middleware, interceptor, guard or advice is not
   promoted to `entrypoint` by its package path.
2. **Crosscut detection.** Controls are recognized from framework contracts
   present in the parsed metadata (for example `OncePerRequestFilter`,
   `@ControllerAdvice`, Express or FastAPI middleware, Go middleware wrappers),
   from annotations and decorators, and from path/name tokens such as `filter`,
   `middleware`, `guard`, `advice` or `interceptor` when no stack is detected.
   Test and fixture paths are never treated as context. Global controls are
   preferred over route-scoped ones (files with literal route hints), followed
   by configuration and documentation.
3. **Route-aware eligibility.** Route-scoped controls are offered only to batches
   whose primary route-defining files declare a compatible route prefix. A
   route-defining file is an `entrypoint` or a file whose AST contains an actual
   server route declaration (controller mappings, route decorators, router
   registration in Java, Python, Go and JavaScript/TypeScript). HTTP clients,
   gateways and services that only contain URL string literals are ignored. A
   batch with route definers but no extractable route hints keeps the conservative
   fallback of receiving all route controls; a route control with no route hints
   remains applicable everywhere.
4. **Budget-aware context injection.** Every batch that contains at least one
   primary file may receive copies of control files, configuration files and
   documentation that are primary in another batch. Each copy is marked
   `context: true`. Context uses at most `min(32 KiB, 20% of the batch budget)`
   and never causes a primary file to be truncated or dropped. Candidates that
   do not fit a batch are listed per batch under *Context omitted from specific
   batches (budget)*, with the omitted batch indexes and the batches where the
   same path was included as primary or context.
5. **Retry of unaccepted submissions.** After the first pass, batches whose
   submission was not accepted (`RATE_LIMITED`, `5xx`, transport timeout) are
   resubmitted up to `--retry-failed-batches` extra rounds, respecting
   `Retry-After` and the shared submission gate. A batch that already returned
   an `analysisUuid` is never resubmitted, so quota is not charged twice. Quota
   exhaustion is terminal and is not retried.
6. **Honest coverage.** The report separates files in scope, files analyzed
   (primary files of completed batches), context files, and files of failed
   batches, which are listed by path. `filesScanned` now reports analyzed files
   only, so a failed batch can no longer inflate the count.

Limits:

| Item | Limit |
|------|-------|
| `--include-project-docs` total | 32 KiB (`DefaultProjectDocsMaxBytes`) |
| Context per batch | `min(32 KiB, 20% of the effective batch budget)` |
| `--retry-failed-batches` | `0`..`3` (default `1`) |

#### Dry-run output

`--dry-run` shows the same plan without any request. For each batch it prints
the primary file count (`files=`), the context file count (`context=`), the
manifests, the characters used against the budget, and each file with its role.
Context entries are suffixed with `context: true` and show only their path and
size. After the batch contents it prints `context omitted (budget): N` and the
paths omitted in that batch. The coverage line reads `primary files X/Y in
batches; context files Z distinct; manifests X/Y attached`, followed by the
*Context omitted from specific batches (budget)* section with each path's
omitted/included batch indexes (or `not included in any batch`), the *Not
evaluated* list (curated infrastructure left out without `--include-infra`) and
the *Skipped files* list grouped by reason — including `not_source` for
unclassified text such as `README.md` when `--include-project-docs` is not set.
No file content is printed, and `--dry-run` never runs `git status`.

#### Rollout and retention

- The payload is unchanged for scans without context: the `context` field is
  omitted unless it is `true`, and the request is byte-identical to earlier
  versions. An older API or MCP that does not know the field ignores it, and the
  context files then arrive as ordinary files.
- Use `--no-context-config` and omit `--include-project-docs` to restore the
  previous file selection. Use `--retry-failed-batches 0` to disable retries.
- Context files are held in memory for the single invocation only. Source code,
  configuration values and documentation text are never written to disk, cached
  or logged. Logs and reports show paths and counts only.

#### Honest file coverage, SCA completeness and worktree — compatibility

The scanner classification (`not_source`, expanded infrastructure), the
uninspected warning, and the worktree metadata are local and take effect as soon
as this CLI version runs; they add no flag, environment variable or dependency.

- **Additive contracts.** The JSON report keeps `schemaVersion` `1.0` and SARIF
  stays `2.1.0`; the new fields (`coverage.ignoredNotInspected`,
  `coverage.skipped[]`, `metadata.worktree`, `metadata.worktreeFiles`,
  `analysisCoverage.sca.dependenciesUnresolved`, `analysisCoverage.sca.manifestCoverage[]`,
  and `runs[0].properties.redalertCoverage.worktree`) are additions only.
  Consumers that do not recognize them can ignore them.
- **Request unchanged.** The `POST /v1/cli/analyses` request and its metadata are
  byte-identical to earlier versions; worktree state and the new SCA fields are
  read from the response or computed locally and are never sent.
- **Distinct SCA counts need the backend.** The per-manifest aggregation
  (`manifestCoverage`) is only available once the Red Alert Bot backend/engine
  emits those fields. Against an older server the counters keep the historical
  per-batch sums, the report adds a note that the per-manifest breakdown is
  unavailable for multi-batch scans, and rendering succeeds.
- **No persistence.** Worktree paths, `not_source` paths and the SCA breakdown are
  metadata only. Nothing is written to disk beyond the optional report (`--out`,
  mode `0600`) and no file content is included in any of them.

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
3. **Packing** (`internal/slicer/packer`): first, cohesive groups are grown so
   that an entrypoint stays with the services and repositories it imports
   whenever the budget allows. Shared helpers (`ImportedBy >= 2`) are reused as
   direct context across batches only when needed, and reused context is never
   traversed again, so unrelated components are not bridged and the budget is
   not wasted on duplicated files. A second **First-Fit Decreasing** bin-packing
   pass then consolidates multiple small disconnected groups into the same
   batch while the effective cost fits `--max-payload-chars`. Manifests are
   attached only to batches whose languages match their ecosystem (for example
   `go.mod` to Go, `package.json` to npm); each manifest appears at most once
   per batch, and ancestor manifests closest to the included files are
   prioritized while root manifests are retained. Batches are additionally
   split to stay within the API guard ceilings of 200 files and 50 manifests.

Each batch's size is measured as the serialized JSON payload: the root request
envelope (run metadata and batch counters) plus each file and deduplicated
manifest item marshaled exactly as submitted, including JSON escaping of `<`,
`>`, `&`, quotes, backslashes and control characters, and the commas between
array elements. The online scan passes the exact request metadata envelope size,
so every batch stays within the budget enforced by the client after
`json.Marshal`. Groups are ordered deterministically for the bin-packing pass,
with ties broken by the lexicographically smallest path. For online scans the budget is resolved dynamically from
`GET /v1/analysis/ingress-limits` (`maxDiffChars`, capped at 85% of
`maxPayloadChars`, with `250000` as the fallback), and can be lowered with
`--max-batch-chars` or `REDALERT_MAX_BATCH_CHARS`. Offline dry runs use the
fallback or the explicit flag/env value. If a single source file exceeds the
budget it is truncated to fit and a warning with path and byte counts is logged;
it is never silently discarded. Curated infrastructure files and manifests that
cannot fit are never truncated: they are listed as skipped with reason
`batch_budget_exceeded` and appear in the coverage line of the dry-run report.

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
| `1` | Error: invalid usage or flags, configuration or I/O failure, runtime error, or partial batch failure (when at least one batch completed, the report is still rendered before exiting). |
| `2` | Findings meet or exceed the `--fail-on` severity. If some batches also failed, both conditions are reported on stderr. |

## Environment variables

Precedence for each setting is: command-line flag, then environment variable,
then the configuration file, then the built-in default.

| Variable | Default | Purpose |
|----------|---------|---------|
| `REDALERT_API_KEY` | — | API key. Overrides the key stored by `auth login`. Never written to disk by the CLI. |
| `REDALERT_API_URL` | `https://api.redalertbot.ai` | API base URL. HTTPS only, except `localhost` and `127.0.0.1`. |
| `REDALERT_LANG` | `en` | Default report language for `scan` (`en` or `pt-BR`; `pt` is accepted as an alias; other values fall back to `en`). Overrides `lang` in `config.yaml`; `--lang` overrides it. |
| `REDALERT_MAX_BATCH_CHARS` | dynamic API limit (`250000` fallback) | Explicit per-batch character budget for online scans; same as `--max-batch-chars`. Clamped to the API limit when available. |
| `REDALERT_HOME` | `~/.redalert` | Alternative configuration directory. Useful for isolating tests and CI runners. |
| `REDALERT_LLM_BASE_URL` | — | BYOK: base URL of your LLM endpoint. Same as `--llm-base-url`. |
| `REDALERT_LLM_API_KEY` | — | BYOK: API key for your LLM endpoint. Same as `--llm-api-key`. Held in memory only. |
| `REDALERT_LLM_MODEL` | — | BYOK: model name. Same as `--llm-model`. |

Global flags, available on every command:

| Flag | Default | Description |
|------|---------|-------------|
| `--verbose` | `false` | Debug logs on stderr, including the client's rate-limit and ingress-limit diagnostics (redacted). Secrets and source snippets stay redacted. |
| `--quiet` | `false` | Only warnings and errors on stderr, and no scan progress. Mutually exclusive with `--verbose`. |

## Bring your own LLM (BYOK)

By default, analysis runs on the Red Alert Bot backend. You can instead direct
the analysis to your own LLM endpoint:

```sh
redalert scan \
  --llm-base-url <your-llm-base-url> \
  --llm-model my-model \
  --llm-api-key "$MY_LLM_KEY" \
  --fail-on high --yes
```

The same values can come from `REDALERT_LLM_BASE_URL`, `REDALERT_LLM_API_KEY`
and `REDALERT_LLM_MODEL`. Flags take precedence over the environment.

- **All or none:** the three values must be provided together. A partial
  configuration fails before any file is read or any request is made.
- **Ephemeral:** the LLM API key is kept in process memory for the single
  invocation. It is never written to `~/.redalert/config.yaml`, never printed,
  and never logged. `auth login` does not accept LLM settings.
- **Rejections stop the run:** if the API rejects the override
  (`LLM_OVERRIDE_REJECTED`), the command exits with code `1` without retrying.
- Prefer the environment variable over `--llm-api-key` so the key does not end
  up in shell history.

## Excluding files with `.redalertignore`

The scanner reads `.gitignore` files from the workspace and its subdirectories,
`<root>/.git/info/exclude` (resolving worktree/submodule gitdir pointers), the
user-level Git excludes file (`core.excludesFile`, or
`$XDG_CONFIG_HOME/git/ignore` / `~/.config/git/ignore`), and `.redalertignore`
files, and skips matching paths. Use `.redalertignore` for paths that are
tracked by git but should not be sent for analysis, such as generated code or
vendored fixtures:

```text
# .redalertignore
vendor/
**/generated/
*.min.js
```

The sensitive-file blocklist is applied in addition to these rules and cannot
be disabled. Check the `--dry-run` output to confirm the scope before a scan.

## SARIF Viewer integration

The `sarif` format produces a SARIF v2.1.0 log that VS Code can display inline:

1. Generate the report:

   ```sh
   redalert scan --format sarif --out redalert.sarif --fail-on none --yes
   ```

   `--out` creates the file with mode `0600`, and stdout stays empty.
2. Install the **SARIF Viewer** extension (`MS-SarifVSCode.sarif-viewer`) in
   VS Code.
3. Open `redalert.sarif` from the Explorer or run **SARIF: Open SARIF file** from
   the command palette. Findings appear in the Problems panel and link to the
   affected lines.

The same file can be uploaded to any code-scanning service that accepts SARIF
v2.1.0.

## License

Red Alert Bot CLI is released under the [MIT License](LICENSE).

## Contributing and security

- Report vulnerabilities through the process in [SECURITY.md](SECURITY.md).
- Contribution guidelines are in [CONTRIBUTING.md](CONTRIBUTING.md). Release
  history is in [CHANGELOG.md](CHANGELOG.md).

## Known limitations

- **Ignore rules are partial.** The walker honours `.gitignore` files
  (including `.git/info/exclude` and the user-level Git excludes file),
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
