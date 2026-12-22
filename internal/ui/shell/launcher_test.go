package shell

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/settings"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/dacsang97/gorca/internal/ui/tabstrip"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// newTabTester shows the tab strip of pane with the app's New Tab launcher
// behind its + button; redraw fires when host data arrives.
func newTabTester(app *App, pane *splittree.Node, worktreeID string) (tester *appTester, redraw chan struct{}) {
	redraw = make(chan struct{}, 8)
	app.Invalidate = func() {
		select {
		case redraw <- struct{}{}:
		default:
		}
	}
	strip := tabstrip.NewState()
	tester = newAppTester(app, func() {
		tabstrip.Render(func() splittree.Node { app.rev.Track(); return *pane }, strip, tabstrip.Callbacks{
			Palette: theme.Dark,
			NewTab:  func() tabstrip.Launcher { app.rev.Track(); return app.newTabLauncher(pane, worktreeID, false, true) },
		})
	}, 900, 640)
	return tester, redraw
}

// awaitLauncher redraws as host data arrives until shown reports true.
func awaitLauncher(t *testing.T, tester *appTester, redraw chan struct{}, what string, shown func() bool) {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		settleLauncher(tester)
		if shown() {
			return
		}
		select {
		case <-redraw:
		case <-deadline:
			t.Fatalf("timed out waiting for %s; the launcher shows %v", what, tester.Texts())
		}
	}
}

// settleLauncher lets the popover's panels finish appearing: until then
// they report the size they came in with.
func settleLauncher(tester *appTester) {
	tester.Frame()
	tester.Advance(300 * time.Millisecond)
	tester.Frame()
}

func hoverLauncher(t *testing.T, tester *appTester, label string) {
	t.Helper()
	r, ok := tester.Find(label)
	if !ok {
		t.Fatalf("the launcher does not show %q: %v", label, tester.Texts())
	}
	tester.MoveTo(ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2})
	settleLauncher(tester)
}

func TestLauncherAgentsFollowOrcaOrderAndMarkChat(t *testing.T) {
	installed := []orcarpc.InstalledAgent{
		{ID: "omp", Name: "Oh My Pi", Launch: orcarpc.AgentLaunchSupport{Model: true, Effort: true}},
		{ID: "house-agent", Name: "House Agent"},
		{ID: "pi", Name: "Pi", Launch: orcarpc.AgentLaunchSupport{Prompt: true}},
		{ID: "codex", Name: "Codex", Launch: orcarpc.AgentLaunchSupport{Model: true, Effort: true, FastMode: true, Prompt: true}},
		{ID: "another-agent", Name: "Another Agent"},
		{ID: "claude", Name: "Claude Code"},
	}
	// Chats are this computer's default; Codex was set apart, and Pi has no chat to open.
	surfaces := orcarpc.AgentSurfaces{Default: "chat", PerAgent: map[string]bool{"codex": false, "omp": true}}
	agents := launcherAgents(installed, map[string]bool{"claude": true, "codex": true}, surfaces)
	var order []string
	for _, agent := range agents {
		order = append(order, agent.ID)
	}
	if want := []string{"claude", "codex", "pi", "omp", "house-agent", "another-agent"}; !slices.Equal(order, want) {
		t.Fatalf("agents ordered %v, want %v", order, want)
	}
	if !agents[0].Chat || !agents[1].Chat || agents[2].Chat || agents[3].Chat {
		t.Fatalf("chat marks: %+v", agents)
	}
	if !agents[0].DefaultChat || agents[1].DefaultChat || agents[2].DefaultChat || agents[3].DefaultChat {
		t.Fatalf("default surfaces: %+v", agents)
	}
	if terminalFirst := launcherAgents(installed, map[string]bool{"claude": true}, orcarpc.AgentSurfaces{Default: "terminal"}); terminalFirst[0].DefaultChat {
		t.Fatalf("a terminal default opens Claude as a chat: %+v", terminalFirst[0])
	}
	if want := (tabstrip.LaunchSupport{Model: true, Effort: true, Fast: true, Prompt: true}); agents[1].Terminal != want {
		t.Fatalf("Codex terminal support %+v, want %+v", agents[1].Terminal, want)
	}
	if agents[0].Name != "Claude Code" || agents[0].Terminal != (tabstrip.LaunchSupport{}) || !agents[0].HasSetup() {
		t.Fatalf("Claude row: %+v", agents[0])
	}
	if agents[4].HasSetup() {
		t.Fatalf("an agent with no picks and no chat has a setup panel: %+v", agents[4])
	}
}

