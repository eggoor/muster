#!/bin/sh
# Bootstrap installer for muster on macOS, Linux and FreeBSD.
set -eu

DEFAULT_DOWNLOAD_BASE="https://github.com/eggoor/muster/releases/latest/download"

usage() {
	cat <<'EOF'
Usage: install.sh [options]

Download, verify and install the muster binary to ~/.local/bin/muster.

Options:
  --from-source DIR        Build from a source checkout in DIR with Go
                           (CGO_ENABLED=0) instead of downloading a release.
  --no-setup               Do not offer to run "muster setup" after installing.
  --insecure-skip-verify   Skip SHA-256 checksum verification (not recommended).
  -h, --help               Show this help.

Environment:
  MUSTER_INSTALL_DIR       Installation directory (default: ~/.local/bin)
  MUSTER_DOWNLOAD_BASE     Release download base URL
                           (default: https://github.com/eggoor/muster/releases/latest/download)
EOF
}

die() {
	printf 'error: %s\n' "$*" >&2
	exit 1
}

warn() {
	printf 'warning: %s\n' "$*" >&2
}

no_setup=0
insecure=0
from_source=""

while [ "$#" -gt 0 ]; do
	case "$1" in
	-h | --help)
		usage
		exit 0
		;;
	--no-setup)
		no_setup=1
		;;
	--insecure-skip-verify)
		insecure=1
		;;
	--from-source)
		if [ "$#" -lt 2 ]; then
			die "--from-source requires a directory"
		fi
		from_source="$2"
		shift
		;;
	--from-source=*)
		from_source="${1#--from-source=}"
		;;
	*)
		die "unknown option: $1 (try --help)"
		;;
	esac
	shift
done

TMPDIR_DL=""
TMP_INSTALL=""
cleanup() {
	if [ -n "$TMP_INSTALL" ]; then
		rm -f "$TMP_INSTALL"
	fi
	if [ -n "$TMPDIR_DL" ]; then
		rm -rf "$TMPDIR_DL"
	fi
}
trap cleanup EXIT INT TERM HUP

download() {
	url="$1"
	dest="$2"
	if command -v curl >/dev/null 2>&1; then
		curl -fsSL -o "$dest" "$url"
	elif command -v wget >/dev/null 2>&1; then
		wget -q -O "$dest" "$url"
	else
		die "curl or wget is required to download releases"
	fi
}

hash_file() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$1" | awk '{print $1}'
	elif command -v shasum >/dev/null 2>&1; then
		shasum -a 256 "$1" | awk '{print $1}'
	elif command -v sha256 >/dev/null 2>&1; then
		sha256 -q "$1"
	else
		return 1
	fi
}

TMPDIR_DL="$(mktemp -d "${TMPDIR:-/tmp}/muster-install.XXXXXX")"
TMPDIR_DL="$(cd "$TMPDIR_DL" && pwd)"

if [ -n "$from_source" ]; then
	if [ ! -d "$from_source" ]; then
		die "source directory not found: $from_source"
	fi
	if ! command -v go >/dev/null 2>&1; then
		die "--from-source requires go on PATH"
	fi
	printf 'Building muster from source in %s...\n' "$from_source"
	if ! (cd "$from_source" || exit 1; CGO_ENABLED=0 go build -o "$TMPDIR_DL/muster" ./cmd/muster); then
		die "go build failed"
	fi
	built="$TMPDIR_DL/muster"
else
	os_name="$(uname -s)"
	case "$os_name" in
	Darwin)
		os="darwin"
		;;
	Linux)
		os="linux"
		;;
	FreeBSD)
		os="freebsd"
		;;
	MINGW* | MSYS* | CYGWIN*)
		die "Windows detected; run scripts/install.ps1 in PowerShell instead"
		;;
	*)
		die "unsupported operating system: $os_name"
		;;
	esac

	machine="$(uname -m)"
	case "$machine" in
	x86_64 | amd64)
		arch="amd64"
		;;
	arm64 | aarch64)
		arch="arm64"
		;;
	*)
		die "unsupported architecture: $machine"
		;;
	esac

	base="${MUSTER_DOWNLOAD_BASE:-$DEFAULT_DOWNLOAD_BASE}"
	base="${base%/}"
	asset="muster_${os}_${arch}"
	dl_file="$TMPDIR_DL/$asset"

	printf 'Downloading %s/%s...\n' "$base" "$asset"
	if ! download "$base/$asset" "$dl_file"; then
		die "failed to download $base/$asset"
	fi

	if [ "$insecure" -eq 1 ]; then
		warn "skipping checksum verification (--insecure-skip-verify)"
	elif command -v sha256sum >/dev/null 2>&1 ||
		command -v shasum >/dev/null 2>&1 ||
		command -v sha256 >/dev/null 2>&1; then
		sums="$TMPDIR_DL/SHA256SUMS"
		if ! download "$base/SHA256SUMS" "$sums"; then
			die "failed to download $base/SHA256SUMS"
		fi
		expected="$(awk -v f="$asset" '$2 == f || $2 == ("*" f) {print $1; exit}' "$sums" | tr 'A-F' 'a-f')"
		if [ -z "$expected" ]; then
			die "no checksum for $asset in SHA256SUMS"
		fi
		actual="$(hash_file "$dl_file" | awk '{print $1}' | tr 'A-F' 'a-f')"
		if [ "$actual" != "$expected" ]; then
			die "checksum mismatch for $asset (expected $expected, got $actual)"
		fi
		printf 'Checksum verified.\n'
	else
		die "no SHA-256 tool found (need sha256sum, shasum or sha256); use --insecure-skip-verify to continue without verification"
	fi
	built="$dl_file"
fi

if [ -n "${MUSTER_INSTALL_DIR:-}" ]; then
	install_dir="$MUSTER_INSTALL_DIR"
elif [ -n "${HOME:-}" ]; then
	install_dir="$HOME/.local/bin"
else
	die "HOME is not set; set MUSTER_INSTALL_DIR"
fi

if ! mkdir -p "$install_dir"; then
	die "cannot create installation directory: $install_dir"
fi

TMP_INSTALL="$install_dir/.muster.tmp.$$"
cp "$built" "$TMP_INSTALL"
chmod 755 "$TMP_INSTALL"
mv -f "$TMP_INSTALL" "$install_dir/muster"
TMP_INSTALL=""

printf 'Installed muster to %s/muster\n' "$install_dir"

case ":${PATH:-}:" in
*":$install_dir:"*) ;;
*)
	# $PATH is printed literally, for the user to paste into their shell profile.
	# shellcheck disable=SC2016
	printf 'Add %s to your PATH, for example:\n  export PATH="%s:$PATH"\n' "$install_dir" "$install_dir"
	;;
esac

if [ "$no_setup" -eq 0 ] && [ -t 0 ]; then
	printf 'Run "muster setup" now? [y/N] '
	answer=""
	if read -r answer; then
		:
	fi
	case "$answer" in
	y | Y | yes | YES | Yes)
		"$install_dir/muster" setup
		;;
	esac
fi
