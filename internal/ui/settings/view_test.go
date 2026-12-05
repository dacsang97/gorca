package settings

import (
	"testing"

	"github.com/dacsang97/gorca/internal/agenthooks"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestAgentHooksSettingsPageRendersStatesAndToggle(t *testing.T) {
	st := NewState()
	st.ActiveTab = TabAgentHooks
	st.AgentHooks = &agenthooks.SetupStatus{
		Enabled:        true,
		ReceiverActive: true,
		ReopenRequired: true,
		Notice:         "Reopen existing terminal tabs so running shells receive GOrca hook credentials.",
		Providers: []agenthooks.ProviderStatus{
			{Provider: agenthooks.ProviderCodex, DisplayName: "Codex", State: "approval_required", Version: "0.163.0", Detail: "Launch Codex and approve GOrca's hook prompt to finish setup."},
			{Provider: agenthooks.ProviderClaude, DisplayName: "Claude Code", State: "ready", Version: "2.1.302"},
			{Provider: agenthooks.ProviderPi, DisplayName: "Pi", State: "not_installed"},
			{Provider: agenthooks.ProviderOmp, DisplayName: "Oh My Pi", State: "unsupported", Version: "8.0.0", Detail: "Older than minimum supported 10.0.0."},
		},
	}

	var toggled *bool
	tester := ui.NewTester(func(c *ui.Context) {
		Render(c, st, state.RuntimeStatus{Connected: true, Owned: true}, theme.Dark, Callbacks{
			OnToggleHooks: func(enabled bool) {
				v := enabled
				toggled = &v
			},
		})
	}, 860, 680)

	for _, want := range []string{
		"Agent Hooks",
		"Enabled",
		"Reopen existing tabs",
		"Codex",
		"Approval required",
		"Claude Code",
		"Ready",
		"Pi",
		"Not installed",
		"Oh My Pi",
		"Unsupported",
	} {
		if !tester.HasText(want) {
			t.Fatalf("Settings Agent Hooks page missing %q; rendered texts: %v", want, tester.Texts())
		}
	}

	if err := tester.Click("Disable"); err != nil {
		t.Fatalf("Click Disable: %v", err)
	}
	if toggled == nil || *toggled != false {
		t.Fatalf("expected Disable button click to invoke OnToggleHooks(false), got %v", toggled)
	}

	// Remote server view disables local hook configuration cleanly.
	st.ActiveRemoteID = "rem_1"
	tester.Frame()
	if !tester.HasText("Local host only") {
		t.Fatalf("expected remote host guard on Agent Hooks page, got %v", tester.Texts())
	}
}

func TestEmbeddedTailnetSettings(t *testing.T) {
	st := NewState()
	st.ActiveTab = TabRuntime
	st.Tailnet = &orcarpc.TailnetStatus{State: "disabled"}
	const login = "https://login.tailscale.example/authorize"
	enabled, copied, signedOut, opened := false, false, false, ""
	var patch orcarpc.TailnetSettingsPatch
	tester := ui.NewTester(func(c *ui.Context) {
		Render(c, st, state.RuntimeStatus{Connected: true}, theme.Dark, Callbacks{
			OnSetTailnet:       func(on bool) { enabled = on },
			OnTailnetLogin:     func(url string) { opened = url },
			OnTailnetSignOut:   func() { signedOut = true },
			OnConfigureTailnet: func(p orcarpc.TailnetSettingsPatch) { patch = p },
			OnCopyTailnetLink:  func() { copied = true },
		})
	}, 820, 850)
	if err := tester.Click("Enable"); err != nil || !enabled {
		t.Fatalf("enable action: %v", err)
	}
	st.Tailnet = &orcarpc.TailnetStatus{Enabled: true, State: "needs-login", LoginURL: login}
	tester.Frame()
	if err := tester.Click("Open sign-in"); err != nil || opened != login || tester.HasText(login) {
		t.Fatalf("owner sign-in action failed or rendered the URL: %v", err)
	}
	const endpoint = "ws://100.99.88.77:6768"
	st.Tailnet = &orcarpc.TailnetStatus{
		Enabled: true, State: "running", Endpoint: endpoint,
		Account: "owner@example.com", Tailnet: "team.ts.net", Tags: "tag:orca",
		ControlServer: "Tailscale", PreferredHostname: "team-orcad",
	}
	tester.Frame()
	for _, want := range []string{endpoint, "Signed in to Tailscale", "owner@example.com", "team.ts.net", "tag:orca", "Tailscale", "team-orcad", "Serving"} {
		if !tester.HasText(want) {
			t.Fatalf("missing tailnet detail %q", want)
		}
	}
	if err := tester.Click("Off"); err != nil || patch.AccountOnly == nil || !*patch.AccountOnly {
		t.Fatalf("account restriction toggle: %v", err)
	}
	if err := tester.Click("Edit"); err != nil || st.TailnetHostnameDraft != "team-orcad" {
		t.Fatalf("hostname editor: %v", err)
	}
	st.TailnetHostnameDraft = "team-orcad-new"
	tester.Frame()
	if err := tester.Click("Save hostname"); err != nil || patch.Hostname == nil || *patch.Hostname != "team-orcad-new" {
		t.Fatalf("save hostname: %v", err)
	}
	if err := tester.Click("Cancel edit"); err != nil {
		t.Fatal(err)
	}
	if err := tester.Click("Copy desktop pairing link"); err != nil || !copied {
		t.Fatalf("desktop pairing action: %v", err)
	}
	if err := tester.Click("Disable"); err != nil || enabled {
		t.Fatalf("disable action: %v", err)
	}
	if err := tester.Click("Sign out…"); err != nil || signedOut {
		t.Fatalf("sign out was not gated on confirmation: %v", err)
	}
	if err := tester.Click("Cancel"); err != nil || signedOut || tester.HasText("Confirm sign-out") {
		t.Fatalf("could not cancel sign out: %v", err)
	}
	if err := tester.Click("Sign out…"); err != nil {
		t.Fatal(err)
	}
	if err := tester.Click("Confirm sign-out"); err != nil || !signedOut {
		t.Fatalf("confirmed sign-out action: %v", err)
	}
	st.ActiveRemoteID = "saved-remote"
	tester.Frame()
	if !tester.HasText("Local runtime only") || tester.HasText(endpoint) || tester.HasText("owner@example.com") || tester.HasText("Host Network Bind Policy") {
		t.Fatal("remote settings expose local tailnet credentials or controls")
	}
}

func TestRuntimeHelpersSettingsWhenDisconnected(t *testing.T) {
	st := NewState()
	st.ActiveRemoteID = "saved-remote"
	st.Helpers.Managed = true
	st.CanRestartHelpers = true
	var actions []string
	tester := ui.NewTester(func(c *ui.Context) {
		Render(c, st, state.RuntimeStatus{}, theme.Dark, Callbacks{
			OnHelperAction: func(action string) { actions = append(actions, action) },
		})
	}, 820, 620)

	requireText := func(labels ...string) {
		t.Helper()
		for _, label := range labels {
			if !tester.HasText(label) {
				t.Fatalf("missing %q in %v", label, tester.Texts())
			}
		}
	}
	clickAction := func(label, want string) {
		t.Helper()
		n := len(actions)
		if err := tester.Click(label); err != nil {
			t.Fatalf("Click %q: %v", label, err)
		}
		if len(actions) != n+1 || actions[n] != want {
			t.Fatalf("Click %q: actions = %v, want one new %q", label, actions, want)
		}
	}
	requireDisabled := func(labels ...string) {
		t.Helper()
		requireText(labels...)
		n := len(actions)
		for _, label := range labels {
			_ = tester.Click(label)
		}
		if len(actions) != n {
			t.Fatalf("disabled controls triggered actions: %v", actions[n:])
		}
	}

	if err := tester.Click("Runtime Helpers"); err != nil {
		t.Fatal(err)
	}
	requireText("Built in", "Downloadable helpers", "Not installed", "Not checked")
	if tester.HasText("Apply via Restart Orcad") {
		t.Fatal("restart shown before any changes are pending")
	}
	clickAction("Check for updates", "check")
	clickAction("Install", "install")

	st.Helpers.Installed, st.Helpers.Available = "v1.2.3", "v1.2.4"
	tester.Frame()
	requireText("v1.2.3", "v1.2.4", "Update available")
	clickAction("Update", "install")

	st.Helpers.Installed = st.Helpers.Available
	st.Helpers.RestartRequired = true
	tester.Frame()
	requireText("Up to date", "Changes pending")
	clickAction("Repair", "install")
	requireDisabled("Apply via Restart Orcad")
	st.ActiveRemoteID = ""
	tester.Frame()
	clickAction("Apply via Restart Orcad", "restart")

	st.Helpers.Busy = true
	tester.Frame()
	requireText("Working on runtime helpers…")
	requireDisabled("Check for updates", "Repair", "Apply via Restart Orcad")

	st.Helpers.Busy = false
	st.Helpers.Error = "Could not download helpers"
	st.CanRestartHelpers = false
	tester.Frame()
	requireText(st.Helpers.Error)
	requireDisabled("Apply via Restart Orcad")
	clickAction("Repair", "install")

	st.Helpers.Managed = false
	tester.Frame()
	requireDisabled("Check for updates", "Repair")
}

func TestSettingsHerdrSingleLayerAlignment(t *testing.T) {
	st := NewState()
	st.ActiveTab = TabAppearance
	tester := ui.NewTester(func(c *ui.Context) {
		Render(c, st, state.RuntimeStatus{Connected: true, Owned: true, PID: 1234, BindHost: "127.0.0.1", BindMode: "loopback"}, theme.Dark, Callbacks{})
	}, 820, 620)
	tester.Frame()

	// Both group headings ("Theme" and "Size and fonts") and both row titles ("Color mode" and "Terminal & editor font size")
	// must align strictly on their left X coordinates without nested tray offsets.
	h1, ok1 := tester.Find("Theme")
	h2, ok2 := tester.Find("Size and fonts")
	r1, ok3 := tester.Find("Color mode")
	r2, ok4 := tester.Find("Terminal & editor font size")
	if !ok1 || !ok2 || !ok3 || !ok4 {
		t.Fatalf("missing look elements: h1=%v h2=%v r1=%v r2=%v", ok1, ok2, ok3, ok4)
	}
	if h1.X != h2.X {
		t.Fatalf("group headings misaligned: Theme.X=%v vs SizeAndFonts.X=%v", h1.X, h2.X)
	}
	if r1.X != r2.X {
		t.Fatalf("setting rows misaligned: ColorMode.X=%v vs FontSize.X=%v", r1.X, r2.X)
	}

	st.ActiveTab = TabRuntime
	tester.Frame()
	connRow, okC := tester.Find("Connection")
	procRow, okP := tester.Find("Process")
	if !okC || !okP || connRow.X != procRow.X || connRow.X != r1.X {
		t.Fatalf("runtime rows misaligned: Connection=%+v Process=%+v wantX=%v", connRow, procRow, r1.X)
	}
}