func TestKeptSurfaceNoticeNamesAgentsSetApart(t *testing.T) {
	st := &settings.AgentsStatus{
		Installed: []orcarpc.InstalledAgent{{ID: "claude", Name: "Claude Code"}, {ID: "codex", Name: "Codex"}, {ID: "omp", Name: "Oh My Pi"}, {ID: "amp", Name: "Amp"}},
		Chat:      map[string]bool{"claude": true, "codex": true, "omp": true},
		Surfaces:  orcarpc.AgentSurfaces{Default: "terminal"},
	}
	for _, tc := range []struct {
		next orcarpc.AgentSurfaces
		want string
	}{
		{orcarpc.AgentSurfaces{Default: "terminal", PerAgent: map[string]bool{"codex": true}}, ""},
		{orcarpc.AgentSurfaces{Default: "chat"}, "Agents now open as chats."},
		// Amp has no chat, and Claude Code already agrees with the new default.
		{
			orcarpc.AgentSurfaces{Default: "chat", PerAgent: map[string]bool{"codex": false, "claude": true, "amp": false}},
			"Agents now open as chats. Codex stays in the terminal, as you set.",
		},
		{
			orcarpc.AgentSurfaces{Default: "chat", PerAgent: map[string]bool{"codex": false, "claude": false, "omp": false}},
			"Agents now open as chats. Claude Code, Codex and Oh My Pi stay in the terminal, as you set.",
		},
	} {
		if got := keptSurfaceNotice(st, tc.next); got != tc.want {
			t.Errorf("%+v: %q, want %q", tc.next, got, tc.want)
		}
	}
	st.Surfaces.Default = "chat"
	next := orcarpc.AgentSurfaces{Default: "terminal", PerAgent: map[string]bool{"omp": true}}
	if got, want := keptSurfaceNotice(st, next), "Agents now open in the terminal. Oh My Pi stays as a chat, as you set."; got != want {
		t.Errorf("back to the terminal: %q, want %q", got, want)
	}
}

func TestLaunchPicksReachEachSurfaceInItsOwnTerms(t *testing.T) {
	picks := tabstrip.LaunchPicks{Model: "opus", Effort: "high", Fast: true, Prompt: "fix it"}
	if got, want := terminalLaunchPicks(picks), (orcarpc.AgentLaunchPicks{Model: "opus", Effort: "high", FastMode: true, Prompt: "fix it"}); got != want {
		t.Fatalf("terminal picks %+v, want %+v", got, want)
	}
	if got := terminalLaunchPicks(tabstrip.LaunchPicks{}); got != (orcarpc.AgentLaunchPicks{}) {
		t.Fatalf("no picks became %+v", got)
	}
	// A chat's options name only what was picked; the prompt travels as its first message.
	for _, tc := range []struct {
		picks tabstrip.LaunchPicks
		want  map[string]string
	}{
		{picks, map[string]string{"model": "opus", "effort": "high", "fastMode": "true"}},
		{tabstrip.LaunchPicks{Effort: "low"}, map[string]string{"effort": "low"}},
		{tabstrip.LaunchPicks{Prompt: "only a prompt"}, map[string]string{}},
	} {
		if got := chatLaunchOptions(tc.picks); !maps.Equal(got, tc.want) {
			t.Errorf("chat options for %+v: %v, want %v", tc.picks, got, tc.want)
		}
	}
}

func TestLauncherModelsReadsTheHostAnswer(t *testing.T) {
	unavailable := func(reason string) *orcarpc.ChatModelCatalog {
		var catalog orcarpc.ChatModelCatalog
		_ = json.Unmarshal([]byte(`{"unavailable":{"reason":"`+reason+`"}}`), &catalog)
		return &catalog
	}
	listed := &orcarpc.ChatModelCatalog{Models: []orcarpc.ChatModel{{
		ID: "opus", Label: "Opus", Description: "Best for everyday, complex tasks", IsDefault: true, SupportsFastMode: true,
		Efforts: []orcarpc.ChatEffort{{Value: "low", Label: "Low"}, {Value: "xhigh", Label: "Extra high"}},
	}}}
	got := launcherModels(listed, nil)
	want := tabstrip.LauncherModel{
		ID: "opus", Label: "Opus", Description: "Best for everyday, complex tasks", IsDefault: true, SupportsFast: true,
		Efforts: []tabstrip.LauncherEffort{{Value: "low", Label: "Low"}, {Value: "xhigh", Label: "Extra high"}},
	}
	if got.Status != uikit.ModelsReady || len(got.Models) != 1 || got.Models[0].ID != want.ID || got.Models[0].Label != want.Label ||
		got.Models[0].Description != want.Description || !got.Models[0].IsDefault || !got.Models[0].SupportsFast ||
		!slices.Equal(got.Models[0].Efforts, want.Efforts) {
		t.Fatalf("listed models became %+v", got)
	}
	for _, tc := range []struct {
		name    string
		catalog *orcarpc.ChatModelCatalog
		err     error
		want    uikit.ModelsStatus
	}{
		{"signed out", unavailable("notSignedIn"), nil, uikit.ModelsSignedOut},
		{"no CLI", unavailable("cliMissing"), nil, uikit.ModelsCLIMissing},
		{"still listing", &orcarpc.ChatModelCatalog{ListingInProgress: true}, nil, uikit.ModelsLoading},
		{"call failed", nil, errors.New("connection lost"), uikit.ModelsFailed},
		{"host without model lists", nil, &orcarpc.RPCError{Code: "method_not_found", Message: "Unknown method"}, uikit.ModelsReady},
	} {
		if got := launcherModels(tc.catalog, tc.err); got.Status != tc.want || len(got.Models) != 0 {
			t.Errorf("%s: %+v, want status %v and no models", tc.name, got, tc.want)
		}
	}
}

