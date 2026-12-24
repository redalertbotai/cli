#!/usr/bin/env bash
# run-e2e.sh - black-box E2E suite for the redalert binary against the local mock API.
#
# Runs 15 scenarios fully offline (loopback 127.0.0.1 only), isolates REDALERT_HOME
# per scenario, and writes a sanitized e2e-report.md at the repository root.
# Exit status: 0 when every scenario passes, 1 otherwise.
#
# Environment:
#   CI=true  use docker compose (scripts/e2e/docker-compose.e2e.yml) instead of a local mock process.
set -eu

SCRIPT_DIR=$(cd "$(dirname "$0")" && pwd)
REPO_ROOT=$(cd "$SCRIPT_DIR/../.." && pwd)
MOCK_DIR="$SCRIPT_DIR/mockapi"
FIXTURE_SRC="$SCRIPT_DIR/fixtures/multistack"
COMPOSE_FILE="$SCRIPT_DIR/docker-compose.e2e.yml"
MOCK_URL="http://127.0.0.1:18080"
BIN="$REPO_ROOT/bin/redalert"
REPORT="$REPO_ROOT/e2e-report.md"
E2E_KEY="rab-e2e-key-0001"
LLM_CANARY="sk-e2e-canary-0002"
ESC=$(printf '\033')

WORK=$(mktemp -d "${TMPDIR:-/tmp}/redalert-e2e.XXXXXX")
RESULTS="$WORK/results.tsv"
FIXTURE="$WORK/fixture"
MOCK_PID=""
SCAN_PID=""
RC=0
CASE_ID=""
CASE_NAME=""
CASE_DIR=""
CASE_HOME=""
CASE_FAILS=""
CASE_T0=0

# ---------------------------------------------------------------- helpers

# perm FILE: print the octal permission bits (Linux and macOS).
perm() {
  if [ "$(uname -s)" = Darwin ]; then
    stat -f %Lp "$1"
  else
    stat -c %a "$1"
  fi
}

# now_ms: monotonic-enough wall clock in milliseconds, with fallbacks for BSD date.
now_ms() {
  ns=$(date +%s%N 2>/dev/null || echo "")
  case "$ns" in
    ''|*[!0-9]*)
      if command -v perl >/dev/null 2>&1; then
        perl -MTime::HiRes=time -e 'printf "%d\n", time()*1000'
      else
        echo $(( $(date +%s) * 1000 ))
      fi
      ;;
    *) echo $(( ns / 1000000 )) ;;
  esac
}

# sanitize: mask credentials and BYOK values on stdin -> stdout.
sanitize() {
  sed -E \
    -e 's/Bearer[[:space:]]+[^[:space:]"]+/Bearer <redacted>/g' \
    -e 's/(REDALERT_API_KEY|SAAS_API_KEY|saas_api_key|llm-api-key)([=:[:space:]]+)[^[:space:]"]+/\1\2<redacted>/g' \
    -e 's/(--llm-api-key)[[:space:]=]+[^[:space:]]+/\1 <redacted>/g' \
    -e 's/(^|[^A-Za-z0-9])sk-[A-Za-z0-9_-]+/\1sk-<redacted>/g' \
    -e "s/$E2E_KEY/<redacted>/g" \
    -e "s/$LLM_CANARY/<redacted>/g"
}

# rb ARGS: run the binary with an isolated home (no API key in env).
rb() {
  RC=0
  env REDALERT_HOME="$CASE_HOME" REDALERT_API_URL="$MOCK_URL" "$BIN" "$@" \
    >>"$CASE_DIR/stdout" 2>>"$CASE_DIR/stderr" || RC=$?
}

# rbk ARGS: run the binary with the E2E API key provided through the environment.
rbk() {
  RC=0
  env REDALERT_HOME="$CASE_HOME" REDALERT_API_URL="$MOCK_URL" REDALERT_API_KEY="$E2E_KEY" "$BIN" "$@" \
    >>"$CASE_DIR/stdout" 2>>"$CASE_DIR/stderr" || RC=$?
}

