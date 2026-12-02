#!/usr/bin/env bash
set -euo pipefail

ORCA_DIR="${1:-../orca-dacsang97}"
FORK_REMOTE="${FORK_REMOTE:-origin}"
UPSTREAM_REMOTE="${UPSTREAM_REMOTE:-upstream}"
BRANCH="${GORCA_ORCA_BRANCH:-gorca-orcad}"

if [[ ! -d "$ORCA_DIR/.git" ]]; then
  echo "error: $ORCA_DIR is not a git repository" >&2
  exit 1
fi

echo "==> Syncing $ORCA_DIR ($BRANCH) against $UPSTREAM_REMOTE/main"
git -C "$ORCA_DIR" fetch "$UPSTREAM_REMOTE" main
git -C "$ORCA_DIR" checkout "$BRANCH"
git -C "$ORCA_DIR" rebase "$UPSTREAM_REMOTE/main"

echo "==> Running Electron ratchet check (must be 0 Electron imports)"
node "$ORCA_DIR/config/scripts/static-analysis/process-boundaries/check-runtime-electron-ratchet.mjs"

echo "==> Building mobile-web, orcad and orca-cli"
pnpm --dir "$ORCA_DIR" run build:mobile-web
ORCAD_BUNDLE_RUST_HELPERS=1 pnpm --dir "$ORCA_DIR" run build:orcad
pnpm --dir "$ORCA_DIR" run build:cli

echo "==> Done. Review changes before pushing to $FORK_REMOTE/$BRANCH."