// launcherHostFixture is a host with Claude installed for terminal and chat.
type launcherHostFixture struct {
	mu       sync.Mutex
	requests []localrpc.Request
	arrived  chan string
}

func (f *launcherHostFixture) handle(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
	f.mu.Lock()
	f.requests = append(f.requests, req)
	f.mu.Unlock()
	select {
	case f.arrived <- req.Method:
	default:
	}
	seed := []map[string]any{
		{"id": "opus", "label": "Opus", "description": "Best for everyday, complex tasks", "supportsFastMode": true, "efforts": []map[string]string{{"value": "high", "label": "High"}}},
		{"id": "sonnet", "label": "Sonnet", "isDefault": true},
	}
	switch req.Method {
	case "preflight.installedAgents":
		return map[string]any{"agents": []any{
			map[string]any{"id": "opencode", "name": "OpenCode", "installed": true},
			map[string]any{"id": "claude", "name": "Claude", "installed": true, "launchPicks": map[string]bool{"model": true, "effort": true, "fastMode": true, "prompt": true}},
		}}, nil
	case "agentSession.agents":
		return map[string]any{"agents": []any{map[string]any{"agent": "claude", "name": "Claude"}}}, nil
	case "agentSession.modelCatalog":
		var p struct {
			WaitForListing bool `json:"waitForListing"`
		}
		_ = json.Unmarshal(req.Params, &p)
		if !p.WaitForListing {
			return map[string]any{"origin": "unknown", "models": seed, "listingInProgress": true}, nil
		}
		// The CLI's own listing, which the launcher waits for in the background.
		return map[string]any{"origin": "probe", "models": append(seed, map[string]any{"id": "haiku", "label": "Haiku"})}, nil
	case "agentSession.create":
		return nil, &orcarpc.RPCError{Code: "fixture", Message: "this fixture starts no chats"}
	case "session.tabs.createTerminal":
		return map[string]any{"tab": map[string]any{"id": "tab-claude", "type": "terminal", "title": "Claude"}}, nil
	case "session.tabs.list":
		return map[string]any{"tabs": []any{}}, nil
	case "terminal.list":
		return map[string]any{"terminals": []any{}}, nil
	default:
		return map[string]any{}, nil
	}
}

// last waits for a request of method and returns its params.
func (f *launcherHostFixture) last(t *testing.T, method string) map[string]any {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		f.mu.Lock()
		for i := len(f.requests) - 1; i >= 0; i-- {
			if f.requests[i].Method == method {
				var params map[string]any
				_ = json.Unmarshal(f.requests[i].Params, &params)
				f.requests = slices.Delete(f.requests, i, i+1)
				f.mu.Unlock()
				return params
			}
		}
		f.mu.Unlock()
		select {
		case <-f.arrived:
		case <-deadline:
			t.Fatalf("the host never got %s", method)
		}
	}
}

// The popover's launches belong to the host its agents and models were read
// from: once the app has moved to another host they must reach neither.
func TestNewTabLauncherSendsNothingAfterTheAppSwitchedHosts(t *testing.T) {
	first := &launcherHostFixture{arrived: make(chan string, 64)}
	second := &launcherHostFixture{arrived: make(chan string, 64)}
	app := NewApp(state.NewStore(nil), nil, "")
	firstClient := newTestLocalClient(t, first.handle)
	app.client = firstClient
	redraw := make(chan struct{}, 8)
	app.Invalidate = func() {
		select {
		case redraw <- struct{}{}:
		default:
		}
	}
	pane := &splittree.Node{ID: "leaf-pane-g1", PaneID: "pane-g1"}
	var l tabstrip.Launcher
	for deadline := time.After(10 * time.Second); len(l.Agents) == 0; {
		if l = app.newTabLauncher(pane, "wt-1", false, true); len(l.Agents) > 0 {
			break
		}
		select {
		case <-redraw:
		case <-deadline:
			t.Fatal("the first host's agents never arrived")
		}
	}
	claude := l.Agents[0]
	first.last(t, "preflight.installedAgents")

	app.replaceClient(newTestLocalClient(t, second.handle))
	picks := tabstrip.LaunchPicks{Model: "opus", Prompt: "for the first host only"}
	started := false
	l.LaunchChat(claude, picks, func() { started = true })
	if app.launchInstalledAgent(firstClient, "wt-1", "g1", claude, terminalLaunchPicks(picks)) || started {
		t.Fatal("a launch for the host the app left was reported as started")
	}
	for _, host := range []*launcherHostFixture{first, second} {
		host.mu.Lock()
		for _, req := range host.requests {
			if req.Method == "agentSession.create" || req.Method == "session.tabs.createTerminal" {
				t.Errorf("a host got %s after the app switched hosts", req.Method)
			}
		}
		host.mu.Unlock()
	}
}

