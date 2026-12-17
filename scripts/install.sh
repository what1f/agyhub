#!/usr/bin/env sh
set -eu

REPO="what1f/agyhub"
INSTALL_DIR="${AGYHUB_INSTALL_DIR:-$HOME/.local/bin}"
BIN_PATH="$INSTALL_DIR/agyhub"

OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
ARCH="$(uname -m)"
case "$ARCH" in
  x86_64|amd64) ARCH="amd64" ;;
  arm64|aarch64) ARCH="arm64" ;;
  *) echo "Unsupported architecture: $ARCH" >&2; exit 1 ;;
esac

mkdir -p "$INSTALL_DIR"

# 1. Try prebuilt GitHub release asset if available.
ASSET="agyhub_${OS}_${ARCH}.tar.gz"
URL="https://github.com/${REPO}/releases/latest/download/${ASSET}"
TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT

if command -v curl >/dev/null 2>&1 && curl -fsSL "$URL" -o "$TMP_DIR/$ASSET" 2>/dev/null; then
  tar -xzf "$TMP_DIR/$ASSET" -C "$TMP_DIR"
  install -m 755 "$TMP_DIR/agyhub" "$BIN_PATH"
elif command -v go >/dev/null 2>&1; then
  echo "Building agyhub from source via go install..."
  GOBIN="$INSTALL_DIR" go install "github.com/${REPO}/cmd/agyhub@latest"
else
  echo "No prebuilt release found for ${OS}/${ARCH} and Go is not installed." >&2
  echo "Install Go (https://go.dev/dl/) or download a binary from https://github.com/${REPO}/releases" >&2
  exit 1
fi

echo "Installed agyhub to $BIN_PATH"
case ":$PATH:" in
  *":$INSTALL_DIR:"*) ;;
  *) echo "Add to PATH: export PATH=\"$INSTALL_DIR:\$PATH\"" ;;
esac
echo "Run: agyhub up"
