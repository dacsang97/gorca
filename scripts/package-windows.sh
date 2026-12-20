#!/usr/bin/env bash
set -euo pipefail

OUTPUT_DIR="${1:-}"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
GORCA_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
cd "${GORCA_DIR}"

# orcad must know its own desktop (it accepts no other as the owner's app), so the desktop is built
# first and its signature-independent digest embedded in orcad; orcad then goes into the final
# build. The desktop executable does not hold orcad (a resource beside it), so both builds give the
# same digest, and the final one is checked against it.
desktop_digest() { # desktop_digest <dist dir>
  local exe
  exe="$(find "$1/windows-amd64" -maxdepth 1 -type f -iname 'gorca.exe' | head -n 1)"
  [[ -n "${exe}" ]] || { echo "ERROR: gorca.exe not found in $1/windows-amd64" >&2; return 1; }
  GOFLAGS="" go run ./scripts/desktop-digest.go "${exe}"
}

echo "==> Staging windows-amd64 Go orcad (without the digest, for the first build)"
go run ./scripts/stage-native-orcad.go -target windows-amd64

echo "==> Building the GOrca desktop first (not shipped) to embed its digest in orcad"
FIRST_DIR="$(mktemp -d)"
trap 'rm -rf "${FIRST_DIR}"' EXIT
CGO_ENABLED=0 GOFLAGS="-tags=mygo_noinspector" go run ./scripts/build-windows.go build -platform windows/amd64 -skip-installer -o "${FIRST_DIR}"
DESKTOP_DIGEST="$(desktop_digest "${FIRST_DIR}")"
echo "==> Desktop digest ${DESKTOP_DIGEST}"
rm -rf "${FIRST_DIR}"

echo "==> Staging windows-amd64 Go orcad with the desktop's digest"
go run ./scripts/stage-native-orcad.go -target windows-amd64 -desktop-digest "${DESKTOP_DIGEST}"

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

echo "==> Verifying the shipped desktop is the one orcad knows"
FINAL_DIGEST="$(desktop_digest "${TARGET_DIST}")"
if [[ "${FINAL_DIGEST}" != "${DESKTOP_DIGEST}" ]]; then
  echo "ERROR: the shipped desktop (${FINAL_DIGEST}) is not the one orcad knows (${DESKTOP_DIGEST}); the build is not reproducible" >&2
  exit 1
fi

STAGED_WIN_BUNDLE="${TARGET_DIST}/windows-amd64/gorcad-payload"
echo "==> Verifying packaged Windows bundle manifest & PE headers at ${STAGED_WIN_BUNDLE}"
GOFLAGS="" go run ./scripts/verify-packaged-bundle.go -bundle-dir "${STAGED_WIN_BUNDLE}" -target windows-amd64

ls -la "${TARGET_DIST}/windows-amd64"