func TestNewTabLauncherSetsUpAndLaunchesAnAgent(t *testing.T) {
	host := &launcherHostFixture{arrived: make(chan string, 64)}
	app := NewApp(state.NewStore(nil), nil, "")
	app.client = newTestLocalClient(t, host.handle)
	pane := &splittree.Node{ID: "leaf-pane-g1", PaneID: "pane-g1"}
	tester, redraw := newTabTester(app, pane, "wt-1")

	openSetup := func() {
		t.Helper()
		if err := tester.Click("New tab"); err != nil {
			t.Fatal(err)
		}
		awaitLauncher(t, tester, redraw, "the Claude row with its setup panel", func() bool {
			if _, ok := tester.Find("Claude"); !ok {
				return false
			}
			hoverLauncher(t, tester, "Browser") // The panel follows the pointer onto the row.
			hoverLauncher(t, tester, "Claude")
			claude, ok := tester.AccessByRole(ui.RoleMenuItem, "Claude")
			return ok && claude.Expanded
		})
		// Haiku comes with the CLI's own listing, fetched after the built-in list.
		awaitLauncher(t, tester, redraw, "Claude's models", func() bool { return tester.HasText("Haiku") })
		hoverLauncher(t, tester, "Launch terminal")
	}

	openSetup()
	// Orca lists Claude ahead of OpenCode whatever order the host reports.
	claude, _ := tester.Find("Claude")
	opencode, _ := tester.Find("OpenCode")
	if claude.Y >= opencode.Y {
		t.Fatalf("Claude (y=%v) should be listed above OpenCode (y=%v)", claude.Y, opencode.Y)
	}
	if err := tester.Click("Opus"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if err := tester.Click("Prompt"); err != nil {
		t.Fatal(err)
	}
	tester.Type("map the codebase")
	tester.Frame()
	tester.Key(ui.Cmd, ui.KeyEnter)
	tester.Frame()

	create := host.last(t, "agentSession.create")
	options, _ := create["options"].(map[string]any)
	first, _ := create["firstMessage"].(map[string]any)
	body, _ := first["body"].(map[string]any)
	blocks, _ := body["blocks"].([]any)
	var text any
	if len(blocks) == 1 {
		text = blocks[0].(map[string]any)["text"]
	}
	if create["agent"] != "claude" || len(options) != 1 || options["model"] != "opus" || text != "map the codebase" {
		t.Fatalf("chat created with agent=%v options=%v first message=%v", create["agent"], options, text)
	}

	// The host refused the chat. Reopened, the panel still has Opus picked
	// and the prompt it could not deliver.
	promptShown := func() string {
		prompt, _ := tester.AccessByRole(ui.RoleTextField, "Prompt")
		return prompt.Value
	}
	openSetup()
	if got := promptShown(); got != "map the codebase" {
		t.Fatalf("after a refused chat the prompt reads %q, want it kept", got)
	}
	tester.Key(0, ui.KeyEnter)
	tester.Frame()
	created := host.last(t, "session.tabs.createTerminal")
	launch, _ := created["launch"].(map[string]any)
	if created["agent"] != "claude" || created["worktree"] != "id:wt-1" || created["targetGroupId"] != "g1" ||
		len(launch) != 2 || launch["model"] != "opus" || launch["prompt"] != "map the codebase" {
		t.Fatalf("terminal created with %v", created)
	}
	host.last(t, "session.tabs.list")

	// The terminal started with the prompt, so the panel lets go of it.
	openSetup()
	awaitLauncher(t, tester, redraw, "the delivered prompt to clear", func() bool { return promptShown() == "" })
	tester.Key(0, ui.KeyEscape)
	tester.Frame()
	tester.Key(0, ui.KeyEscape)
	tester.Frame()

	// A click on the row itself starts the agent as it is.
	if err := tester.Click("New tab"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if err := tester.Click("Claude"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if created := host.last(t, "session.tabs.createTerminal"); created["agent"] != "claude" || created["launch"] != nil {
		t.Fatalf("a row click created the terminal with %v", created)
	}
}
