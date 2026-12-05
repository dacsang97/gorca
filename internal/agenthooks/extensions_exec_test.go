package agenthooks

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func findLiveOmpBinary() string {
	if p, err := exec.LookPath("omp"); err == nil && p != "" {
		return p
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		cand := filepath.Join(home, ".local", "bin", "omp")
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			return cand
		}
	}
	return ""
}

func TestPiAndOmpExtensionsForegroundOwnershipInLiveOmpRuntime(t *testing.T) {
	ompBin := findLiveOmpBinary()
	if ompBin == "" {
		t.Skip("omp binary not installed on host")
	}

	tmpHome := t.TempDir()
	extDir := filepath.Join(tmpHome, ".omp", "agent", "extensions")
	if err := os.MkdirAll(extDir, 0o700); err != nil {
		t.Fatal(err)
	}

	// Write the exact embedded production extensions into a sub-folder imported by the driver.
	modDir := filepath.Join(tmpHome, "mods")
	if err := os.MkdirAll(modDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(modDir, "gorca-omp-status.ts"), []byte(BuiltExtensionSource(ProviderOmp)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(modDir, "gorca-pi-status.ts"), []byte(BuiltExtensionSource(ProviderPi)), 0o600); err != nil {
		t.Fatal(err)
	}

	// Create a valid private discovery file owned by current UID (0700 dir, 0600 file).
	discDir := filepath.Join(tmpHome, "priv")
	if err := os.MkdirAll(discDir, 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.Chmod(discDir, 0o700)
	discPath := filepath.Join(discDir, "receiver.json")
	discJSON := `{"version":1,"url":"http://127.0.0.1:45999/v1/hook","profileRoot":"/tmp","installationId":"inst","runtimeId":"rt_ext_test","pid":` + strconv.Itoa(os.Getpid()) + `,"startedAtMs":1}`
	if err := os.WriteFile(discPath, []byte(discJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Chmod(discPath, 0o600)

	outPath := filepath.Join(tmpHome, "captured.json")
	driver := `import fs from 'fs';
import ompExt from ` + mustJSONQuote(filepath.Join(modDir, "gorca-omp-status.ts")) + `;
import piExt from ` + mustJSONQuote(filepath.Join(modDir, "gorca-pi-status.ts")) + `;

export default function(_realPi: unknown) {
  void (async () => {
    const flush = async () => {
      for (let i = 0; i < 12; i++) await Promise.resolve();
    };
    const captured: Array<{ provider: string; kind: string; sessionId: string; titleSource?: string; seq: number; runGen: number }> = [];
    let nextStatus = 200;
    const origFetch = globalThis.fetch;
    globalThis.fetch = (async (_url: unknown, init?: { body?: string }) => {
      if (init?.body) {
        captured.push(JSON.parse(init.body));
      }
      return new Response('{"ok":true}', { status: nextStatus });
    }) as typeof fetch;

    const makeBus = () => {
      const handlers = new Map<string, Array<(ev: Record<string, unknown>, ctx: unknown) => void>>();
      return {
        on(name: string, fn: (ev: Record<string, unknown>, ctx: unknown) => void) {
          const list = handlers.get(name) ?? [];
          list.push(fn);
          handlers.set(name, list);
        },
        emit(name: string, ev: Record<string, unknown>, ctx: unknown) {
          for (const fn of handlers.get(name) ?? []) fn(ev, ctx);
        },
        count() {
          let n = 0;
          for (const l of handlers.values()) n += l.length;
          return n;
        }
      };
    };

    // 1. Without GORCA_AGENT_HOOK_AUTH: zero listeners registered!
    delete process.env.GORCA_AGENT_HOOK_AUTH;
    delete process.env.GORCA_AGENT_HOOK_DISCOVERY;
    const unboundBus = makeBus();
    ompExt(unboundBus);
    piExt(unboundBus);
    const unboundCount = unboundBus.count();

    // 2. Scoped OMP session: foreground ownership, subtask rejection, switch, delayed old callback, and 401 revoke.
    process.env.GORCA_AGENT_HOOK_AUTH = 'ghk_omp_test';
    process.env.GORCA_AGENT_HOOK_DISCOVERY = ` + mustJSONQuote(discPath) + `;
    delete process.env.GORCA_OMP_STATUS_OWNED;

    const ompBus = makeBus();
    ompExt(ompBus);

    let curOmpSessionId = 'omp_fg_A';
    const mgrFg = { getSessionId: () => curOmpSessionId, getHeader: () => ({}) };
    const mgrSub = { getSessionId: () => 'omp_sub_1', getHeader: () => ({ parentSession: 'omp_fg_A' }) };
    const mgrForeignTask = { getSessionId: () => 'omp_foreign_task', getHeader: () => ({}) };

    ompBus.emit('before_agent_start', { prompt: 'Foreground OMP Task Alpha' }, { sessionManager: mgrFg });
    // Continuation agent_end (willContinue: true) must NOT end the active turn!
    ompBus.emit('agent_end', { willContinue: true }, { sessionManager: mgrFg });
    // Subtask via agentKind === 'sub', parentSession header, or foreign SessionManager on session_switch -> all must be ignored!
    ompBus.emit('before_agent_start', { prompt: 'Subtask Prompt Leak 1' }, { agentKind: 'sub', sessionManager: mgrFg });
    ompBus.emit('before_agent_start', { prompt: 'Subtask Prompt Leak 2' }, { sessionManager: mgrSub });
    ompBus.emit('session_switch', { reason: 'new' }, { sessionManager: mgrForeignTask });
    ompBus.emit('agent_end', {}, { sessionManager: mgrSub });
    await flush();

    // Switch foreground conversation on the SAME foreground SessionManager (omp_fg_A -> omp_fg_B):
    // must emit turn_end for omp_fg_A and session_start for omp_fg_B!
    curOmpSessionId = 'omp_fg_B';
    ompBus.emit('session_switch', { reason: 'new' }, { sessionManager: mgrFg });
    await flush();

    // New turn on omp_fg_B, then simulate daemon returning 401 (disabled) -> subsequent events must stop!
    nextStatus = 401;
    ompBus.emit('before_agent_start', { prompt: 'Active Turn On B' }, { sessionManager: mgrFg });
    await flush();
    nextStatus = 200;
    ompBus.emit('agent_end', {}, { sessionManager: mgrFg });
    await flush();

    // 3. Scoped Pi session: foreground ownership, subagent startup rejection, /new replacement, delayed old callback.
    process.env.GORCA_AGENT_HOOK_AUTH = 'ghk_pi_test';
    delete process.env.GORCA_PI_STATUS_OWNED;
    const piBus = makeBus();
    piExt(piBus);

    const piMgr1 = { getSessionId: () => 'pi_fg_1', getHeader: () => ({}) };
    const piSubMgr = { getSessionId: () => 'pi_sub_9', getHeader: () => ({}) };
    const piMgr2 = { getSessionId: () => 'pi_fg_2', getHeader: () => ({}) };

    piBus.emit('session_start', { reason: 'startup' }, { sessionManager: piMgr1 });
    piBus.emit('before_agent_start', { prompt: 'Pi Primary Prompt' }, { sessionManager: piMgr1 });
    await flush();
    // Pi subagent starts with reason 'startup' on a different SessionManager -> must NOT steal ownership!
    piBus.emit('session_start', { reason: 'startup' }, { sessionManager: piSubMgr });
    piBus.emit('before_agent_start', { prompt: 'Pi Subagent Leak' }, { sessionManager: piSubMgr });
    // Explicit /new replaces foreground SessionManager to piMgr2; delayed piMgr1 callback is dropped!
    piBus.emit('session_start', { reason: 'new' }, { sessionManager: piMgr2 });
    piBus.emit('agent_end', {}, { sessionManager: piMgr1 });

    await flush();
    globalThis.fetch = origFetch;
    fs.writeFileSync(` + mustJSONQuote(outPath) + `, JSON.stringify({ unboundCount, captured }, null, 2));
  })();
}
`
	if err := os.WriteFile(filepath.Join(extDir, "driver.ts"), []byte(driver), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, ompBin, "--mode", "rpc", "--no-session", "--allow-home")
	cmd.Env = append(os.Environ(), "HOME="+tmpHome)
	stdinPipe, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start omp: %v", err)
	}

	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(outPath); err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	_ = stdinPipe.Close()
	_ = cmd.Process.Kill()
	_ = cmd.Wait()

	rawOut, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("driver did not produce captured output: %v", err)
	}
	var res struct {
		UnboundCount int            `json:"unboundCount"`
		Captured     []EventRequest `json:"captured"`
	}
	if err := json.Unmarshal(rawOut, &res); err != nil {
		t.Fatalf("parse captured output: %v (%s)", err, string(rawOut))
	}
	if res.UnboundCount != 0 {
		t.Fatalf("unbound extension attached %d handlers outside Gorca session", res.UnboundCount)
	}

	// Verify zero subtask or replaced-session prompt leaks!
	for _, ev := range res.Captured {
		if strings.Contains(ev.TitleSource, "Leak") || ev.SessionID == "omp_sub_1" || ev.SessionID == "pi_sub_9" {
			t.Fatalf("subtask or replaced session leaked into published events: %+v", res.Captured)
		}
	}

	// Verify expected OMP sequence:
	// 1. omp_fg_A prompt_start ("Foreground OMP Task Alpha")
	// 2. omp_fg_A turn_end (closed out on session_switch) + omp_fg_B session_start
	// 3. omp_fg_B prompt_start ("Active Turn On B") -> gets 401 -> subsequent agent_end is NOT sent!
	var ompEvents, piEvents []EventRequest
	for _, ev := range res.Captured {
		if ev.Provider == ProviderOmp {
			ompEvents = append(ompEvents, ev)
		} else if ev.Provider == ProviderPi {
			piEvents = append(piEvents, ev)
		}
	}
	if len(ompEvents) != 4 {
		t.Fatalf("expected exact 4 OMP events (prompt_start A, turn_end A, session_start B, prompt_start B), got %+v", ompEvents)
	}
	if ompEvents[0].SessionID != "omp_fg_A" || ompEvents[0].Kind != KindPromptStart || ompEvents[0].TitleSource != "Foreground OMP Task Alpha" {
		t.Fatalf("unexpected OMP event[0]: %+v", ompEvents[0])
	}
	if ompEvents[1].SessionID != "omp_fg_A" || ompEvents[1].Kind != KindTurnEnd {
		t.Fatalf("expected OMP turn_end for omp_fg_A before switch, got %+v", ompEvents[1])
	}
	if ompEvents[2].SessionID != "omp_fg_B" || ompEvents[2].Kind != KindSessionStart {
		t.Fatalf("expected OMP session_start for omp_fg_B after switch, got %+v", ompEvents[2])
	}
	if ompEvents[3].SessionID != "omp_fg_B" || ompEvents[3].Kind != KindPromptStart {
		t.Fatalf("expected OMP prompt_start on omp_fg_B before 401 revoke, got %+v", ompEvents[3])
	}

	// Verify expected Pi sequence: pi_fg_1 session_start, pi_fg_1 prompt_start, pi_fg_1 turn_end (on /new), pi_fg_2 session_start (and NO pi_fg_1 agent_end after switch!).
	if len(piEvents) != 4 ||
		piEvents[0].SessionID != "pi_fg_1" || piEvents[0].Kind != KindSessionStart ||
		piEvents[1].TitleSource != "Pi Primary Prompt" ||
		piEvents[2].SessionID != "pi_fg_1" || piEvents[2].Kind != KindTurnEnd ||
		piEvents[3].SessionID != "pi_fg_2" || piEvents[3].Kind != KindSessionStart {
		t.Fatalf("unexpected Pi foreground sequence: %+v", piEvents)
	}
}
