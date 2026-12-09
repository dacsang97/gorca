package agenthooks

import (
	"reflect"
	"testing"
)

func TestPiFamilyExtensionResumesChildRoster(t *testing.T) {
	events := runPiFamilyExtensionScenario(t, `
const ctx = (id, file) => ({ sessionManager: { getSessionId: () => id, getSessionFile: () => file, getHeader: () => ({}) } })
const startPiChild = (bus, id) => bus.events.emit('subagent:async-started', { id, agent: 'reviewer' })
const finishPiChild = (bus, id) => bus.events.emit('subagent:async-complete', { runId: id })
process.env.GORCA_AGENT_HOOK_AUTH = 'ghk_pi_resume_roster'
const registerPi = (await import('./pi.ts')).default
const pi = makePi(), other = makePi(), resumed = makePi(), reloaded = makePi()
for (const bus of [pi, other, resumed, reloaded]) registerPi(bus)
const source = ctx('pi_source', '/sessions/source.jsonl')
pi.emit('session_start', { reason: 'startup' }, source)
startPiChild(pi, 'parked')
pi.emit('session_shutdown', { reason: 'resume', targetSessionFile: '/sessions/other.jsonl' }, source)
finishPiChild(pi, 'parked') // old registration cannot retire the parked child
const otherCtx = ctx('pi_other', '/sessions/other.jsonl')
other.emit('session_start', { reason: 'resume' }, otherCtx)
other.emit('session_shutdown', { reason: 'resume', targetSessionFile: '/sessions/source.jsonl' }, otherCtx)
const resumedCtx = ctx('pi_source', '/sessions/source.jsonl')
resumed.emit('session_start', { reason: 'resume' }, resumedCtx)
resumed.emit('session_shutdown', { reason: 'resume', targetSessionFile: '/sessions/source.jsonl' }, resumedCtx)
reloaded.emit('session_start', { reason: 'reload' }, ctx('pi_source', '/sessions/source.jsonl'))
finishPiChild(resumed, 'parked')
finishPiChild(reloaded, 'parked')

process.env.GORCA_AGENT_HOOK_AUTH = 'ghk_omp_resume_roster'
const omp = makePi()
let id = 'omp_source'
let jobs = [{ type: 'task' }] // older OMP snapshot without agentId is incomplete
omp.pi = { AgentRegistry: { global: () => ({ get: (id) => id === 'woken' ? { session: { hasPendingAsyncWork: () => true } } : undefined }) } }
const ompCtx = { sessionManager: { getSessionId: () => id, getHeader: () => ({}) }, getAsyncJobSnapshot: () => ({ running: jobs }) }
;(await import('./omp.ts')).default(omp)
omp.emit('session_start', {}, ompCtx)
for (const child of ['job', 'woken', 'ended']) omp.events.emit('task:subagent:lifecycle', { id: child, status: 'started' })
id = 'omp_resume'
omp.emit('session_switch', { reason: 'resume' }, ompCtx)
jobs = [{ type: 'task', agentId: 'job' }]
id = 'omp_fork'
omp.emit('session_branch', { reason: 'fork' }, ompCtx)
omp.emit('session_switch', { reason: 'new' }, ompCtx) // resets even if the manager keeps its ID
omp.events.emit('task:subagent:lifecycle', { id: 'job', status: 'completed' })
omp.events.emit('task:subagent:lifecycle', { id: 'fresh', status: 'started' })
`)
	type child struct {
		session, id, state string
		epoch              uint64
	}
	var pi, omp []child
	for i, ev := range events {
		if ev.Kind != KindChildUpdate {
			continue
		}
		row := child{ev.SessionID, ev.ChildID, ev.ChildState, ev.PiSessionEpoch}
		if ev.ChildState == "working" {
			started := false
			for _, prior := range events[:i] {
				started = started || prior.Provider == ev.Provider && prior.Kind == KindSessionStart &&
					prior.SessionID == ev.SessionID && prior.PiSessionEpoch == ev.PiSessionEpoch
			}
			if !started {
				t.Fatalf("child posted before its parent visit: %+v", ev)
			}
		}
		if ev.Provider == ProviderPi {
			pi = append(pi, row)
		} else {
			omp = append(omp, row)
		}
	}
	wantPi := []child{
		{"pi_source", "parked", "working", 1},
		{"pi_source", "parked", "working", 3},
		{"pi_source", "parked", "done", 3},
	}
	wantOMP := []child{
		{"omp_source", "job", "working", 1},
		{"omp_source", "woken", "working", 1},
		{"omp_source", "ended", "working", 1},
		{"omp_resume", "job", "working", 2},
		{"omp_resume", "woken", "working", 2},
		{"omp_resume", "ended", "working", 2},
		{"omp_fork", "ended", "done", 3},
		{"omp_fork", "job", "working", 3},
		{"omp_fork", "woken", "working", 3},
		{"omp_fork", "fresh", "working", 4},
	}
	if !reflect.DeepEqual(pi, wantPi) || !reflect.DeepEqual(omp, wantOMP) {
		t.Fatalf("resume child events:\nPi  got %v\n    want %v\nOMP got %v\n    want %v", pi, wantPi, omp, wantOMP)
	}
}
