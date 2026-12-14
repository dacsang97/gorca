package orcadserver

import (
	"testing"
	"time"
)

func TestInputGateHoldsForDraftsUntilSubmitted(t *testing.T) {
	g := newInputGate()
	if g.hold("term_a") != 0 {
		t.Fatal("an untouched terminal holds nothing")
	}
	g.observe("term_a", []byte("fix th"))
	if g.hold("term_a") <= humanQuiet {
		t.Fatal("an unsent draft holds deliveries past the quiet pause")
	}
	g.observe("term_a", []byte("\x7f\x7f\x7f\x7f\x7f\x7f"))
	if h := g.hold("term_a"); h == 0 || h > humanQuiet {
		t.Fatalf("an erased draft holds only the quiet pause, got %v", h)
	}
	g.observe("term_a", []byte("go\r"))
	g.observe("term_a", []byte("\x1b[A\x1bOB")) // arrows type no text
	g.terms["term_a"].lastHuman = time.Now().Add(-humanQuiet)
	if g.hold("term_a") != 0 {
		t.Fatal("a submitted line and arrow keys leave no draft")
	}
	g.observe("term_a", []byte("é"))
	if g.terms["term_a"].draft != 1 {
		t.Fatalf("a multi-byte character is one draft character, got %d", g.terms["term_a"].draft)
	}
}

func TestCanTakeMailOnlyAtRestAndOffPrompts(t *testing.T) {
	s := &runtimeServer{inputGate: newInputGate()}
	at := func(state string) terminalView { return terminalView{agent: &detectedTerminalAgent{State: state}} }
	cases := []struct {
		name      string
		view      terminalView
		alive     bool
		interrupt bool
		want      bool
	}{
		{"idle agent", at("idle"), true, false, true},
		{"finished turn", at("done"), true, false, true},
		{"mid-turn waits", at("working"), true, false, false},
		{"mid-turn interrupt", at("working"), true, true, true},
		{"permission prompt", at("blocked"), true, true, false},
		{"bare shell", terminalView{}, true, false, false},
		{"gone", at("idle"), false, false, false},
	}
	for _, c := range cases {
		if got := s.canTakeMail("term_a", c.view, c.alive, c.interrupt); got != c.want {
			t.Errorf("%s: canTakeMail = %v, want %v", c.name, got, c.want)
		}
	}
	s.inputGate.observe("term_a", []byte("half a thought"))
	if s.canTakeMail("term_a", at("idle"), true, true) {
		t.Error("a person's draft holds even interrupting mail")
	}
}

func TestSuperviseWorkersEscalatesStopsOnce(t *testing.T) {
	h := newOrchestrationHub(t.TempDir())
	h.state.Workers = []*orchWorker{
		{DispatchID: "dsp_gone", Status: "running", TerminalHandle: "term_gone", CoordinatorTerminal: "term_coord"},
		{DispatchID: "dsp_shell", Status: "running", TerminalHandle: "term_shell", CoordinatorTerminal: "term_coord", SeenAgent: true},
		{DispatchID: "dsp_prompt", Status: "running", TerminalHandle: "term_prompt", CoordinatorTerminal: "term_coord"},
		{DispatchID: "dsp_start", Status: "running", TerminalHandle: "term_start"},
	}
	s := &runtimeServer{orchestration: h}
	views := map[string]terminalView{
		"term_shell":  {},
		"term_prompt": {agent: &detectedTerminalAgent{State: "blocked"}},
		"term_start":  {}, // agent not up yet: not an exit
	}
	for range agentGoneAfter {
		s.superviseWorkers(views)
	}
	reasons := map[string]string{}
	for _, m := range h.state.Messages {
		if m.Type != "escalation" || m.To != "term_coord" {
			t.Fatalf("escalation misrouted: %+v", m)
		}
		if _, dup := reasons[m.DispatchID]; dup {
			t.Fatalf("escalated twice: %+v", m)
		}
		reasons[m.DispatchID] = m.StopReason
	}
	want := map[string]string{"dsp_gone": "exited", "dsp_shell": "exited", "dsp_prompt": "blocked"}
	if len(reasons) != len(want) {
		t.Fatalf("escalations = %v, want %v", reasons, want)
	}
	for d, r := range want {
		if reasons[d] != r {
			t.Fatalf("escalations = %v, want %v", reasons, want)
		}
	}
	if w := h.workerLocked("dsp_gone"); w.Status != "exited" {
		t.Fatalf("closed terminal leaves worker %q", w.Status)
	}
	if w := h.workerLocked("dsp_prompt"); w.Status != "running" || !w.Blocked {
		t.Fatalf("a prompt keeps the worker running: %+v", w)
	}

	// Answering the prompt re-arms it; a late worker_done still settles.
	views["term_prompt"] = terminalView{agent: &detectedTerminalAgent{State: "working"}}
	s.superviseWorkers(views)
	if h.workerLocked("dsp_prompt").Blocked {
		t.Fatal("the prompt was answered")
	}
	h.state.Tasks = []*orchTask{{ID: "task_shell", Status: "in_progress"}}
	h.workerLocked("dsp_shell").TaskID = "task_shell"
	if _, _, rpcErr := h.recordMessageLocked("orchestration.send", orchSendParams{Type: "worker_done", Body: "ok", DispatchID: "dsp_shell", CallerTerminal: "term_shell"}, 9, nil); rpcErr != nil {
		t.Fatalf("late worker_done: %v", rpcErr)
	}
}

func TestPendingMailSkipsToldReadAndStale(t *testing.T) {
	h := newOrchestrationHub(t.TempDir())
	now := time.Now()
	h.state.Messages = []*orchMessage{
		{ID: "m1", To: "term_a", CreatedAt: now.UnixMilli()},
		{ID: "m2", To: "term_a", Woken: true, CreatedAt: now.UnixMilli()},
		{ID: "m3", To: "term_a", Read: true, CreatedAt: now.UnixMilli()},
		{ID: "m4", To: "term_a", CreatedAt: now.Add(-2 * pendingMailTTL).UnixMilli()},
		{ID: "m5", To: coordinatorMailbox, CreatedAt: now.UnixMilli()},
	}
	got := h.pendingMailLocked(now)
	if len(got) != 1 || len(got["term_a"]) != 1 || got["term_a"][0].ID != "m1" {
		t.Fatalf("pending = %v", got)
	}
}
