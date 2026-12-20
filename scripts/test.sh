#!/bin/sh
set -eu

echo "==> gofmt"
FMT_OUT="$(gofmt -l .)"
if [ -n "$FMT_OUT" ]; then
	echo "gofmt found unformatted files:" >&2
	echo "$FMT_OUT" >&2
	exit 1
fi

echo "==> go vet"
go vet ./...

echo "==> go test"
go test ./...

echo "==> cross-build smoke"
TMPDIR_BUILD="$(mktemp -d)"
trap 'rm -rf "$TMPDIR_BUILD"' EXIT INT TERM

for target in \
	windows/amd64 \
	windows/arm64 \
	darwin/arm64 \
	darwin/amd64 \
	linux/amd64 \
	linux/arm64 \
	freebsd/amd64 \
	freebsd/arm64
do
	GOOS="${target%/*}"
	GOARCH="${target#*/}"
	OUT="$TMPDIR_BUILD/muster-${GOOS}-${GOARCH}"
	if [ "$GOOS" = "windows" ]; then
		OUT="${OUT}.exe"
	fi
	echo "  $GOOS/$GOARCH"
	CGO_ENABLED=0 GOOS="$GOOS" GOARCH="$GOARCH" go build -o "$OUT" ./cmd/muster
done

echo "==> script checks"
sh -n scripts/install.sh
sh -n scripts/release.sh
if command -v shellcheck >/dev/null 2>&1; then
	shellcheck scripts/install.sh scripts/release.sh
fi

echo "all checks passed"
