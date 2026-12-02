# Gorca — Pure-MyGo Native Desktop for Orca

Gorca (`./gorca`, module `github.com/dacsang97/gorca`) is a 100% pure-Go (`CGO_ENABLED=0`, `-tags mygo_nowebview`) native GPU desktop client for Orca built on `github.com/egoist/mygo`, targeting **macOS ARM (≥ 13.5)** and **Windows (x64)** with **zero Electron / Chromium / WebView processes** and **100% Orca ecosystem compatibility** via plain-Node `orcad` (`./orca-dacsang97`).

## Quick Start (Dev)

Gorca automatically attaches to a running Orca runtime if present, or launches its standalone zero-Electron `orcad` (auto-downloading and SHA-256 verifying `orcad-v1.4.214-gorca.2` from [`dacsang97/orca` releases](https://github.com/dacsang97/orca/releases) on first run if no local runtime is staged).

```bash
# Run Gorca natively (zero local Orca build required)
go tool mygo dev
# or
CGO_ENABLED=0 go run -tags mygo_nowebview ./cmd/gorca
```

Optional overrides:
- `GORCA_ORCAD_RELEASE_TAG=orcad-v1.4.214-gorca.2` (or `latest`) — pin or upgrade the downloaded `orcad` release tag.
- `GORCA_ORCAD_JS=../orca-dacsang97/out/orcad/orcad.js` — run directly against a local fork build.

## Testing

```bash
# Unit + headless MyGo UI + downloader + race tests
go test -v -race ./cmd/... ./internal/orcad/... ./internal/state/... ./internal/ui/...

# Live orcad E2EE v2 + terminal.multiplex + git.diff + worktree.set + orca-cli E2E suite
GORCA_LIVE_ORCAD=1 go test -v -race ./internal/orcarpc/... ./tests/e2e/...
```

## Cross-Platform Packaging

The `orcad` release includes the Rust file watcher on both platforms and the Rust terminal host on macOS ARM. Windows x64 keeps the Node terminal host. MyGo itself does not build the Rust helpers.

```bash
# macOS ARM (.app / .dmg — fetches verified orcad release from github.com/dacsang97/orca)
./scripts/package-macos.sh

# Windows x64 (NSIS installer — fetches verified orcad release from github.com/dacsang97/orca)
pwsh ./scripts/package-windows.ps1

# Or package from a local fork build instead of GitHub Releases:
./scripts/package-macos.sh --from-local ../orca-dacsang97/out
```

See [GORCA_PATCHES.md](./GORCA_PATCHES.md), [docs/mygo-patches.md](./docs/mygo-patches.md), and [docs/phase-01-spike-report.md](./docs/phase-01-spike-report.md) for patch ledgers and verification evidence.
