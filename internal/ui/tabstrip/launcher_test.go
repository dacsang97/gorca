package tabstrip

import (
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func saveLauncherSnapshot(t *testing.T, name string, tester *ui.Tester) {
	t.Helper()
	dir := os.Getenv("GORCA_RENDER_SNAPSHOT_DIR")
	if dir == "" {
		return
	}
	// Let the popup's enter transition finish.
	tester.Advance(400 * time.Millisecond)
	tester.Frame()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tester.Image()); err != nil {
		t.Fatal(err)
	}
}

var claudeEfforts = []LauncherEffort{
	{Value: "low", Label: "Low"},
	{Value: "medium", Label: "Medium"},
	{Value: "high", Label: "High"},
	{Value: "xhigh", Label: "Extra high"},
	{Value: "max", Label: "Max"},
}

// claudeModels is the list a GOrca host seeds for Claude.
var claudeModels = []LauncherModel{
	{ID: "fable", Label: "Fable", Description: "Most capable for the hardest, longest-running tasks", Efforts: claudeEfforts},
	{ID: "opus", Label: "Opus", Description: "Best for everyday, complex tasks", Efforts: claudeEfforts, SupportsFast: true},
	{ID: "sonnet", Label: "Sonnet", Description: "Efficient for routine tasks", IsDefault: true, Efforts: claudeEfforts[:3]},
	{ID: "haiku", Label: "Haiku", Description: "Fastest for quick answers"},
}

var allPicks = LaunchSupport{Model: true, Effort: true, Fast: true, Prompt: true}

// launcherFixture is a strip whose + popover offers agents, and a record of
// what was run and launched from it.
type launcherFixture struct {
	state    *State
	rev      rx.Rev
	agents   []LauncherAgent
	note     string
	models   map[string]LauncherModels
	ran      []string
	launched []string
	picks    []LaunchPicks
	// shells are extra terminal rows, as a host adds once it lists its shells.
	shells []string
	// pending holds the host's answers back: each entry reports one launch
	// as started when called. Without hold a launch starts at once.
	hold    bool
	pending []func()
}

func (f *launcherFixture) launcher() Launcher {
	f.rev.Track()
	run := func(name string) LauncherAction {
		return LauncherAction{ID: name, Run: func() { f.ran = append(f.ran, name) }}
	}
	row := func(action LauncherAction, label string, icon *ui.SVG, hotkey string) LauncherAction {
		action.Label, action.Icon, action.Hotkey = label, icon, hotkey
		return action
	}
	launch := func(surface string) func(LauncherAgent, LaunchPicks, func()) {
		return func(agent LauncherAgent, picks LaunchPicks, launched func()) {
			f.launched = append(f.launched, surface+":"+agent.ID)
			f.picks = append(f.picks, picks)
			if f.hold {
				f.pending = append(f.pending, launched)
			} else {
				launched()
			}
		}
	}
	create := []LauncherAction{row(run("terminal"), "Terminal", icons.Terminal, "mod+t")}
	for _, shell := range f.shells {
		create = append(create, row(run("shell:"+shell), "Terminal: "+shell, nil, ""))
	}
	return Launcher{
		Create:     append(create, row(run("browser"), "Browser", icons.Globe, "")),
		Agents:     f.agents,
		AgentsNote: f.note,
		More: [][]LauncherAction{
			{
				row(run("split-right"), "Split Pane Right", icons.SplitRight, "mod+d"),
				row(run("split-down"), "Split Pane Down", icons.SplitDown, "mod+shift+d"),
				row(run("zoom"), "Zoom Pane", icons.Zoom, ""),
			},
			{row(run("open-folder"), "Open Project Folder…", icons.FolderPlus, "mod+o")},
		},
		Models:         func(agentID string) LauncherModels { return f.models[agentID] },
		LaunchTerminal: launch("terminal"),
		LaunchChat:     launch("chat"),
	}
}

func (f *launcherFixture) tester(t *testing.T, dark bool, width float32) *ui.Tester {
	leaf := &splittree.Node{PaneID: "pane-1", Tabs: []splittree.Tab{
		{ID: "t1", Kind: splittree.TabTerminal, Title: "zsh", TerminalHandle: "term_1"},
	}}
	p := theme.Colors
	tester := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.BgPanel)).Children(func() {
			Render(shown(leaf), f.state, Callbacks{Palette: p, NewTab: f.launcher})
		})
	}, width, 560)
	tester.SetDark(dark)
	tester.SetScale(2)
	tester.Frame()
	t.Cleanup(func() { clean(t, tester) })
	return tester
}

// open shows the popover.
func (f *launcherFixture) open(t *testing.T, tester *ui.Tester) {
	t.Helper()
	if err := tester.Click("New tab"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
}

func moveTo(t *testing.T, tester *ui.Tester, label string) {
	t.Helper()
	r, ok := tester.Find(label)
	if !ok {
		t.Fatalf("nothing shows %q: %v", label, tester.Texts())
	}
	tester.MoveTo(ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2})
	tester.Frame()
}

// setup opens the popover and the agent's panel, and brings the pointer into it.
func (f *launcherFixture) setup(t *testing.T, tester *ui.Tester, agent string) *agentDraft {
	t.Helper()
	f.open(t, tester)
	moveTo(t, tester, agent)
	moveTo(t, tester, "Launch terminal")
	tester.Frame()
	return f.state.launcher.draft(f.agentID(agent))
}

func (f *launcherFixture) agentID(name string) string {
	for _, agent := range f.agents {
		if agent.Name == name {
			return agent.ID
		}
	}
	return ""
}

func click(t *testing.T, tester *ui.Tester, label string) {
	t.Helper()
	if err := tester.Click(label); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
}

func key(tester *ui.Tester, mods ui.Modifiers, k ui.Key) {
	tester.Key(mods, k)
	tester.Frame()
}

