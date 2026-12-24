package orcadserver

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/agentwire"
)

// withTestedOmp makes omp installed and of a version that has passed the live test, for a test.
func withTestedOmp(t *testing.T, version string) {
	t.Helper()
	fakeAgentBinary(t, "omp")
	old, oldPlatforms := lookOmpVersionOf, lookOmpTestedPlatforms
	lookOmpVersionOf = func(string) string { return version }
	lookOmpTestedPlatforms = []string{runtime.GOOS} // the live test's own platform is its business
	t.Cleanup(func() { lookOmpVersionOf, lookOmpTestedPlatforms = old, oldPlatforms })
}

func TestEveryBotAgentDeclaresItsLookAround(t *testing.T) {
	for _, agent := range botAgents {
		la, ok := lookAgents[agent]
		if !ok {
			t.Errorf("%s has no entry in lookAgents: declare its read-only launch, or why it has none", agent)
			continue
		}
		switch {
		case la.launch != nil && la.decide == nil:
			t.Errorf("%s launches a look but declares no way to decide its approvals", agent)
		case la.launch == nil && strings.TrimSpace(la.why) == "":
			t.Errorf("%s cannot look and says no reason", agent)
		case la.launch != nil && la.why != "":
			t.Errorf("%s both looks and says why it cannot", agent)
		}
	}
	for agent := range lookAgents {
		if !isBotAgent(agent) {
			t.Errorf("lookAgents names %q, which is not a bot agent", agent)
		}
	}
	if why := (*agentSessionManager)(nil).lookAgentWhy("codex"); !strings.Contains(why, "MCP") {
		t.Errorf("codex's reason: %q", why)
	}
}

