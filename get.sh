#!/bin/sh
# Install haco from a GitHub release, picking the build for this machine.
#
#   curl -fsSL https://raw.githubusercontent.com/abhishek776655/docker-orchestrator/main/get.sh | sh
#
# Options (after `sh -s --` when piped):
#   --node            worker node only: agent and haco (no control plane, no web console)
#   --version vX.Y.Z  a specific release (default: the latest)
#   --dir PATH        where the binaries go (default: ~/.local/bin)
#
#   curl -fsSL .../get.sh | sh -s -- --node
#
# The same settings can come from HACO_NODE=1, HACO_VERSION, HACO_INSTALL_DIR.
# Needs curl or wget, tar, and shasum or sha256sum. macOS or Linux, arm64 or amd64.
set -eu

REPO="abhishek776655/docker-orchestrator"
NODE="${HACO_NODE:-}"
VERSION="${HACO_VERSION:-}"
DIR="${HACO_INSTALL_DIR:-$HOME/.local/bin}"
WEB_DIR="${HACO_DATA_DIR:-$HOME/.haco}/web"

say() { printf '%s\n' "$*"; }
die() { printf 'haco install: %s\n' "$*" >&2; exit 1; }

while [ $# -gt 0 ]; do
	case "$1" in
	--node) NODE=1 ;;
	--version) [ $# -ge 2 ] || die "--version needs a value, e.g. v0.1.0"; VERSION="$2"; shift ;;
	--version=*) VERSION="${1#*=}" ;;
	--dir) [ $# -ge 2 ] || die "--dir needs a path"; DIR="$2"; shift ;;
	--dir=*) DIR="${1#*=}" ;;
	-h | --help) sed -n '2,15p' "$0" 2>/dev/null || true; exit 0 ;;
	*) die "unknown option: $1" ;;
	esac
	shift
done

# ---- this machine -----------------------------------------------------------

case "$(uname -s)" in
Darwin) OS=darwin ;;
Linux) OS=linux ;;
*) die "unsupported OS $(uname -s): haco runs on macOS and Linux" ;;
esac
case "$(uname -m)" in
x86_64 | amd64) ARCH=amd64 ;;
arm64 | aarch64) ARCH=arm64 ;;
*) die "unsupported CPU $(uname -m): haco is built for arm64 and amd64" ;;
esac
# A shell running under Rosetta reports x86_64 on an Apple Silicon Mac:
# install the native build anyway.
if [ "$OS" = darwin ] && [ "$ARCH" = amd64 ] && [ "$(sysctl -n sysctl.proc_translated 2>/dev/null || echo 0)" = 1 ]; then
	ARCH=arm64
fi

# ---- tools ------------------------------------------------------------------

if command -v curl >/dev/null 2>&1; then
	fetch() { curl -fsSL -o "$2" "$1"; }
	final_url() { curl -fsSLI -o /dev/null -w '%{url_effective}' "$1"; }
elif command -v wget >/dev/null 2>&1; then
	fetch() { wget -q -O "$2" "$1"; }
	final_url() { wget -S --spider "$1" 2>&1 | sed -n 's/^ *[Ll]ocation: *//p' | tail -1 | tr -d '\r'; }
else
	die "needs curl or wget"
fi
if command -v sha256sum >/dev/null 2>&1; then
	sha256() { sha256sum "$1" | cut -d' ' -f1; }
elif command -v shasum >/dev/null 2>&1; then
	sha256() { shasum -a 256 "$1" | cut -d' ' -f1; }
else
	die "needs sha256sum or shasum to check the download"
fi
command -v tar >/dev/null 2>&1 || die "needs tar"

# ---- which release ----------------------------------------------------------

if [ -z "$VERSION" ]; then
	# /releases/latest redirects to /releases/tag/<tag>; no API call, no rate limit.
	url="$(final_url "https://github.com/$REPO/releases/latest" || true)"
	VERSION="${url##*/tag/}"
	case "$VERSION" in
	v[0-9]*) ;;
	*) die "could not find the latest release of $REPO (got '$url')" ;;
	esac
fi
case "$VERSION" in v*) ;; *) VERSION="v$VERSION" ;; esac
NUM="${VERSION#v}"

if [ -n "$NODE" ]; then
	ARCHIVE="haco-node_${NUM}_${OS}_${ARCH}.tar.gz"
	BINS="agent haco"
else
	ARCHIVE="haco_${NUM}_${OS}_${ARCH}.tar.gz"
	BINS="haco agent controlplane"
fi
BASE="https://github.com/$REPO/releases/download/$VERSION"

# ---- download and check -----------------------------------------------------

