#!/bin/bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

# Build config-api if needed or always keep fresh
(
  cd packages/config-api
  npm run build >/dev/null
  npm run generate-types >/dev/null
  cp dist/finickyConfigAPI.js ../../apps/finicky/src/assets/finickyConfigAPI.js
)

# Build finicky-ui if dist missing
if [ ! -d "apps/finicky/src/assets/templates" ] || [ -z "$(ls -A apps/finicky/src/assets/templates 2>/dev/null || true)" ]; then
  (
    cd packages/finicky-ui
    npm run build >/dev/null
    mkdir -p ../../apps/finicky/src/assets/templates
    cp -r dist/* ../../apps/finicky/src/assets/templates/
  )
fi

COMMIT_HASH=$(git rev-parse --short HEAD)
BUILD_DATE=$(date -u '+%Y-%m-%d %H:%M:%S UTC')
APP_NAME="Finicky.app"
OUT_DIR="$ROOT/apps/finicky/build/${APP_NAME}"

rm -rf "$OUT_DIR"
mkdir -p "$OUT_DIR/Contents/MacOS" "$OUT_DIR/Contents/Resources"

export GOARCH=arm64
export CGO_CFLAGS="-mmacosx-version-min=12.0"
export CGO_LDFLAGS="-mmacosx-version-min=12.0"
export CGO_ENABLED=1
export CC=clang

GO_BIN="/opt/homebrew/bin/go"
if [ ! -x "$GO_BIN" ]; then
  GO_BIN="go"
fi

"$GO_BIN" build -C apps/finicky/src \
  -ldflags "-X 'finicky/version.commitHash=${COMMIT_HASH}' -X 'finicky/version.buildDate=${BUILD_DATE}'" \
  -o "../build/${APP_NAME}/Contents/MacOS/Finicky"

cp packages/config-api/dist/finicky.d.ts "$OUT_DIR/Contents/Resources/finicky.d.ts"
rsync -a --exclude='menu.iconset' apps/finicky/assets/ "$OUT_DIR/Contents/"
codesign --force --deep --sign - "$OUT_DIR" >/dev/null

python3 "$ROOT/scripts/bench.py"