func standardAgents() []LauncherAgent {
	return []LauncherAgent{
		{ID: "claude", Name: "Claude", Terminal: allPicks, Chat: true},
		{ID: "codex", Name: "Codex", Terminal: allPicks, Chat: true},
		{ID: "antigravity", Name: "Antigravity", Terminal: allPicks, Chat: true},
		{ID: "pi", Name: "Pi", Terminal: allPicks, Chat: true},
		{ID: "omp", Name: "OMP", Terminal: allPicks, Chat: true},
		{ID: "opencode", Name: "OpenCode"},
	}
}

func claudeFixture() *launcherFixture {
	return &launcherFixture{state: NewState(), agents: standardAgents(), models: map[string]LauncherModels{"claude": {Models: claudeModels}}}
}

func TestLauncherRenders(t *testing.T) {
	for _, tc := range []struct {
		name string
		dark bool
	}{{"dark", true}, {"light", false}} {
		t.Run(tc.name, func(t *testing.T) {
			f := &launcherFixture{state: NewState(), agents: standardAgents(), models: map[string]LauncherModels{
				"claude":      {Models: claudeModels},
				"codex":       {Status: uikit.ModelsLoading},
				"antigravity": {Status: uikit.ModelsSignedOut},
				"pi":          {},
			}}
			// Stock Orca hosts start a terminal agent as it is; only a chat takes picks.
			f.agents[4].Terminal = LaunchSupport{}
			f.models["omp"] = LauncherModels{Models: []LauncherModel{
				{ID: "anthropic/claude-opus", Label: "Claude Opus", Description: "anthropic", Efforts: claudeEfforts},
				{ID: "devin/claude-fable-5", Label: "Claude Fable 5", Description: "devin", Efforts: claudeEfforts},
				{ID: "anthropic/claude-fable-5", Label: "Claude Fable 5", Description: "anthropic", Efforts: claudeEfforts},
				{ID: "devin/gpt-5.6-sol", Label: "GPT-5.6 Sol", Description: "devin"},
			}}
			tester := f.tester(t, tc.dark, 820)
			f.open(t, tester)
			for _, want := range []string{"Terminal", "Browser", "Agents", "Claude", "OpenCode", "Split Pane Right", "Split Pane Down", "Zoom Pane", "Open Project Folder…"} {
				if !tester.HasText(want) {
					t.Fatalf("popover is missing %q: %v", want, tester.Texts())
				}
			}
			saveLauncherSnapshot(t, "launcher-popover-"+tc.name, tester)

			moveTo(t, tester, "Claude")
			saveLauncherSnapshot(t, "launcher-setup-claude-"+tc.name, tester)
			moveTo(t, tester, "Launch terminal")
			click(t, tester, "Opus")
			f.state.launcher.draft("claude").effort = "xhigh"
			f.state.launcher.draft("claude").rev.Touch()
			click(t, tester, "Fast")
			click(t, tester, "Prompt")
			tester.Type("Find why the nightly build is slow")
			saveLauncherSnapshot(t, "launcher-setup-claude-picked-"+tc.name, tester)
			key(tester, ui.Shift, ui.KeyTab)
			saveLauncherSnapshot(t, "launcher-setup-claude-fast-focused-"+tc.name, tester)
			key(tester, ui.Shift, ui.KeyTab)
			saveLauncherSnapshot(t, "launcher-setup-claude-effort-focused-"+tc.name, tester)

			for agent, want := range map[string]string{
				"Codex":       "Loading models…",
				"Antigravity": "Sign in to Antigravity to load its models.",
				"Pi":          "Pi lists no models. It starts on its own default.",
			} {
				moveTo(t, tester, agent)
				if !tester.HasText(want) || tester.HasText("Search "+agent+" models…") {
					t.Fatalf("%s panel should say %q and list nothing: %v", agent, want, tester.Texts())
				}
				saveLauncherSnapshot(t, "launcher-setup-"+f.agentID(agent)+"-"+tc.name, tester)
			}

			moveTo(t, tester, "OMP")
			moveTo(t, tester, "Launch terminal")
			// The same model under two providers is told apart by its heading.
			if !tester.HasText("Anthropic") || !tester.HasText("Devin") {
				t.Fatalf("OMP's models are not grouped by provider: %v", tester.Texts())
			}
			saveLauncherSnapshot(t, "launcher-setup-omp-providers-"+tc.name, tester)
			click(t, tester, "Claude Opus")
			click(t, tester, "Prompt")
			tester.Type("Summarize the open pull requests")
			saveLauncherSnapshot(t, "launcher-setup-chat-only-picks-"+tc.name, tester)

			// The host stopped listing the model picked for Claude.
			f.models["claude"] = LauncherModels{Models: slices.Concat(claudeModels[:1], claudeModels[2:])}
			f.rev.Touch()
			moveTo(t, tester, "Claude")
			saveLauncherSnapshot(t, "launcher-setup-unlisted-model-"+tc.name, tester)
		})
	}
}

// The setup panel has to stay on screen when the + button sits near the
// window's far edge.
func TestLauncherSetupPanelFitsNarrowWindow(t *testing.T) {
	f := claudeFixture()
	const width = 620
	tester := f.tester(t, true, width)
	f.open(t, tester)
	moveTo(t, tester, "Claude")
	tester.Advance(400 * time.Millisecond)
	tester.Frame()
	panel, ok := tester.AccessByRole(ui.RoleMenu, "Claude")
	terminal, _ := tester.AccessByRole(ui.RoleButton, "Launch terminal")
	// A panel cut off by the window would show its buttons narrower than itself.
	if !ok || panel.Bounds.X+panel.Bounds.W > width || terminal.Bounds.W < panel.Bounds.W-2*setupPadX-1 {
		t.Fatalf("the panel runs off the window: panel %+v, Launch terminal %+v", panel.Bounds, terminal.Bounds)
	}
	saveLauncherSnapshot(t, "launcher-setup-narrow-window", tester)
}

