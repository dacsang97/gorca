<div align="center">
  <img src="assets/icon.svg" width="132" height="132" alt="GOrca icon" />

  <h1>GOrca</h1>

  <p>
    <strong>A native GPU terminal and coding-agent workbench — Orca-compatible, without Electron.</strong>
  </p>

  <p>
    <a href="https://github.com/dacsang97/gorca/actions/workflows/ci.yml"><img src="https://github.com/dacsang97/gorca/actions/workflows/ci.yml/badge.svg" alt="CI" /></a>
    <img src="https://img.shields.io/badge/CGO__ENABLED-0-00ADD8?logo=go&logoColor=white" alt="CGO_ENABLED=0" />
    <img src="https://img.shields.io/badge/platform-macOS%20ARM64%20%7C%20Windows%20x64-1B2026" alt="macOS ARM64 | Windows x64" />
    <a href="LICENSE"><img src="https://img.shields.io/badge/license-Apache--2.0-blue" alt="Apache-2.0 License" /></a>
  </p>
</div>

---

Run Claude Code, Codex, Gemini, OpenCode, or plain shells side by side in workspaces that stay alive in the background. **GOrca** pairs a native GPU desktop interface with a pure-Go `orcad` daemon — keeping full compatibility with your Orca workspaces, Remote Servers, and Orca Mobile app while shipping **zero Node.js, Bun, or Electron dependencies**.

