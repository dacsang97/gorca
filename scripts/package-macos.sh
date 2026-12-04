#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)"
GORCA_DIR="$(cd "$SCRIPT_DIR/.." && pwd -P)"
cd "$GORCA_DIR"

RUST_BIN_DIR="${GORCA_RUST_BIN_DIR:-}"
PTY_SHA256="${GORCA_PTY_SHA256:-}"
WATCHER_SHA256="${GORCA_WATCHER_SHA256:-}"
SIGN_ID="${GORCA_MACOS_SIGN_ID:--}"
OUT_DIR="${GORCA_DIST_DIR:-}"

stage_args=(run ./scripts/stage-native-orcad.go -target darwin-arm64 -release-mobile-web)
if [[ -n "$RUST_BIN_DIR" ]]; then stage_args+=(-rust-bin-dir "$RUST_BIN_DIR"); fi
if [[ -n "$PTY_SHA256" ]]; then stage_args+=(-pty-sha256 "$PTY_SHA256"); fi
if [[ -n "$WATCHER_SHA256" ]]; then stage_args+=(-watcher-sha256 "$WATCHER_SHA256"); fi

echo "==> Staging darwin-arm64 native Go orcad + Go orca CLI + Rust PTY/sidecar (zero Node/Bun)"
go "${stage_args[@]}"

echo "==> Building GOrca macOS ARM (.app + .dmg) with CGO_ENABLED=0 and -tags mygo_noinspector (WebView enabled)"
export CGO_ENABLED=0
export GOFLAGS="-tags=mygo_noinspector"
mygo_args=(tool mygo build -platform darwin/arm64 -sign "$SIGN_ID" -skip-notarize)
if [[ -n "$OUT_DIR" ]]; then mygo_args+=(-o "$OUT_DIR"); fi
go "${mygo_args[@]}"

TARGET_DIST="${OUT_DIR:-$GORCA_DIR/dist}"
echo "==> Verifying packaged output in $TARGET_DIST contains zero Node/Bun runtimes"
if find "$TARGET_DIST" \( -name "node" -o -name "bun" -o -name "orcad.js" -o -name "*.cjs" \) | grep -q .; then
  echo "ERROR: Forbidden Node/Bun/orcad.js found in $TARGET_DIST" >&2
  exit 1
fi

APP_BUNDLE_ORCAD="$TARGET_DIST/darwin-arm64/GOrca.app/Contents/Resources/orcad"
for candidate in \
  "$TARGET_DIST/darwin-arm64/GOrca.app/Contents/Resources/orcad" \
  "$TARGET_DIST/GOrca.app/Contents/Resources/orcad" \
  "$TARGET_DIST/darwin-arm64/Gorca.app/Contents/Resources/orcad" \
  "$TARGET_DIST/Gorca.app/Contents/Resources/orcad"; do
  if [[ -d "$candidate" ]]; then
    APP_BUNDLE_ORCAD="$candidate"
    break
  fi
done
echo "==> Verifying post-codesign GOrca.app bundle manifest & OS signatures at $APP_BUNDLE_ORCAD"
GOFLAGS="" go run ./scripts/verify-packaged-bundle.go -bundle-dir "$APP_BUNDLE_ORCAD"
ls -la "$TARGET_DIST"
