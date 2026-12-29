#!/usr/bin/env bash
set -euo pipefail

REPO_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
BIN_DIR="$REPO_DIR/bin"
BIN_PATH="$BIN_DIR/envctl"
USER_BIN="$HOME/.local/bin"

OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
ARCH="$(uname -m)"
case "$ARCH" in
    x86_64|amd64) ARCH="amd64" ;;
    aarch64|arm64) ARCH="arm64" ;;
esac

echo "[envctl] Bootstrap starting on ${OS}/${ARCH} (repo: ${REPO_DIR})"

build_from_source() {
    local go_bin=""
    if command -v go >/dev/null 2>&1; then
        go_bin="$(command -v go)"
    elif [ -x /usr/local/go/bin/go ]; then
        go_bin="/usr/local/go/bin/go"
    elif [ -x "$HOME/.local/opt/go/bin/go" ]; then
        go_bin="$HOME/.local/opt/go/bin/go"
    fi

    if [ -z "$go_bin" ]; then
        return 1
    fi

    echo "[envctl] Building binary using ${go_bin} (offline vendored build)..."
    mkdir -p "$BIN_DIR"
    (cd "$REPO_DIR" && "$go_bin" build -mod=vendor -trimpath -o "$BIN_PATH" ./cmd/envctl)
    return 0
}

# 1. Check prebuilt binary in dist/ or build from source.
PREBUILT="$REPO_DIR/dist/envctl-${OS}-${ARCH}"
if [ -x "$PREBUILT" ] && [ ! -x "$BIN_PATH" ]; then
    mkdir -p "$BIN_DIR"
    cp "$PREBUILT" "$BIN_PATH"
    chmod +x "$BIN_PATH"
elif ! build_from_source; then
    if [ ! -x "$BIN_PATH" ]; then
        echo "[envctl] Go toolchain not found and no prebuilt binary at $PREBUILT."
        echo "[envctl] Install Go (e.g. apt install golang-go / brew install go) or place a prebuilt binary in dist/, then re-run."
        exit 1
    fi
fi

# 2. Link into ~/.local/bin so `envctl` is available globally.
mkdir -p "$USER_BIN"
ln -sf "$BIN_PATH" "$USER_BIN/envctl"
echo "[envctl] Installed symlink: $USER_BIN/envctl -> $BIN_PATH"

export ENVCTL_REPO="$REPO_DIR"
if [ $# -gt 0 ]; then
    exec "$BIN_PATH" "$@"
else
    echo "[envctl] Ready! Suggested next steps:"
    echo "  $BIN_PATH status                # Inspect system"
    echo "  $BIN_PATH adopt                 # Adopt already-installed tools on this machine"
    echo "  $BIN_PATH apply --profile dev   # Install dev profile + deploy dotfiles + sync shell env"
    echo "  $BIN_PATH install fish --choose # Install fish and pick apt-ppa / source / brew"
fi
