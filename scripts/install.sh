#!/usr/bin/env bash
# Installs yangctl from its GitHub releases, like helm's get-helm-3:
#
#   curl -fsSL https://raw.githubusercontent.com/rogersacchelli/yangctl/main/scripts/install.sh | bash
#
# It picks the archive for this OS and CPU, checks it against the release's
# checksums.txt and installs the binary (with sudo only if the directory
# needs it). While the repository is private, downloads need GitHub access:
# GITHUB_TOKEN in the environment, or a logged-in gh CLI.
#
# Options (or environment variables):
#   -v, --version vX.Y.Z    release to install (YANGCTL_VERSION; default: latest)
#   -d, --install-dir DIR   where to put yangctl (YANGCTL_INSTALL_DIR; default /usr/local/bin)
#   --no-sudo               never use sudo
#   -f, --force             reinstall even if that version is installed
#   -h, --help
set -euo pipefail

REPO=rogersacchelli/yangctl
BIN=yangctl
VERSION=${YANGCTL_VERSION:-}
INSTALL_DIR=${YANGCTL_INSTALL_DIR:-/usr/local/bin}
USE_SUDO=1
FORCE=0

say() { printf '%s\n' "$*" >&2; }
die() { say "error: $*"; exit 1; }

usage() {
	cat <<EOF
Installs yangctl from https://github.com/$REPO/releases.

Usage: install.sh [options]
  -v, --version vX.Y.Z    release to install (YANGCTL_VERSION; default: latest)
  -d, --install-dir DIR   where to put yangctl (YANGCTL_INSTALL_DIR; default /usr/local/bin)
  --no-sudo               never use sudo
  -f, --force             reinstall even if that version is installed
  -h, --help

While the repository is private, set GITHUB_TOKEN or log in with 'gh auth login'.
EOF
}

while [ $# -gt 0 ]; do
	case $1 in
	-v | --version) VERSION=${2:?--version needs a value}; shift ;;
	-d | --install-dir) INSTALL_DIR=${2:?--install-dir needs a value}; shift ;;
	--no-sudo) USE_SUDO=0 ;;
	-f | --force) FORCE=1 ;;
	-h | --help) usage; exit 0 ;;
	*) die "unknown option $1 (see --help)" ;;
	esac
	shift
done
if [ -n "$VERSION" ] && [ "${VERSION#v}" = "$VERSION" ]; then
	VERSION=v$VERSION
fi

detect_platform() {
	case $(uname -s) in
	Linux) OS=linux ;;
	Darwin) OS=darwin ;;
	MINGW* | MSYS* | CYGWIN*) die "on Windows, download the .zip from https://github.com/$REPO/releases" ;;
	*) die "unsupported OS $(uname -s)" ;;
	esac
	case $(uname -m) in
	x86_64 | amd64) ARCH=amd64 ;;
	aarch64 | arm64) ARCH=arm64 ;;
	*) die "unsupported CPU $(uname -m)" ;;
	esac
}

# How releases are fetched: the GitHub API with a token, the gh CLI, or
# plain downloads (public repository).
pick_method() {
	command -v curl >/dev/null || die "curl is required"
	if [ -n "${GITHUB_TOKEN:-}" ]; then
		METHOD=token
	elif command -v gh >/dev/null && gh auth status --hostname github.com >/dev/null 2>&1; then
		METHOD=gh
	else
		METHOD=public
	fi
}

api() { # path → JSON on stdout, newlines removed
	curl -fsL -H "Authorization: Bearer $GITHUB_TOKEN" -H "Accept: application/vnd.github+json" \
		"https://api.github.com/repos/$REPO/$1" | tr -d '\n'
}

resolve_version() {
	[ -n "$VERSION" ] && return
	case $METHOD in
	token) VERSION=$(api releases/latest | grep -o '"tag_name": *"[^"]*"' | head -1 | sed 's/.*"\([^"]*\)"$/\1/') || true ;;
	gh) VERSION=$(gh release view --repo "$REPO" --json tagName --jq .tagName 2>/dev/null) || true ;;
	public) VERSION=$(curl -fsLI -o /dev/null -w '%{url_effective}' "https://github.com/$REPO/releases/latest" | sed 's#.*/tag/##') || true ;;
	esac
	case $VERSION in
	v[0-9]*) ;;
	*) not_found "the latest release" ;;
	esac
}