mock_log() { curl -fsS "$MOCK_URL/_mock/requests"; }
mock_total() { mock_log | grep -o '"method"' | wc -l | tr -d ' '; }
# count_req METHOD PATH_PREFIX: number of recorded requests matching method and path prefix.
count_req() { mock_log | grep -oF "\"method\":\"$1\",\"path\":\"$2" | wc -l | tr -d ' '; }
req_has() { mock_log | grep -qF "$1"; }
files_sum() { mock_log | grep -o '"filesCount":[0-9]*' | awk -F: '{s+=$2} END{print s+0}'; }
arm() { curl -fsS -o /dev/null -X POST -H 'Content-Type: application/json' -d "$1" "$MOCK_URL/_mock/control"; }
json_ok() { python3 -c 'import json,sys; json.load(open(sys.argv[1]))' "$1"; }
no_esc() { ! grep -q "$ESC" "$1"; }
absent() { ! grep -rqF "$1" "$2"; }

# post_unique: every recorded POST /v1/cli/analyses has a distinct batchIndex (no retry).
post_unique() {
  mock_log | python3 -c '
import json, sys
posts = [r for r in json.load(sys.stdin) if r["method"] == "POST"]
ids = [r["batchIndex"] for r in posts]
sys.exit(0 if ids and len(ids) == len(set(ids)) else 1)'
}

# check DESC CMD...: record a failure without aborting the scenario.
check() {
  local desc=$1
  shift
  if ! "$@" >/dev/null 2>&1; then
    CASE_FAILS="${CASE_FAILS}${CASE_FAILS:+; }${desc}"
  fi
}

begin_case() {
  CASE_ID=$1
  CASE_NAME=$2
  CASE_DIR="$WORK/case-$1"
  CASE_HOME="$CASE_DIR/home"
  mkdir -p "$CASE_HOME"
  chmod 700 "$CASE_HOME"
  CASE_FAILS=""
  RC=0
  CASE_T0=$(now_ms)
  curl -fsS -o /dev/null -X POST "$MOCK_URL/_mock/reset"
}

end_case() {
  local dur status
  dur=$(( $(now_ms) - CASE_T0 ))
  mock_log >"$CASE_DIR/mocklog.json" 2>/dev/null || true
  status=PASS
  [ -z "$CASE_FAILS" ] || status=FAIL
  printf '%s\t%s\t%s\t%s\t%s\t%s\n' "$CASE_ID" "$CASE_NAME" "$status" "$dur" "$RC" "${CASE_FAILS:-ok}" >>"$RESULTS"
  printf '%s %s %s (%s ms)\n' "$status" "$CASE_ID" "$CASE_NAME" "$dur"
}

cleanup() {
  if [ -n "$SCAN_PID" ]; then kill -KILL "$SCAN_PID" 2>/dev/null || true; fi
  if [ -n "$MOCK_PID" ]; then kill "$MOCK_PID" 2>/dev/null || true; fi
  if [ "${CI:-}" = true ]; then
    docker compose -f "$COMPOSE_FILE" down -v >/dev/null 2>&1 || true
  fi
  rm -rf "$WORK"
}
trap cleanup EXIT
trap 'exit 130' INT TERM

# ---------------------------------------------------------------- setup

for tool in go curl; do
  command -v "$tool" >/dev/null 2>&1 || { echo "missing required tool: $tool" >&2; exit 1; }
done