func TestLauncherRowsRunAndClose(t *testing.T) {
	f := claudeFixture()
	tester := f.tester(t, true, 820)
	for _, tc := range []struct{ label, ran string }{
		{"Browser", "browser"},
		{"Split Pane Down", "split-down"},
		{"Open Project Folder…", "open-folder"},
	} {
		f.open(t, tester)
		click(t, tester, tc.label)
		if !slices.Contains(f.ran, tc.ran) || f.state.launcher.open.Peek() {
			t.Fatalf("%s: ran %v, popover open %v", tc.label, f.ran, f.state.launcher.open.Peek())
		}
	}
}

func TestLauncherAgentRowLaunchesTerminalAsItIs(t *testing.T) {
	f := claudeFixture()
	// A draft with picks must not leak into a plain row click.
	f.state.launcher.draft("claude").model = "opus"
	tester := f.tester(t, true, 820)
	for _, agent := range []string{"OpenCode", "Claude"} {
		f.open(t, tester)
		click(t, tester, agent)
		if f.state.launcher.open.Peek() {
			t.Fatalf("clicking %s left the popover open", agent)
		}
	}
	if want := []string{"terminal:opencode", "terminal:claude"}; !slices.Equal(f.launched, want) {
		t.Fatalf("launched %v, want %v", f.launched, want)
	}
	for _, picks := range f.picks {
		if picks != (LaunchPicks{}) {
			t.Fatalf("a row click carried picks: %+v", picks)
		}
	}
}

// Settings can have an agent open as a chat: its row then starts a chat, the
// chat is the solid button on plain Enter, and the terminal takes the modifier.
func TestLauncherOpensAnAgentOnItsDefaultSurface(t *testing.T) {
	chatFirst := func() *launcherFixture {
		f := claudeFixture()
		f.agents[0].DefaultChat = true
		return f
	}
	f := chatFirst()
	f.state.launcher.draft("claude").model = "opus"
	tester := f.tester(t, true, 820)
	for _, agent := range []string{"Claude", "Codex"} {
		f.open(t, tester)
		click(t, tester, agent)
	}
	if want := []string{"chat:claude", "terminal:codex"}; !slices.Equal(f.launched, want) {
		t.Fatalf("row clicks launched %v, want %v", f.launched, want)
	}
	if f.picks[0] != (LaunchPicks{}) {
		t.Fatalf("a row click carried picks: %+v", f.picks[0])
	}

	for _, tc := range []struct {
		name string
		mods ui.Modifiers
		want string
	}{
		{"Enter", 0, "chat:claude"},
		{"the modifier with Enter", ui.Cmd, "terminal:claude"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := chatFirst()
			tester := f.tester(t, true, 820)
			f.setup(t, tester, "Claude")
			saveLauncherSnapshot(t, "launcher-setup-chat-default-dark", tester)
			// The default surface is the last button, as in Orca.
			chat, _ := tester.Find("Launch chat")
			terminal, _ := tester.Find("Launch terminal")
			if chat.X <= terminal.X {
				t.Fatalf("Launch chat at x=%v is not after Launch terminal at x=%v", chat.X, terminal.X)
			}
			key(tester, tc.mods, ui.KeyEnter)
			if !slices.Equal(f.launched, []string{tc.want}) {
				t.Fatalf("launched %v, want %v", f.launched, tc.want)
			}
		})
	}
}

// The host's answers arrive while the popover shows and shift its rows:
// the open setup panel has to stay with its agent, focus and all.
func TestLauncherSetupPanelStaysWithItsAgentAsRowsChange(t *testing.T) {
	f := claudeFixture()
	f.agents = f.agents[:3] // Claude, Codex, Antigravity
	f.models["codex"] = LauncherModels{Models: []LauncherModel{{ID: "gpt-5.5", Label: "GPT-5.5"}}}
	tester := f.tester(t, true, 820)
	f.setup(t, tester, "Codex")
	tester.Type("gpt")
	tester.Frame()

	f.shells = []string{"PowerShell", "Git Bash"}
	f.agents = append([]LauncherAgent{{ID: "amp", Name: "Amp", Terminal: allPicks}}, f.agents...)
	f.rev.Touch()
	tester.Frame()
	tester.Frame()
	if f.state.launcher.panel != "codex" || !tester.Focused("Search Codex models…") {
		t.Fatalf("after the rows shifted the panel is %q, Codex search focused %v", f.state.launcher.panel, tester.Focused("Search Codex models…"))
	}
	tester.Type("-5")
	tester.Frame()
	if got := f.state.launcher.draft("codex").search; got != "gpt-5" {
		t.Fatalf("typing went astray after the rows shifted: Codex search is %q", got)
	}
	if codex, ok := tester.AccessByRole(ui.RoleMenuItem, "Codex"); !ok || !codex.Expanded {
		t.Fatalf("Codex row is not the one showing its panel: %+v", codex)
	}
}

