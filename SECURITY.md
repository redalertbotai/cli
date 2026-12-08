# Security Policy

This document describes how to report security vulnerabilities in `redalert`,
the Red Alert Bot command-line client, and what the client does and does not do
with your code and credentials.

## Supported Versions

| Version | Supported          |
| ------- | ------------------ |
| `1.x`   | :white_check_mark: |
| `< 1.0` | :x:                |

Security fixes are released for the `1.x` line. Versions below `1.0` are
pre-release builds and do not receive security updates; upgrade to the latest
`1.x` release.

## Reporting a Vulnerability

Please report suspected vulnerabilities privately to:

**security@redalertbot.ai**

We follow responsible disclosure. Please:

- **Do not** open a public issue, pull request, or discussion describing the
  vulnerability before it has been triaged and fixed.
- Include the affected version (`redalert version`), your operating system,
  steps to reproduce, and the expected and actual impact. Redact any real API
  keys, source code, or customer data from your report.
- Keep the details to the minimum needed to reproduce the issue.

Response window (business days, excluding public holidays):

- **Acknowledgement:** within 48 hours of your report.
- **Triage:** within 5 business days, including a severity assessment and whether
  we can reproduce the issue.
- **Fix:** we do not commit to a fixed deadline. We prioritise by severity and
  keep you informed of progress and of the planned release.

If you need to send sensitive material, contact us at the address above and ask
for a current encryption key before sending it. We do not publish a PGP
fingerprint in this document; always obtain keys through that channel.

## Security Model

`redalert` is a **stateless, zero-code-retention local client**.

- The client walks your workspace on your machine and builds analysis batches
  from the source files in scope. Those batches are sent to the Red Alert Bot API
  as part of the analysis request.
- The client does not write source code to disk, to a cache, or to logs, and it
  does not keep any state between runs other than the optional configuration
  file described below. Whatever the server retains is governed by the Red Alert
  Bot service; the client itself persists nothing beyond the request.
- The only local state is `~/.redalert/config.yaml`. The directory is created with
  mode `0700` and the file with mode `0600`. It is created only by
  `redalert auth login`, and `redalert auth logout` removes the stored API key from
  it.
- Set `REDALERT_HOME` to use another configuration directory.
- Report files written with `--out` are created with mode `0600`.

## Sensitive Files

Files that commonly hold secrets are excluded from workspace traversal
unconditionally. They are never opened, read, or sent, and this blocklist cannot
be disabled:

- `.env`, `.env.*`
- `*.pem`, `*.key`, `*.p12`, `*.pfx`
- `id_rsa*`, `id_ed25519*`
- `*.credentials`

Use a `.redalertignore` file at the workspace root to exclude additional paths
(for example generated code or vendored fixtures). It uses the same pattern style
as `.gitignore`. `.redalertignore` can only narrow the scope; it cannot re-include
blocklisted files.

## Transport Security

- The API endpoint must use **HTTPS**. Plain HTTP is rejected for any host other
  than loopback.
- `localhost` and `127.0.0.1` are accepted over HTTP for local testing only. Do
  not point production credentials at a plain-HTTP endpoint.
- The HTTP client requires **TLS 1.2 or newer**.
- Certificates are validated by the standard Go TLS stack against the system
  trust store.

## Bring Your Own LLM (BYOK)

When you supply your own LLM endpoint with `--llm-base-url`, `--llm-api-key` and
`--llm-model`:

- The three values are **all-or-none**. A partial configuration is rejected
  before any file is read or any request is made.
- `--llm-api-key` (or `REDALERT_LLM_API_KEY`) is held **only in process memory**
  for the single invocation. It is never written to `~/.redalert/config.yaml` or
  to any other file.
- The key is never printed, including with `--verbose`, and it is redacted from
  diagnostic output.
- Prefer the environment variable over the flag so the key does not end up in
  your shell history.

`redalert auth login` does not accept LLM settings.

## Credentials

- The Red Alert Bot API key is read from `REDALERT_API_KEY` first, then from the
  configuration file.
- The API key is sent only in the `Authorization` header over HTTPS and is never
  logged, including with `--verbose`.
- Use `redalert auth status --offline` to check which source is in use without
  making a network request.

## Scope

**In scope** for this policy: the `redalert` command-line client in this
repository, including its build and release artifacts (binaries, archives,
`checksums.txt`, the container image published to
`ghcr.io/redalertbotai/cli`, and the install scripts). Examples:

- Code execution, file disclosure, or secret leakage caused by the client.
- Bypass of the sensitive-file blocklist, the HTTPS requirement, or the `0600` /
  `0700` permissions on local state.
- Persistence or logging of the BYOK key, the API key, or source code.
- Install-script or release-artifact integrity issues, such as checksum bypass.

**Out of scope** for this repository: the Red Alert Bot SaaS backend and its
infrastructure. Report issues in the hosted service through the same address
(**security@redalertbot.ai**); we will route them internally. Do not test the
hosted service in ways that degrade it for other customers or that access data
that is not yours.

General findings in third-party dependencies should also be reported to the
upstream project; tell us if the issue affects `redalert`.

## Disclosure

Once a fix is available, we publish a release and describe the issue in the
release notes and the changelog, crediting the reporter if they wish. We ask
reporters to keep the details confidential until that release is published.

## Acknowledgements

We are grateful to researchers who report vulnerabilities responsibly. Reporters
who agree will be credited in the release notes for the fix.
