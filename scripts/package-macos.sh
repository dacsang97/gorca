#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
GORCA_DIR="$(cd "$SCRIPT_DIR/.." && pwd)"
cd "$GORCA_DIR"

echo "==> Staging darwin-arm64 orcad + sibling pinned Node runtime"
if [[ " $* " == *" --from-local "* ]]; then
  node ./scripts/bundle-orcad.mjs --platform darwin-arm64 "${@}"
else
  node ./scripts/fetch-orcad.mjs --platform darwin-arm64 "${@}"
fi

echo "==> Building Gorca macOS ARM (.app / .dmg) with CGO_ENABLED=0 and -tags mygo_nowebview,mygo_noinspector"
export CGO_ENABLED=0
export GOFLAGS="-tags=mygo_nowebview,mygo_noinspector"
go tool mygo build -platform darwin/arm64

echo "==> Package output in $GORCA_DIR/dist/"
ls -la "$GORCA_DIR/dist"
