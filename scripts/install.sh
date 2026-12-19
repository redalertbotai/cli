#!/bin/sh
# install.sh - install the redalert CLI from a GitHub release, verifying SHA-256 first.
#
# Supported: Linux (amd64, arm64) and macOS (amd64, arm64). On Windows use install.ps1.
#
# Environment overrides:
#   REDALERT_VERSION   Version to install, with or without a leading "v".
#                      Default: latest release (resolved through the GitHub API).
#   INSTALL_DIR        Destination directory for the redalert binary.
#                      Default: /usr/local/bin when writable, otherwise $HOME/.local/bin.
#   REDALERT_BASE_URL  Base URL serving the release archive and checksums.txt.
#                      Default: https://github.com/redalertbotai/cli/releases/download/v<VERSION>
#                      Accepts https://, file:// (local testing) and http:// for localhost/127.0.0.1 only.
#
# Assumption: GoReleaser's {{ .Version }} is the git tag without its leading "v",
# so tag v1.2.3 produces redalert_1.2.3_linux_amd64.tar.gz (see .goreleaser.yaml).
#
# The binary is only copied into INSTALL_DIR after the archive's SHA-256 has been
# verified against checksums.txt. Any mismatch aborts with a non-zero exit code.

set -eu

REPO="redalertbotai/cli"
API_LATEST="https://api.github.com/repos/${REPO}/releases/latest"

die() {
	printf 'error: %s\n' "$*" >&2
	exit 1
}

warn() {
	printf 'warning: %s\n' "$*" >&2
}

have() {
	command -v "$1" >/dev/null 2>&1
}

# download URL DEST: fetch a URL into a file (curl preferred, wget fallback).
download() {
	if have curl; then
		curl -fsSL -o "$2" "$1"
	elif have wget; then
		wget -q -O "$2" "$1"
	else
		return 1
	fi
}

# fetch_stdout URL: print a URL's body to stdout (curl preferred, wget fallback).
fetch_stdout() {
	if have curl; then
		curl -fsSL "$1"
	elif have wget; then
		wget -q -O - "$1"
	else
		return 1
	fi
}

if ! have curl && ! have wget; then
	die "neither curl nor wget is available; install one of them and retry"
fi

# --- Platform detection -----------------------------------------------------

case "$(uname -s)" in
Linux) OS=linux ;;
Darwin) OS=darwin ;;
*) die "unsupported operating system '$(uname -s)': supported are Linux and Darwin (macOS); on Windows use scripts/install.ps1" ;;
esac

case "$(uname -m)" in
x86_64 | amd64) ARCH=amd64 ;;
aarch64 | arm64) ARCH=arm64 ;;
*) die "unsupported architecture '$(uname -m)': supported are x86_64/amd64 and aarch64/arm64" ;;
esac

# --- Version resolution -----------------------------------------------------

if [ -n "${REDALERT_VERSION:-}" ]; then
	VERSION_RAW=$REDALERT_VERSION
else
	VERSION_RAW=$(fetch_stdout "$API_LATEST" |
		sed -n 's/.*"tag_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' |
		head -n 1) || VERSION_RAW=""
	if [ -z "$VERSION_RAW" ]; then
		die "could not resolve the latest release from ${API_LATEST}; set REDALERT_VERSION explicitly (e.g. REDALERT_VERSION=1.0.0)"
	fi
fi

VERSION=${VERSION_RAW#v}
case "$VERSION" in
'' | *[!0-9A-Za-z.+_-]*) die "invalid version '${VERSION_RAW}'" ;;
esac

# --- Download location ------------------------------------------------------

BASE_URL=${REDALERT_BASE_URL:-https://github.com/${REPO}/releases/download/v${VERSION}}
BASE_URL=${BASE_URL%/}
case "$BASE_URL" in
https://* | file://* | http://127.0.0.1/* | http://127.0.0.1:* | http://localhost/* | http://localhost:*) ;;
*) die "REDALERT_BASE_URL must use https (http is allowed only for localhost or 127.0.0.1): ${BASE_URL}" ;;
esac

ARCHIVE="redalert_${VERSION}_${OS}_${ARCH}.tar.gz"

# --- Install directory ------------------------------------------------------

if [ -z "${INSTALL_DIR:-}" ]; then
	if [ -d /usr/local/bin ] && [ -w /usr/local/bin ]; then
		INSTALL_DIR=/usr/local/bin
	else
		[ -n "${HOME:-}" ] || die "HOME is not set; set INSTALL_DIR to a writable directory"
		INSTALL_DIR="${HOME}/.local/bin"
	fi
fi

if [ -d "$INSTALL_DIR" ] && [ ! -w "$INSTALL_DIR" ]; then
	die "INSTALL_DIR '${INSTALL_DIR}' is not writable; re-run with a writable directory, e.g. INSTALL_DIR=\$HOME/.local/bin sh install.sh (or use sudo for /usr/local/bin)"
fi

# --- Download to a private temporary directory ------------------------------

