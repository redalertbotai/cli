# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog 1.1.0](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org).

Changes are written for humans: each entry describes a user-visible change, grouped by type.

## [Unreleased]

## [1.0.0] - 2026-12-08

### Added

- `redalert auth` commands to store, check and remove the API key: `login`, `status` (online or `--offline`) and `logout`.
- `redalert scan` for workspaces, git diffs (`--diff <base-ref>`) and staged changes (`--staged`), with `--dry-run` for an offline inventory and batch plan.
- Workspace filtering that honours `.gitignore` and a project-level `.redalertignore`, plus a built-in, non-disableable blocklist of sensitive files.
- Automatic detection of technology stacks and dependency manifests for software composition analysis (SCA).
- Multi-stack AST slicing with Tree-sitter for Go, Java, Python, TypeScript and JavaScript, grouping related files into cohesive analysis batches within a configurable payload budget (`--max-payload-chars`).
- Asynchronous analysis client using HTTP/2 with a bounded concurrent worker pool (`--concurrency`), `Retry-After` handling on rate-limit responses, and exponential polling until each analysis reaches a terminal state (`--poll-timeout`).
- Ephemeral bring-your-own-LLM (BYOK) configuration through `--llm-base-url`, `--llm-api-key` and `--llm-model`, or the matching environment variables.
- Report formats: `terminal`, `markdown`, `json` and SARIF v2.1.0 (`--format`), with `--out` to write a report to a file.
- Cross-batch deduplication of findings by deterministic fingerprint, with code findings and SCA findings merged into one report.
- `--fail-on` severity gate with a dedicated exit code for CI pipelines.
- `redalert version`, reporting the version, commit and build date.

### Security

- Unconditional exclusion of sensitive files from scanning and batch payloads: `.env`, `.env.*`, `*.pem`, `*.key`, `*.p12`, `*.pfx`, `id_rsa*`, `id_ed25519*` and `*.credentials`.
- Configuration file written with `0600` permissions inside a `0700` directory; reports written with `--out` are created with `0600` permissions.
- HTTPS is required for API and LLM endpoints; plain HTTP is accepted only for `localhost` and `127.0.0.1`.
- BYOK LLM API keys are kept in process memory for a single invocation and are never persisted to disk.
- Secret redaction in logs and reports, including under `--verbose`; source code snippets and authorization headers are never logged.

### Documentation

- Expanded `README.md` covering installation channels, quick start, command and flag reference, BYOK, ignore rules, report formats and SARIF integration.
- `SECURITY.md` with the vulnerability disclosure process and the security model.
- `CONTRIBUTING.md` with development setup, quality gates and the release process.

### Build

- Cross-platform release builds with GoReleaser v2: `.tar.gz` archives for Linux and macOS, `.zip` for Windows, `checksums.txt` with SHA-256 digests, and a changelog grouped by change type.
- Native CGO build matrix covering five targets: `linux/amd64`, `linux/arm64`, `darwin/amd64`, `darwin/arm64` and `windows/amd64`.
- Multi-architecture container image (`linux/amd64`, `linux/arm64`) published to GitHub Container Registry, running as a non-root user.
- Install scripts for Linux and macOS (`install.sh`) and Windows (`install.ps1`) that verify the SHA-256 digest of the downloaded archive before installing.
- End-to-end black-box test suite with 12 scenarios, run against the compiled binary and a mock API.
- Release workflow that builds, tests end-to-end and publishes artifacts from version tags.

[Unreleased]: https://github.com/redalertbotai/cli/compare/v1.0.0...HEAD
[1.0.0]: https://github.com/redalertbotai/cli/releases/tag/v1.0.0
