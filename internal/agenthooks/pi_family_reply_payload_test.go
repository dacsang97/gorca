package agenthooks

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// TestPiFamilyExtensionPayloadCarriesReplyAndToolInput runs the embedded Pi and Oh My Pi
// extensions in Node against a scripted event bus and checks what they post: the last
// assistant message_end text rides on the turn_end that agent_end sends (as Orca's
// extension posts message_end before agent_end), tool calls carry an argument preview, a
// credential path previews as nothing, and an omp approval previews its reason.
func TestPiFamilyExtensionPayloadCarriesReplyAndToolInput(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	dir := t.TempDir()
	for name, provider := range map[string]string{"pi.ts": ProviderPi, "omp.ts": ProviderOmp} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(BuiltExtensionSource(provider)), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	discDir := filepath.Join(dir, "priv")
	if err := os.Mkdir(discDir, 0o700); err != nil {
		t.Fatal(err)
	}
	discPath := filepath.Join(discDir, "receiver.json")
	disc := `{"version":1,"url":"http://127.0.0.1:45999/v1/hook","runtimeId":"rt_reply","pid":` + strconv.Itoa(os.Getpid()) + `}`
	if err := os.WriteFile(discPath, []byte(disc), 0o600); err != nil {
		t.Fatal(err)
	}
	outPath := filepath.Join(dir, "captured.json")
	driver := `import fs from 'node:fs'
const step = (name) => process.stderr.write('step: ' + name + '\n')
step('node ' + process.version + ' ' + process.platform)
import { createRequire } from 'node:module'
globalThis.require = createRequire(import.meta.url)
const captured = []
globalThis.fetch = async (_url, init) => {
  if (init?.body) captured.push(JSON.parse(init.body))
  return new Response('{}', { status: 200 })
}
const flush = async () => { for (let i = 0; i < 40; i++) await new Promise((r) => setImmediate(r)) }
const makeBus = () => {
  const handlers = new Map()
  return {
    on(name, fn) { handlers.set(name, [...(handlers.get(name) ?? []), fn]) },
    emit(name, ev, ctx) { for (const fn of handlers.get(name) ?? []) fn(ev, ctx) }
  }
}
process.env.GORCA_AGENT_HOOK_DISCOVERY = ` + mustJSONQuote(discPath) + `

process.env.GORCA_AGENT_HOOK_AUTH = 'ghk_pi_reply'
const pi = makeBus()
step('import pi')
;(await import('./pi.ts')).default(pi)
step('pi events')
const piCtx = { sessionManager: { getSessionId: () => 'pi_reply', getHeader: () => ({}) } }
pi.emit('session_start', { reason: 'startup' }, piCtx)
pi.emit('before_agent_start', { prompt: 'Run the tests' }, piCtx)
pi.emit('tool_call', { toolName: 'bash', input: { command: 'npm test\n--watch=false' } }, piCtx)
pi.emit('tool_execution_start', { toolName: 'read', args: { path: '/home/u/.ssh/id_ed25519' } }, piCtx)
pi.emit('message_end', { message: { role: 'assistant', content: [{ type: 'text', text: 'Interim note.' }] } }, piCtx)
pi.emit('message_end', { message: { role: 'user', content: 'not a reply' } }, piCtx)
pi.emit('message_end', { message: { role: 'assistant', content: [
  { type: 'thinking', thinking: 'hidden reasoning' },
  { type: 'text', text: '  All 42 tests pass.\n\n\n\nNothing else to do.  ' }
] } }, piCtx)
pi.emit('agent_end', {}, piCtx)
pi.emit('before_agent_start', { prompt: 'Again' }, piCtx)
pi.emit('agent_end', {}, piCtx)
step('pi flush')
await flush()

process.env.GORCA_AGENT_HOOK_AUTH = 'ghk_omp_reply'
const omp = makeBus()
step('import omp')
;(await import('./omp.ts')).default(omp)
step('omp events')
const ompCtx = { sessionManager: { getSessionId: () => 'omp_reply', getHeader: () => ({}) } }
omp.emit('before_agent_start', { prompt: 'Clean up' }, ompCtx)
omp.emit('tool_approval_requested', { toolName: 'bash', reason: 'Delete the build folder' }, ompCtx)
omp.emit('tool_approval_resolved', { toolName: 'bash', approved: true }, ompCtx)
omp.emit('message_end', { message: { role: 'assistant', content: 'Removed build/.' } }, ompCtx)
omp.emit('agent_end', { willContinue: true }, ompCtx)
omp.emit('agent_end', {}, ompCtx)
step('omp flush')
await flush()
step('write result')
fs.writeFileSync(` + mustJSONQuote(outPath) + `, JSON.stringify(captured))
`
	driverPath := filepath.Join(dir, "driver.mjs")
	if err := os.WriteFile(driverPath, []byte(driver), 0o600); err != nil {
		t.Fatal(err)
	}
	// Node on a cold Windows runner has taken from a few seconds to over 30 here, so the
	// limit only guards against a real hang; the step lines show where one stopped.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, node, driverPath)
	cmd.WaitDelay = 5 * time.Second
	cmd.Dir = dir
	// HOME stays as is: a version-manager node shim would fetch a runtime into a fresh HOME.
	cmd.Env = append(os.Environ(), "NODE_NO_WARNINGS=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("node driver failed: %v\n%s", err, out)
	}
	raw, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	var events []EventRequest
	if err := json.Unmarshal(raw, &events); err != nil {
		t.Fatalf("parse captured events: %v (%s)", err, raw)
	}
	type step struct{ provider, kind, tool, input, reply string }
	want := []step{
		{ProviderPi, KindSessionStart, "", "", ""},
		{ProviderPi, KindPromptStart, "", "", ""},
		{ProviderPi, KindWorking, "bash", "npm test\n--watch=false", ""},
		{ProviderPi, KindWorking, "read", "", ""},
		{ProviderPi, KindTurnEnd, "", "", "All 42 tests pass.\n\n\n\nNothing else to do."},
		{ProviderPi, KindPromptStart, "", "", ""},
		{ProviderPi, KindTurnEnd, "", "", ""},
		{ProviderOmp, KindPromptStart, "", "", ""},
		{ProviderOmp, KindBlocked, "bash", "Delete the build folder", ""},
		{ProviderOmp, KindWorking, "", "", ""},
		{ProviderOmp, KindTurnEnd, "", "", "Removed build/."},
	}
	if len(events) != len(want) {
		t.Fatalf("got %d events, want %d: %+v", len(events), len(want), events)
	}
	for i, w := range want {
		ev := events[i]
		if ev.Provider != w.provider || ev.Kind != w.kind || ev.ToolName != w.tool || ev.ToolInput != w.input || ev.LastAssistantMessage != w.reply {
			t.Fatalf("event %d = %+v, want %+v", i, ev, w)
		}
	}
	// The daemon applies Orca's reply normalization to what the extension sends.
	if got := NormalizeAssistantMessage(events[4].LastAssistantMessage); got != "All 42 tests pass.\n\nNothing else to do." {
		t.Fatalf("normalized reply = %q", got)
	}
}