// A launch reports back later, and may be refused: the prompt has to
// survive until the host has taken it.
func TestLauncherKeepsThePromptUntilTheLaunchStarted(t *testing.T) {
	f := claudeFixture()
	f.hold = true
	tester := f.tester(t, true, 820)
	d := f.setup(t, tester, "Claude")
	click(t, tester, "Prompt")
	tester.Type("first try")
	key(tester, ui.Cmd, ui.KeyEnter)
	if f.state.launcher.open.Peek() || len(f.pending) != 1 {
		t.Fatalf("after the launch: popover open %v, %d launches pending", f.state.launcher.open.Peek(), len(f.pending))
	}

	// The host refused (it never reports a start): the prompt is still there.
	f.setup(t, tester, "Claude")
	if prompt, ok := tester.AccessByRole(ui.RoleTextField, "Prompt"); !ok || prompt.Value != "first try" {
		t.Fatalf("the reopened panel shows prompt %q, want the one that was not taken", prompt.Value)
	}
	click(t, tester, "Launch terminal")
	if len(f.pending) != 2 || f.picks[1].Prompt != "first try" {
		t.Fatalf("second launch: %d pending, picks %+v", len(f.pending), f.picks)
	}
	f.pending[1]()
	tester.Frame()
	if d.prompt.String() != "" {
		t.Fatalf("the prompt %q stayed after its launch started", d.prompt.String())
	}

	// A prompt typed while an earlier launch is still starting is a new one.
	f.setup(t, tester, "Claude")
	click(t, tester, "Prompt")
	tester.Type("next task")
	tester.Frame()
	f.pending[0]()
	tester.Frame()
	if d.prompt.String() != "next task" {
		t.Fatalf("a late start of an earlier launch changed the new prompt to %q", d.prompt.String())
	}
}

// A model remembered from an earlier list may be gone from the host: it is
// shown as such, and nothing launches on it.
func TestLauncherDoesNotLaunchOnAModelTheHostStoppedListing(t *testing.T) {
	f := claudeFixture()
	f.state.launcher.draft("claude").model = "opus-retired"
	tester := f.tester(t, true, 820)
	d := f.setup(t, tester, "Claude")
	reason := "opus-retired is not in the list any more. Pick another model or Default."
	if !tester.HasText(reason) || !tester.HasText("Not in the list") {
		t.Fatalf("the unlisted model is not explained: %v", tester.Texts())
	}
	for _, label := range []string{"Launch chat", "Launch terminal"} {
		if button, ok := tester.AccessByRole(ui.RoleButton, label); !ok || !button.Disabled {
			t.Fatalf("%s should be disabled: %+v", label, button)
		}
	}
	key(tester, 0, ui.KeyEnter)
	key(tester, ui.Cmd, ui.KeyEnter)
	if len(f.launched) != 0 || !f.state.launcher.open.Peek() {
		t.Fatalf("launched %v on an unlisted model; popover open %v", f.launched, f.state.launcher.open.Peek())
	}
	click(t, tester, "Default")
	if d.model != "" || tester.HasText(reason) || tester.HasText("Not in the list") {
		t.Fatalf("after picking Default: model %q, texts %v", d.model, tester.Texts())
	}
	click(t, tester, "Launch chat")
	if !slices.Equal(f.launched, []string{"chat:claude"}) || f.picks[0] != (LaunchPicks{}) {
		t.Fatalf("launched %v on %+v", f.launched, f.picks)
	}
}

func TestLauncherWithoutAgentsSaysWhy(t *testing.T) {
	f := &launcherFixture{state: NewState(), note: "Checking installed agents…"}
	tester := f.tester(t, true, 820)
	f.open(t, tester)
	if !tester.HasText("Checking installed agents…") || !tester.HasText("Browser") {
		t.Fatalf("popover: %v", tester.Texts())
	}
}

func TestLauncherSetupLaunchesOnPicksAndRemembersThem(t *testing.T) {
	f := claudeFixture()
	tester := f.tester(t, true, 820)
	d := f.setup(t, tester, "Claude")
	if !tester.Focused("Search Claude models…") {
		t.Fatal("the model search is not focused in the open panel")
	}
	if _, offered := tester.AccessByRole(ui.RoleSwitch, "Fast mode"); offered {
		t.Fatal("Fast is offered for the default model, which does not support it")
	}
	click(t, tester, "Opus")
	slider, ok := tester.AccessByRole(ui.RoleSlider, "Effort")
	if !ok {
		t.Fatal("no effort slider for Opus")
	}
	// Stops are Default, Low, Med, High, XHigh, Max: the fourth is High.
	tester.ClickAt(ui.Point{X: slider.Bounds.X + uikit.StopSliderThumb/2 + (slider.Bounds.W-uikit.StopSliderThumb)*3/5, Y: slider.Bounds.Y + slider.Bounds.H/2})
	tester.Frame()
	click(t, tester, "Fast")
	click(t, tester, "Prompt")
	tester.Type("fix the build")
	tester.Frame()
	click(t, tester, "Launch terminal")

	want := LaunchPicks{Model: "opus", Effort: "high", Fast: true, Prompt: "fix the build"}
	if !slices.Equal(f.launched, []string{"terminal:claude"}) || f.picks[0] != want {
		t.Fatalf("launched %v on %+v, want the terminal on %+v", f.launched, f.picks, want)
	}
	if f.state.launcher.open.Peek() {
		t.Fatal("the popover stayed open after the launch")
	}

	// Reopened, the panel shows the last picks and an empty prompt.
	f.setup(t, tester, "Claude")
	if opus, ok := tester.AccessByRole(ui.RoleMenuItemRadio, "Opus"); !ok || !opus.Checked {
		t.Fatalf("Opus is not checked after reopening: %+v", opus)
	}
	if slider, _ := tester.AccessByRole(ui.RoleSlider, "Effort"); slider.Value != "High" {
		t.Fatalf("effort reads %q after reopening, want High", slider.Value)
	}
	if !d.fast || d.prompt.String() != "" {
		t.Fatalf("after a launch: fast %v, prompt %q", d.fast, d.prompt.String())
	}
	click(t, tester, "Launch chat")
	if want := (LaunchPicks{Model: "opus", Effort: "high", Fast: true}); f.launched[1] != "chat:claude" || f.picks[1] != want {
		t.Fatalf("chat launched as %v on %+v, want %+v", f.launched, f.picks[1], want)
	}
}

