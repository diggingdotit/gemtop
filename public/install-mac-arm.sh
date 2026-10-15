#!/usr/bin/env bash
set -euo pipefail

# ==============================================================================
# gemtop — Native Apple Silicon (ARM64) Build Script
# Compiles gemtop natively on your M-series Mac with 0 third-party dependencies.
# ==============================================================================

echo "🍏 Checking system architecture..."

OS="$(uname -s)"
ARCH="$(uname -m)"

if [ "$OS" != "Darwin" ]; then
  echo "❌ Error: This script is intended for macOS (Darwin). Current OS: $OS"
  exit 1
fi

if [ "$ARCH" != "arm64" ]; then
  echo "❌ Error: This script is exclusively for Apple Silicon M-series chips (arm64). Current arch: $ARCH"
  exit 1
fi

echo "✅ Verified: macOS Apple Silicon ($ARCH) detected."

APP_URL="${GEMTOP_SOURCE_URL:-https://ais-dev-25l2pxbbryugu7x4nfnb5w-141373973737.europe-west1.run.app}"
WORK_DIR="$(pwd)/gemtop-build"

mkdir -p "$WORK_DIR"
cd "$WORK_DIR"

echo "📥 Fetching official main.go and go.mod..."
curl -fsSL "$APP_URL/main.go" -o main.go
curl -fsSL "$APP_URL/GEMTOP_SPECIFICATION_v1.1.md" -o GEMTOP_SPECIFICATION_v1.1.md || true

cat << 'EOF' > go.mod
module gemtop

go 1.22
EOF

# Check for native Go compiler on macOS
if command -v go >/dev/null 2>&1; then
  echo "🔨 Compiling gemtop natively on Apple Silicon using $(go version)..."
  go build -ldflags="-s -w" -o ../gemtop main.go
else
  echo "📦 No Go installation detected. Downloading standalone official Go 1.22 for macOS ARM64..."
  TMP_GO="/tmp/go-macos-arm64"
  rm -rf "$TMP_GO"
  mkdir -p "$TMP_GO"
  curl -fsSL "https://go.dev/dl/go1.22.10.darwin-arm64.tar.gz" -o /tmp/go-arm64.tar.gz
  tar -C /tmp -xzf /tmp/go-arm64.tar.gz
  rm -f /tmp/go-arm64.tar.gz

  echo "🔨 Compiling gemtop natively with Apple Silicon toolchain..."
  /tmp/go/bin/go build -ldflags="-s -w" -o ../gemtop main.go
  rm -rf /tmp/go
fi

cd ..
rm -rf "$WORK_DIR"
chmod +x gemtop

echo ""
echo "🎉 Successfully built gemtop natively on Apple Silicon!"
echo "File details:"
ls -lh gemtop
file gemtop
echo ""
echo "To launch gemtop on your Mac:"
echo "  ./gemtop"
