# Offline multi-stack fixture

This tree is the deterministic, offline workspace used by scanner, config and
CLI tests. It contains no real secrets: every credential-like file holds a
placeholder. Tests must read it through `internal/testutil` (`FixtureDir`,
`CopyFixture`, `IsolateRedalertHome`) and never write into it.

## Ignore files

| Path | Purpose |
| --- | --- |
| `.gitignore` | Exercises `#` comments, blank lines, `!` negation, `/prefix`, `dir/`, `?`, `*` and `**`. |
| `.redalertignore` | Scanner-specific ignore rules using the same pattern classes. |
| `generated/`, `scratch1.txt`, `root-only.tmp`, `cache/entry.txt`, `go/internal/handler/api.gen.go` | Files matched by `.gitignore` rules (`generated/`, `scratch?.txt`, `/root-only.tmp`, `**/cache/**`, `*.gen.go`). |
| `go/internal/handler/keep.gen.go` | Matches `*.gen.go` but is re-included by `!keep.gen.go`. |

## Stacks

| Path | Purpose |
| --- | --- |
| `java-spring/pom.xml` | Maven manifest for the Spring stack. |
| `java-spring/src/main/java/...` | Java sources (entrypoint and service). |
| `java-spring/target/` | Build output, excluded by default. |
| `python-fastapi/requirements.txt` | Python manifest for the FastAPI stack. |
| `python-fastapi/app/main.py` | Python source. |
| `python-fastapi/.venv/` | Virtualenv, excluded by default. |
| `node-nextjs/package.json`, `tsconfig.json` | Node/Next.js manifests. |
| `node-nextjs/package-lock.json` | Lockfile, excluded by default. |
| `node-nextjs/app/page.tsx` | TypeScript source. |
| `node-nextjs/node_modules/` | Dependencies, excluded by default. |
| `node-express/package.json`, `src/server.js` | Express stack (JavaScript). |
| `node-express/public/app.min.js` | Minified asset, excluded by default. |
| `go/go.mod`, `go/go.sum` | Go manifest and lockfile (`go.sum` excluded by default). |
| `go/main.go`, `go/internal/handler/` | Go sources. `keep.gen.go` is re-included by a `.gitignore` negation. |

## Sensitive files (placeholders only)

| Path | Purpose |
| --- | --- |
| `node-nextjs/.env`, `node-nextjs/.env.local` | Env files with dummy values. Must be skipped by the sensitive blocklist. |
| `secrets/server.pem`, `secrets/app.key` | Dummy key material. Blocklisted by extension. |
| `secrets/id_rsa`, `secrets/id_ed25519` | Dummy SSH key placeholders. Blocklisted by name. |

## Binary and size edge cases

| Path | Purpose |
| --- | --- |
| `assets/logo.bin` | Small binary with a null byte in the first 512 bytes. Expected to be skipped as `binary`. |

The oversized case (> 256 KiB) is **not** versioned. Use
`testutil.WriteOversized(t, root, rel)` to generate it inside a test.

## Ignore-rule targets

| Path | Purpose |
| --- | --- |
| `root-only.txt`, `nested/root-only.txt` | `/root-only.txt` in `.redalertignore` matches only the root file. |
| `draft1.md`, `draft12.md` | Match `draft?.md` (single character) only for `draft1.md`. |
| `docs-drafts/notes.md` | Matched by the `docs-drafts/` directory rule. |
| `old.snapshot`, `keep.snapshot` | `*.snapshot` excludes both; `!keep.snapshot` re-includes one. |
| `snapshots/golden/result.txt` | Matched by `**/golden/**`. |