func TestLauncherSetupKeys(t *testing.T) {
	t.Run("Enter in the search launches the terminal", func(t *testing.T) {
		f := claudeFixture()
		tester := f.tester(t, true, 820)
		f.setup(t, tester, "Claude")
		key(tester, 0, ui.KeyEnter)
		if !slices.Equal(f.launched, []string{"terminal:claude"}) || f.picks[0] != (LaunchPicks{}) {
			t.Fatalf("launched %v on %+v", f.launched, f.picks)
		}
	})
	t.Run("the modifier with Enter launches a chat", func(t *testing.T) {
		f := claudeFixture()
		tester := f.tester(t, true, 820)
		f.setup(t, tester, "Claude")
		key(tester, ui.Cmd, ui.KeyEnter)
		if !slices.Equal(f.launched, []string{"chat:claude"}) {
			t.Fatalf("launched %v", f.launched)
		}
	})
	t.Run("arrows move in the model list and Enter picks before it launches", func(t *testing.T) {
		f := claudeFixture()
		tester := f.tester(t, true, 820)
		d := f.setup(t, tester, "Claude")
		key(tester, 0, ui.KeyDown)
		key(tester, 0, ui.KeyDown)
		key(tester, 0, ui.KeyEnter)
		if d.model != "opus" || len(f.launched) != 0 {
			t.Fatalf("after Down, Down, Enter: model %q, launched %v", d.model, f.launched)
		}
		key(tester, 0, ui.KeyEnter)
		if !slices.Equal(f.launched, []string{"terminal:claude"}) || f.picks[0].Model != "opus" {
			t.Fatalf("launched %v on %+v", f.launched, f.picks)
		}
	})
	t.Run("typing filters the list and Enter picks the match", func(t *testing.T) {
		f := claudeFixture()
		tester := f.tester(t, true, 820)
		d := f.setup(t, tester, "Claude")
		tester.Type("HAI")
		tester.Frame()
		if tester.HasText("Opus") || !tester.HasText("Haiku") {
			t.Fatalf("search for HAI shows %v", tester.Texts())
		}
		key(tester, 0, ui.KeyEnter)
		if d.model != "haiku" {
			t.Fatalf("picked %q, want haiku", d.model)
		}
	})
	t.Run("Enter in the prompt adds a line; with the modifier it launches a chat", func(t *testing.T) {
		f := claudeFixture()
		tester := f.tester(t, true, 820)
		d := f.setup(t, tester, "Claude")
		click(t, tester, "Prompt")
		tester.Type("first")
		key(tester, 0, ui.KeyEnter)
		tester.Type("second")
		tester.Frame()
		if len(f.launched) != 0 || d.prompt.String() != "first\nsecond" {
			t.Fatalf("launched %v, prompt %q", f.launched, d.prompt.String())
		}
		key(tester, ui.Cmd, ui.KeyEnter)
		if !slices.Equal(f.launched, []string{"chat:claude"}) || f.picks[0].Prompt != "first\nsecond" {
			t.Fatalf("launched %v on %+v", f.launched, f.picks)
		}
	})
	t.Run("a panel reopened after a launch from the prompt starts on its search again", func(t *testing.T) {
		f := claudeFixture()
		tester := f.tester(t, true, 820)
		f.setup(t, tester, "Claude")
		click(t, tester, "Prompt")
		tester.Type("first task")
		key(tester, ui.Cmd, ui.KeyEnter)
		f.setup(t, tester, "Claude")
		key(tester, 0, ui.KeyEnter)
		if want := []string{"chat:claude", "terminal:claude"}; !slices.Equal(f.launched, want) {
			t.Fatalf("launched %v, want %v", f.launched, want)
		}
	})
	t.Run("Tab walks the panel's controls to the prompt instead of closing the popover", func(t *testing.T) {
		f := claudeFixture()
		tester := f.tester(t, true, 820)
		d := f.setup(t, tester, "Claude")
		click(t, tester, "Opus")
		key(tester, 0, ui.KeyTab) // effort
		key(tester, 0, ui.KeyRight)
		key(tester, 0, ui.KeyRight)
		key(tester, 0, ui.KeyTab) // Fast
		key(tester, 0, ui.KeySpace)
		key(tester, 0, ui.KeyTab) // prompt
		tester.Type("from the keys")
		tester.Frame()
		if !f.state.launcher.open.Peek() || d.effort != "medium" || !d.fast || d.prompt.String() != "from the keys" {
			t.Fatalf("open %v, effort %q, fast %v, prompt %q", f.state.launcher.open.Peek(), d.effort, d.fast, d.prompt.String())
		}
		key(tester, ui.Shift, ui.KeyTab)
		key(tester, ui.Shift, ui.KeyTab)
		key(tester, ui.Shift, ui.KeyTab)
		if !tester.Focused("Search Claude models…") {
			t.Fatal("Shift+Tab did not walk back to the model search")
		}
	})
	t.Run("the keys open the panel on its search, and Escape closes it before the popover", func(t *testing.T) {
		f := claudeFixture()
		tester := f.tester(t, true, 820)
		f.open(t, tester)
		for range 3 { // Terminal, Browser, Claude
			key(tester, 0, ui.KeyDown)
		}
		key(tester, 0, ui.KeyRight)
		tester.Frame()
		if f.state.launcher.panel != "claude" || !tester.Focused("Search Claude models…") {
			t.Fatalf("panel %q, search focused %v", f.state.launcher.panel, tester.Focused("Search Claude models…"))
		}
		key(tester, 0, ui.KeyEscape)
		if f.state.launcher.panel != "" || !f.state.launcher.open.Peek() {
			t.Fatalf("first Escape: panel %q, popover open %v", f.state.launcher.panel, f.state.launcher.open.Peek())
		}
		key(tester, 0, ui.KeyEscape)
		if f.state.launcher.open.Peek() {
			t.Fatal("second Escape left the popover open")
		}
	})
}

