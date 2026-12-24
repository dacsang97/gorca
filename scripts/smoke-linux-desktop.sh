#!/usr/bin/env bash
# Installs the GOrca .deb, starts the installed desktop under Xvfb (X11) and checks that its window is
# there and drawn, then removes the package and checks that nothing is left. Needs Ubuntu 24.04 or
# later, network access (apt, and the runtime's helper download) and an X server and screenshot tools:
#   sudo apt-get install -y xvfb x11-utils imagemagick dbus-x11 libgl1-mesa-dri fonts-dejavu-core
# Usage: scripts/smoke-linux-desktop.sh <gorca_<version>_amd64.deb> <evidence dir>
# Run as an unprivileged user with sudo, or as root with GORCA_SMOKE_USER naming the user to run the app as.
set -euo pipefail

DEB="${1:?usage: smoke-linux-desktop.sh <deb> <evidence dir>}"
EVIDENCE="${2:?usage: smoke-linux-desktop.sh <deb> <evidence dir>}"
DEB="$(cd "$(dirname "${DEB}")" && pwd -P)/$(basename "${DEB}")"
mkdir -p "${EVIDENCE}"
EVIDENCE="$(cd "${EVIDENCE}" && pwd -P)"
WAIT="${GORCA_SMOKE_WAIT:-90}"

if [[ "$(id -u)" == 0 ]]; then
  SUDO=""
  APP_USER="${GORCA_SMOKE_USER:?run as root only with GORCA_SMOKE_USER set}"
  as_user() { runuser -u "${APP_USER}" -- env "DISPLAY=${DISPLAY_NUM}" "$@"; }
else
  SUDO="sudo"
  APP_USER="$(id -un)"
  as_user() { env "DISPLAY=${DISPLAY_NUM}" "$@"; }
fi
DISPLAY_NUM=":97"
APP_HOME="$(getent passwd "${APP_USER}" | cut -d: -f6)"

echo "==> Installing ${DEB}"
${SUDO} apt-get install -y --no-install-recommends "${DEB}" 2>&1 | tee "${EVIDENCE}/install.log" | tail -5
dpkg -s gorca | tee "${EVIDENCE}/dpkg-status.txt" | grep -E '^(Status|Version|Depends):'
for f in /opt/gorca/gorca /opt/gorca/gorcad/gorcad /opt/gorca/gorcad/gorca /opt/gorca/libghostty-vt.so \
  /usr/share/applications/gorca.desktop /usr/share/icons/hicolor/256x256/apps/gorca.png; do
  [[ -e "$f" ]] || { echo "ERROR: $f was not installed" >&2; exit 1; }
done
if command -v desktop-file-validate > /dev/null; then desktop-file-validate /usr/share/applications/gorca.desktop; fi

echo "==> Starting the installed desktop under Xvfb (${DISPLAY_NUM}) as ${APP_USER}"
RUNTIME_DIR="$(mktemp -d)"
chmod 700 "${RUNTIME_DIR}"
[[ -z "${SUDO}" ]] && chown "${APP_USER}" "${RUNTIME_DIR}"
Xvfb "${DISPLAY_NUM}" -screen 0 1440x900x24 > "${EVIDENCE}/xvfb.log" 2>&1 &
XVFB_PID=$!
cleanup() { as_user pkill -u "${APP_USER}" -f '^/opt/gorca/gorca' 2>/dev/null || true; kill "${XVFB_PID}" 2>/dev/null || true; }
trap cleanup EXIT
sleep 2
as_user env "XDG_RUNTIME_DIR=${RUNTIME_DIR}" "HOME=${APP_HOME}" dbus-run-session -- /opt/gorca/gorca > "${EVIDENCE}/gorca.log" 2>&1 &

echo "==> Waiting up to ${WAIT}s for the GOrca window"
found=""
for ((i = 0; i < WAIT; i++)); do
  if DISPLAY="${DISPLAY_NUM}" xwininfo -root -tree 2> /dev/null | grep -q '"GOrca"'; then found=1; break; fi
  sleep 1
done
DISPLAY="${DISPLAY_NUM}" xwininfo -root -tree > "${EVIDENCE}/xwininfo.txt" 2>&1 || true
[[ -n "${found}" ]] || { echo "ERROR: no GOrca window after ${WAIT}s; see ${EVIDENCE}/gorca.log" >&2; tail -30 "${EVIDENCE}/gorca.log" >&2; exit 1; }
# The window exists once the surface does; give the first frames and the runtime time to draw.
sleep 20
DISPLAY="${DISPLAY_NUM}" import -window root "${EVIDENCE}/screenshot.png"
colours="$(convert "${EVIDENCE}/screenshot.png" -format '%k' info:)"
echo "screenshot: ${colours} distinct colours" | tee "${EVIDENCE}/screenshot-colours.txt"
(( colours > 200 )) || { echo "ERROR: the window did not draw (only ${colours} colours)" >&2; exit 1; }
pgrep -u "${APP_USER}" -f 'runtime-images/current/gorcad' > /dev/null || { echo "ERROR: the runtime (gorcad) is not running" >&2; exit 1; }
as_user pgrep -f '^/opt/gorca/gorca' > /dev/null || { echo "ERROR: the desktop exited" >&2; exit 1; }

echo "==> Removing the package"
cleanup
trap - EXIT
sleep 2
${SUDO} apt-get remove -y gorca 2>&1 | tee "${EVIDENCE}/remove.log" | tail -3
if dpkg -s gorca 2> /dev/null | grep -q 'Status: install ok installed'; then echo "ERROR: gorca is still installed" >&2; exit 1; fi
for f in /opt/gorca/gorca /opt/gorca/gorcad /usr/share/applications/gorca.desktop /usr/share/icons/hicolor/256x256/apps/gorca.png /usr/share/icons/hicolor/512x512/apps/gorca.png; do
  [[ ! -e "$f" ]] || { echo "ERROR: $f is still there after removal" >&2; exit 1; }
done
echo "==> The package installs, the desktop draws, and removal leaves no files in /opt or /usr"
