package orcadserver

import (
	"context"
	"encoding/json"
	"net"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

// twoMachines is a home Orca with bots Alpha and Beta, paired to a server that has a project and
// bots of its own. The home listens to the server as it does when it runs.
type twoMachines struct {
	home, far *mailEnv
	worktree  orcarpc.WorktreeInfo
	repo      orcarpc.RepoInfo
	server    orcarpc.SavedRemoteSummary
	http      *httptest.Server
}

func newTwoMachines(t *testing.T) *twoMachines {
	t.Helper()
	home, far := newMailEnv(t), newMailEnv(t)
	home.srv.id, far.srv.id = "rt_home", "rt_far"
	m := &twoMachines{home: home, far: far}
	repoDir := filepath.Join(t.TempDir(), "project")
	initTestGitRepo(t, repoDir)
	m.repo, m.worktree = addRepoToServer(t, far.srv, repoDir)
	m.http, m.server = pairWithServer(t, home.srv, far.srv, false)
	ctx, cancel := context.WithCancel(context.Background())
	home.srv.remoteOrchestration().start(ctx)
	t.Cleanup(func() {
		cancel()
		home.settle()
		far.settle()
	})
	return m
}

// pairWithServer serves far over a real paired connection and saves its access link on home.
// An older server answers every orchestration call without doing anything.
func pairWithServer(t *testing.T, home, far *runtimeServer, older bool) (*httptest.Server, orcarpc.SavedRemoteSummary) {
	t.Helper()
	var err error
	if far.identity, err = paired.LoadOrCreateHostIdentity(far.root); err != nil {
		t.Fatal(err)
	}
	if far.registry, err = paired.LoadDeviceRegistry(far.root); err != nil {
		t.Fatal(err)
	}
	if far.sourceGuard, err = paired.LoadSourceAdmissionGuard(far.root, true, false, ""); err != nil {
		t.Fatal(err)
	}
	far.mux = &multiplex{server: far, streams: map[*paired.Connection]map[uint32]*terminalStream{}, appliedSeq: map[string]uint64{}}
	opts := paired.ServerOptions{KeyFunc: far.currentE2EEKey, Registry: far.registry, SourceGuard: far.sourceGuard, Dispatch: far.mux.dispatch}
	if older {
		opts.Dispatch = func(ctx context.Context, c *paired.Connection, msg paired.Message) error {
			var req struct{ ID, Method string }
			if json.Unmarshal(msg.Payload, &req) != nil || !strings.HasPrefix(req.Method, "orchestration.") {
				return far.mux.dispatch(ctx, c, msg)
			}
			return c.SendText(ctx, mustJSON(map[string]any{"id": req.ID, "ok": true, "result": map[string]any{"ok": true}, "_meta": map[string]any{"runtimeId": far.id}}))
		}
	}
	srv := httptest.NewUnstartedServer(paired.NewWithRegistry(opts))
	srv.Listener = &cuttableListener{Listener: srv.Listener}
	srv.Start()
	t.Cleanup(srv.Close)
	url := "ws" + strings.TrimPrefix(srv.URL, "http")
	offer, err := far.registry.CreateOffer(paired.CreateOfferRequest{Scope: "runtime", Reach: "network", GrantDesktopControl: true}, url, far.identity.PublicKeyB64, &far.identity.Descriptor)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := orcarpc.AddRemoteAccessLink(t.Context(), home.root, offer.PairingURL, orcarpc.ConnectOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return srv, saved
}

// cuttableListener drops open connections, WebSockets included, as a network does.
type cuttableListener struct {
	net.Listener
	mu    sync.Mutex
	conns []net.Conn
}

func (l *cuttableListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err == nil {
		l.mu.Lock()
		l.conns = append(l.conns, c)
		l.mu.Unlock()
	}
	return c, err
}

func (m *twoMachines) cut() {
	l := m.http.Listener.(*cuttableListener)
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, c := range l.conns {
		_ = c.Close()
	}
	l.conns = nil
}

// duringStart runs do while the server is starting a worker, once.
func (m *twoMachines) duringStart(do func()) {
	next := m.far.m.relaySendForTest
	var once sync.Once
	m.far.m.relaySendForTest = func(ctx context.Context, sid, agent, a, cwd, b, c, d, perm string, e []string, f, g, text string, h []string) error {
		once.Do(do)
		return next(ctx, sid, agent, a, cwd, b, c, d, perm, e, f, g, text, h)
	}
}

func (e *mailEnv) orchestrate(t *testing.T, method string, params map[string]any) (map[string]any, *orcarpc.RPCError) {
	t.Helper()
	out, rpcErr, handled := e.srv.dispatchOrchestration(t.Context(), nil, localRequest("orchestration."+method, params))
	if !handled {
		t.Fatalf("%s was not handled", method)
	}
	if rpcErr != nil {
		return nil, rpcErr
	}
	var m map[string]any
	if err := json.Unmarshal(mustJSON(out), &m); err != nil {
		t.Fatal(err)
	}
	return m, nil
}

func (e *mailEnv) mustOrchestrate(t *testing.T, method string, params map[string]any) map[string]any {
	t.Helper()
	out, rpcErr := e.orchestrate(t, method, params)
	if rpcErr != nil {
		t.Fatalf("%s: %s: %s", method, rpcErr.Code, rpcErr.Message)
	}
	return out
}

func (e *mailEnv) worker(id string) orchWorker {
	h := e.srv.orchestration
	h.mu.Lock()
	defer h.mu.Unlock()
	if w := h.workerLocked(id); w != nil {
		return w.clone()
	}
	return orchWorker{}
}

func (e *mailEnv) onlyWorker(t *testing.T) orchWorker {
	t.Helper()
	h := e.srv.orchestration
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.state.Workers) != 1 {
		t.Fatalf("%d workers, want 1", len(h.state.Workers))
	}
	return h.state.Workers[0].clone()
}

func (e *mailEnv) task(id string) orchTask {
	h := e.srv.orchestration
	h.mu.Lock()
	defer h.mu.Unlock()
	if t := h.taskLocked(id); t != nil {
		return *t
	}
	return orchTask{}
}

func (m *twoMachines) start(t *testing.T) (receipt map[string]any, dispatchID string) {
	t.Helper()
	receipt = m.home.mustOrchestrate(t, "workerStart", map[string]any{
		"callerToolToken": "tt_alpha", "on": m.server.Name, "worktree": "id:" + m.worktree.ID, "agent": "claude",
		"spec": "Fix the installer on Windows", "taskTitle": "Fix the installer",
	})
	return receipt, receipt["dispatchId"].(string)
}

// workerToken is the token the worker's own commands carry on its machine.
func (m *twoMachines) workerToken(w orchWorker) string {
	return m.far.session(w.WorkerSessionID).ToolToken
}

func TestABotManagesAWorkerOnAPairedServer(t *testing.T) {
	m := newTwoMachines(t)
	receipt, id := m.start(t)
	if receipt["status"] != "running" || receipt["warning"] != nil {
		t.Fatalf("receipt: %v", receipt)
	}
	far := m.far.onlyWorker(t)
	turns := m.far.sendsTo(far.WorkerSessionID)
	if far.WorktreeID != m.worktree.ID || len(turns) != 1 || !strings.Contains(turns[0].text, "Fix the installer on Windows") {
		t.Fatalf("the server's worker: %+v, turns %v", far, turns)
	}
	if home := m.home.onlyWorker(t); home.Remote == nil || home.Remote.DispatchID != far.DispatchID || home.TaskID != far.TaskID || home.WorkerSessionID != "" {
		t.Fatalf("the home's record: %+v", home)
	}
	work, err := m.home.srv.openBotWork(t.Context(), m.home.alpha, "")
	if err != nil || len(work) != 1 || work[0].DispatchID != id {
		t.Fatalf("Alpha's work: %v %v", work, err)
	}
	if note := m.home.srv.botWorkNote(t.Context(), m.home.alphaHome); !strings.Contains(note, "on server") {
		t.Fatalf("the bot is not told where its worker is: %q", note)
	}

	// The worker asks; the question wakes the bot, and the bot's answer wakes the worker.
	m.far.mustOrchestrate(t, "ask", map[string]any{"callerToolToken": m.workerToken(far), "question": "MSI or EXE?"})
	waitFor(t, "the question to reach Alpha", func() bool { return len(m.home.sendsTo(m.home.alphaHome)) == 1 })
	asked := m.home.sendsTo(m.home.alphaHome)[0].text
	if !strings.Contains(asked, "MSI or EXE?") || !strings.Contains(asked, "dispatch:"+id) {
		t.Fatalf("Alpha's turn:\n%s", asked)
	}
	var question string
	h := m.home.srv.orchestration
	h.mu.Lock()
	for _, msg := range h.state.Messages {
		if msg.Type == "question" {
			question = msg.ID
		}
	}
	h.mu.Unlock()
	m.far.claude(far.WorkerSessionID, claudeInit, claudeResult("Waiting.", "w1"))
	if out := m.home.mustOrchestrate(t, "reply", map[string]any{"callerToolToken": "tt_alpha", "id": question, "body": "EXE."}); out["delivery"] != "woke" {
		t.Fatalf("reply: %v", out)
	}
	if turns := m.far.sendsTo(far.WorkerSessionID); len(turns) != 2 || !strings.Contains(turns[1].text, "EXE.") {
		t.Fatalf("the worker's turns: %v", turns)
	}

	// It finishes: the Task closes here and the bot hears of it.
	m.home.claude(m.home.alphaHome, claudeInit, claudeResult("Answered.", "a1"))
	m.far.mustOrchestrate(t, "send", map[string]any{
		"callerToolToken": m.workerToken(m.far.onlyWorker(t)), "type": "worker_done", "dispatchId": far.DispatchID,
		"subject": "Installer fixed", "body": "The EXE installs.",
	})
	waitFor(t, "the report to reach Alpha", func() bool { return len(m.home.sendsTo(m.home.alphaHome)) == 2 })
	if got := m.home.sendsTo(m.home.alphaHome)[1].text; !strings.Contains(got, "The EXE installs.") {
		t.Fatalf("the report:\n%s", got)
	}
	if w := m.home.worker(id); w.Status != "done" || w.Outcome != "succeeded" {
		t.Fatalf("the worker here after its report: %+v", w)
	}
	if task := m.home.task(far.TaskID); task.Status != "completed" || task.Result != "The EXE installs." {
		t.Fatalf("the Task here: %+v", task)
	}
	waitFor(t, "the server's queue to be acknowledged", func() bool {
		h := m.far.srv.orchestration
		h.mu.Lock()
		defer h.mu.Unlock()
		return len(h.state.Federation.Queue) == 0
	})

	// Follow-up work goes to the same worker and reopens it here too.
	m.far.claude(far.WorkerSessionID, claudeResult("Done.", "w2"))
	m.home.mustOrchestrate(t, "send", map[string]any{"callerToolToken": "tt_alpha", "to": "dispatch:" + id, "type": "handoff", "body": "Sign it too."})
	waitFor(t, "the worker to run again here", func() bool { return m.home.worker(id).Status == "running" })

	m.home.mustOrchestrate(t, "workerStop", map[string]any{"dispatch": id})
	if w := m.far.onlyWorker(t); w.Status != "stopped" {
		t.Fatalf("the server's worker after a stop: %s", w.Status)
	}
	if w := m.home.worker(id); w.Status != "stopped" || w.Remote.StopRequest != "" {
		t.Fatalf("the record after a stop: %+v", w)
	}
}

func TestAStartOnAServerIsRefusedBeforeItDoesAnything(t *testing.T) {
	m := newTwoMachines(t)
	base := map[string]any{"callerToolToken": "tt_alpha", "on": m.server.Name, "worktree": "id:" + m.worktree.ID, "agent": "claude", "spec": "x"}
	for name, tc := range map[string]struct {
		change map[string]any
		code   string
	}{
		"an item":               {map[string]any{"item": "1"}, "invalid_argument"},
		"no workspace":          {map[string]any{"worktree": ""}, "invalid_argument"},
		"this workspace":        {map[string]any{"worktree": "current"}, "invalid_argument"},
		"a child, no project":   {map[string]any{"worktree": "new-child"}, "invalid_argument"},
		"an unknown server":     {map[string]any{"on": "nowhere"}, "not_found"},
		"an unknown task":       {map[string]any{"task": "task_missing"}, "not_found"},
		"a Task id of a peer's": {map[string]any{"on": "", "adoptTaskId": "task_x"}, "invalid_argument"},
	} {
		params := map[string]any{}
		for k, v := range base {
			params[k] = v
		}
		for k, v := range tc.change {
			params[k] = v
		}
		if _, rpcErr := m.home.orchestrate(t, "workerStart", params); rpcErr == nil || rpcErr.Code != tc.code {
			t.Errorf("%s: %+v, want %s", name, rpcErr, tc.code)
		}
	}
	for _, e := range []*mailEnv{m.home, m.far} {
		h := e.srv.orchestration
		h.mu.Lock()
		if len(h.state.Workers) != 0 || len(h.state.Tasks) != 0 {
			t.Errorf("a refused start left %d workers and %d Tasks", len(h.state.Workers), len(h.state.Tasks))
		}
		h.mu.Unlock()
	}
	// One the server itself refuses is failed here, and leaves no open work.
	base["worktree"] = "id:missing"
	if _, rpcErr := m.home.orchestrate(t, "workerStart", base); rpcErr == nil {
		t.Fatal("a start in an unknown workspace was accepted")
	}
	if w := m.home.onlyWorker(t); w.Status != "failed" || w.Remote.Start != nil || m.home.task(w.TaskID).Status != "failed" {
		t.Fatalf("the refused start's record: %+v", w)
	}
	if work, _ := m.home.srv.openBotWork(t.Context(), m.home.alpha, ""); len(work) != 0 {
		t.Fatalf("open work: %v", work)
	}
}

func TestAStartWhoseAnswerWasLostIsNotRunTwice(t *testing.T) {
	m := newTwoMachines(t)
	_, id := m.start(t)
	h := m.home.srv.orchestration
	h.mu.Lock()
	w := h.workerLocked(id)
	link := *h.linkLocked(w.Remote.ConversationID)
	params := map[string]any{"spec": w.Prompt, "adoptTaskId": w.TaskID, "worktree": "id:" + m.worktree.ID, "agent": "claude", "chatLineage": true}
	// As after a crash between the server's answer and this Orca storing it.
	farID := w.Remote.DispatchID
	w.Status, w.Remote.DispatchID, w.Remote.Start = "starting", "", mustJSON(params)
	h.mu.Unlock()
	m.home.srv.remoteOrchestration().kick()
	waitFor(t, "the start to be settled", func() bool { return m.home.worker(id).Remote.DispatchID == farID })
	if got := m.home.worker(id); got.Status != "running" || got.Remote.Start != nil {
		t.Fatalf("the settled start: %+v", got)
	}
	m.far.onlyWorker(t)

	// Another pairing cannot use the conversation, and no phone may coordinate here.
	other := &paired.Principal{Scope: "runtime", DeviceID: "someone-else"}
	req := localRequest("orchestration.workerList", nil)
	req.OrchestrationEnvelope = link.envelope("x", "")
	if _, rpcErr, _ := m.far.srv.dispatchOrchestration(t.Context(), other, req); rpcErr == nil || rpcErr.Code != "request_mismatch" {
		t.Fatalf("another pairing: %+v", rpcErr)
	}
	if _, rpcErr, _ := m.far.srv.dispatchOrchestration(t.Context(), &paired.Principal{Scope: "mobile", DeviceID: "phone"}, req); rpcErr == nil || rpcErr.Code != "mail_requires_server_pairing" {
		t.Fatalf("a phone: %+v", rpcErr)
	}
	pull := localRequest("orchestration.peerMailPull", map[string]any{"waitMs": 0})
	out, rpcErr, _ := m.far.srv.dispatchOrchestration(t.Context(), other, pull)
	if rpcErr != nil || len(out.(map[string]any)["items"].([]*peerQueueItem)) != 0 {
		t.Fatalf("another pairing read the queue: %v %+v", out, rpcErr)
	}
}

func TestMailToABotOnAPairedServerBringsItsAnswerBack(t *testing.T) {
	m := newTwoMachines(t)
	out := m.home.mustOrchestrate(t, "send", map[string]any{
		"callerToolToken": "tt_alpha", "on": m.server.Name, "to": "bot:Beta", "type": "question", "subject": "Build?", "body": "Is the Windows build green?",
	})
	if out["delivery"] != "sent" {
		t.Fatalf("receipt: %v", out)
	}
	turns := m.far.sendsTo(m.far.betaHome)
	if len(turns) != 1 || !strings.Contains(turns[0].text, "Is the Windows build green?") {
		t.Fatalf("Beta's turns: %v", turns)
	}
	m.far.claude(m.far.betaHome, claudeInit, claudeResult("Yes, since noon.", "b1"))
	waitFor(t, "the answer to reach Alpha", func() bool { return len(m.home.sendsTo(m.home.alphaHome)) == 1 })
	if got := m.home.sendsTo(m.home.alphaHome)[0].text; !strings.Contains(got, "Yes, since noon.") {
		t.Fatalf("Alpha's turn:\n%s", got)
	}
	if turns := m.home.sendsTo(m.home.betaHome); len(turns) != 0 {
		t.Fatalf("this computer's own Beta was told: %v", turns)
	}

	for to, code := range map[string]string{"dispatch:x": "invalid_argument", "bot:Nobody": "", "term_dead": "not_found"} {
		_, rpcErr := m.home.orchestrate(t, "send", map[string]any{"callerToolToken": "tt_alpha", "on": m.server.Name, "to": to, "body": "x"})
		if rpcErr == nil || code != "" && rpcErr.Code != code {
			t.Errorf("mail to %s: %+v", to, rpcErr)
		}
	}
}

func TestAWorkerIsClosedWhenItsServerIsRemoved(t *testing.T) {
	m := newTwoMachines(t)
	_, id := m.start(t)
	m.http.Close()
	m.cut()
	out := m.home.mustOrchestrate(t, "workerStop", map[string]any{"dispatch": id})
	if out["state"] != "stop_requested" || m.home.worker(id).Remote.StopRequest == "" {
		t.Fatalf("a stop the server did not confirm: %v", out)
	}
	h := m.home.srv.orchestration
	h.mu.Lock()
	h.workerLocked(id).Status = "running"
	h.mu.Unlock()
	if err := orcarpc.RemoveSavedRemote(m.home.srv.root, m.server.ID); err != nil {
		t.Fatal(err)
	}
	// The list of paired servers is read every few seconds; read it now.
	r := m.home.srv.remoteOrchestration()
	r.mu.Lock()
	r.catalog = time.Time{}
	r.mu.Unlock()
	waitFor(t, "the worker to be closed", func() bool { return m.home.worker(id).Status == "failed" })
	waitFor(t, "Alpha to hear why", func() bool {
		turns := m.home.sendsTo(m.home.alphaHome)
		return len(turns) > 0 && strings.Contains(turns[len(turns)-1].text, "was removed from this Orca's paired servers")
	})
	if _, rpcErr := m.home.orchestrate(t, "send", map[string]any{"callerToolToken": "tt_alpha", "to": "dispatch:" + id, "body": "x"}); rpcErr == nil {
		t.Fatal("mail to a worker on a removed server was accepted")
	}
}

func TestResettingAnOrcaStopsItsWorkersOnServers(t *testing.T) {
	m := newTwoMachines(t)
	m.start(t)
	m.home.mustOrchestrate(t, "reset", map[string]any{})
	waitFor(t, "the server's worker to stop", func() bool { return m.far.onlyWorker(t).Status == "stopped" })
}

func TestAnOlderServerTakesNoWork(t *testing.T) {
	home, far := newMailEnv(t), newMailEnv(t)
	home.srv.id, far.srv.id = "rt_home", "rt_far"
	_, saved := pairWithServer(t, home.srv, far.srv, true)
	t.Cleanup(home.srv.remoteOrchestration().closeAll)
	_, rpcErr := home.orchestrate(t, "workerStart", map[string]any{"on": saved.Name, "worktree": "id:x", "agent": "claude", "spec": "x"})
	if rpcErr == nil || rpcErr.Code != "server_mail_unsupported" {
		t.Fatalf("a start on an older server: %+v", rpcErr)
	}
}

func TestAConnectionLostDuringAStartNeitherFailsNorRepeatsIt(t *testing.T) {
	m := newTwoMachines(t)
	m.duringStart(m.cut)
	receipt, id := m.start(t)
	if receipt["status"] == "failed" {
		t.Fatalf("a lost connection was taken for a refusal: %v", receipt)
	}
	waitFor(t, "the start to be settled", func() bool { return m.home.worker(id).Remote.DispatchID != "" })
	if w, far := m.home.worker(id), m.far.onlyWorker(t); w.Status != "running" || w.Remote.DispatchID != far.DispatchID || m.home.task(w.TaskID).Status != "in_progress" {
		t.Fatalf("the settled start: %+v, the server's: %+v", w, far)
	}
}

func TestAStopTheServerIsTooBusyForStaysOwed(t *testing.T) {
	m := newTwoMachines(t)
	_, id := m.start(t)
	m.far.srv.updateAdmission.Lock()
	out, rpcErr := m.home.orchestrate(t, "workerStop", map[string]any{"dispatch": id})
	m.far.srv.updateAdmission.Unlock()
	if rpcErr != nil || out["state"] != "stop_requested" {
		t.Fatalf("a stop while the server updates: %v %+v", out, rpcErr)
	}
	waitFor(t, "the server's worker to stop", func() bool { return m.far.onlyWorker(t).Status == "stopped" })
}

func TestAResetDuringAStartLeavesNoWorkerBehind(t *testing.T) {
	m := newTwoMachines(t)
	entered, release := make(chan struct{}), make(chan struct{})
	m.duringStart(func() { close(entered); <-release })
	done := make(chan *orcarpc.RPCError, 1)
	go func() {
		_, rpcErr, _ := m.home.srv.dispatchOrchestration(context.Background(), nil, localRequest("orchestration.workerStart", map[string]any{
			"callerToolToken": "tt_alpha", "on": m.server.Name, "worktree": "id:" + m.worktree.ID, "agent": "claude", "spec": "x",
		}))
		done <- rpcErr
	}()
	select {
	case <-entered:
	case rpcErr := <-done:
		t.Fatalf("the start ended before the server began it: %+v", rpcErr)
	}
	letGo := sync.OnceFunc(func() { close(release) })
	defer letGo()
	m.home.mustOrchestrate(t, "reset", map[string]any{})
	waitFor(t, "the server to close the Run", func() bool {
		h := m.far.srv.orchestration
		h.mu.Lock()
		defer h.mu.Unlock()
		return len(h.state.Federation.PeerRuns) == 1 && h.state.Federation.PeerRuns[0].Closed
	})
	letGo()
	<-done
	waitFor(t, "the late worker to stop", func() bool { return m.far.onlyWorker(t).Status == "stopped" })
}

func TestRefusedMailIsReportedOnce(t *testing.T) {
	m := newTwoMachines(t)
	if _, rpcErr := m.home.orchestrate(t, "send", map[string]any{"callerToolToken": "tt_alpha", "on": m.server.Name, "to": "bot:Nobody", "body": "x"}); rpcErr == nil {
		t.Fatal("mail to an unknown bot was accepted")
	}
	h := m.home.srv.orchestration
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.state.Messages) != 0 || len(h.state.Federation.Mail) != 0 {
		t.Fatalf("a refused message left %d messages and %d conversations", len(h.state.Messages), len(h.state.Federation.Mail))
	}
}