// A stock Orca host starts a terminal agent as it is: picks reach only a
// chat, and a typed prompt leaves the terminal nothing it could do with it.
func TestLauncherTerminalThatTakesNoPicks(t *testing.T) {
	f := claudeFixture()
	f.agents[0].Terminal = LaunchSupport{}
	tester := f.tester(t, true, 820)
	d := f.setup(t, tester, "Claude")
	click(t, tester, "Opus")
	if !tester.HasText("A terminal starts without the model picked here.") {
		t.Fatalf("no word that the terminal skips the model: %v", tester.Texts())
	}
	click(t, tester, "Prompt")
	tester.Type("explain this repo")
	tester.Frame()
	if !tester.HasText(setup{agent: f.agents[0], draft: d}.terminalBlocked()) {
		t.Fatalf("no reason shown for the disabled terminal launch: %v", tester.Texts())
	}
	if button, ok := tester.AccessByRole(ui.RoleButton, "Launch terminal"); !ok || !button.Disabled {
		t.Fatalf("Launch terminal should be disabled: %+v", button)
	}
	if err := tester.Click("Launch terminal"); err == nil {
		tester.Frame()
	}
	if len(f.launched) != 0 {
		t.Fatalf("a blocked terminal launched: %v", f.launched)
	}
	key(tester, ui.Cmd, ui.KeyEnter)
	if want := (LaunchPicks{Model: "opus", Prompt: "explain this repo"}); !slices.Equal(f.launched, []string{"chat:claude"}) || f.picks[0] != want {
		t.Fatalf("launched %v on %+v, want a chat on %+v", f.launched, f.picks, want)
	}
}

func newSetup(agent LauncherAgent, models ...LauncherModel) setup {
	return setup{agent: agent, models: LauncherModels{Models: models}, draft: &agentDraft{}}
}

func rowLabels(rows []modelRow) []string {
	labels := make([]string, len(rows))
	for i, row := range rows {
		labels[i] = row.label
	}
	return labels
}

func TestSetupModelFilter(t *testing.T) {
	st := newSetup(LauncherAgent{ID: "codex", Name: "Codex", Chat: true},
		LauncherModel{ID: "gpt-5.6-sol", Label: "GPT-5.6 Sol"},
		LauncherModel{ID: "gpt-5.5", Label: "GPT-5.5", IsDefault: true},
		LauncherModel{ID: "o-mini-fast", Label: "Mini"},
	)
	for _, tc := range []struct {
		search string
		want   []string
	}{
		{"", []string{"Default", "GPT-5.6 Sol", "GPT-5.5", "Mini"}},
		{"sol", []string{"GPT-5.6 Sol"}},
		{"  GPT ", []string{"GPT-5.6 Sol", "GPT-5.5"}},
		{"FAST", []string{"Mini"}}, // by id
		{"def", []string{"Default"}},
		{"nothing", nil},
	} {
		st.draft.search = tc.search
		if got := rowLabels(st.rows()); !slices.Equal(got, tc.want) {
			t.Errorf("search %q lists %v, want %v", tc.search, got, tc.want)
		}
	}
	st.draft.search = ""
	if rows := st.rows(); rows[0].detail != "Uses GPT-5.5" {
		t.Errorf("Default row says %q, want the agent's default model", rows[0].detail)
	}
	// An agent that lists one model under several providers gets its rows
	// grouped by provider, and a search can name both.
	routed := newSetup(LauncherAgent{ID: "omp", Name: "OMP", Chat: true},
		LauncherModel{ID: "anthropic/claude-fable-5", Label: "Claude Fable 5"},
		LauncherModel{ID: "devin/claude-fable-5", Label: "Claude Fable 5"},
		LauncherModel{ID: "anthropic/claude-haiku-4-5", Label: "Claude Haiku 4.5"},
	)
	var listed []string
	for _, row := range routed.rows()[1:] {
		listed = append(listed, row.group+":"+row.label+":"+row.detail)
	}
	if want := []string{"anthropic:Claude Fable 5:claude-fable-5", "anthropic:Claude Haiku 4.5:claude-haiku-4-5", "devin:Claude Fable 5:claude-fable-5"}; !slices.Equal(listed, want) {
		t.Errorf("provider groups: %v, want %v", listed, want)
	}
	routed.draft.search = "fable devin"
	if rows := routed.rows(); len(rows) != 1 || rows[0].id != "devin/claude-fable-5" {
		t.Errorf("a search naming model and provider lists %+v", rows)
	}
	// A remembered pick the host stopped listing can still be seen and changed.
	st.draft.model = "gpt-4-retired"
	if got := rowLabels(st.rows()); !slices.Contains(got, "gpt-4-retired") {
		t.Errorf("an unlisted pick is hidden: %v", got)
	}
}

func effortLabels(stops []LauncherEffort) []string {
	labels := make([]string, len(stops))
	for i, stop := range stops {
		labels[i] = stop.Label
	}
	return labels
}

