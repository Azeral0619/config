#!/usr/bin/env bash
set -euo pipefail

REPO_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
GO_BIN="$(command -v go || echo /usr/local/go/bin/go)"
DIST_DIR="$REPO_DIR/dist"

mkdir -p "$DIST_DIR"

TARGETS=(
    "linux/amd64"
    "linux/arm64"
    "darwin/amd64"
    "darwin/arm64"
    "windows/amd64"
    "windows/arm64"
)

cd "$REPO_DIR"
for target in "${TARGETS[@]}"; do
    GOOS="${target%/*}"
    GOARCH="${target#*/}"
    EXT=""
    if [ "$GOOS" = "windows" ]; then
        EXT=".exe"
    fi
    OUT="$DIST_DIR/envctl-${GOOS}-${GOARCH}${EXT}"
    echo "Building $OUT..."
    CGO_ENABLED=0 GOOS="$GOOS" GOARCH="$GOARCH" "$GO_BIN" build -mod=vendor -trimpath -ldflags="-s -w" -o "$OUT" ./cmd/envctl
done

echo "All cross-platform binaries built in $DIST_DIR:"
ls -lh "$DIST_DIR"
