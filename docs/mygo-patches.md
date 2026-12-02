# Upstream `github.com/egoist/mygo` Notes

Gorca depends directly on the published upstream Go module `github.com/egoist/mygo` (zero local `replace` directives, zero vendor patches required).

## Packaged `libghostty-vt` Supply-Chain Hardening
Instead of patching `mygo`'s internal `plugins/terminal/internal/library/library.go`, Gorca enforces the guard directly at startup in `cmd/gorca/ghostty_guard.go`:
- When `mygo.App.IsPackaged() == true`, Gorca calls `os.Unsetenv("MYGO_GHOSTTY_VT")` and verifies the bundled `libghostty-vt` binary in `mygo.PathResources` / executable dir against its pinned SHA-256 before any terminal is created.
- Unpackaged development runs (`go run`, `go test`) retain normal dev behavior.

## IME Verification Notes
- Mapped `mygo` IME sites audited in Phase 1 (`ui/input.go`, `plugins/terminal/view.go`, `internal/darwin/surface.go`, `internal/windows/surface.go`).
- If hardware testing on macOS/Windows ever uncovers an upstream IME bug, submit upstream to `github.com/egoist/mygo` or add a temporary tracked patch here.