func TestARetryStaysInItsTasksRun(t *testing.T) {
	m := newTwoMachines(t)
	_, id := m.start(t)
	m.home.mustOrchestrate(t, "workerStop", map[string]any{"dispatch": id})
	m.home.mustOrchestrate(t, "runCreate", map[string]any{"title": "Another"})
	out := m.home.mustOrchestrate(t, "workerStart", map[string]any{"callerToolToken": "tt_alpha", "retryOf": id})
	first, second := m.home.worker(id), m.home.worker(out["dispatchId"].(string))
	if second.Status != "running" || second.TaskID != first.TaskID || second.RunID != first.RunID || second.Remote.WorktreeID != m.worktree.ID {
		t.Fatalf("the retry: %+v", second)
	}
}

func TestAPeerAddressTakesMailOnlyFromItsOwnAgent(t *testing.T) {
	m := newTwoMachines(t)
	m.start(t)
	far := m.far.onlyWorker(t)
	// The server's bot Alpha did not start this worker and is no party to its Run.
	if _, rpcErr := m.far.orchestrate(t, "send", map[string]any{"callerToolToken": "tt_alpha", "to": far.CoordinatorTerminal, "dispatchId": far.DispatchID, "body": "x"}); rpcErr == nil || rpcErr.Code != "forbidden" {
		t.Fatalf("another agent's mail to the coordinator: %+v", rpcErr)
	}
	m.far.mustOrchestrate(t, "send", map[string]any{"callerToolToken": m.workerToken(far), "to": far.CoordinatorTerminal, "body": "Halfway."})
}