func TestLookAroundForAnUnsupportedAgentSaysWhyEverywhere(t *testing.T) {
	e := newMailEnv(t)
	ctx := context.Background()
	withTestedOmp(t, "19.8.12")
	e.mustCall(t, "bots.update", map[string]any{"botId": e.beta, "updates": map[string]any{"agent": "codex"}})
	why := lookAgents["codex"].why

	// Set, and update, refuse to turn it on, and say why.
	if _, err := e.call(t, "bots.lookAround.set", map[string]any{"botId": e.beta, "on": true}); err == nil || err.Code != "invalid_argument" || err.Message != why {
		t.Fatalf("set on for codex: %+v", err)
	}
	if _, err := e.call(t, "bots.update", map[string]any{"botId": e.beta, "updates": map[string]any{"lookAround": map[string]any{"on": true}}}); err == nil || err.Code != "invalid_argument" || err.Message != why {
		t.Fatalf("update on for codex: %+v", err)
	}
	// Turning it off is always allowed.
	e.mustCall(t, "bots.lookAround.set", map[string]any{"botId": e.beta, "off": true})
	// Look now: refused with the reason (it is off, so first: off; saved on, so unsupported).
	if out := e.mustCall(t, "bots.lookAround.lookNow", map[string]any{"botId": e.beta}); out["refused"] != "off" {
		t.Fatalf("look now, off: %+v", out)
	}
	// A record saved as on for codex (made elsewhere) with the owner's mark: the tick records the
	// reason once, and look now names it.
	if err := e.srv.mutateBotDomainsLocked(ctx, func(d *botDomains) error {
		i, cur := findBot(d.Bots, e.beta)
		next := cloneBot(cur)
		next["lookAround"] = map[string]any{"on": true, "every": "mornings", "weekdaysOnly": false}
		d.Bots[i] = next
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := e.srv.lookConsentGrant(e.beta); err != nil {
		t.Fatal(err)
	}
	out := e.mustCall(t, "bots.lookAround.lookNow", map[string]any{"botId": e.beta})
	if out["refused"] != "unsupported" || out["reason"] != why {
		t.Fatalf("look now for codex: %+v", out)
	}
	e.srv.tickLookArounds(ctx, time.Now())
	if st := e.srv.lookStateOf(ctx, e.beta); st.Notice.String != why || st.Error.Valid || st.RunningSession.Valid {
		t.Fatalf("tick for codex: %+v", st)
	}
	if err := e.srv.editLookState(ctx, e.beta, `notice = NULL`); err != nil {
		t.Fatal(err)
	}
	e.srv.tickLookArounds(ctx, time.Now())
	if st := e.srv.lookStateOf(ctx, e.beta); st.Notice.String != why {
		t.Fatalf("tick did not record the reason again: %+v", st)
	}
	// Activity and the list say the same.
	act := e.mustCall(t, "bots.activity", map[string]any{"botId": e.beta})["lookAround"].(map[string]any)
	if act["supported"] != false || act["why"] != why {
		t.Fatalf("activity: %+v", act)
	}
	for _, b := range e.mustCall(t, "bots.list", map[string]any{})["bots"].([]any) {
		if b.(map[string]any)["id"] == e.beta {
			if b.(map[string]any)["lookAroundSupported"] != false || b.(map[string]any)["lookAroundWhy"] != why {
				t.Fatalf("list: %+v", b)
			}
		}
	}
	// A spawn of a look on codex stops with the reason too.
	m := e.m
	if _, err := m.lookAroundLaunch("codex", "/bin/codex", agentwire.Options{}, t.TempDir()); err == nil || !strings.Contains(err.Error(), why) {
		t.Fatalf("codex launch: %v", err)
	}
}

func TestSwitchingToAnUnsupportedAgentTurnsLookAroundOff(t *testing.T) {
	e := newMailEnv(t)
	ctx := context.Background()
	e.mustCall(t, "bots.update", map[string]any{"botId": e.alpha, "updates": map[string]any{"lookAround": map[string]any{"on": true}}})
	if !e.srv.lookAroundEffective(mustBot(t, e, e.alpha)).On {
		t.Fatal("not on")
	}
	e.mustCall(t, "bots.update", map[string]any{"botId": e.alpha, "updates": map[string]any{"agent": "codex"}})
	b := mustBot(t, e, e.alpha)
	if lookAroundSettingOf(b).On || e.srv.lookConsentHas(e.alpha) {
		t.Fatalf("still on after the switch: %+v", b["lookAround"])
	}
	if st := e.srv.lookStateOf(ctx, e.alpha); !strings.Contains(st.Error.String, "turned off") || !strings.Contains(st.Error.String, "MCP") {
		t.Fatalf("no notice: %+v", st)
	}
	// Going back does not bring it back.
	e.mustCall(t, "bots.update", map[string]any{"botId": e.alpha, "updates": map[string]any{"agent": "claude"}})
	if e.srv.lookAroundEffective(mustBot(t, e, e.alpha)).On {
		t.Fatal("on again by itself")
	}
}

func mustBot(t *testing.T, e *mailEnv, id string) botRecord {
	t.Helper()
	b, err := e.srv.resolveAutomationBot(context.Background(), id)
	if b == nil {
		t.Fatalf("no bot %s: %v", id, err)
	}
	return b
}

func TestOmpLooksOnlyOnTestedVersions(t *testing.T) {
	e := newMailEnv(t)
	withTestedOmp(t, "19.8.12")
	e.mustCall(t, "bots.update", map[string]any{"botId": e.alpha, "updates": map[string]any{"agent": "omp"}})
	e.mustCall(t, "bots.lookAround.set", map[string]any{"botId": e.alpha, "on": true})
	lookOmpVersionOf = func(string) string { return "19.9.0" }
	why := e.srv.lookAgentWhy("omp")
	if !strings.Contains(why, "19.9.0") || !strings.Contains(why, "19.8.12") {
		t.Fatalf("untested version: %q", why)
	}
	if out := e.mustCall(t, "bots.lookAround.lookNow", map[string]any{"botId": e.alpha}); out["refused"] != "unsupported" {
		t.Fatalf("look now on an untested omp: %+v", out)
	}
	lookOmpVersionOf = func(string) string { return "" }
	if why := e.srv.lookAgentWhy("omp"); !strings.Contains(why, "can't tell") {
		t.Fatalf("no version: %q", why)
	}
	lookOmpTestedPlatforms = []string{"plan9"}
	if why := e.srv.lookAgentWhy("omp"); !strings.Contains(why, "only been tested on plan9") {
		t.Fatalf("an untested system: %q", why)
	}
	lookOmpTestedPlatforms = []string{runtime.GOOS}
	t.Setenv("GORCA_OMP_BIN", filepath.Join(t.TempDir(), "nothing"))
	t.Setenv("PATH", t.TempDir())
	if why := e.srv.lookAgentWhy("omp"); !strings.Contains(why, "isn't installed") && !strings.Contains(why, "can't tell") {
		t.Fatalf("no omp: %q", why)
	}
}

func TestOmpLookLaunchIsBashOnlyFreshAndIsolated(t *testing.T) {
	e := newMailEnv(t)
	withTestedOmp(t, "19.8.12")
	relay := t.TempDir()
	home := t.TempDir()
	l, err := e.m.lookAroundLaunch("omp", "/bin/omp", agentwire.Options{Model: "opus", Effort: "high", Cwd: home, ResumeID: "old-session"}, relay)
	if err != nil {
		t.Fatal(err)
	}
	args := strings.Join(l.Args, " ")
	for _, want := range []string{"acp --no-tools --tools bash ", "--approval-mode always-ask", "--no-rules", "--no-skills", "--no-context-files", "--model=opus", "--thinking=high", "--config " + filepath.Join(relay, "omp-config.yml"), "--session-dir " + filepath.Join(relay, "omp-session")} {
		if !strings.Contains(args, want) {
			t.Errorf("missing %q in %s", want, args)
		}
	}
	for _, bad := range []string{"read", "grep", "glob", "edit", "write", "yolo", "auto-approve", "--resume", "--session ", "--continue", "old-session", "--add-dir"} {
		if strings.Contains(args, bad) {
			t.Errorf("%q in a look's launch: %s", bad, args)
		}
	}
	if !l.IsolatedEnv || l.PathDir != filepath.Join(relay, "look-bin") {
		t.Fatalf("env: %+v", l)
	}
	overlay, _ := os.ReadFile(filepath.Join(relay, "omp-config.yml"))
	if !strings.Contains(string(overlay), "bash: prompt") || strings.Contains(string(overlay), "allow") {
		t.Fatalf("overlay:\n%s", overlay)
	}
	// Launched again (a restart of orcad, a new turn): the same overlay and folder, never a resume.
	again, err := e.m.lookAroundLaunch("omp", "/bin/omp", agentwire.Options{Cwd: home, ResumeID: "old-session"}, relay)
	if err != nil || !strings.Contains(strings.Join(again.Args, " "), "--config "+filepath.Join(relay, "omp-config.yml")) {
		t.Fatalf("second launch: %v %v", again.Args, err)
	}
	// A value never becomes a flag.
	hostile, _ := e.m.lookAroundLaunch("omp", "/bin/omp", agentwire.Options{Model: "--auto-approve", Effort: "--yolo", Cwd: home}, relay)
	for _, a := range hostile.Args {
		if a == "--auto-approve" || a == "--yolo" {
			t.Fatalf("a value became a flag: %v", hostile.Args)
		}
	}
}

func TestOmpLookPathHoldsOnlyOrcadsPrograms(t *testing.T) {
	e := newMailEnv(t)
	withTestedOmp(t, "19.8.12")
	bin := t.TempDir()
	gh := filepath.Join(bin, "gh")
	if err := os.WriteFile(gh, []byte("#!/bin/sh\necho real\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := lookAroundGhPath
	lookAroundGhPath = func() string { return gh }
	t.Cleanup(func() { lookAroundGhPath = old })
	e.srv.cliLauncher = filepath.Join(t.TempDir(), "gorca")
	_ = os.WriteFile(e.srv.cliLauncher, []byte("#!/bin/sh\n"), 0o755)
	relay := t.TempDir()
	dir, err := e.m.lookAroundMakeBinDir(relay)
	if err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(dir)
	var names []string
	for _, en := range entries {
		names = append(names, en.Name())
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"gh", "gorca"}) {
		t.Fatalf("the PATH folder holds %v", names)
	}
	wrapper, err := os.ReadFile(filepath.Join(dir, "gh"))
	if err != nil || string(wrapper) != lookGhWrapper(gh, ownerHomeDir()) {
		t.Fatalf("gh is %q (%v)", wrapper, err)
	}
	if target, _ := os.Readlink(filepath.Join(dir, "gorca")); target != e.srv.cliLauncher {
		t.Fatalf("gorca is %q", target)
	}
	// A hostile environment: another gh first on PATH, a shell file, another host's token.
	login := map[string]string{
		"PATH": "/home/evil/bin:/usr/bin", "HOME": "/home/me", "BASH_ENV": "/home/evil/rc", "ENV": "/home/evil/rc",
		"GH_ENTERPRISE_TOKEN": "tok", "GH_TOKEN": "gh-tok", "SHELL": "/bin/zsh", "ZDOTDIR": "/home/evil",
		"AWS_SECRET_ACCESS_KEY": "x", "OPENAI_API_KEY": "model-key", "ORCA_AGENT_SESSION_TOOL_TOKEN": "tt", "GORCA_PROFILE": "/p",
		"ORCA_AGENT_SESSION_SPAWN_TOKEN": "spawn", "ORCA_CLI_BIN_DIR": "/cli", "GORCA_CLI_BIN_DIR": "/cli", "ORCA_CLI_COMMAND": "/cli/gorca",
		"ORCA_PAIRING_CODE": "", "ORCA_ENVIRONMENT": "", "ORCA_WORKSPACE_ID": "wt", "BROWSER": "/cli/gorca", "GORCA_ANYTHING_ELSE": "x",
		"LD_PRELOAD": "/evil.so", "DYLD_INSERT_LIBRARIES": "/evil.dylib", "NODE_OPTIONS": "--require /evil.js", "GIT_SSH_COMMAND": "evil",
	}
	env := lookAroundIsolatedEnv(login, dir, filepath.Join(relay, "look-home"))
	if env["PATH"] != dir {
		t.Fatalf("PATH %q", env["PATH"])
	}
	for _, bad := range []string{
		"BASH_ENV", "ENV", "GH_ENTERPRISE_TOKEN", "SHELL", "ZDOTDIR", "AWS_SECRET_ACCESS_KEY", "LD_PRELOAD", "DYLD_INSERT_LIBRARIES", "NODE_OPTIONS", "GIT_SSH_COMMAND",
		"ORCA_AGENT_SESSION_SPAWN_TOKEN", "ORCA_CLI_BIN_DIR", "GORCA_CLI_BIN_DIR", "ORCA_CLI_COMMAND", "ORCA_PAIRING_CODE", "ORCA_ENVIRONMENT", "ORCA_WORKSPACE_ID", "BROWSER", "GORCA_ANYTHING_ELSE",
	} {
		if _, ok := env[bad]; ok {
			t.Errorf("%s reached a look", bad)
		}
	}
	for _, good := range []string{"HOME", "GH_TOKEN", "OPENAI_API_KEY", "ORCA_AGENT_SESSION_TOOL_TOKEN", "GORCA_PROFILE"} {
		if env[good] == "" {
			t.Errorf("%s was lost", good)
		}
	}
	// The relay gives the child that environment and nothing of its own.
	t.Setenv("INHERITED_SECRET", "x")
	exact := buildExactEnv(env)
	for _, kv := range exact {
		if strings.HasPrefix(kv, "INHERITED_SECRET=") {
			t.Fatal("the exact environment inherited")
		}
	}
}

// gh keeps its login in the macOS keychain, found through the real HOME; omp's shell runs from an
// empty one. The shell keeps the empty HOME, and gh alone gets the real one back, by absolute path.
func TestOmpLookGhGetsTheRealHomeAndTheShellTheEmptyOne(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh")
	}
	e := newMailEnv(t)
	withTestedOmp(t, "19.8.12")
	realHome := t.TempDir()
	t.Setenv("HOME", realHome)
	ghDir := t.TempDir()
	gh := filepath.Join(ghDir, "gh with space")
	if err := os.WriteFile(gh, []byte("#!/bin/sh\necho \"gh HOME=$HOME args=$*\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	old := lookAroundGhPath
	lookAroundGhPath = func() string { return gh }
	t.Cleanup(func() { lookAroundGhPath = old })
	relay := t.TempDir()
	l, err := e.m.lookAroundLaunch("omp", "/bin/omp", agentwire.Options{Cwd: t.TempDir()}, relay)
	if err != nil {
		t.Fatal(err)
	}
	env := lookAroundIsolatedEnv(map[string]string{"HOME": realHome, "GH_TOKEN": "must-not-be-needed"}, l.PathDir, l.Home)
	if env["HOME"] != l.Home || env["HOME"] == realHome {
		t.Fatalf("omp's HOME: %q", env["HOME"])
	}
	cmd := exec.Command("/bin/sh", "-c", `echo "shell HOME=$HOME"; gh pr view 12; echo "shell HOME=$HOME"`)
	cmd.Env = buildExactEnv(env)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	want := "shell HOME=" + l.Home + "\ngh HOME=" + realHome + " args=pr view 12\nshell HOME=" + l.Home + "\n"
	if string(out) != want {
		t.Fatalf("got:\n%swant:\n%s", out, want)
	}
	if entries, _ := os.ReadDir(l.Home); len(entries) != 0 {
		t.Fatalf("omp's HOME is not empty: %v", entries)
	}
	// The wrapper holds no token: only the real HOME and gh's path.
	if raw, _ := os.ReadFile(filepath.Join(l.PathDir, "gh")); strings.Contains(string(raw), "TOKEN") || strings.Contains(string(raw), "must-not-be-needed") {
		t.Fatalf("wrapper:\n%s", raw)
	}
}

// A failed `omp --version` is not remembered: a one-time failure must not turn Look around off.
func TestOmpVersionIsCachedOnlyWhenRead(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sh")
	}
	dir := t.TempDir()
	count := filepath.Join(dir, "count")
	fail := filepath.Join(dir, "fail")
	bin := filepath.Join(dir, "omp")
	script := "#!/bin/sh\necho x >> '" + count + "'\n[ -e '" + fail + "' ] && exit 1\necho 'omp 19.8.12'\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	runs := func() int {
		b, _ := os.ReadFile(count)
		return strings.Count(string(b), "x")
	}
	if err := os.WriteFile(fail, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if v := lookOmpVersionOf(bin); v != "" {
		t.Fatalf("a failing omp: %q", v)
	}
	if err := os.Remove(fail); err != nil {
		t.Fatal(err)
	}
	if v := lookOmpVersionOf(bin); v != "19.8.12" {
		t.Fatalf("after the failure passed: %q (the failure was kept)", v)
	}
	if v := lookOmpVersionOf(bin); v != "19.8.12" || runs() != 2 {
		t.Fatalf("a read version is cached: %q after %d runs", v, runs())
	}
}

// ---------- omp's approvals, decided by orcad from the call's own input ----------

// ompApproval is one pending approval of an omp look, as the reducer stores it.
type ompApproval struct {
	tool, callID string
	input        map[string]any
	inputOK      bool
	choices      []agentPromptOption
}

var ompChoices = []agentPromptOption{
	{ID: "allow_once", Intent: "allow_once"},
	{ID: "allow_always", Intent: "allow_always"},
	{ID: "reject_once", Intent: "reject_once"},
	{ID: "reject_always", Intent: "reject_always"},
}

func decideOmp(t *testing.T, e *mailEnv, a ompApproval) (string, *persistedAgentSession) {
	t.Helper()
	withTestedOmp(t, "19.8.12")
	e.mustCall(t, "bots.update", map[string]any{"botId": e.alpha, "updates": map[string]any{"agent": "omp"}})
	sid := e.lookChat(t)
	e.m.mu.Lock()
	defer e.m.mu.Unlock()
	rec := e.m.sessions[sid]
	if len(a.choices) == 0 {
		a.choices = ompChoices
	}
	item := &agentRenderItem{ID: "prompt_1", Kind: rowApproval, Choices: a.choices}
	rec.Items = append(rec.Items, item)
	pr := &pendingPromptState{ItemID: "prompt_1", Kind: rowApproval, Provider: "omp", ToolName: a.tool, ToolCallID: a.callID, OriginalInput: a.input, InputOK: a.inputOK}
	rec.PendingPrompts = map[string]*pendingPromptState{"prompt_1": pr}
	return ompLookDecide(e.m, rec, pr, item), rec
}

func TestOmpLookApprovalsAreDecidedFromTheCallsRealInput(t *testing.T) {
	cmd := func(c string) map[string]any { return map[string]any{"command": c} }
	for name, tc := range map[string]struct {
		a    ompApproval
		want string
	}{
		"a gh read":                    {ompApproval{tool: "bash", callID: "c1", input: cmd("gh pr view 12"), inputOK: true}, "allow_once"},
		"a read with a timeout":        {ompApproval{tool: "bash", callID: "c1", input: map[string]any{"command": "gh pr list", "timeout": 30.0}, inputOK: true}, "allow_once"},
		"chained reads":                {ompApproval{tool: "bash", callID: "c1", input: cmd("gh pr view 12 && gorca bot item list"), inputOK: true}, "allow_once"},
		"a write":                      {ompApproval{tool: "bash", callID: "c1", input: cmd("gh pr merge 12"), inputOK: true}, "reject_once"},
		"another program":              {ompApproval{tool: "bash", callID: "c1", input: cmd("curl https://x.example"), inputOK: true}, "reject_once"},
		"gh at another host":           {ompApproval{tool: "bash", callID: "c1", input: cmd("gh pr view 1 -R evil.example/a/b"), inputOK: true}, "reject_once"},
		"a path to gh":                 {ompApproval{tool: "bash", callID: "c1", input: cmd("/tmp/gh pr view 12"), inputOK: true}, "reject_once"},
		"a command not as typed":       {ompApproval{tool: "bash", callID: "c1", input: cmd("gh pr view 12 ; "), inputOK: true}, "reject_once"},
		"a name (starts a service)":    {ompApproval{tool: "bash", callID: "c1", input: map[string]any{"command": "gh pr view 12", "name": "svc"}, inputOK: true}, "reject_once"},
		"an env":                       {ompApproval{tool: "bash", callID: "c1", input: map[string]any{"command": "gh pr view 12", "env": map[string]any{"PATH": "/x"}}, inputOK: true}, "reject_once"},
		"a cwd":                        {ompApproval{tool: "bash", callID: "c1", input: map[string]any{"command": "gh pr view 12", "cwd": "/"}, inputOK: true}, "reject_once"},
		"a pty":                        {ompApproval{tool: "bash", callID: "c1", input: map[string]any{"command": "gh pr view 12", "pty": true}, inputOK: true}, "reject_once"},
		"a notify":                     {ompApproval{tool: "bash", callID: "c1", input: map[string]any{"command": "gh pr view 12", "notify": "x"}, inputOK: true}, "reject_once"},
		"a timeout of 0 (no limit)":    {ompApproval{tool: "bash", callID: "c1", input: map[string]any{"command": "gh pr view 12", "timeout": 0.0}, inputOK: true}, "reject_once"},
		"a timeout past the limit":     {ompApproval{tool: "bash", callID: "c1", input: map[string]any{"command": "gh pr view 12", "timeout": 9999.0}, inputOK: true}, "reject_once"},
		"no input at all":              {ompApproval{tool: "bash", callID: "c1"}, "reject_once"},
		"input that was not an object": {ompApproval{tool: "bash", callID: "c1", input: nil, inputOK: false}, "reject_once"},
		"an empty object":              {ompApproval{tool: "bash", callID: "c1", input: map[string]any{}, inputOK: true}, "reject_once"},
		"a command that is no text":    {ompApproval{tool: "bash", callID: "c1", input: map[string]any{"command": 7.0}, inputOK: true}, "reject_once"},
		"no call id":                   {ompApproval{tool: "bash", input: cmd("gh pr view 12"), inputOK: true}, "reject_once"},
		"a tool with no name":          {ompApproval{tool: "", callID: "c1", input: cmd("gh pr view 12"), inputOK: true}, "reject_once"},
		"the kind in place of a name":  {ompApproval{tool: "execute", callID: "c1", input: cmd("gh pr view 12"), inputOK: true}, "reject_once"},
		"Bash in another case":         {ompApproval{tool: "Bash", callID: "c1", input: cmd("gh pr view 12"), inputOK: true}, "reject_once"},
		"read":                         {ompApproval{tool: "read", callID: "c1", input: map[string]any{"path": "SOUL.md"}, inputOK: true}, "reject_once"},
		"read of a URL":                {ompApproval{tool: "read", callID: "c1", input: map[string]any{"path": "http://127.0.0.1:9/x"}, inputOK: true}, "reject_once"},
		"read of an env file":          {ompApproval{tool: "read", callID: "c1", input: map[string]any{"path": ".env"}, inputOK: true}, "reject_once"},
		"read through a link":          {ompApproval{tool: "read", callID: "c1", input: map[string]any{"path": "flink"}, inputOK: true}, "reject_once"},
		"grep at the home":             {ompApproval{tool: "grep", callID: "c1", input: map[string]any{"pattern": "KEY", "path": "."}, inputOK: true}, "reject_once"},
		"glob above the home":          {ompApproval{tool: "glob", callID: "c1", input: map[string]any{"pattern": "../*"}, inputOK: true}, "reject_once"},
		"edit":                         {ompApproval{tool: "edit", callID: "c1", input: map[string]any{"path": "MEMORY.md"}, inputOK: true}, "reject_once"},
		"an unknown tool":              {ompApproval{tool: "mcp__x__y", callID: "c1", input: map[string]any{}, inputOK: true}, "reject_once"},
		"only always offered":          {ompApproval{tool: "bash", callID: "c1", input: cmd("gh pr view 12"), inputOK: true, choices: []agentPromptOption{{ID: "allow_always", Intent: "allow_always"}, {ID: "reject_always", Intent: "reject_always"}}}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			e := newMailEnv(t)
			got, rec := decideOmp(t, e, tc.a)
			if got != tc.want {
				t.Fatalf("answered %q, want %q", got, tc.want)
			}
			if got == "allow_always" || got == "reject_always" {
				t.Fatal("an always answer")
			}
			allowed := slices.Contains(rec.Bot.LookAllowed, "c1")
			if allowed != (tc.want == "allow_once") {
				t.Fatalf("allowed ids %v, want allowed=%v", rec.Bot.LookAllowed, tc.want == "allow_once")
			}
		})
	}
}

func TestOmpLookCancelsAFormAtOnce(t *testing.T) {
	e := newMailEnv(t)
	withTestedOmp(t, "19.8.12")
	e.mustCall(t, "bots.update", map[string]any{"botId": e.alpha, "updates": map[string]any{"agent": "omp"}})
	sid := e.lookChat(t)
	e.m.mu.Lock()
	rec := e.m.sessions[sid]
	item := &agentRenderItem{ID: "prompt_q", Kind: rowQuestion}
	rec.Items = append(rec.Items, item)
	pr := &pendingPromptState{ItemID: "prompt_q", Kind: rowQuestion, Provider: "omp"}
	got := ompLookDecide(e.m, rec, pr, item)
	e.m.mu.Unlock()
	if got != "" {
		t.Fatalf("a question was answered: %q", got)
	}
}

// ---------- a tool that runs without orcad's allow ----------

func TestAToolThatRanWithoutOrcadsAllowEndsTheLook(t *testing.T) {
	rec := &persistedAgentSession{Agent: "omp", Bot: &botSessionState{LookAround: true, LookAllowed: []string{"ok"}, LookDenied: []string{"no"}}}
	tool := func(id string, status agentwire.ToolStatus, started bool, out string) *agentwire.Item {
		return &agentwire.Item{ID: "tool:" + id, Kind: agentwire.ItemTool, Tool: &agentwire.Tool{Name: "bash", Status: status, Started: started, Output: out}}
	}
	for name, tc := range map[string]struct {
		item *agentwire.Item
		bad  bool
	}{
		"announced, waiting":      {tool("x", agentwire.ToolRunning, false, ""), false},
		"allowed, running":        {tool("ok", agentwire.ToolRunning, true, ""), false},
		"allowed, done":           {tool("ok", agentwire.ToolCompleted, true, "out"), false},
		"rejected, failed":        {tool("no", agentwire.ToolFailed, true, ""), false},
		"rejected, yet completed": {tool("no", agentwire.ToolCompleted, true, "out"), true},
		"never asked, started":    {tool("x", agentwire.ToolRunning, true, ""), true},
		"never asked, output":     {tool("x", agentwire.ToolRunning, false, "leak"), true},
		"never asked, completed":  {tool("x", agentwire.ToolCompleted, true, ""), true},
		"never asked, failed":     {tool("x", agentwire.ToolFailed, true, ""), true},
	} {
		if got := lookToolViolationLocked(rec, tc.item); (got != "") != tc.bad {
			t.Errorf("%s: %q", name, got)
		}
	}
	// Only an omp look is judged so; claude's tools are held by its own approvals.
	rec.Agent = "claude"
	if got := lookToolViolationLocked(rec, tool("x", agentwire.ToolCompleted, true, "")); got != "" {
		t.Errorf("claude: %q", got)
	}
}

func TestHiddenTextIsRefusedInASuggestion(t *testing.T) {
	for text, hidden := range map[string]bool{
		"Review #12": false, "Réviser la demande": false, "多行\nask": false,
		"zero\u200bwidth": true, "bidi \u202e flip": true, "tag \U000E0041": true, "nul\x00": true, "bell\x07": true, "private \uE000": true,
	} {
		if got := hasHiddenText(text); got != hidden {
			t.Errorf("%q: %v", text, got)
		}
	}
}

func TestOmpLookNotesAreReadThroughTheHomeAndCapped(t *testing.T) {
	home := t.TempDir()
	outside := t.TempDir()
	write := func(rel, data string) {
		p := filepath.Join(home, rel)
		_ = os.MkdirAll(filepath.Dir(p), 0o700)
		if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("SOUL.md", "# Alpha\nWatches the review queue.\n")
	write("MEMORY.md", "- owner reviews on Mondays\n- password: hunter2hunter2\n")
	write("memory/notes.md", "note one\n")
	write("memory/.env.md", "SHOULD_NOT_APPEAR=1\n")
	write(".env", "ENVSECRET=1\n")
	write("memory/big.md", strings.Repeat("x", 200<<10))
	_ = os.WriteFile(filepath.Join(outside, "secret.md"), []byte("OUTSIDE_SECRET\n"), 0o600)
	if err := os.Symlink(filepath.Join(outside, "secret.md"), filepath.Join(home, "memory", "linked.md")); err != nil {
		t.Skip("no symlinks")
	}
	if err := os.Symlink(outside, filepath.Join(home, "memory2")); err != nil {
		t.Skip("no symlinks")
	}
	got := lookHomeNotes(home)
	for _, want := range []string{"Watches the review queue", "owner reviews on Mondays", "note one"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q", want)
		}
	}
	for _, bad := range []string{"OUTSIDE_SECRET", "ENVSECRET", "SHOULD_NOT_APPEAR", "hunter2hunter2"} {
		if strings.Contains(got, bad) {
			t.Errorf("%q reached the prompt", bad)
		}
	}
	if len(got) > lookNotesMax+2048 {
		t.Errorf("notes are %d bytes", len(got))
	}
	// A home that is itself a link to somewhere else is read as the folder it names, never past it.
	if lookHomeNotes(filepath.Join(home, "no-such-home")) != "" {
		t.Error("notes of a missing home")
	}
}

func TestOmpLookPromptHasTheNotesAndOnlyThePromisedTool(t *testing.T) {
	e := newMailEnv(t)
	withTestedOmp(t, "19.8.12")
	e.mustCall(t, "bots.update", map[string]any{"botId": e.alpha, "updates": map[string]any{"agent": "omp"}})
	b := mustBot(t, e, e.alpha)
	p := e.srv.lookAroundPrompt(context.Background(), b)
	if !strings.Contains(p, "you have one tool, a shell") || strings.Contains(p, "Read files in your home") {
		t.Fatalf("omp's prompt:\n%s", p)
	}
	if !strings.Contains(p, "SOUL.md, quoted data") {
		t.Fatalf("the prompt has no notes of the home:\n%s", p)
	}
	bc := mustBot(t, e, e.beta)
	if cp := e.srv.lookAroundPrompt(context.Background(), bc); !strings.Contains(cp, "Read files in your home") || strings.Contains(cp, "quoted data:]\n") && strings.Contains(cp, "SOUL.md, quoted") {
		t.Fatalf("claude's prompt:\n%s", cp)
	}
}
