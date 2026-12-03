# Gorca — Native MyGo Desktop & Pure-Go `orcad` Runtime

Gorca (`github.com/dacsang97/gorca`) is a zero-CGO (`CGO_ENABLED=0`) native GPU desktop client and pure-Go `orcad` daemon + `orca` CLI built on `github.com/egoist/mygo`, targeting **Windows x64** and **macOS ARM (≥ 13.5)** with **zero Node.js, Bun, or Electron dependencies**.

## Architecture

- **`cmd/gorca`**: Native GPU desktop UI (`mygo`) with Ghostty VT terminal rendering, embedded native `mygo.WebView` browser tabs, multi-profile switcher, and interactive Orca profile cutover/rollback.
- **`cmd/orcad`**: Detached pure-Go (`CGO_ENABLED=0`) background daemon speaking Orca's local Named Pipe / Unix Socket RPC and E2EE v1/v2 WebSocket protocol (`X25519`, `XSalsa20-Poly1305`, `AES-256-GCM`, `Ed25519` device keys) for paired Remote Orca Servers and Orca Mobile, backed by verified Rust `orca-terminal-host` (PTY) and `orca-sidecar` (file watcher) helpers.
- **`cmd/orca`**: Pure-Go profile-scoped CLI (`ORCA_USER_DATA_PATH`) prepended to interactive shell and structured agent (`claude` / `codex`) `PATH`.

## Development

```bash
# Run MyGo desktop + Go orcad dev loop via naspeed (uses ~/.gorca/dev-orcad-profile by default)
ns dev

# Or run MyGo dev directly
CGO_ENABLED=0 go tool mygo dev
```

## Testing

```bash
# Run unit, protocol, SQLite v3 migration, cutover journal, and contract suites
CGO_ENABLED=0 go test -tags=mygo_nowebview ./cmd/... ./internal/... ./tests/e2e/...
```

## Packaging

Stage verified Rust helpers (`orca-terminal-host` and `orca-sidecar`, plus `conpty/` on Windows) and build signed Node-free installers:

```bash
# macOS ARM (.app + .dmg)
./scripts/package-macos.sh

# Windows x64 (MyGo .exe + NSIS setup installer)
pwsh ./scripts/package-windows.ps1 -RustBinDir <path-to-rust-helpers>
```