func TestPeerStateFitsOrcasLimits(t *testing.T) {
	run := &peerRun{HomeRunID: "run_a", RunID: "run_b"}
	task := &orchTask{Notes: []string{strings.Repeat("😀", 400)}}
	state := workerStateWire(run, &orchWorker{DispatchID: "dsp_x", TaskID: "task_x", Status: "running"}, task)
	if got := state.Progress.Note; got != strings.Repeat("😀", 250) {
		t.Fatalf("a note of %d characters", len([]rune(got)))
	}
}

func TestAFollowUpAsANewDispatchKeepsItsRecord(t *testing.T) {
	h := newOrchestrationHub(t.TempDir())
	s := &runtimeServer{orchestration: h}
	l := &remoteLink{ConversationID: "peerconv_000000000001", ServerID: "env"}
	w := &orchWorker{DispatchID: "dsp_home", TaskID: "task_1", Status: "done", Outcome: "succeeded", Remote: &remoteWorker{ConversationID: l.ConversationID, DispatchID: "ctx_first"}}
	h.state.Workers = []*orchWorker{w}
	h.state.Tasks = []*orchTask{{ID: "task_1", Status: "completed", AssigneeID: "dsp_home"}}
	earlier := "ctx_first"
	take := func(id, status string) {
		payload := mustJSON(wireWorkerState{V: 1, Dispatch: wireDispatchState{ID: id, TaskID: "task_2", Status: status, FollowUpOf: &earlier}})
		h.importWorkerStateLocked(s.remoteOrchestration(), l, peerQueueItem{Payload: string(payload)})
	}
	take("ctx_second", "dispatched")
	if w.Status != "running" || w.Remote.DispatchID != "ctx_second" {
		t.Fatalf("after a follow-up began: %+v %+v", w, w.Remote)
	}
	take("ctx_second", "completed")
	if w.Status != "done" || h.state.Tasks[0].Status != "completed" {
		t.Fatalf("after it ended: %+v", w)
	}
}