func TestSetupEffortFollowsTheModel(t *testing.T) {
	st := newSetup(LauncherAgent{ID: "claude", Name: "Claude", Chat: true, Terminal: allPicks}, claudeModels...)
	st.models.Models = append(st.models.Models, LauncherModel{ID: "wide", Label: "Wide", Efforts: []LauncherEffort{
		{Value: "minimal", Label: "Minimal"}, {Value: "ultra", Label: "Ultra"}, {Value: "custom"},
	}})

	// No pick: the default model's levels (Sonnet stops at High).
	if got, want := effortLabels(st.efforts()), []string{"Default", "Low", "Med", "High"}; !slices.Equal(got, want) {
		t.Fatalf("default model stops %v, want %v", got, want)
	}
	st.pickModel("fable")
	if got, want := effortLabels(st.efforts()), []string{"Default", "Low", "Med", "High", "XHigh", "Max"}; !slices.Equal(got, want) {
		t.Fatalf("Fable stops %v, want %v", got, want)
	}
	st.draft.effort = "max"
	st.pickModel("opus")
	if st.draft.effort != "max" {
		t.Fatalf("effort %q was dropped although Opus offers max", st.draft.effort)
	}
	st.pickModel("")
	if st.draft.effort != "" {
		t.Fatalf("effort %q survived a model that does not offer it", st.draft.effort)
	}
	st.pickModel("haiku")
	if stops := st.efforts(); stops != nil {
		t.Fatalf("Haiku takes no effort, got stops %v", stops)
	}
	st.pickModel("wide")
	if got, want := effortLabels(st.efforts()), []string{"Default", "Min", "Ultra", "custom"}; !slices.Equal(got, want) {
		t.Fatalf("stops %v, want %v", got, want)
	}

	// Before the host has listed models, a remembered effort is kept.
	waiting := setup{agent: st.agent, models: LauncherModels{Status: uikit.ModelsLoading}, draft: &agentDraft{model: "opus", effort: "high"}}
	waiting.settle()
	if waiting.draft.effort != "high" {
		t.Fatal("effort was dropped while the models were still loading")
	}
}

func TestSetupFastOnlyForModelsThatSupportIt(t *testing.T) {
	st := newSetup(LauncherAgent{ID: "claude", Name: "Claude", Chat: true, Terminal: allPicks}, claudeModels...)
	if st.offersFast() {
		t.Fatal("Fast offered for the default model, Sonnet")
	}
	st.pickModel("opus")
	if !st.offersFast() {
		t.Fatal("Fast not offered for Opus")
	}
	st.draft.fast = true
	st.pickModel("fable")
	if st.offersFast() || st.draft.fast {
		t.Fatalf("Fast offered %v, still on %v after moving to Fable", st.offersFast(), st.draft.fast)
	}
}

func TestSetupPicksPerSurface(t *testing.T) {
	draft := func() *agentDraft {
		d := &agentDraft{model: "opus", effort: "high", fast: true}
		d.prompt.Set("  ship it \n")
		return d
	}
	models := LauncherModels{Models: claudeModels}
	full := LaunchPicks{Model: "opus", Effort: "high", Fast: true, Prompt: "ship it"}
	for _, tc := range []struct {
		name     string
		terminal LaunchSupport
		want     LaunchPicks
		blocked  bool
		skips    string
	}{
		{"takes everything", allPicks, full, false, ""},
		{"no prompt", LaunchSupport{Model: true, Effort: true, Fast: true}, LaunchPicks{Model: "opus", Effort: "high", Fast: true}, true, ""},
		{"model only", LaunchSupport{Model: true, Prompt: true}, LaunchPicks{Model: "opus", Prompt: "ship it"}, false, "A terminal starts without the effort and Fast picked here."},
		{"nothing", LaunchSupport{}, LaunchPicks{}, true, "A terminal starts without the model, effort and Fast picked here."},
	} {
		st := setup{agent: LauncherAgent{ID: "claude", Name: "Claude", Chat: true, Terminal: tc.terminal}, models: models, draft: draft()}
		if got := st.terminalPicks(); got != tc.want {
			t.Errorf("%s: terminal picks %+v, want %+v", tc.name, got, tc.want)
		}
		if got := st.chatPicks(); got != full {
			t.Errorf("%s: chat picks %+v, want %+v", tc.name, got, full)
		}
		if got := st.terminalBlocked() != ""; got != tc.blocked {
			t.Errorf("%s: terminal blocked %v, want %v", tc.name, got, tc.blocked)
		}
		if got := st.terminalSkips(); got != tc.skips {
			t.Errorf("%s: skips %q, want %q", tc.name, got, tc.skips)
		}
	}

	// Picks remembered from before stay off a launch while the host has not
	// listed models: the panel cannot show them yet.
	unlisted := setup{agent: LauncherAgent{ID: "claude", Name: "Claude", Chat: true, Terminal: allPicks}, models: LauncherModels{Status: uikit.ModelsLoading}, draft: draft()}
	if got, want := unlisted.chatPicks(), (LaunchPicks{Prompt: "ship it"}); got != want || unlisted.terminalPicks() != want || unlisted.draft.model != "opus" {
		t.Errorf("before models are listed: chat %+v, terminal %+v, remembered model %q", got, unlisted.terminalPicks(), unlisted.draft.model)
	}

	// A model the host no longer lists is never sent, on either surface.
	stale := setup{agent: unlisted.agent, models: models, draft: draft()}
	stale.draft.model = "opus-retired"
	stale.settle()
	if stale.chatPicks().Model != "" || stale.terminalPicks().Model != "" || stale.launchBlocked() == "" || stale.terminalBlocked() == "" {
		t.Errorf("unlisted model: chat %+v, terminal %+v, blocked %q", stale.chatPicks(), stale.terminalPicks(), stale.launchBlocked())
	}
	stale.seatCursor()
	if stale.onEnter(true) != setupNone || stale.onEnter(false) != setupNone {
		t.Error("Enter launched on an unlisted model")
	}

	// Without a chat, picks the terminal cannot take are not offered at all.
	terminalOnly := setup{agent: LauncherAgent{ID: "amp", Name: "Amp", Terminal: LaunchSupport{Model: true}}, models: models, draft: &agentDraft{}}
	terminalOnly.pickModel("opus")
	if terminalOnly.efforts() != nil || terminalOnly.offersFast() || terminalOnly.offersPrompt() || !terminalOnly.offersModels() {
		t.Fatalf("a model-only terminal offers efforts %v, fast %v, prompt %v, models %v",
			terminalOnly.efforts(), terminalOnly.offersFast(), terminalOnly.offersPrompt(), terminalOnly.offersModels())
	}
}

