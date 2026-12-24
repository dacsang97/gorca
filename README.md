<div align="center">
  <img src="assets/icon.svg" width="132" height="132" alt="GOrca icon" />

  <h1>GOrca</h1>

  <p>
    <strong>A native GPU terminal and coding-agent workbench — Orca-compatible, without Electron.</strong>
  </p>

  <p>
    <a href="https://github.com/dacsang97/gorca/actions/workflows/ci.yml"><img src="https://github.com/dacsang97/gorca/actions/workflows/ci.yml/badge.svg" alt="CI" /></a>
    <img src="https://img.shields.io/badge/CGO__ENABLED-0-00ADD8?logo=go&logoColor=white" alt="CGO_ENABLED=0" />
    <img src="https://img.shields.io/badge/platform-macOS%20ARM64%20%7C%20Windows%20x64%20%7C%20Ubuntu%20x64-1B2026" alt="macOS ARM64 | Windows x64 | Ubuntu x64" />
    <a href="LICENSE"><img src="https://img.shields.io/badge/license-Apache--2.0-blue" alt="Apache-2.0 License" /></a>
  </p>
</div>

<p align="center">
  <a href="https://gorca.sangn.dev/">Website</a> ·
  <a href="https://gorca.sangn.dev/docs/">Documentation</a> ·
  <a href="https://github.com/dacsang97/gorca/releases/latest">Download</a>
</p>

Run Claude Code, Codex, Gemini, OpenCode, and shells side by side in separate Git worktrees. The Go daemon `gorcad` keeps sessions running when you close the window. Reconnect from your desktop or a paired Orca Mobile device.

## Get started

[Download the latest release](https://github.com/dacsang97/gorca/releases/latest) for macOS 13.5+ on Apple Silicon (`.dmg`), Windows x64 (`.exe`) or Ubuntu 24.04 on x64 (`.deb`: `sudo apt install ./gorca_<version>_amd64.deb`). On Linux the desktop needs GTK 4.14 and WebKitGTK 6.0, which the package depends on, so Ubuntu 22.04 (GTK 4.6) cannot install the app; `gorcad` and the `gorca` CLI build and run there from source (`CGO_ENABLED=0 go build ./cmd/gorcad ./cmd/gorca`). The Linux app does not update itself: to upgrade, quit GOrca and install the newer `.deb` the same way (an app left open cannot pair devices or confirm actions until you restart it). Start at login is off until you turn it on in Settings › Runtime.

**Already using Orca?** GOrca automatically imports your profile and takes over device pairings on first launch. Read [Switching from Orca](https://gorca.sangn.dev/docs/migration/) before opening the app.

- [Set up a workspace](https://gorca.sangn.dev/docs/workspaces/) and [launch coding agents](https://gorca.sangn.dev/docs/agents/).
- [Connect Orca Mobile](https://gorca.sangn.dev/docs/mobile/) or [schedule automations](https://gorca.sangn.dev/docs/automations/).
- [Explore the CLI and architecture](https://gorca.sangn.dev/docs/cli/) or [build and test GOrca](https://gorca.sangn.dev/docs/development/).

## Credits & Prior Art

- [**Orca**](https://github.com/stablyai/orca) — the workspace, agent orchestration, local/remote RPC contract, E2EE mobile pairing protocol, and Rust `orca-terminal-host` / `orca-sidecar` foundations that GOrca interoperates with.
- [**Herdr**](https://github.com/herdrdev/herdr-app) — inspiration for workspace layout and agent urgency signaling.
- [**Kero**](https://github.com/egoist/kero) & [**MyGo**](https://github.com/egoist/mygo) — pioneering a fast, zero-Electron Go + `libghostty-vt` native GPU terminal workbench with daemon-backed session persistence.

The Go Gopher character in the GOrca icon is inspired by the original Go Gopher designed by Renée French ([CC BY 4.0](https://creativecommons.org/licenses/by/4.0/)).

## License

Licensed under the [Apache License, Version 2.0](LICENSE). See [NOTICE](NOTICE) for third-party attributions.