TMP_DIR=$(mktemp -d) || die "could not create a temporary directory"
trap 'rm -rf "$TMP_DIR"' EXIT INT TERM

printf 'Installing redalert %s (%s/%s)\n' "$VERSION" "$OS" "$ARCH"
printf 'Downloading %s\n' "$ARCHIVE"
download "${BASE_URL}/${ARCHIVE}" "${TMP_DIR}/${ARCHIVE}" ||
	die "failed to download ${BASE_URL}/${ARCHIVE}"
download "${BASE_URL}/checksums.txt" "${TMP_DIR}/checksums.txt" ||
	die "failed to download ${BASE_URL}/checksums.txt"

# --- SHA-256 verification (before any extraction or installation) -----------

ENTRY_COUNT=$(awk -v f="$ARCHIVE" '{ n = $2; sub(/^\*/, "", n); if (n == f) c++ } END { print c + 0 }' \
	"${TMP_DIR}/checksums.txt")
if [ "$ENTRY_COUNT" -ne 1 ]; then
	die "checksums.txt has ${ENTRY_COUNT} entries for ${ARCHIVE} (expected exactly 1); aborting, nothing installed"
fi

if [ "$OS" = darwin ] && have shasum; then
	verify_checksum() { (cd "$TMP_DIR" && shasum -a 256 -c --ignore-missing checksums.txt); }
elif have sha256sum; then
	verify_checksum() { (cd "$TMP_DIR" && sha256sum -c --ignore-missing checksums.txt); }
elif have shasum; then
	verify_checksum() { (cd "$TMP_DIR" && shasum -a 256 -c --ignore-missing checksums.txt); }
else
	die "no SHA-256 tool found (need sha256sum or shasum); refusing to install unverified binary"
fi

printf 'Verifying SHA-256 checksum\n'
if ! verify_checksum; then
	die "SHA-256 checksum mismatch for ${ARCHIVE}; aborting before extraction, nothing installed"
fi

# --- Extraction and installation --------------------------------------------

EXTRACT_DIR="${TMP_DIR}/extract"
mkdir -p "$EXTRACT_DIR"
tar -xzf "${TMP_DIR}/${ARCHIVE}" -C "$EXTRACT_DIR" ||
	die "failed to extract ${ARCHIVE}"
[ -f "${EXTRACT_DIR}/redalert" ] ||
	die "archive ${ARCHIVE} does not contain the redalert binary"

mkdir -p "$INSTALL_DIR" 2>/dev/null ||
	die "could not create INSTALL_DIR '${INSTALL_DIR}'; re-run with a writable directory, e.g. INSTALL_DIR=\$HOME/.local/bin"
[ -w "$INSTALL_DIR" ] ||
	die "INSTALL_DIR '${INSTALL_DIR}' is not writable; re-run with a writable directory, e.g. INSTALL_DIR=\$HOME/.local/bin"

cp "${EXTRACT_DIR}/redalert" "${INSTALL_DIR}/redalert"
chmod +x "${INSTALL_DIR}/redalert"

printf 'Installed redalert %s to %s/redalert\n' "$VERSION" "$INSTALL_DIR"

case ":${PATH}:" in
*":${INSTALL_DIR}:"*) ;;
*)
	shell_name=$(basename "${SHELL:-sh}")
	rc_file=""
	fish_shell=0
	if [ -n "${HOME:-}" ]; then
		case "$shell_name" in
		zsh) rc_file="${HOME}/.zshrc" ;;
		bash)
			if [ -f "${HOME}/.bashrc" ]; then
				rc_file="${HOME}/.bashrc"
			else
				rc_file="${HOME}/.bash_profile"
			fi
			;;
		fish) fish_shell=1 ;;
		*) rc_file="${HOME}/.profile" ;;
		esac
	fi

	export_line="export PATH=\"${INSTALL_DIR}:\$PATH\""

	warn "${INSTALL_DIR} is not in your PATH, so 'redalert' cannot be run yet."
	printf '\nAdd it for this terminal:\n  %s\n' "$export_line" >&2
	if [ "$fish_shell" -eq 1 ]; then
		printf '\nMake it permanent by running once:\n  fish_add_path %s\n' "$INSTALL_DIR" >&2
	elif [ -n "$rc_file" ] && grep -qF "$INSTALL_DIR" "$rc_file" 2>/dev/null; then
		printf '\n%s already references %s; open a new terminal to pick it up.\n' "$rc_file" "$INSTALL_DIR" >&2
	elif [ -n "$rc_file" ]; then
		printf '\nMake it permanent by adding that line to %s:\n  echo %s >> %s\n' \
			"$rc_file" "'${export_line}'" "$rc_file" >&2
	fi
	printf '\nThen verify with:\n  redalert --help\n' >&2
	printf '\nAlternatively, install into a directory that is already on your PATH:\n  sudo INSTALL_DIR=/usr/local/bin sh install.sh\n' >&2
	;;
esac
