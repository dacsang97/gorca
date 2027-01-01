#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)"
GORCA_DIR="$(cd "$SCRIPT_DIR/.." && pwd -P)"
cd "$GORCA_DIR"

SIGN_ID="${GORCA_MACOS_SIGN_ID:--}"
OUT_DIR="${GORCA_DIST_DIR:-}"

# orcad must know its own desktop (it accepts no other as the owner's app), so the desktop is built
# first and its signature-independent digest embedded in orcad; orcad then goes into the final
# build. The desktop's executable does not hold orcad (it is a bundle resource), so both builds
# give the same digest, and the final one is checked against it.
find_app() { # find_app <dist dir>: the .app a mygo build left there
  local d
  for d in "$1/darwin-arm64/GOrca.app" "$1/GOrca.app" "$1/darwin-arm64/Gorca.app" "$1/Gorca.app"; do
    if [[ -d "$d" ]]; then echo "$d"; return 0; fi
  done
  return 1
}
desktop_digest() { GOFLAGS="" go run ./scripts/desktop-digest.go "$(find_app "$1")/Contents/MacOS/GOrca"; }

export CGO_ENABLED=0
export GOFLAGS="-tags=mygo_noinspector"

echo "==> Building the GOrca desktop first (ad-hoc, not shipped) to embed its digest in orcad"
echo "==> Staging darwin-arm64 Go orcad (without the digest, for the first build)"
GOFLAGS="" go run ./scripts/stage-native-orcad.go -target darwin-arm64
FIRST_DIR="$(mktemp -d)"
trap 'rm -rf "$FIRST_DIR"' EXIT
go tool mygo build -platform darwin/arm64 -sign - -skip-notarize -o "$FIRST_DIR"
DESKTOP_DIGEST="$(desktop_digest "$FIRST_DIR")"
echo "==> Desktop digest $DESKTOP_DIGEST"
rm -rf "$FIRST_DIR"

echo "==> Staging darwin-arm64 Go orcad with the desktop's digest"
GOFLAGS="" go run ./scripts/stage-native-orcad.go -target darwin-arm64 -desktop-digest "$DESKTOP_DIGEST"

echo "==> Building GOrca macOS ARM (.app + .dmg) with CGO_ENABLED=0 and -tags mygo_noinspector (WebView enabled)"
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

APP_BUNDLE_ORCAD="$TARGET_DIST/darwin-arm64/GOrca.app/Contents/Resources/gorcad"
for candidate in \
  "$TARGET_DIST/darwin-arm64/GOrca.app/Contents/Resources/gorcad" \
  "$TARGET_DIST/GOrca.app/Contents/Resources/gorcad" \
  "$TARGET_DIST/darwin-arm64/Gorca.app/Contents/Resources/gorcad" \
  "$TARGET_DIST/Gorca.app/Contents/Resources/gorcad"; do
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
  codesign --force -s - -o runtime --entitlements entitlements/helper.plist "$APP_DIR/Contents/Resources/gorcad/gorcad"
  codesign --force -s - -o runtime --entitlements entitlements/helper.plist "$APP_DIR/Contents/Resources/gorcad/gorca"
  find "$APP_DIR/Contents" -name '*.dylib' -exec codesign --force -s - {} \;
  codesign --force -s - -o runtime --entitlements entitlements/app-adhoc.plist "$APP_DIR"
  codesign --verify --strict "$APP_DIR"
fi
echo "==> Verifying the shipped desktop is the one orcad was given the digest of"
FINAL_DIGEST="$(desktop_digest "$TARGET_DIST")"
if [[ "$FINAL_DIGEST" != "$DESKTOP_DIGEST" ]]; then
  echo "ERROR: the shipped desktop ($FINAL_DIGEST) is not the one orcad knows ($DESKTOP_DIGEST); the build is not reproducible" >&2
  exit 1
fi
echo "==> Verifying post-codesign GOrca.app bundle manifest & OS signatures at $APP_BUNDLE_ORCAD"
GOFLAGS="" go run ./scripts/verify-packaged-bundle.go -target darwin-arm64 -bundle-dir "$APP_BUNDLE_ORCAD"
ls -la "$TARGET_DIST"
