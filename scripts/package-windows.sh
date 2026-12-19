#!/usr/bin/env bash
set -euo pipefail

OUTPUT_DIR="${1:-}"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
GORCA_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
cd "${GORCA_DIR}"

echo "==> Staging windows-amd64 Go gorcad"
go run ./scripts/stage-native-orcad.go -target windows-amd64

echo "==> Building GOrca Windows x64 MyGo desktop + NSIS installer (CGO_ENABLED=0, WebView enabled, -tags=mygo_noinspector)"
BUILD_ARGS=(run ./scripts/build-windows.go build -platform windows/amd64)
if [[ -n "${OUTPUT_DIR}" ]]; then
  BUILD_ARGS+=(-o "${OUTPUT_DIR}")
fi
CGO_ENABLED=0 GOFLAGS="-tags=mygo_noinspector" go "${BUILD_ARGS[@]}"

TARGET_DIST="${OUTPUT_DIR:-${GORCA_DIR}/dist}"
echo "==> Verifying packaged output in ${TARGET_DIST} contains zero Node/Bun runtimes"
BAD_FILES="$(find "${TARGET_DIST}" -type f \( -iname 'node.exe' -o -iname 'bun.exe' -o -iname 'orcad.js' \) 2>/dev/null || true)"
if [[ -n "${BAD_FILES}" ]]; then
  echo "Forbidden Node/Bun/JS server artifact found in output: ${BAD_FILES}" >&2
  exit 1
fi

STAGED_WIN_BUNDLE="${TARGET_DIST}/windows-amd64/gorcad-payload"
echo "==> Verifying packaged Windows bundle manifest & PE headers at ${STAGED_WIN_BUNDLE}"
GOFLAGS="" go run ./scripts/verify-packaged-bundle.go -bundle-dir "${STAGED_WIN_BUNDLE}" -target windows-amd64

ls -la "${TARGET_DIST}/windows-amd64"