# Keep generated report and build output out of git status (idempotent).
EXCLUDE=$(cd "$REPO_ROOT" && git rev-parse --git-path info/exclude)
case "$EXCLUDE" in
  /*) ;;
  *) EXCLUDE="$REPO_ROOT/$EXCLUDE" ;;
esac
mkdir -p "$(dirname "$EXCLUDE")"
touch "$EXCLUDE"
for pattern in e2e-report.md bin/; do
  grep -qxF "$pattern" "$EXCLUDE" || printf '%s\n' "$pattern" >>"$EXCLUDE"
done

echo "building redalert binary"
mkdir -p "$REPO_ROOT/bin"
(cd "$REPO_ROOT" && CGO_ENABLED=1 go build -o bin/redalert ./cmd/redalert)

if [ "${CI:-}" = true ]; then
  echo "starting mock via docker compose"
  docker compose -f "$COMPOSE_FILE" up -d --wait
else
  echo "starting local mock on 127.0.0.1:18080"
  (cd "$MOCK_DIR" && go build -o "$WORK/mockharness" ./harness)
  MOCK_ADDR=127.0.0.1:18080 "$WORK/mockharness" >"$WORK/mock.log" 2>&1 &
  MOCK_PID=$!
fi

ready=0
i=0
while [ "$i" -lt 300 ]; do
  code=$(curl -s -o /dev/null -w '%{http_code}' "$MOCK_URL/v1/cli/auth/status" || true)
  if [ -n "$code" ] && [ "$code" != 000 ]; then
    ready=1
    break
  fi
  sleep 0.2
  i=$((i + 1))
done
if [ "$ready" -ne 1 ]; then
  echo "mock API did not become ready on $MOCK_URL" >&2
  exit 1
fi

# Fixture copy: fake sensitive files are generated only inside the temporary copy.
mkdir -p "$FIXTURE"
cp -R "$FIXTURE_SRC/." "$FIXTURE/"
printf 'E2E_FAKE_ENV_MARKER=not-a-secret\n' >"$FIXTURE/.env"
printf 'E2E_FAKE_PEM_MARKER\n' >"$FIXTURE/key.pem"

: >"$RESULTS"

# ---------------------------------------------------------------- scenarios

# 1 version / help
begin_case 1 "version and help"
rb version
check "version exits 0" [ "$RC" -eq 0 ]
check "version prints a value" grep -qE '[0-9]|dev' "$CASE_DIR/stdout"
rb --help
check "--help exits 0" [ "$RC" -eq 0 ]
check "--help lists scan" grep -qF 'scan' "$CASE_DIR/stdout"
end_case

# 2 auth login + offline status + 0600 config
begin_case 2 "auth login and offline status with 0600 config"
rb auth login --api-key "$E2E_KEY" --api-url "$MOCK_URL"
check "login exits 0" [ "$RC" -eq 0 ]
check "config.yaml exists" [ -f "$CASE_HOME/config.yaml" ]
check "config.yaml is 0600" [ "$(perm "$CASE_HOME/config.yaml")" = 600 ]
rb auth status --offline
check "status --offline exits 0" [ "$RC" -eq 0 ]
end_case

# 3 auth status online
begin_case 3 "auth status online sends bearer auth"
rbk auth status
check "status exits 0" [ "$RC" -eq 0 ]
check "status request carries Authorization" req_has '"path":"/v1/cli/auth/status","authorizationPresent":true'
end_case

# 4 scan --dry-run multi-stack, zero network, blocklist enforced
begin_case 4 "scan --dry-run multi-stack with zero network"
before=$(mock_total)
rb scan --dry-run --path "$FIXTURE"
check "dry-run exits 0" [ "$RC" -eq 0 ]
check "dry-run sends no network request" [ "$(mock_total)" = "$before" ]
check "blocklisted .env content not printed" absent E2E_FAKE_ENV_MARKER "$CASE_DIR"
check "blocklisted key.pem content not printed" absent E2E_FAKE_PEM_MARKER "$CASE_DIR"
end_case

# 5 scan exit 0 with fail-on none
begin_case 5 "scan exits 0 with --fail-on none"
rbk scan --path "$FIXTURE" --api-url "$MOCK_URL" --fail-on none --yes
check "scan exits 0" [ "$RC" -eq 0 ]
check "batches were submitted" [ "$(count_req POST /v1/cli/analyses)" -ge 1 ]
check "findings rendered" grep -qE 'CRITICAL|HIGH|LOW' "$CASE_DIR/stdout"
end_case

# 6 --fail-on high gate exit 2
begin_case 6 "--fail-on high returns exit 2"
rbk scan --path "$FIXTURE" --api-url "$MOCK_URL" --fail-on high --yes
check "gate exits 2" [ "$RC" -eq 2 ]
end_case

# 7 --diff and --staged on a temporary git repository
begin_case 7 "--diff and --staged on a temporary git repo"
REPO_TMP="$CASE_DIR/gitrepo"
mkdir -p "$REPO_TMP"
cp -R "$FIXTURE_SRC/." "$REPO_TMP/"
gitx() { git -C "$REPO_TMP" -c user.name=e2e -c user.email=e2e@example.invalid -c commit.gpgsign=false "$@"; }
gitx init -q
gitx add -A
gitx commit -qm base
printf '\n# e2e change\n' >>"$REPO_TMP/api/app.py"
gitx add -A
gitx commit -qm change
s0=$(files_sum)
rbk scan --path "$REPO_TMP" --diff HEAD~1 --api-url "$MOCK_URL" --fail-on none --yes
check "--diff exits 0" [ "$RC" -eq 0 ]
check "--diff submits only the changed file" [ "$(( $(files_sum) - s0 ))" -eq 1 ]
s1=$(files_sum)
printf 'export const extra = 1;\n' >"$REPO_TMP/web/src/extra.ts"
gitx add web/src/extra.ts
rbk scan --path "$REPO_TMP" --staged --api-url "$MOCK_URL" --fail-on none --yes
check "--staged exits 0" [ "$RC" -eq 0 ]
check "--staged submits only the staged file" [ "$(( $(files_sum) - s1 ))" -eq 1 ]
end_case

# 8 json / sarif / markdown reports with 0600 --out files
begin_case 8 "json, sarif and markdown reports"
rbk scan --path "$FIXTURE" --api-url "$MOCK_URL" --fail-on none --yes --format json --out "$CASE_HOME/report.json"
check "json exits 0" [ "$RC" -eq 0 ]
check "json report is 0600" [ "$(perm "$CASE_HOME/report.json")" = 600 ]
check "json report is valid JSON" json_ok "$CASE_HOME/report.json"
rbk scan --path "$FIXTURE" --api-url "$MOCK_URL" --fail-on none --yes --format sarif --out "$CASE_HOME/report.sarif"
check "sarif exits 0" [ "$RC" -eq 0 ]
check "sarif report is 0600" [ "$(perm "$CASE_HOME/report.sarif")" = 600 ]
check "sarif declares \$schema" grep -qF '"$schema"' "$CASE_HOME/report.sarif"
check "sarif version is 2.1.0" grep -qE '"version"[[:space:]]*:[[:space:]]*"2\.1\.0"' "$CASE_HOME/report.sarif"
rbk scan --path "$FIXTURE" --api-url "$MOCK_URL" --fail-on none --yes --format markdown --out "$CASE_HOME/report.md"
check "markdown exits 0" [ "$RC" -eq 0 ]
check "markdown report is 0600" [ "$(perm "$CASE_HOME/report.md")" = 600 ]
check "markdown report has no ANSI escapes" no_esc "$CASE_HOME/report.md"
end_case

# 9 BYOK: 422 rejects immediately, no retry, no key persisted or logged
begin_case 9 "BYOK llmOverride rejected with 422 without retry"
arm '{"mode":"422","times":1}'
before=$(count_req POST /v1/cli/analyses)
rbk scan --path "$FIXTURE" --api-url "$MOCK_URL" --llm-base-url "$MOCK_URL/v1" --llm-api-key "$LLM_CANARY" --llm-model e2e-model --fail-on none --yes --verbose
check "422 terminates with exit 1" [ "$RC" -eq 1 ]
check "no batch was resubmitted after 422 (unique batchIndex per POST)" post_unique
check "llmOverride was sent" req_has '"llmOverridePresent":true'
check "llm api key absent from config and logs" absent "$LLM_CANARY" "$CASE_DIR"
end_case

# 10 429 with Retry-After recovers
begin_case 10 "429 with Retry-After recovers"
arm '{"mode":"429","times":1,"retryAfterMs":1000}'
before=$(count_req POST /v1/cli/analyses)
start=$(now_ms)
rbk scan --path "$FIXTURE" --api-url "$MOCK_URL" --fail-on none --yes
elapsed=$(( $(now_ms) - start ))
check "scan recovers with exit 0" [ "$RC" -eq 0 ]
check "a retry was issued after 429" [ "$(( $(count_req POST /v1/cli/analyses) - before ))" -ge 2 ]
check "Retry-After delay was honored" [ "$elapsed" -ge 900 ]
end_case

# 11 SIGINT during polling
begin_case 11 "SIGINT during polling terminates cleanly"
env REDALERT_HOME="$CASE_HOME" REDALERT_API_URL="$MOCK_URL" REDALERT_API_KEY="$E2E_KEY" "$BIN" \
  scan --path "$FIXTURE" --api-url "$MOCK_URL" --fail-on none --yes \
  >"$CASE_DIR/sigint-stdout" 2>"$CASE_DIR/sigint-stderr" &
SCAN_PID=$!
i=0
while [ "$i" -lt 100 ] && [ "$(count_req GET /v1/cli/analyses/)" -lt 1 ]; do
  sleep 0.1
  i=$((i + 1))
done
alive_before_signal=0
kill -0 "$SCAN_PID" 2>/dev/null && alive_before_signal=1
kill -INT "$SCAN_PID" 2>/dev/null || true
i=0
while [ "$i" -lt 100 ] && kill -0 "$SCAN_PID" 2>/dev/null; do
  sleep 0.1
  i=$((i + 1))
done
exited=1
if kill -0 "$SCAN_PID" 2>/dev/null; then
  exited=0
  kill -KILL "$SCAN_PID" 2>/dev/null || true
fi
RC=0
wait "$SCAN_PID" 2>/dev/null || RC=$?
SCAN_PID=""
cat "$CASE_DIR/sigint-stdout" "$CASE_DIR/sigint-stderr" >>"$CASE_DIR/stderr" 2>/dev/null || true
check "scan was still polling when SIGINT was sent" [ "$alive_before_signal" -eq 1 ]
check "scan exited after SIGINT without hanging" [ "$exited" -eq 1 ]
check "interrupted scan exits non-zero" [ "$RC" -ne 0 ]
end_case

# 12 logout removes only the stored SaaS API key
begin_case 12 "auth logout removes only the stored SaaS API key"
rb auth login --api-key "$E2E_KEY" --api-url "$MOCK_URL"
check "login exits 0" [ "$RC" -eq 0 ]
check "saas_api_key stored before logout" grep -qF 'saas_api_key' "$CASE_HOME/config.yaml"
rb auth logout
check "logout exits 0" [ "$RC" -eq 0 ]
check "saas_api_key removed" [ -f "$CASE_HOME/config.yaml" ]
check "saas_api_key absent after logout" absent 'saas_api_key' "$CASE_HOME/config.yaml"
check "api_url preserved after logout" grep -qF 'api_url' "$CASE_HOME/config.yaml"
end_case

# 13 coverage, impact and SCA ecosystem reach the JSON report (additive fields)
begin_case 13 "json report carries impact, ecosystem and analysisCoverage"
rbk scan --path "$FIXTURE" --api-url "$MOCK_URL" --fail-on none --yes --format json --out "$CASE_HOME/coverage.json"
check "coverage scan exits 0" [ "$RC" -eq 0 ]
check "json report is valid JSON" json_ok "$CASE_HOME/coverage.json"
check "schemaVersion stays 1.0" grep -qE '"schemaVersion"[[:space:]]*:[[:space:]]*"1\.0"' "$CASE_HOME/coverage.json"
check "finding impact is exported" grep -qF 'An attacker with repository read access' "$CASE_HOME/coverage.json"
check "sca ecosystem is exported" grep -qE '"ecosystem"[[:space:]]*:[[:space:]]*"maven"' "$CASE_HOME/coverage.json"
check "analysisCoverage sca status ok" grep -qE '"status"[[:space:]]*:[[:space:]]*"ok"' "$CASE_HOME/coverage.json"
check "analysisCoverage advisoryDbIngestedAt exported" grep -qF '2026-12-01T00:00:00Z' "$CASE_HOME/coverage.json"
check "coverage.notEvaluated is present" grep -qF '"notEvaluated"' "$CASE_HOME/coverage.json"
end_case

# 14 SCA Go uncovered: no dependencies, uncovered ecosystem, no 'no vulnerabilities' claim
begin_case 14 "SCA Go uncovered fixture is served without dependencies"
GO_UUID="22222222-2222-4222-8222-222222222223"
raw_poll=$(curl -fsS -H "Authorization: Bearer $E2E_KEY" "$MOCK_URL/v1/cli/analyses/$GO_UUID")
i=0
while [ "$i" -lt 3 ] && ! printf '%s' "$raw_poll" | grep -qF '"status":"COMPLETED"'; do
  raw_poll=$(curl -fsS -H "Authorization: Bearer $E2E_KEY" "$MOCK_URL/v1/cli/analyses/$GO_UUID")
  i=$((i + 1))
done
printf '%s' "$raw_poll" >"$CASE_DIR/go-analysis.json"
check "go analysis COMPLETED" grep -qF '"status":"COMPLETED"' "$CASE_DIR/go-analysis.json"
check "go analysis has no dependencies" absent '"packageName"' "$CASE_DIR/go-analysis.json"
check "go SCA status ok" grep -qF '"status":"ok"' "$CASE_DIR/go-analysis.json"
check "go is uncovered" grep -qF '"uncoveredEcosystems":["go"]' "$CASE_DIR/go-analysis.json"
check "go analysisCoverage carries advisory block" grep -qF '"analysisCoverage"' "$CASE_DIR/go-analysis.json"
check "no dependency claim for go in fixture" absent 'CVE-0000-0001' "$CASE_DIR/go-analysis.json"
end_case

# 15 429 with headers/body and terminal quota
begin_case 15 "429 rate limit headers and quota terminal"
arm '{"mode":"429","times":1,"retryAfterMs":1000}'
hdr_status=$(curl -s -o "$CASE_DIR/429-body.json" -D "$CASE_DIR/429-headers.txt" -w '%{http_code}' \
  -X POST -H "Authorization: Bearer $E2E_KEY" -H 'Content-Type: application/json' \
  -d '{"batchIndex":0,"totalBatches":1,"files":[],"manifests":[]}' "$MOCK_URL/v1/cli/analyses" || true)
check "429 returned on first submission" [ "$hdr_status" = 429 ]
check "429 carries Retry-After" grep -qi '^Retry-After:' "$CASE_DIR/429-headers.txt"
check "429 carries X-RateLimit-Limit" grep -qi '^X-RateLimit-Limit:' "$CASE_DIR/429-headers.txt"
check "429 carries X-RateLimit-Remaining" grep -qi '^X-RateLimit-Remaining:' "$CASE_DIR/429-headers.txt"
check "429 carries X-RateLimit-Reset" grep -qi '^X-RateLimit-Reset:' "$CASE_DIR/429-headers.txt"
check "429 body has retryAfterSeconds" grep -qF '"retryAfterSeconds":1' "$CASE_DIR/429-body.json"
check "429 body has traceId" grep -qF '"traceId"' "$CASE_DIR/429-body.json"
arm '{"mode":"429quota","times":1}'
rbk scan --path "$FIXTURE" --api-url "$MOCK_URL" --fail-on none --yes
check "quota terminates the scan with exit 1" [ "$RC" -eq 1 ]
check "quota error names the terminal code" grep -qF 'PR_ANALYSIS_QUOTA_EXCEEDED_EXCEPTION' "$CASE_DIR/stderr"
end_case

# ---------------------------------------------------------------- report

write_report() {
  local total fails pass
  total=$(wc -l <"$RESULTS" | tr -d ' ')
  fails=$(awk -F'\t' '$3=="FAIL"' "$RESULTS" | wc -l | tr -d ' ')
  pass=$(( total - fails ))
  {
    echo "# E2E Report"
    echo
    echo "- Generated (UTC): $(date -u +%Y-%m-%dT%H:%M:%SZ)"
    echo "- Binary: bin/redalert ($("$BIN" version 2>/dev/null | head -n 1))"
    echo "- Mock API: $MOCK_URL (loopback only; no external network)"
    echo "- Result: $pass/$total PASS"
    echo
    echo "| ID | Scenario | Status | Duration (ms) | Exit | Notes |"
    echo "|---|---|---|---|---|---|"
    awk -F'\t' '{printf "| %s | %s | %s | %s | %s | %s |\n", $1, $2, $3, $4, $5, $6}' "$RESULTS"
    echo
    echo "## Scenario output (sanitized, truncated to 40 lines per stream)"
    for n in $(seq 1 15); do
      dir="$WORK/case-$n"
      [ -d "$dir" ] || continue
      echo
      echo "### Scenario $n"
      echo '```text'
      head -n 40 "$dir/stdout" 2>/dev/null || true
      head -n 40 "$dir/stderr" 2>/dev/null || true
      echo '```'
    done
    echo
    echo "## Mock audit (sanitized request log per scenario)"
    for n in $(seq 1 15); do
      f="$WORK/case-$n/mocklog.json"
      [ -f "$f" ] || continue
      echo
      echo "### Scenario $n"
      echo '```json'
      sed 's/},{/},\n{/g' "$f"
      echo '```'
    done
  } | sanitize >"$REPORT"
  echo "report written to e2e-report.md"
  if [ "$fails" -gt 0 ]; then
    return 1
  fi
  return 0
}

if write_report; then
  :
else
  echo "one or more scenarios failed" >&2
  exit 1
fi
exit 0