- **Native GPU speed, zero Chromium bloat.** Rendered directly on the GPU with [`mygo`](https://github.com/egoist/mygo) and `libghostty-vt` (`CGO_ENABLED=0`), with native OS WebViews reserved strictly for browser tabs when you open one.
- **Sessions outlive the window.** Terminals and structured agent sessions run inside `orcad`, a detached background daemon. Quit GOrca and your shells keep running; reopen it and every split, tab, and scrollback is right where you left it.
- **Seamless desktop-to-phone handoff.** Speaks Orca's end-to-end encrypted WebSocket protocol (`X25519`, `AES-256-GCM`, `XSalsa20-Poly1305`, `Ed25519` device keys). Pair **Orca Mobile** via QR over Tailscale or LAN, work at phone-fitted dimensions on the go, and click **Restore** when you return to your desk.
- **Safe, reversible Orca migration.** Imports existing Orca SQLite v3 profiles, open tabs, saved Remote Servers, and paired devices into an isolated GOrca profile — sealing a rollback backup so you can switch back in one click without re-pairing.
- **A CLI agents can drive.** Ships a pure-Go, profile-scoped `orca` CLI automatically placed on every shell and agent `PATH` to open tabs, split panes, inspect worktrees, and coordinate worker runs.

## Architecture

| Binary | Role |
| :--- | :--- |
| **`cmd/gorca`** | Native GPU desktop app (`mygo` + `libghostty-vt` terminal panes, split tree, Git diff review, file explorer, native `mygo.WebView` browser tabs, QR mobile pairing, and profile switcher). |
| **`cmd/orcad`** | Detached pure-Go (`CGO_ENABLED=0`) runtime daemon speaking Orca's local Unix Socket / Named Pipe RPC and E2EE v1/v2 WebSocket protocol, backed by verified Rust `orca-terminal-host` (PTY) and `orca-sidecar` (file watcher) helpers. |
| **`cmd/orca`** | Pure-Go profile-scoped CLI (`ORCA_USER_DATA_PATH`) injected onto interactive shell and structured agent (`claude`, `codex`) `PATH`s. |

## Quick Start

Open **Settings** with the sidebar gear, the **Open Settings** command, or **⌘ ,** on macOS (**Ctrl+,** on Windows). Settings opens in its own window so you can keep using the workspace.

Use **+** on the workspace tab bar to open a terminal, browser, or agent chat, or to split the pane. The menu also suggests installed agent CLIs detected on the workspace runtime host; select one to launch its terminal interface. Switch profiles in **Settings → Profiles**.

### Run in Development

With [Naspeed](https://github.com/dacsang97/naspeed) and the native helper bundle staged in `resources/<os>-<arch>/orcad`, run:

```bash
ns dev
```

MyGo reloads the desktop UI. Naspeed rebuilds `orcad` when its Go sources change and only replaces the running daemon after a successful build. The desktop reconnects to the replacement. Both use `~/.gorca/dev-orcad-profile` by default; set `GORCA_GO_ORCAD_PROFILE` before `ns dev` to choose a different development profile. `go tool mygo dev` on its own does not rebuild `orcad`.

On macOS ARM64 and Windows x64, `ns dev` verifies the staged helpers and mobile bundle before startup. If they're missing or invalid, it uses `gh` and `tar` to download and verify the pinned release and stage it automatically. A valid local bundle works offline.

A new `ns dev` profile starts empty even if Orca is installed. Add a project directly; no migration is required. Existing dev profiles keep their projects.

For mobile pairing in `ns dev`, connect the development machine and the phone to the same Tailscale network before launching `ns dev`. The daemon binds to the Tailscale IP when available, otherwise to loopback (desktop only). If you enable Tailscale later, restart `ns dev` and scan a fresh QR.

### Run the Test Suite

```bash
# Run unit, E2EE protocol, SQLite v3 migration, cutover journal, and contract suites
CGO_ENABLED=0 go test -tags=mygo_nowebview ./cmd/... ./internal/... ./tests/e2e/...
```

### Build Signed Installers

Stage verified Rust helpers (`orca-terminal-host` and `orca-sidecar`) and package Node-free native bundles:

The installer scripts require `gh` and `tar`. They download the pinned `orcad-mobile-web.tar.gz` from the Orca fork, verify `SHA256SUMS.txt`, and bundle it with GOrca. A missing or corrupt mobile bundle stops packaging; users don't need Node or pnpm.

```bash
# macOS Apple Silicon ≥ 13.5 (GOrca.app + .dmg)
./scripts/package-macos.sh
```

```powershell
# Windows x64 (GOrca.exe + NSIS setup installer)
pwsh ./scripts/package-windows.ps1 -RustBinDir <path-to-rust-helpers>
```

## Managed Agent Hooks

Enable opt-in terminal status and prompt-derived conversation titles in **Settings → Agent Hooks** (local host workspaces only; remote server connections do not install or read local hook titles).

- **Supported CLIs & approval:** Supports **Codex** (`codex`), **Claude Code** (`claude`), **Pi** (`pi`), and **Oh My Pi** (`omp`) without an Orca installation or any external LLM naming call. Codex hooks stay at **Approval required** until you approve GOrca's hook prompt inside Codex; GOrca never writes self-approvals into `~/.codex/config.toml` or shifts existing approved hook slots on install/repair.
- **Reopening existing terminals:** Terminals opened before enabling hooks do not carry pane-scoped hook credentials. Reopen existing terminal tabs after enabling so newly spawned shells and `+` menu launches bind to the local receiver.
- **Privacy & automatic fallback:** Prompt-derived titles stay on the host and are read only over the authenticated owner-local socket (`gorca.agentHooks.localTitles`) — never in shared tab snapshots, `worktree.ps`, or paired Mobile/Remote WebSocket streams. When hooks are disabled, unavailable, or unapproved, GOrca falls back automatically to native process, terminal title, and OSC status detection without blocking terminal use.
- **Clean disable & coexistence:** Disabling revokes live pane capabilities immediately and removes only unmodified GOrca-owned artifacts (`~/.gorca/agent-hooks/`, `gorca-agent-status.ts` under `~/.pi/agent/extensions/` and `~/.omp/agent/extensions/`, and GOrca hook entries in `~/.claude/settings.json` and `~/.codex/hooks.json`), preserving user edits and any existing Orca hooks.

## Switching from Orca

- **Does GOrca touch my existing Orca installation?**
  No. GOrca stores its state in a separate profile directory and reads your existing Orca profile read-only during preview. If you opt in to paired Mobile & Remote Server continuity handoff, GOrca seals a verified rollback snapshot first.
- **Do I need to re-pair Orca Mobile or Remote Servers?**
  No. Confirmed cutover transfers your host E2EE identity, paired device registry, and saved outgoing server credentials so existing devices reconnect automatically.

## Credits & Prior Art

GOrca stands on the shoulders of three projects:

- [**Orca**](https://github.com/stablyai/orca) — the workspace, agent orchestration, local/remote RPC contract, E2EE mobile pairing protocol, and Rust `orca-terminal-host` / `orca-sidecar` foundations that GOrca interoperates with.
- [**Herdr**](https://github.com/herdrdev/herdr-app) — inspiration for the calm sheet-on-chrome layout, agent urgency signaling, and flat geometric icon craft.
- [**Kero**](https://github.com/egoist/kero) & [**MyGo**](https://github.com/egoist/mygo) — pioneering a fast, zero-Electron Go + `libghostty-vt` native GPU terminal workbench with daemon-backed session persistence.

The Go Gopher character in the GOrca icon is inspired by the original Go Gopher designed by Renée French ([CC BY 4.0](https://creativecommons.org/licenses/by/4.0/)).

## License

Licensed under the [Apache License, Version 2.0](LICENSE). See [NOTICE](NOTICE) for third-party attributions.

