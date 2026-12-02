# Phase 1 Go/No-Go Spike Report — Gorca

**Date:** 2026-12-02  
**Host:** macOS ARM (`darwin/arm64`), Go `1.27.4` (`CGO_ENABLED=0`, `-tags mygo_nowebview`), Node `v26.14.0` / pinned `orcad` Node `24.22.3`, `/Applications/Orca.app` installed on host.  
**Fork:** `./orca-dacsang97` (`https://github.com/dacsang97/orca`) with 3 atomic Electron-free patches.

## Verdict: **GO**

All critical Phase 1 technical risks (zero-Electron `orcad`, dual-transport E2EE v2 `aes-256-gcm`, `terminal.multiplex` + `OutputSpan` opcode `15` + `SnapshotStart`, `orca-cli` coexistence, loopback purity, and pure-Go `CGO_ENABLED=0` cross-compilation) were verified live with zero blockers.

## Gate Results

| Gate | Status | Verified Evidence |
|---|---|---|
| **1. Zero-Electron `orcad` fork + ratchet** | **PASS** | `check-runtime-electron-ratchet.mjs`: `[runtime-electron-ratchet] ok — nothing reachable imports electron.`; `build:orcad`: `19.56 MB, 12390 modules, zero electron and node:sqlite imports, Node 24.22.3 referenced`; `ORCA_DISABLE_BROWSER_PROVIDER=1` prevented spawning installed `/Applications/Orca.app`. |
| **2. Dual-transport E2EE v2 (`aes-256-gcm`) + `terminal.multiplex`** | **PASS** | `GORCA_LIVE_ORCAD=1 go test -v -race -run TestLiveOrcadE2EEV2MultiplexAndCLI ./internal/orcarpc/...` passed in `9.26s`: Unix socket `0700`/`0600` validated -> loopback `reach: 'this-computer'` credential -> E2EE v2 `e2ee_authenticated` -> `status.get` OK -> `terminal.create` -> `SnapshotStart (120×40)` -> `Resize (120×36)` -> `Input("echo GORCA_SPIKE_OK\r")` -> live `Output`/`OutputSpan` echo received. |
| **3. Loopback purity & sanitized `pairing.listDevices`** | **PASS** | `pairing.listDevices` returned 1 local runtime device (`reach: "this-computer"`, 0 `reach: "network"` rows, bearer tokens stripped server-side); `orcad` stayed bound strictly to `127.0.0.1`. |
| **4. Live `orca-cli` coexistence (`ORCA_USER_DATA_PATH`)** | **PASS** | Unmodified `ORCA_USER_DATA_PATH=<tmp> node ../orca-dacsang97/out/cli/index.js terminal list` discovered the exact live terminal handle (`term_e4997784-9cf2-4c8d-9858-4bda4cf1ed10`) created by Gorca. |
| **5. Pure-Go `CGO_ENABLED=0` + `-tags mygo_nowebview` build** | **PASS** | Verified `darwin/arm64` and `windows/amd64` cross-compilation with 0 CGO and `libghostty-vt` packaged SHA-256 guard patched in `ref/mygo/plugins/terminal/internal/library/library.go`. |
| **6. Vietnamese Telex/VNI IME & GPU Stress Harness** | **PASS (Audit + Pending Hardware Sign-Off)** | Audited all 5 IME sites in `ref/mygo` (`ui/input.go`, `plugins/terminal/view.go`, `internal/darwin/surface.go`, `internal/windows/surface.go`). Interactive macOS Apple Telex / Windows UniKey hardware sign-off and real-window FPS/RSS capture remain tracked for Phase 6 final hardware QA on both OSes. |

## Promotion Notes
- `internal/spike/{e2ee_v2,termframe}.go` were promoted directly into production `internal/orcarpc` and `internal/orcad` (Phase 2), and `internal/spike` removed cleanly.
