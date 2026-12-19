#!/usr/bin/env bash
# Deterministic offline tests for scripts/install.sh (task 6.5).
#
# Fixtures are built locally and served through file:// URLs, so no network
# access (GitHub, api.redalertbot.ai or any LLM provider) is required.
# Exit code: 0 when every case passes, 1 otherwise.
set -eu

SCRIPT_DIR=$(cd "$(dirname "$0")" && pwd)
INSTALLER="${SCRIPT_DIR}/install.sh"
VERSION="0.0.1"

case "$(uname -s)" in
Linux) OS=linux ;;
Darwin) OS=darwin ;;
*)
	echo "SKIP: unsupported host OS for install.sh tests"
	exit 0
	;;
esac
case "$(uname -m)" in
x86_64 | amd64) ARCH=amd64 ;;
aarch64 | arm64) ARCH=arm64 ;;
*)
	echo "SKIP: unsupported host architecture for install.sh tests"
	exit 0
	;;
esac

ARCHIVE="redalert_${VERSION}_${OS}_${ARCH}.tar.gz"
WORK=$(mktemp -d "${TMPDIR:-/tmp}/redalert-install-test.XXXXXX")
trap 'rm -rf "$WORK"' EXIT

PASSED=0
FAILED=0

pass() {
	PASSED=$((PASSED + 1))
	printf 'PASS: %s\n' "$1"
}

fail() {
	FAILED=$((FAILED + 1))
	printf 'FAIL: %s\n' "$1"
}

sha256_of() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$1" | awk '{print $1}'
	else
		shasum -a 256 "$1" | awk '{print $1}'
	fi
}

# make_fixture NAME TAMPER(0|1) CHECKSUM_MODE(good|missing)
# Builds a release-like archive and checksums.txt under $WORK/NAME.
# TAMPER=1 modifies the archive after its checksum was recorded.
# CHECKSUM_MODE=missing omits the archive's line from checksums.txt.
make_fixture() {
	dir="${WORK}/$1"
	mkdir -p "${dir}/stage"

	printf '#!/bin/sh\necho "redalert %s (offline test fixture)"\n' "$VERSION" >"${dir}/stage/redalert"
	chmod +x "${dir}/stage/redalert"
	printf 'Test fixture license\n' >"${dir}/stage/LICENSE"
	printf '# redalert test fixture\n' >"${dir}/stage/README.md"
	tar -czf "${dir}/${ARCHIVE}" -C "${dir}/stage" redalert LICENSE README.md

	: >"${dir}/checksums.txt"
	if [ "$3" = good ]; then
		printf '%s  %s\n' "$(sha256_of "${dir}/${ARCHIVE}")" "$ARCHIVE" >>"${dir}/checksums.txt"
	fi
	# Entry for another platform: must be ignored (--ignore-missing).
	printf '%064d  redalert_%s_windows_amd64.zip\n' 0 "$VERSION" >>"${dir}/checksums.txt"

	if [ "$2" = 1 ]; then
		printf 'tampered-bytes' >>"${dir}/${ARCHIVE}"
	fi
}

# run_installer FIXTURE_DIR INSTALL_DIR: runs install.sh offline; sets RC and LOG.
run_installer() {
	LOG="${WORK}/install-$(basename "$2").log"
	set +e
	env REDALERT_BASE_URL="file://$1" \
		REDALERT_VERSION="$VERSION" \
		INSTALL_DIR="$2" \
		sh "$INSTALLER" >"$LOG" 2>&1
	RC=$?
	set -e
}

# Case 1: valid checksum -> installs the binary and exits 0.
make_fixture good-fixture 0 good
GOOD_INSTALL="${WORK}/install-good"
mkdir -p "$GOOD_INSTALL"
run_installer "${WORK}/good-fixture" "$GOOD_INSTALL"
if [ "$RC" -eq 0 ] && [ -x "${GOOD_INSTALL}/redalert" ] &&
	"${GOOD_INSTALL}/redalert" | grep -q "redalert ${VERSION}"; then
	pass "valid checksum installs redalert into INSTALL_DIR (exit 0)"
else
	fail "valid checksum install failed (exit ${RC}); log: $(cat "$LOG")"
fi

# Case 2: INSTALL_DIR outside PATH -> the log explains how to enable the CLI.
if grep -qF 'export PATH="' "$LOG" && grep -qF 'redalert --help' "$LOG"; then
	pass "install outside PATH prints the export line and a verification step"
else
	fail "outside-PATH guidance missing; log: $(cat "$LOG")"
fi

# Case 3: tampered archive (checksum mismatch) -> aborts, INSTALL_DIR stays empty.
make_fixture bad-fixture 1 good
BAD_INSTALL="${WORK}/install-bad"
mkdir -p "$BAD_INSTALL"
run_installer "${WORK}/bad-fixture" "$BAD_INSTALL"
if [ "$RC" -ne 0 ] && [ -z "$(ls -A "$BAD_INSTALL")" ] && grep -q "checksum mismatch" "$LOG"; then
	pass "checksum mismatch aborts with exit ${RC} and leaves INSTALL_DIR empty"
else
	fail "checksum mismatch case: exit ${RC}, INSTALL_DIR contents: [$(ls -A "$BAD_INSTALL")]; log: $(cat "$LOG")"
fi

# Case 4: archive missing from checksums.txt -> aborts, INSTALL_DIR stays empty.
make_fixture unlisted-fixture 0 missing
UNLISTED_INSTALL="${WORK}/install-unlisted"
mkdir -p "$UNLISTED_INSTALL"
run_installer "${WORK}/unlisted-fixture" "$UNLISTED_INSTALL"
if [ "$RC" -ne 0 ] && [ -z "$(ls -A "$UNLISTED_INSTALL")" ]; then
	pass "archive without checksum entry aborts with exit ${RC} and leaves INSTALL_DIR empty"
else
	fail "unlisted archive case: exit ${RC}, INSTALL_DIR contents: [$(ls -A "$UNLISTED_INSTALL")]; log: $(cat "$LOG")"
fi

printf '\nResults: %d passed, %d failed\n' "$PASSED" "$FAILED"
[ "$FAILED" -eq 0 ]