not_found() {
	if [ "$METHOD" = public ]; then
		die "cannot get $1 of $REPO. The repository may be private: set GITHUB_TOKEN or log in with 'gh auth login'"
	fi
	if [ "$METHOD" = token ]; then
		die "cannot get $1 of $REPO: check GITHUB_TOKEN (it needs read access to the repository's contents)"
	fi
	die "cannot get $1 of $REPO"
}

download() { # asset file → saved in $TMP
	case $METHOD in
	token)
		local id
		id=$(api "releases/tags/$VERSION" |
			grep -o '"url": *"[^"]*/releases/assets/[0-9]*"[^}]*"name": *"[^"]*"' |
			grep "\"name\": *\"$1\"" | head -1 | sed 's#.*/releases/assets/\([0-9]*\)".*#\1#') || true
		[ -n "$id" ] || not_found "$1 in $VERSION"
		curl -fsSL -H "Authorization: Bearer $GITHUB_TOKEN" -H "Accept: application/octet-stream" \
			-o "$TMP/$1" "https://api.github.com/repos/$REPO/releases/assets/$id" || not_found "$1"
		;;
	gh) gh release download "$VERSION" --repo "$REPO" --pattern "$1" --dir "$TMP" >/dev/null 2>&1 || not_found "$1 in $VERSION" ;;
	public) curl -fsSL -o "$TMP/$1" "https://github.com/$REPO/releases/download/$VERSION/$1" || not_found "$1 in $VERSION" ;;
	esac
}

sha256() {
	if command -v sha256sum >/dev/null; then
		sha256sum "$1" | cut -d' ' -f1
	elif command -v shasum >/dev/null; then
		shasum -a 256 "$1" | cut -d' ' -f1
	else
		die "sha256sum or shasum is required to check the download"
	fi
}

verify() { # archive
	local want got
	want=$(grep " $1\$" "$TMP/checksums.txt" | cut -d' ' -f1) || true
	[ -n "$want" ] || die "$1 is not listed in checksums.txt"
	got=$(sha256 "$TMP/$1")
	[ "$want" = "$got" ] || die "checksum mismatch for $1: expected $want, got $got"
}

# prepare_dir decides, before downloading, whether installing needs sudo.
prepare_dir() {
	SUDO=()
	mkdir -p "$INSTALL_DIR" 2>/dev/null || true
	if [ ! -w "$INSTALL_DIR" ]; then
		[ "$USE_SUDO" = 1 ] || die "$INSTALL_DIR is not writable; use --install-dir \$HOME/.local/bin"
		command -v sudo >/dev/null || die "$INSTALL_DIR is not writable and sudo is not available"
		say "Installing to $INSTALL_DIR needs sudo."
		SUDO=(sudo)
	fi
}

install_bin() {
	# ${a[@]+...}: bash 3.2 (macOS) treats an empty array as unset under set -u.
	${SUDO[@]+"${SUDO[@]}"} mkdir -p "$INSTALL_DIR"
	${SUDO[@]+"${SUDO[@]}"} install -m 0755 "$1" "$INSTALL_DIR/$BIN"
}

main() {
	detect_platform
	pick_method
	resolve_version

	local target=$INSTALL_DIR/$BIN
	if [ "$FORCE" = 0 ] && [ -x "$target" ] && "$target" --version 2>/dev/null | grep -q "version ${VERSION#v} "; then
		say "$BIN $VERSION is already installed at $target (use --force to reinstall)."
		return
	fi

	prepare_dir
	local archive=${BIN}_${VERSION#v}_${OS}_${ARCH}.tar.gz
	TMP=$(mktemp -d)
	trap 'rm -rf "$TMP"' EXIT
	say "Downloading $BIN $VERSION for $OS/$ARCH..."
	download checksums.txt
	download "$archive"
	verify "$archive"
	mkdir "$TMP/x"
	tar -xzf "$TMP/$archive" -C "$TMP/x" "$BIN"
	install_bin "$TMP/x/$BIN"

	say "Installed $("$target" --version) at $target"
	local found
	found=$(command -v "$BIN" || true)
	if [ -z "$found" ]; then
		say "Note: $INSTALL_DIR is not in your PATH."
	elif [ "$found" != "$target" ]; then
		say "Note: '$BIN' runs $found, which comes before $INSTALL_DIR in your PATH."
	fi
	say "Shell completion: add 'source <($BIN completion bash)' to ~/.bashrc (or see '$BIN completion --help')."
}

main
