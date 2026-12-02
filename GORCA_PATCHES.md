# Gorca Patches for `github.com/dacsang97/orca` (`gorca-orcad` branch)

This ledger tracks the minimal, Electron-free commits maintained on top of `upstream/main` (`https://github.com/stablyai/orca`) in `https://github.com/dacsang97/orca` (branch `gorca-orcad`).
All patches MUST preserve 0 Electron imports verified by `node config/scripts/static-analysis/process-boundaries/check-runtime-electron-ratchet.mjs`.

## Atomic Commits

1. **`gorca: opt-out of Electron browser provider via ORCA_DISABLE_BROWSER_PROVIDER=1`**
   - File: `src/main/orcad/browser-providers/orcad-browser-provider.ts`
   - Behavior: When `ORCA_DISABLE_BROWSER_PROVIDER=1` (or `true`), `resolveOrcadBrowserProvider` returns `null` immediately with `{ reason: 'unconfigured' }` before probing `/Applications/Orca.app` or `Orca.exe`. Ensures 0 Electron/Chromium processes when Gorca runs on a host where Electron Orca is installed.

2. **`gorca: allow loopback reach='this-computer' in pairing.createOffer`**
   - Files:
     - `src/shared/remote-runtime/pairing/pairing-create-offer-contract.ts`
     - `src/main/runtime/rpc/server/pairing/pairing-offer-requests.ts`
   - Behavior: Exposes optional `reach: 'this-computer' | 'network'` on `pairing.createOffer` (restricted to `scope: 'runtime'`) and forwards it to `requestRuntimePairingOffer`, allowing loopback-pinned `orcad` to mint a local desktop runtime credential without widening the WS listener to `0.0.0.0`.

3. **`gorca: add sanitized owner-only pairing.listDevices RPC`**
   - Files:
     - `src/shared/remote-runtime/pairing/pairing-create-offer-contract.ts`
     - `src/main/runtime/rpc/core.ts`
     - `src/main/runtime/rpc/server/runtime-rpc-mobile-pairing.ts`
     - `src/main/runtime/rpc/methods/pairing/pairing.ts`
   - Behavior: Adds `pairing.listDevices` (`permission: 'pairing-admin'`, local owner transport only) returning `{ devices: [{ id, name, scope, reach, pairedAt, lastSeenAt }] }` with `token` and `exchangeToken` stripped so Gorca UI never reads raw `orca-devices.json`.

## Sync & Build Workflow

```bash
# Rebase gorca-orcad onto upstream/main and verify Electron ratchet:
./scripts/sync-orca-fork.sh

# Stage orcad + sibling runtimes/node-<sha256> into ./resources/<os>-<arch>/:
node ./scripts/bundle-orcad.mjs --from-local ../orca-dacsang97/out
```
