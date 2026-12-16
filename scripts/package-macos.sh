#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)"
GORCA_DIR="$(cd "$SCRIPT_DIR/.." && pwd -P)"
cd "$GORCA_DIR"

SIGN_ID="${GORCA_MACOS_SIGN_ID:--}"
OUT_DIR="${GORCA_DIST_DIR:-}"

echo "==> Staging darwin-arm64 Go orcad"
go run ./scripts/stage-native-orcad.go -target darwin-arm64

echo "==> Building GOrca macOS ARM (.app + .dmg) with CGO_ENABLED=0 and -tags mygo_noinspector (WebView enabled)"
export CGO_ENABLED=0
export GOFLAGS="-tags=mygo_noinspector"
mygo_args=(tool mygo build -platform darwin/arm64 -sign "$SIGN_ID")
if [[ "$SIGN_ID" == "-" ]]; then mygo_args+=(-skip-notarize); fi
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
if [[ "$SIGN_ID" == "-" ]]; then
  # An ad-hoc build still runs with the hardened runtime: no DYLD_* injection, no task_for_pid by
  # another program of the user's (orcad knows the desktop as the owner's app by its file).
  APP_DIR="$(cd "$APP_BUNDLE_ORCAD/../../.." && pwd -P)"
  echo "==> Re-signing $APP_DIR ad-hoc with the hardened runtime"
  codesign --force -s - -o runtime --entitlements entitlements/helper.plist "$APP_DIR/Contents/Resources/orcad/orcad"
  codesign --force -s - -o runtime --entitlements entitlements/helper.plist "$APP_DIR/Contents/Resources/orcad/orca"
  find "$APP_DIR/Contents" -name '*.dylib' -exec codesign --force -s - {} \;
  codesign --force -s - -o runtime --entitlements entitlements/app-adhoc.plist "$APP_DIR"
  codesign --verify --strict "$APP_DIR"
fi
echo "==> Verifying post-codesign GOrca.app bundle manifest & OS signatures at $APP_BUNDLE_ORCAD"
GOFLAGS="" go run ./scripts/verify-packaged-bundle.go -bundle-dir "$APP_BUNDLE_ORCAD"
ls -la "$TARGET_DIST"
