# Contributing to redalert

Thank you for helping improve `redalert`, the Red Alert Bot command-line client.
This guide covers the local setup, the quality gate every change must pass, the
architectural rules that protect the codebase, and how releases are produced.

Read the [README](README.md) for the user-facing behaviour and the
[SECURITY policy](SECURITY.md) before touching code that handles credentials,
configuration, source files, or network requests.

## Prerequisites

- **Go 1.23 or newer.**
- **`CGO_ENABLED=1`** and a C toolchain. The AST parser links Tree-sitter through
  its C bindings, so builds fail when CGO is disabled.
- **[golangci-lint](https://golangci-lint.run/welcome/install/)**. CI pins
  `v1.64.8`; use the same version locally to avoid surprises.
- **Git**.

## Getting Started

```sh
git clone https://github.com/redalertbotai/cli.git
cd cli
go mod tidy
CGO_ENABLED=1 go build -o bin/redalert ./cmd/redalert
./bin/redalert --help
```

`go mod tidy` only needs to run when you add or remove dependencies. Do not
commit changes to `go.sum` that are unrelated to your change.

## Quality Gate

Every change must pass the following checks. They are **mandatory** and run
**100% offline**: no network access, no Docker, and no real API or LLM calls.

```sh
go build -o bin/redalert ./cmd/redalert
go test -race ./...
go vet ./...
golangci-lint run
```

The `.github/workflows/ci.yml` workflow runs build, `go test -race`, `go vet`, and
`golangci-lint` on every pull request. It needs no secrets and makes no network
calls to the Red Alert Bot API, to LLM providers, or to Docker.

## Architecture Invariants

The layout and dependency rules are described in
[`cmd/`](cmd/) and [`internal/`](internal/). Keep these invariants:

- **`internal/domain` is pure.** It must not import `net/http`, `os`,
  `github.com/spf13/cobra`, or any Tree-sitter package. All filesystem, clock,
  and HTTP access is injected through interfaces. The rule is enforced by
  `internal/domain/architecture_test.go`, which fails the test suite if it is
  broken.
- **Only `internal/slicer/ast` imports Tree-sitter.** Other packages must not
  import the parser bindings directly.
- **CGO is required at build time.** Any package that links Tree-sitter needs
  `CGO_ENABLED=1`. Do not try to cross-compile the binary; release builds run on
  native runners instead.
- Errors are wrapped explicitly with `fmt.Errorf("...: %w", err)`.
- Code, comments, runtime messages, `--help` text, and documentation are written
  in English.

## Testing

- Use `net/http/httptest` servers, injected transports, and fakes for every
  HTTP-dependent test. Fixtures live under `testdata/`.
- **Never** call `api.redalertbot.ai`, `api.github.com`, or any LLM provider from
  a test. Tests must pass with no network access.
- Never put real API keys, tokens, customer data, or real source code in tests or
  fixtures. Use obviously fake values.
- Add or update tests with every behaviour change.

## Pull Requests

Open issues and pull requests on the
[official repository](https://github.com/redalertbotai/cli).

- Branch from `main`. Use a short, descriptive branch name.
- Write commit messages in the **Conventional Commits** style, such as
  `feat(scan): ...`, `fix(client): ...`, `security(config): ...`, or
  `docs(readme): ...`. The release changelog groups entries by these prefixes
  (`feat`, `fix`, `security`, `docs`), so use them accurately.
- Keep pull requests small and focused on one change.
- Include tests with the change, and confirm the quality gate passes locally.
- Describe the user-visible effect and any security implication in the pull
  request body.
- Do not include secrets, real source code, or generated local output such as
  `bin/` or `e2e-report.md`.

### Merge policy

`main` is the only long-lived branch; there is no separate integration branch.
The repository ruleset on `main` enforces:

- Changes land through a pull request; direct pushes are rejected.
- The pull request branch is up to date with `main` and the `Build`, `Test`,
  `Vet` and `Lint` checks are green.
- **Squash merge only**, with linear history. One pull request becomes one
  commit on `main`.

Because the squash rewrites history, a branch that is squash-merged into
another branch and then promoted loses its shared ancestry. This is why there is
no `develop` branch: cut every branch from `main`, and promote nothing. Version
tags are created on the squashed commit in `main`, never on a side branch.

## Local E2E

The end-to-end suite exercises the compiled binary against a local mock of the
API. It is not part of `go test` and is not required for every pull request; run
it before changes that touch the CLI contract, reports, or the scan flow.

```sh
# Local mock on the loopback interface (127.0.0.1:18080)
bash scripts/e2e/run-e2e.sh

# Mock started with docker compose (scripts/e2e/docker-compose.e2e.yml)
CI=true bash scripts/e2e/run-e2e.sh
```

Requirements:

- `CGO_ENABLED=1` when building the binary.
- `go`, `curl`, `git`, `perl` and `python3` on `PATH`. The `CI=true` variant also
  needs Docker with the `docker compose` plugin.
- The suite listens only on loopback and writes `e2e-report.md` at the
  repository root. That file is local output; do not commit it.

## Release Process

The release workflow is `.github/workflows/release.yml`. It runs when a tag
matching `v*.*.*` is pushed, or manually from **Actions > Release > Run
workflow**. A manual run can publish a release or only build artifacts:

- **`version`** is optional when the workflow is dispatched from a `v*.*.*`
  tag, required when it is dispatched from `main`, and other branches are
  dry-run only. It accepts `v1.2.3` or `1.2.3`, including prerelease suffixes
  such as `-rc.1`.
- **`dry_run`** builds and uploads the archives but skips the GitHub Release,
  the GHCR image and the `v1` tag move.

A non-dry-run manual dispatch must be started from `main` or from a `v*.*.*`
tag; other branches are supported only with `dry_run=true`. It publishes/updates
release `vX.Y.Z` at the selected commit, creates the tag if it does not exist,
and uploads the five archives plus `checksums.txt`. If the tag already exists at
a different commit, the run fails instead of publishing artifacts that do not
match the tag. Pushing a version tag remains the preferred path for automation.

The release workflow does not re-run E2E. Pull-request CI (Build, Test, Vet and
Lint) is the merge gate enforced by the `main` ruleset; the E2E suite remains
available for local validation as described above.

Pipeline:

1. **Native CGO build matrix.** Because the binary links Tree-sitter, cross
   compilation is not supported and each target is built on a native runner with
   `CGO_ENABLED=1`. The five supported targets are:
   - `linux/amd64`
   - `linux/arm64`
   - `darwin/amd64`
   - `darwin/arm64`
   - `windows/amd64`
2. **Archives and checksums.** The workflow packages `.tar.gz` archives (`.zip`
   for Windows) containing the binary, `LICENSE`, and `README.md`, plus a SHA-256
   `checksums.txt`.
3. **GitHub Release.** `softprops/action-gh-release` publishes the release with
   generated release notes.
4. **GHCR image.** Stable, non-dry-run releases push the multi-arch Docker image
   after the release succeeds.
5. **Floating `v1` tag.** The major-version tag `v1` is moved **last**, and only
   for a stable release: a `1.*.*` version without `-rc` or `-alpha` suffixes,
   after the binaries and the GHCR image have succeeded.

GoReleaser (`.goreleaser.yaml`) is kept for local snapshot builds only
(`goreleaser release --snapshot --clean --skip=publish`) and is not part of the
publication path.

### Repository ruleset and `github-actions[bot]` bypass

The repository ruleset protects tags matching `v*`, which blocks rewriting them.
Moving the floating `v1` tag is an intentional force-update, so the workflow
needs an explicit exception:

- The ruleset for tags `v*` must allow **bypass for `github-actions[bot]`**. This
  is the only actor allowed to create or update `v*` tags, and only through the
  release workflow.
- Without this bypass, the final `v1` step fails with a protected-tag error. The
  release itself is unaffected, because the versioned tag and its artifacts are
  created before that step.
- Do not grant the bypass to human maintainers or to any other actor. Changing
  `v*` tags by hand is not part of the release process.

The floating tag is moved with:

```sh
git tag -f v1 <stable-release-tag-commit>
git push -f origin v1
```

Do not run these commands manually for a pre-release, a dry run, or any tag that
has not passed the release workflow.

## License

By contributing to this repository, you agree that your contributions are
licensed under the [MIT License](LICENSE).
