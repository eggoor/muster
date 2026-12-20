#!/bin/sh
# Build release binaries into dist/ and write dist/SHA256SUMS.
set -eu

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

VERSION="${1:-}"
if [ -z "$VERSION" ]; then
	VERSION="$(git describe --tags --always --dirty)"
fi

rm -rf "$ROOT/dist"
mkdir -p "$ROOT/dist"

LD_LIB_VERSION="-s -w -X github.com/eggoor/muster/internal/version.Version=$VERSION"

hash_file() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$1" | awk '{print $1}'
	elif command -v shasum >/dev/null 2>&1; then
		shasum -a 256 "$1" | awk '{print $1}'
	elif command -v sha256 >/dev/null 2>&1; then
		sha256 -q "$1"
	else
		printf 'error: no SHA-256 tool found (need sha256sum, shasum or sha256)\n' >&2
		exit 1
	fi
}

: >"$ROOT/dist/SHA256SUMS"

for target in \
	windows/amd64 \
	windows/arm64 \
	darwin/amd64 \
	darwin/arm64 \
	linux/amd64 \
	linux/arm64 \
	freebsd/amd64 \
	freebsd/arm64
do
	GOOS="${target%/*}"
	GOARCH="${target#*/}"
	NAME="muster_${GOOS}_${GOARCH}"
	if [ "$GOOS" = "windows" ]; then
		NAME="${NAME}.exe"
	fi
	printf 'Building %s (%s)...\n' "$NAME" "$VERSION"
	CGO_ENABLED=0 GOOS="$GOOS" GOARCH="$GOARCH" go build -trimpath \
		-ldflags "$LD_LIB_VERSION" \
		-o "$ROOT/dist/$NAME" ./cmd/muster
	SUM="$(hash_file "$ROOT/dist/$NAME")"
	printf '%s  %s\n' "$SUM" "$NAME" >>"$ROOT/dist/SHA256SUMS"
done

printf 'Wrote %s/dist/SHA256SUMS\n' "$ROOT"
