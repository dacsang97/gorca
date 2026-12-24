#!/usr/bin/env bash
# Builds the GOrca Linux desktop (amd64) and its Debian package, gorca_<version>_amd64.deb, in
# <output dir>/linux-amd64/ (dist/linux-amd64/ without an argument). MyGo writes the .deb, its
# desktop entry and its icons; it needs no cgo and runs on any system. Nothing is published here.
set -euo pipefail

OUTPUT_DIR="${1:-}"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)"
GORCA_DIR="$(cd "${SCRIPT_DIR}/.." && pwd -P)"
cd "${GORCA_DIR}"

TARGET=linux-amd64
VERSION="$(jq -er '.version' mygo.json)"
DEB="gorca_${VERSION}_amd64.deb"

# orcad must know its own desktop (it accepts no other as the owner's app), so the desktop is built
# first and its digest embedded in orcad; orcad then goes into the final build. The desktop's
# executable does not hold orcad (a file beside it), so both builds give the same digest, and the
# final one is checked against it. An ELF file has no signature: the digest is that of the whole file.
desktop_digest() { # desktop_digest <dist dir>
  local exe="$1/${TARGET}/gorca"
  [[ -f "${exe}" ]] || { echo "ERROR: ${exe} not found" >&2; return 1; }
  GOFLAGS="" go run ./scripts/desktop-digest.go "${exe}"
}

echo "==> Staging ${TARGET} Go orcad (without the digest, for the first build)"
GOFLAGS="" go run ./scripts/stage-native-orcad.go -target "${TARGET}"

echo "==> Building the GOrca desktop first (not shipped) to embed its digest in orcad"
FIRST_DIR="$(mktemp -d)"
trap 'rm -rf "${FIRST_DIR}"' EXIT
CGO_ENABLED=0 GOFLAGS="-tags=mygo_noinspector" go tool mygo build -platform linux/amd64 -o "${FIRST_DIR}"
DESKTOP_DIGEST="$(desktop_digest "${FIRST_DIR}")"
echo "==> Desktop digest ${DESKTOP_DIGEST}"
rm -rf "${FIRST_DIR}"

echo "==> Staging ${TARGET} Go orcad with the desktop's digest"
GOFLAGS="" go run ./scripts/stage-native-orcad.go -target "${TARGET}" -desktop-digest "${DESKTOP_DIGEST}"

echo "==> Building GOrca Linux amd64 (.deb) with CGO_ENABLED=0 and -tags mygo_noinspector (WebView enabled)"
BUILD_ARGS=(tool mygo build -platform linux/amd64)
if [[ -n "${OUTPUT_DIR}" ]]; then
  BUILD_ARGS+=(-o "${OUTPUT_DIR}")
fi
CGO_ENABLED=0 GOFLAGS="-tags=mygo_noinspector" go "${BUILD_ARGS[@]}"

TARGET_DIST="${OUTPUT_DIR:-${GORCA_DIR}/dist}"
echo "==> Verifying packaged output in ${TARGET_DIST} contains zero Node/Bun runtimes"
BAD_FILES="$(find "${TARGET_DIST}" \( -name 'node' -o -name 'bun' -o -name 'orcad.js' -o -name '*.cjs' \) 2>/dev/null || true)"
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

echo "==> Verifying ${DEB}: bundle manifest, ELF headers, desktop entry, icons, dependencies and desktop digest"
GOFLAGS="" go run ./scripts/verify-packaged-bundle.go -deb "${TARGET_DIST}/${TARGET}/${DEB}" -desktop-digest "${DESKTOP_DIGEST}"

# MyGo always writes the archive and install.sh its updater and the PKGBUILD use. The .deb is the
# only Linux download (dpkg updates it; MyGo's updater does not run from /opt), so the archive is
# dropped here, and cannot be uploaded by a glob that matches it.
rm -f "${TARGET_DIST}/${TARGET}/gorca-${VERSION}-linux-amd64.tar.gz"
if compgen -G "${TARGET_DIST}/${TARGET}/*.tar.gz" > /dev/null; then
  echo "ERROR: an archive is left in ${TARGET_DIST}/${TARGET}, and the release would publish it" >&2
  exit 1
fi

ls -la "${TARGET_DIST}/${TARGET}"