TMP="$(mktemp -d 2>/dev/null || mktemp -d -t haco)"
trap 'rm -rf "$TMP"' EXIT INT TERM

say "Installing haco $VERSION ($OS/$ARCH$([ -n "$NODE" ] && echo ', node only'))"
fetch "$BASE/checksums.txt" "$TMP/checksums.txt" || die "no release $VERSION (could not download checksums.txt)"

# checked <file>: whether the download matches checksums.txt; says why not.
checked() {
	want="$(awk -v f="$1" '$2 == f { print $1 }' "$TMP/checksums.txt")"
	if [ -z "$want" ]; then
		say "$1 is not listed in $VERSION's checksums.txt"
		return 1
	fi
	got="$(sha256 "$TMP/$1")"
	if [ "$got" != "$want" ]; then
		say "$1 does not match its checksum (got $got, want $want)"
		return 1
	fi
}

fetch "$BASE/$ARCHIVE" "$TMP/$ARCHIVE" || die "could not download $ARCHIVE"
checked "$ARCHIVE" || die "refusing to install an archive that fails its check"
mkdir -p "$TMP/x"
tar -xzf "$TMP/$ARCHIVE" -C "$TMP/x"

# ---- install ----------------------------------------------------------------

mkdir -p "$DIR" || die "cannot create $DIR (pick another with --dir)"
for b in $BINS; do
	[ -f "$TMP/x/$b" ] || die "$ARCHIVE has no $b"
	# Write a new file and rename it into place: a running agent keeps its
	# old binary until it restarts, instead of crashing on a changed one.
	cp "$TMP/x/$b" "$DIR/.$b.new"
	chmod 755 "$DIR/.$b.new"
	if [ "$OS" = darwin ]; then
		xattr -d com.apple.quarantine "$DIR/.$b.new" 2>/dev/null || true
	fi
	mv -f "$DIR/.$b.new" "$DIR/$b"
done
say "Installed $(echo "$BINS" | sed 's/ /, /g') to $DIR"

if [ -z "$NODE" ]; then
	if ! fetch "$BASE/haco-web.tar.gz" "$TMP/haco-web.tar.gz"; then
		say "Skipped the web console: $VERSION has no haco-web.tar.gz"
	elif ! checked haco-web.tar.gz; then
		say "Skipped the web console: it could not be checked (a later release fixes this)"
	else
		mkdir -p "$WEB_DIR.new"
		tar -xzf "$TMP/haco-web.tar.gz" -C "$WEB_DIR.new"
		if [ -d "$WEB_DIR" ]; then mv "$WEB_DIR" "$WEB_DIR.old"; fi
		mv "$WEB_DIR.new" "$WEB_DIR"
		if [ -d "$WEB_DIR.old" ]; then rm -r "$WEB_DIR.old"; fi
		say "Installed the web console to $WEB_DIR"
	fi
fi

"$DIR/haco" version 2>/dev/null || true

# ---- what next --------------------------------------------------------------

case ":$PATH:" in
*":$DIR:"*)
	other="$(command -v haco 2>/dev/null || true)"
	if [ -n "$other" ] && [ "$other" != "$DIR/haco" ]; then
		say ""
		say "Note: 'haco' on your PATH is $other, not this one. Remove it, or put $DIR first."
	fi
	;;
*)
	rc="$HOME/.profile"
	case "${SHELL:-}" in */zsh) rc="$HOME/.zshrc" ;; */bash) rc="$HOME/.bashrc" ;; esac
	say ""
	say "$DIR is not on your PATH. Add it:"
	say "  echo 'export PATH=\"$DIR:\$PATH\"' >> $rc && . $rc"
	;;
esac

if [ "$OS" = darwin ] && [ -f "$HOME/Library/LaunchAgents/co.haco.agent.plist" ]; then
	say ""
	say "An agent service is installed here. If it runs the binary in $DIR, restart it to use $VERSION:"
	say "  launchctl kickstart -k gui/\$(id -u)/co.haco.agent"
elif [ "$OS" = linux ] && [ -f "$HOME/.config/systemd/user/haco-agent.service" ]; then
	say ""
	say "An agent service is installed here. If it runs the binary in $DIR, restart it to use $VERSION:"
	say "  systemctl --user restart haco-agent"
fi

say ""
if [ -n "$NODE" ]; then
	say "Next: on the control-plane machine run 'haco node join-token', then here:"
	say "  agent join '<token>'"
else
	say "Next:"
	say "  haco start --web                 # control plane, console at http://localhost:8099/"
	say "  haco node join-token             # then on each worker: agent join '<token>'"
fi