func TestSetupEnterRouting(t *testing.T) {
	chatAgent := LauncherAgent{ID: "claude", Name: "Claude", Chat: true, Terminal: LaunchSupport{Model: true}}
	terminalAgent := LauncherAgent{ID: "amp", Name: "Amp", Terminal: allPicks}

	st := newSetup(chatAgent, claudeModels...)
	if got := st.onEnter(false); got != setupLaunchTerminal {
		t.Fatalf("Enter on the picked model: %v, want a terminal launch", got)
	}
	if got := st.onEnter(true); got != setupLaunchChat {
		t.Fatalf("modifier+Enter: %v, want a chat launch", got)
	}
	st.moveCursor(2) // Default, Fable, Opus
	if got := st.onEnter(false); got != setupPickModel || st.draft.model != "opus" {
		t.Fatalf("Enter on another row: %v with model %q, want Opus picked", got, st.draft.model)
	}
	if got := st.onEnter(false); got != setupLaunchTerminal {
		t.Fatalf("Enter after the pick: %v, want a terminal launch", got)
	}
	st.draft.prompt.Set("hello")
	if got := st.onEnter(false); got != setupNone {
		t.Fatalf("Enter with a prompt the terminal cannot take: %v, want nothing", got)
	}
	if got := st.onEnter(true); got != setupLaunchChat {
		t.Fatalf("modifier+Enter with a prompt: %v, want a chat launch", got)
	}
	if got := newSetup(terminalAgent).onEnter(true); got != setupNone {
		t.Fatalf("modifier+Enter for an agent without chat: %v, want nothing", got)
	}
	if got := newSetup(terminalAgent).onEnter(false); got != setupLaunchTerminal {
		t.Fatalf("Enter for an agent without models: %v, want a terminal launch", got)
	}

	// With the chat as the default surface the two keys trade places, and a
	// prompt the terminal cannot take blocks only the terminal.
	chatAgent.DefaultChat = true
	st = newSetup(chatAgent, claudeModels...)
	st.moveCursor(2)
	if got := st.onEnter(false); got != setupPickModel {
		t.Fatalf("chat default, Enter on another row: %v, want the model picked", got)
	}
	if got := st.onEnter(false); got != setupLaunchChat {
		t.Fatalf("chat default, Enter after the pick: %v, want a chat launch", got)
	}
	if got := st.onEnter(true); got != setupLaunchTerminal {
		t.Fatalf("chat default, modifier+Enter: %v, want a terminal launch", got)
	}
	st.draft.prompt.Set("hello")
	if got := st.onEnter(true); got != setupNone {
		t.Fatalf("chat default, modifier+Enter with a prompt the terminal cannot take: %v, want nothing", got)
	}
	if got := st.onEnter(false); got != setupLaunchChat {
		t.Fatalf("chat default, Enter with a prompt: %v, want a chat launch", got)
	}
}

func TestLauncherAgentSetupAvailability(t *testing.T) {
	for _, tc := range []struct {
		agent LauncherAgent
		want  bool
	}{
		{LauncherAgent{ID: "a"}, false},
		{LauncherAgent{ID: "b", Chat: true}, true},
		{LauncherAgent{ID: "c", Terminal: LaunchSupport{Prompt: true}}, true},
	} {
		if got := tc.agent.HasSetup(); got != tc.want {
			t.Errorf("%+v: HasSetup %v, want %v", tc.agent, got, tc.want)
		}
	}
	// A plain agent row is a menu item that launches; it opens no panel.
	f := &launcherFixture{state: NewState(), agents: []LauncherAgent{{ID: "opencode", Name: "OpenCode"}}}
	tester := f.tester(t, true, 820)
	f.open(t, tester)
	moveTo(t, tester, "OpenCode")
	if f.state.launcher.panel != "" || tester.HasText("Launch terminal") {
		t.Fatalf("an agent with nothing to set up opened a panel: %v", tester.Texts())
	}
}

// The way from a row to its panel can cross the rows below it.
func TestLauncherSetupPanelStaysOpenAsThePointerHeadsForIt(t *testing.T) {
	f := claudeFixture()
	tester := f.tester(t, true, 820)
	f.open(t, tester)
	tester.Advance(time.Second)
	moveTo(t, tester, "Claude")
	claude, _ := tester.AccessByRole(ui.RoleMenuItem, "Claude")
	codex, _ := tester.AccessByRole(ui.RoleMenuItem, "Codex")
	from := claude.Bounds.Center()
	to := ui.Point{X: from.X + 90, Y: codex.Bounds.Y + 3}
	tester.MoveTo(from)
	tester.MoveTo(to)
	if f.state.launcher.panel != "claude" {
		t.Fatalf("crossing Codex toward the panel opened %q", f.state.launcher.panel)
	}
	tester.Advance(time.Second)
	if f.state.launcher.panel != "codex" {
		t.Fatalf("resting on Codex left %q open", f.state.launcher.panel)
	}
	moveTo(t, tester, "OpenCode")
	tester.Advance(time.Second)
	if f.state.launcher.panel != "" {
		t.Fatalf("a row without a panel left %q open", f.state.launcher.panel)
	}
}

func TestLauncherUnrelatedAnswerMakesNothing(t *testing.T) {
	f := claudeFixture()
	tester := f.tester(t, true, 820)
	f.setup(t, tester, "Claude")
	tester.Advance(time.Second)
	before := tester.Stats().Made
	f.rev.Touch()
	tester.Frame()
	if made := tester.Stats().Made - before; made != 0 {
		t.Fatalf("an answer that changed nothing made %d nodes", made)
	}
	f.state.launcher.draft("claude").rev.Touch()
	key(tester, 0, ui.KeyDown)
	if made := tester.Stats().Made - before; made != 0 {
		t.Fatalf("moving in the list made %d nodes", made)
	}
}
