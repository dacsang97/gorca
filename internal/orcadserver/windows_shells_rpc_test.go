package orcadserver

import (
	"context"
	"encoding/json"
	"runtime"
	"slices"
	"testing"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func TestTerminalShellChoicesRPCContractForMobileAndDesktop(t *testing.T) {
	ctx := context.Background()
	s := &runtimeServer{id: "rt_shell_choices_test"}

	out, rpcErr, handled := s.dispatchSessionExtras(ctx, localrpc.Request{
		Method: "session.tabs.terminalShellChoices",
		Params: json.RawMessage(`{}`),
	})
	if !handled || rpcErr != nil {
		t.Fatalf("dispatchSessionExtras handled=%v err=%v", handled, rpcErr)
	}
	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatalf("marshal response: %v", err)
	}

	var parsed orcarpc.TerminalShellChoicesResult
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("unmarshal as orcarpc.TerminalShellChoicesResult failed: %v (raw=%s)", err, raw)
	}

	// Verify mobile contract: `shells` is always a JSON array of strings (never objects).
	knownWindowsShells := []string{
		orcad.WindowsShellPowerShell,
		orcad.WindowsShellCmd,
		orcad.WindowsShellGitBash,
		orcad.WindowsShellWSL,
	}
	if parsed.Shells == nil {
		t.Fatalf("expected non-nil shells array in %s", raw)
	}
	if runtime.GOOS == "windows" {
		if len(parsed.Shells) == 0 {
			t.Fatalf("expected at least one detected Windows shell, got %s", raw)
		}
		for _, sh := range parsed.Shells {
			if !slices.Contains(knownWindowsShells, sh) {
				t.Fatalf("shells[%q] is not a canonical Orca BuiltInWindowsTerminalShell (%v)", sh, knownWindowsShells)
			}
		}
		if parsed.HostPlatform != "win32" {
			t.Fatalf("hostPlatform = %q, want win32", parsed.HostPlatform)
		}
		menu := parsed.MenuChoices()
		if len(menu) != len(parsed.Shells) {
			t.Fatalf("MenuChoices len=%d != shells len=%d (%+v)", len(menu), len(parsed.Shells), parsed)
		}
		if !menu[0].IsDefault {
			t.Fatalf("first menu choice must be marked default: %+v", menu[0])
		}
	} else {
		if len(parsed.Shells) != 0 {
			t.Fatalf("non-Windows host must return empty mobile shells list, got %v", parsed.Shells)
		}
		if len(parsed.Choices) == 0 {
			t.Fatalf("non-Windows host should still populate rich choices, got %s", raw)
		}
	}

	// Verify status.get reports terminalWindowsShell on Windows for mobile resume quoting.
	st, ok := s.buildRuntimeStatus(nil, nil).(orcarpc.StatusResult)
	if !ok {
		t.Fatalf("buildRuntimeStatus returned unexpected type")
	}
	if runtime.GOOS == "windows" && st.TerminalWindowsShell == "" {
		t.Fatalf("Windows status.get must report terminalWindowsShell")
	}
}

func TestHostShellAvailabilityAndCapabilitiesRPC(t *testing.T) {
	ctx := context.Background()
	s := &runtimeServer{id: "rt_host_shell_test"}

	for _, method := range []string{
		"host.pwsh.isAvailable",
		"host.gitBash.isAvailable",
		"host.wsl.isAvailable",
		"host.wsl.listDistros",
	} {
		out, rpcErr, handled := s.dispatchHostDomain(ctx, localrpc.Request{Method: method})
		if !handled || rpcErr != nil || out == nil {
			t.Fatalf("%s: handled=%v err=%v out=%v", method, handled, rpcErr, out)
		}
	}

	out, rpcErr, handled := s.dispatchPreflightDomain(ctx, localrpc.Request{
		Method: "preflight.detectRemoteWindowsTerminalCapabilities",
	})
	if !handled || rpcErr != nil {
		t.Fatalf("preflight.detectRemoteWindowsTerminalCapabilities: handled=%v err=%v", handled, rpcErr)
	}
	m, ok := out.(map[string]any)
	if !ok {
		t.Fatalf("unexpected preflight output type %T", out)
	}
	for _, key := range []string{"isWindows", "hostPlatform", "pwshAvailable", "gitBashAvailable", "wslAvailable", "wslDistros"} {
		if _, exists := m[key]; !exists {
			t.Fatalf("preflight.detectRemoteWindowsTerminalCapabilities missing key %q: %v", key, m)
		}
	}
}
