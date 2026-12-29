package settings

import (
	"errors"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/agenthooks"
	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/orcaskills"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func saveSettingsSnapshot(t *testing.T, name string, tester *ui.Tester) {
	t.Helper()
	dir := os.Getenv("GORCA_RENDER_SNAPSHOT_DIR")
	if dir == "" {
		return
	}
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

func TestAgentHooksSettingsPageRendersStatesAndToggle(t *testing.T) {
	st := NewState()
	st.ActiveTab = TabIntegrations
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
	tester := newTester(t, true, func() {
		Render(st, rx.Const(state.RuntimeStatus{Connected: true, Owned: true}), theme.Colors, Callbacks{
			OnToggleHooks: func(enabled bool) {
				v := enabled
				toggled = &v
			},
		})
	}, 860, 680)

	for _, want := range []string{
		"Integrations",
		"Orchestrator",
		"Agent hooks",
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

	// Hooks are this computer's: they stay configurable with another
	// machine's workspace open.
	st.ActiveRemoteID = "rem_1"
	refresh(st, tester)
	if tester.HasText("Local host only") || !tester.HasText("Report agent status and titles") {
		t.Fatalf("Agent Hooks depend on the active machine: %v", tester.Texts())
	}
}

func TestExperimentalProgramResume(t *testing.T) {
	if !orcad.ProgramResumeSupported() {
		t.Skip("requires an unelevated macOS or Linux user")
	}
	t.Setenv(orcad.ProgramResumeEnv, "")
	profile := t.TempDir()
	st := NewState()
	st.ActiveTab = TabExperimental
	tester := newTester(t, true, func() {
		Render(st, rx.Const(state.RuntimeStatus{Connected: true, Owned: true, UserDataDir: profile}), theme.Colors, Callbacks{})
	}, 860, 680)
	if err := tester.Click("Enable"); err != nil {
		t.Fatal(err)
	}
	refresh(st, tester)
	if !orcad.ProgramResumeEnabled(profile) || !tester.HasText("Enabled") {
		t.Fatal("experimental setting did not enable program resume")
	}
	saveSettingsSnapshot(t, "experimental-program-resume", tester)
	if err := tester.Click("Disable"); err != nil {
		t.Fatal(err)
	}
	if orcad.ProgramResumeEnabled(profile) {
		t.Fatal("experimental setting did not disable program resume")
	}
}

func TestOrchestratorSettingsInstallsSkillAndShowsCoverage(t *testing.T) {
	st := NewState()
	st.ActiveTab = TabIntegrations
	st.OrchestrationSkill = &orcaskills.Status{
		Agents: []orcaskills.AgentStatus{
			{Agent: "claude", Path: "~/.claude/skills"},
			{Agent: "codex", Path: "~/.agents/skills"},
			{Agent: "aider", Unsupported: true},
		},
	}
	var installed *bool
	tester := newTester(t, true, func() {
		Render(st, rx.Const(state.RuntimeStatus{Connected: true, Owned: true}), theme.Colors, Callbacks{
			OnSetOrchestrationSkill: func(on bool) { installed = &on },
		})
	}, 860, 900)

	for _, want := range []string{"Orchestration skill", "Missing", "No skills support"} {
		if !tester.HasText(want) {
			t.Fatalf("Orchestrator section missing %q; rendered texts: %v", want, tester.Texts())
		}
	}
	if err := tester.Click("Install orchestration skill"); err != nil {
		t.Fatalf("Click switch: %v", err)
	}
	if installed == nil || !*installed {
		t.Fatalf("switch should request install, got %v", installed)
	}

	// An installed but older copy offers an update alongside the switch.
	st.OrchestrationSkill.Installed = true
	st.OrchestrationSkill.Agents[0].Installed = true
	installed = nil
	refresh(st, tester)
	if !tester.HasText("Ready") {
		t.Fatalf("installed agent should read Ready: %v", tester.Texts())
	}
	if err := tester.Click("Update"); err != nil {
		t.Fatalf("Click Update: %v", err)
	}
	if installed == nil || !*installed {
		t.Fatalf("Update should reinstall, got %v", installed)
	}
}

func TestEmbeddedTailnetSettings(t *testing.T) {
	st := NewState()
	st.ActiveTab = TabRuntime
	st.Tailnet = &orcarpc.TailnetStatus{State: "disabled"}
	const login = "https://login.tailscale.example/authorize"
	enabled, signedOut, opened := false, false, ""
	var patch orcarpc.TailnetSettingsPatch
	const viewportHeight = 620
	tester := newTester(t, true, func() {
		Render(st, rx.Const(state.RuntimeStatus{Connected: true}), theme.Colors, Callbacks{
			OnSetTailnet:       func(on bool) { enabled = on },
			OnTailnetLogin:     func(url string) { opened = url },
			OnTailnetSignOut:   func() { signedOut = true },
			OnConfigureTailnet: func(p orcarpc.TailnetSettingsPatch) { patch = p },
		})
	}, 820, viewportHeight)
	click := func(label string) error {
		// Find returns a zero-area box when the element is fully clipped.
		// Its Y still distinguishes content above and below the viewport.
		if box, ok := tester.Find(label); ok {
			center := box.Y + box.H/2
			if box.H == 0 || center < 0 || center >= viewportHeight {
				tester.Scroll(ui.Point{X: 460, Y: viewportHeight / 2}, 0, center-viewportHeight/2)
				refresh(st, tester)
			}
		}
		return tester.Click(label)
	}
	if err := click("Enable"); err != nil || !enabled {
		t.Fatalf("enable action: %v", err)
	}
	st.Tailnet = &orcarpc.TailnetStatus{Enabled: true, State: "needs-login", LoginURL: login}
	refresh(st, tester)
	if err := click("Open sign-in"); err != nil || opened != login || tester.HasText(login) {
		t.Fatalf("owner sign-in action failed or rendered the URL: %v", err)
	}
	const endpoint = "ws://100.99.88.77:6768"
	st.Tailnet = &orcarpc.TailnetStatus{
		Enabled: true, State: "running", Endpoint: endpoint,
		Account: "owner@example.com", Tailnet: "team.ts.net", Tags: "tag:orca",
		ControlServer: "Tailscale", PreferredHostname: "team-orcad",
	}
	refresh(st, tester)
	for _, want := range []string{endpoint, "Signed in to Tailscale", "owner@example.com", "team.ts.net", "tag:orca", "Tailscale", "team-orcad", "Serving"} {
		if !tester.HasText(want) {
			t.Fatalf("missing tailnet detail %q", want)
		}
	}
	if err := click("Off"); err != nil || patch.AccountOnly == nil || !*patch.AccountOnly {
		t.Fatalf("account restriction toggle: %v", err)
	}
	if err := click("Edit"); err != nil || st.TailnetHostnameDraft.Peek() != "team-orcad" {
		t.Fatalf("hostname editor: %v", err)
	}
	st.TailnetHostnameDraft.Set("team-orcad-new")
	refresh(st, tester)
	if err := click("Save hostname"); err != nil || patch.Hostname == nil || *patch.Hostname != "team-orcad-new" {
		t.Fatalf("save hostname: %v", err)
	}
	if err := click("Cancel edit"); err != nil {
		t.Fatal(err)
	}
	if tester.HasText("Copy desktop pairing link") {
		t.Fatal("sharing belongs in Machines, not Tailscale settings")
	}
	if err := click("Disable"); err != nil || enabled {
		t.Fatalf("disable action: %v", err)
	}
	if err := click("Sign out…"); err != nil || signedOut {
		t.Fatalf("sign out was not gated on confirmation: %v", err)
	}
	if err := click("Cancel"); err != nil || signedOut || tester.HasText("Confirm sign-out") {
		t.Fatalf("could not cancel sign out: %v", err)
	}
	if err := click("Sign out…"); err != nil {
		t.Fatal(err)
	}
	if err := click("Confirm sign-out"); err != nil || !signedOut {
		t.Fatalf("confirmed sign-out action: %v", err)
	}
	// Tailscale and networking are this computer's: they stay manageable
	// with another machine's workspace open.
	st.ActiveRemoteID = "saved-remote"
	refresh(st, tester)
	if tester.HasText("Local runtime only") || !tester.HasText("Listening interfaces") || !tester.HasText("Embedded Tailscale") {
		t.Fatalf("local runtime settings depend on the active machine: %v", tester.Texts())
	}
}

func TestRuntimeHelpersSettingsWhenDisconnected(t *testing.T) {
	st := NewState()
	st.ActiveRemoteID = "saved-remote"
	st.Helpers.Managed = true
	st.CanRestartHelpers = true
	var actions []string
	tester := newTester(t, true, func() {
		Render(st, rx.Const(state.RuntimeStatus{}), theme.Colors, Callbacks{
			OnHelperAction: func(action string) { actions = append(actions, action) },
		})
	}, 820, 760)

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

	if err := tester.Click("Runtime"); err != nil {
		t.Fatal(err)
	}
	requireText("Manage runtime updates")
	if tester.HasText("Install Web Shell") {
		t.Fatal("runtime connection settings must not duplicate update actions")
	}
	if err := tester.Click("Manage runtime updates"); err != nil {
		t.Fatal(err)
	}
	requireText("Not installed", "GOrca desktop")
	clickAction("Install Web Shell", "install")
	st.Helpers.RestartRequired, st.Helpers.RestartFailed = true, true
	refresh(st, tester)
	if tester.HasText("Force restart…") {
		t.Fatal("cannot restart before the Web Shell is available")
	}
	clickAction("Install Web Shell", "install")
	st.Helpers.RestartRequired, st.Helpers.RestartFailed = false, false

	st.Helpers.Installed = "v1.2.3"
	refresh(st, tester)
	clickAction("Check Web Shell", "check")
	st.Helpers.Available = "v1.2.4"
	refresh(st, tester)
	requireText("v1.2.3 → v1.2.4")
	clickAction("Update Web Shell", "install")

	st.Helpers.Installed = st.Helpers.Available
	st.Helpers.RestartRequired = true
	refresh(st, tester)
	// This computer's runtime restarts while another machine's workspace is open.
	requireText("Restart required")
	if tester.HasText("v1.2.4 · Up to date") || tester.HasText("Repair Web Shell") {
		t.Fatal("staged updates must not show conflicting actions")
	}
	clickAction("Restart Orcad", "restart")
	st.ActiveRemoteID = ""
	refresh(st, tester)
	saveSettingsSnapshot(t, "updates-helpers-pending", tester)

	st.Helpers.Busy, st.Helpers.Operation = true, "restart"
	refresh(st, tester)
	requireDisabled("Restarting…")

	st.Helpers.Busy = false
	if tester.HasText("Force restart…") {
		t.Fatal("force restart must only be offered after a guarded restart fails")
	}
	st.Helpers.Error = "Orcad did not stop"
	st.Helpers.RestartFailed = true
	refresh(st, tester)
	if tester.HasText("Force restart…") {
		t.Fatal("force restart exposed without a verified process")
	}
	st.Helpers.CorePID, st.Helpers.ForceTargetPID = 1442, 1442
	refresh(st, tester)
	saveSettingsSnapshot(t, "updates-runtime-recovery", tester)
	clickAction("Retry restart", "restart")
	openForce := func() {
		t.Helper()
		before := len(actions)
		if err := tester.Click("Force restart…"); err != nil || len(actions) != before || !tester.Focused("Cancel") {
			t.Fatalf("force must require confirmation: %v, %v", err, tester.Texts())
		}
	}
	openForce()
	requireText("Force restart Orcad (PID 1442)?")
	saveSettingsSnapshot(t, "updates-confirm", tester)
	st.Helpers.ForceTargetPID = 1443
	refresh(st, tester)
	if _, confirm := tester.Find("Force restart"); confirm || tester.HasText("Cancel") {
		t.Fatal("force confirmation survived a change of target")
	}
	openForce()
	beforeCancel := len(actions)
	if err := tester.Click("Cancel"); err != nil || len(actions) != beforeCancel || tester.HasText("Cancel") {
		t.Fatalf("cancel should leave Orcad alone: %v, %v", err, actions)
	}
	openForce()
	tester.Key(0, ui.KeyEscape)
	if tester.HasText("Cancel") || len(actions) != beforeCancel {
		t.Fatal("Escape must cancel without restarting")
	}
	openForce()
	clickAction("Force restart", "force-restart")
	st.Helpers.Busy, st.Helpers.Operation = true, "force-restart"
	refresh(st, tester)
	requireDisabled("Force restarting…")

	st.Helpers.Busy = false
	st.Helpers.RestartRequired = false
	st.Helpers.Error = "Runtime exit could not be confirmed"
	refresh(st, tester)
	requireText("Runtime update failed")
	openForce()
	clickAction("Force restart", "force-restart")
	st.Helpers.RestartRequired = true
	st.Helpers.Error = "Could not verify terminal sessions"
	st.CanRestartHelpers = false
	refresh(st, tester)
	requireText(st.Helpers.Error, "Restart local Orcad manually to apply the update.")
	if tester.HasText("Retry restart") || tester.HasText("Force restart…") {
		t.Fatal("unmanaged restart must not be offered")
	}
	st.Helpers.RestartRequired, st.Helpers.Error, st.Helpers.RestartFailed = false, "", false
	st.Helpers.ForceTargetPID = 0
	refresh(st, tester)
	requireText("v1.2.4 · Up to date")
	if tester.HasText("Repair Web Shell") {
		t.Fatal("repair should not compete with the normal update action")
	}
	if err := tester.Click("Version details"); err != nil {
		t.Fatal(err)
	}
	clickAction("Repair Web Shell", "install")

	st.Helpers.Managed = false
	refresh(st, tester)
	requireText("Managed externally")
	if tester.HasText("Repair Web Shell") || tester.HasText("Check Web Shell") {
		t.Fatal("local helper controls must not be offered in unmanaged settings")
	}
}

func TestSettingsContentAlignment(t *testing.T) {
	st := NewState()
	st.ActiveTab = TabAppearance
	tester := newTester(t, true, func() {
		Render(st, rx.Const(state.RuntimeStatus{Connected: true, Owned: true, PID: 1234, BindHost: "127.0.0.1", BindMode: "loopback"}), theme.Colors, Callbacks{})
	}, 820, 620)
	refresh(st, tester)

	h1, ok1 := tester.Find("Theme")
	h2, ok2 := tester.Find("Typography")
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
	refresh(st, tester)
	if tester.HasText("Process") {
		t.Fatal("process details should be collapsed by default")
	}
	if err := tester.Click("Details"); err != nil {
		t.Fatal(err)
	}
	refresh(st, tester)
	connRow, okC := tester.Find("Connection")
	procRow, okP := tester.Find("Process")
	if !okC || !okP || connRow.X != procRow.X || connRow.X != r1.X {
		t.Fatalf("runtime rows misaligned: Connection=%+v Process=%+v wantX=%v", connRow, procRow, r1.X)
	}
}

// removeSSH asks to remove the SSH host Build box, up to the confirmation.
func removeSSH(tester *ui.Tester) error {
	if err := tester.Click("More actions for Build box"); err != nil {
		return err
	}
	return tester.Click("Remove…")
}

func TestMachinesConnectionActionsMatchRuntimeState(t *testing.T) {
	s := NewState()
	s.ActiveTab = TabHosts
	s.SavedRemotes = []orcarpc.SavedRemoteSummary{
		{ID: "studio", Name: "Studio"},
		{ID: "desk", Name: "Desktop"},
		{ID: "invalid", Name: "Archived", Unavailable: "Profile unavailable"},
	}
	s.SSHTargets = []orcarpc.SSHTarget{{ID: "ssh", Label: "Build box", Connected: true, ConnectionStatus: orcarpc.SSHConnected}}
	s.WSLDistros = []orcarpc.WSLDistro{{Name: "Ubuntu"}}
	var retried string
	var removed string
	tester := newTester(t, false, func() {
		Render(s, rx.Const(state.RuntimeStatus{Connected: true}), theme.Colors, Callbacks{
			OnRetryMachine: func(id string) { retried = id },
			MachineProbeStatus: func(id string) string {
				if id == "desk" {
					return "Offline"
				}
				return ""
			},
			OnRemoveSSH: func(id string) { removed = id },
		})
	}, 700, 620)
	refresh(s, tester)
	for _, label := range []string{"This computer", "Studio", "Desktop", "Archived", "Build box", "Ubuntu", "In use", "Available", "Offline", "Unavailable"} {
		if !tester.HasText(label) {
			t.Fatalf("machine list is missing %q", label)
		}
	}
	for _, label := range []string{"Retry connection — Archived", "Retry connection — Studio", "Retry connection — This computer", "Use machine", "Disconnected", "Add to list", "Share this computer", "Saved Orca Servers"} {
		if _, ok := tester.Find(label); ok {
			t.Fatalf("unexpected control %q on the machine list", label)
		}
	}
	if err := tester.Click("Retry connection — Desktop"); err != nil || retried != "desk" {
		t.Fatalf("retry did not target the offline machine: id=%q err=%v", retried, err)
	}
	if err := removeSSH(tester); err != nil {
		t.Fatal(err)
	}
	if err := tester.Click("Cancel"); err != nil || removed != "" {
		t.Fatalf("cancel should keep the configuration; removed=%q err=%v", removed, err)
	}
	if err := removeSSH(tester); err != nil {
		t.Fatal(err)
	}
	if err := tester.Click("Remove host"); err != nil || removed != "ssh" {
		t.Fatalf("confirmation did not remove the requested configuration; removed=%q err=%v", removed, err)
	}
}

func TestMachinesAddFormKeepsDraftUntilSuccess(t *testing.T) {
	s := NewState()
	s.ActiveTab = TabHosts
	s.BeginAddMachine()
	var added string
	var createdReach string
	var ssh orcarpc.SSHTarget
	tester := newTester(t, false, func() {
		Render(s, rx.Const(state.RuntimeStatus{Connected: true}), theme.Colors, Callbacks{
			OnAddRemoteLink: func(link string) { added = link },
			OnAddSSH:        func(target orcarpc.SSHTarget) { ssh = target },
			OnCreateRemoteLink: func(_, reach string) {
				createdReach = reach
			},
		})
	}, 820, 880)
	refresh(s, tester)
	tester.Type("test-access-link")
	if err := tester.Click("Add to list"); err != nil || added != "test-access-link" {
		t.Fatalf("Add machine did not focus the input or submit it: added=%q err=%v", added, err)
	}
	if s.RemoteLinkDraft.Peek() != added {
		t.Fatal("draft was lost before the runtime confirmed success")
	}
	s.RemoteMachineAdded()
	refresh(s, tester)
	if tester.HasText("Add to list") {
		t.Fatal("form remained open after success")
	}
	if err := tester.Click("Add machine"); err != nil {
		t.Fatal(err)
	}
	if err := tester.Click("Connection method: Orca link"); err != nil {
		t.Fatal(err)
	}
	if err := tester.Click("SSH host"); err != nil {
		t.Fatal(err)
	}
	tester.Type("buildbox")
	if err := tester.Click("Add and connect"); err != nil || ssh.Host != "buildbox" || ssh.Username != "" || ssh.Port != 22 {
		t.Fatalf("SSH mode did not save the edited configuration: host=%q user=%q err=%v", ssh.Host, ssh.Username, err)
	}
	if err := tester.Click("Share this machine"); err != nil {
		t.Fatal(err)
	}
	if err := tester.Click("Network address: Automatic"); err != nil {
		t.Fatal(err)
	}
	if err := tester.Click("LAN"); err != nil {
		t.Fatal(err)
	}
	if err := tester.Click("Create link"); err != nil || createdReach != "lan" {
		t.Fatalf("Machines did not create the local access link: %v", err)
	}
	if err := tester.Click("Share this machine"); err != nil || tester.HasText("Create link") {
		t.Fatalf("sharing controls did not collapse: %v", err)
	}
	if err := tester.Click("Runtime"); err != nil || tester.HasText("Share this computer") {
		t.Fatalf("Runtime still shows the duplicate sharing panel: %v", err)
	}
}

func TestMachinesInboundRevokeTargetsLocalGrantWhileRemoteIsSelected(t *testing.T) {
	s := NewState()
	s.ActiveTab, s.ActiveRemoteID = TabHosts, "outbound"
	s.InboundDevices = []orcarpc.SanitizedPairedDevice{
		{DeviceID: "incoming", Name: "Other desktop", Scope: "runtime"},
		{DeviceID: "phone", Name: "My phone", Scope: "mobile"},
	}
	var revoked string
	tester := newTester(t, false, func() {
		Render(s, rx.Const(state.RuntimeStatus{Connected: true}), theme.Colors, Callbacks{
			OnInboundAccess: func(id string) { revoked = id },
		})
	}, 820, 620)
	refresh(s, tester)
	if !tester.HasText("Access to this computer") || tester.HasText("My phone") {
		t.Fatal("the Machines page should show local runtime grants, not mobile pairings")
	}
	for _, action := range []string{"Cancel", "Revoke access"} {
		if err := tester.Click("Revoke access for Other desktop"); err != nil {
			t.Fatal(err)
		}
		if err := tester.Click(action); err != nil {
			t.Fatal(err)
		}
		if action == "Cancel" && revoked != "" {
			t.Fatal("cancel revoked the grant")
		}
	}
	if revoked != "incoming" || s.ActiveRemoteID != "outbound" {
		t.Fatalf("revoked %q with active runtime %q", revoked, s.ActiveRemoteID)
	}
}

func TestMachinesRemoveConfirmsSavedLinkScope(t *testing.T) {
	for _, shared := range []bool{false, true} {
		s := NewState()
		s.ActiveTab, s.SavedRemotes = TabHosts, []orcarpc.SavedRemoteSummary{{ID: "studio", Name: "Studio"}}
		var removed string
		tester := newTester(t, false, func() {
			Render(s, rx.Const(state.RuntimeStatus{Connected: true}), theme.Colors, Callbacks{
				SharedRemoteCatalog: rx.Const(shared), OnRemoveRemote: func(id string) { removed = id },
			})
		}, 820, 620)
		if err := tester.Click("Remove machine Studio"); err != nil {
			t.Fatal(err)
		}
		copy := "This removes the saved link from GOrca only. Access on the remote machine is not revoked."
		if shared {
			copy = "This removes the saved link from both GOrca and Orca Desktop for this shared profile. If it is the default host in Orca Desktop, change that setting first. Access on the remote machine is not revoked."
		}
		if !tester.HasText(copy) || removed != "" {
			t.Fatal("confirmation did not disclose the affected apps before removing")
		}
		if err := tester.Click("Remove machine"); err != nil || removed != "studio" {
			t.Fatalf("removed %q: %v", removed, err)
		}
		if tester.HasText(copy) {
			t.Fatal("remove dialog stayed open after confirming")
		}
	}
}

func TestSettingsSearchOpensRelevantPageWithoutChangingSettings(t *testing.T) {
	s := NewState()
	tester := newTester(t, false, func() {
		Render(s, rx.Const(state.RuntimeStatus{}), theme.Colors, Callbacks{})
	}, 700, 540)
	if err := tester.Click("Search Settings"); err != nil {
		t.Fatal(err)
	}
	tester.Type("not-a-setting")
	if !tester.HasText("No matching settings") || !tester.HasText("Color mode") {
		t.Fatalf("empty search should leave the current page intact: %v", tester.Texts())
	}
	tester.Key(0, ui.KeyEscape)
	tester.Type("SSH")
	if err := tester.Click("Machines"); err != nil || !tester.HasText("No remote machines") {
		t.Fatalf("SSH search should lead to Machines: %v", err)
	}
	if err := tester.Click("Search Settings"); err != nil {
		t.Fatal(err)
	}
	tester.Type("helper update")
	tester.Key(0, ui.KeyEnter)
	if !tester.HasText("Orca Web Shell") || s.ThemeMode != theme.ModeDark {
		t.Fatalf("Enter should open Updates without modifying preferences: %v", tester.Texts())
	}
	if s.ActiveTab != TabUpdates {
		t.Fatalf("helper update search opened tab %v", s.ActiveTab)
	}
}

func TestUpdatesLocalActionsFitAndReflectLiveState(t *testing.T) {
	s := NewState()
	s.ActiveTab, s.CanRestartHelpers = TabUpdates, true
	s.Helpers = HelperStatus{
		Managed: true, DesktopVersion: "0.16.0", CoreVersion: "7e2bd309",
		Installed: "1.2.3", Available: "1.2.3",
	}
	var copied, action string
	cb := Callbacks{
		OnCheckAppUpdates: func() { action = "desktop" },
		OnRestartApp:      func() { action = "relaunch" },
		OnHelperAction:    func(a string) { action = a },
		OnCopyText:        func(_, text string) { copied = text },
	}
	rt := state.RuntimeStatus{PID: 9342, Connected: true}
	render := func() {
		Render(s, func() state.RuntimeStatus { return rt }, theme.Colors, cb)
	}
	tester := newTester(t, true, render, 700, 450)
	refresh(s, tester)
	for _, label := range []string{"Check for updates…", "Check Web Shell", "Version details", "Copy version info"} {
		b, ok := tester.Find(label)
		if !ok || b.X < 190 || b.X+b.W > 700 || b.Y+b.H > 450 {
			t.Fatalf("%q off screen at minimum window size: %v", label, b)
		}
	}
	saveSettingsSnapshot(t, "updates-min", tester)
	check, _ := tester.Find("Check for updates…")
	tester.MoveTo(ui.Point{X: check.X + check.W/2, Y: check.Y + check.H/2})
	tester.Advance(time.Second)
	saveSettingsSnapshot(t, "updates-hover", tester)
	if err := tester.Click("Copy version info"); err != nil || !strings.Contains(copied, "PID 9342") || !strings.Contains(copied, "1.2.3") {
		t.Fatalf("copied incomplete local diagnostics: %q (%v)", copied, err)
	}
	s.Helpers.RestartRequired, s.Helpers.BusyRefused, s.Helpers.ForceTargetPID = true, true, 9342
	refresh(s, tester)
	if !tester.HasText("Waiting for a safe restart") || tester.HasText("Runtime update failed") || !tester.HasText("Force restart…") {
		t.Fatalf("busy runtime should show deferred work and recovery: %v", tester.Texts())
	}
	saveSettingsSnapshot(t, "updates-deferred", tester)
	s.Helpers.Busy, s.Helpers.Operation = true, "auto-restart"
	refresh(s, tester)
	if !tester.HasText("Restarting…") || tester.HasText("Force restart…") {
		t.Fatalf("automatic retry competing with force: %v", tester.Texts())
	}
	s.Helpers = HelperStatus{Managed: true, DesktopVersion: "0.16.0", CoreVersion: "7e2bd309", Installed: "1.2.3", Available: "1.2.4"}
	s.DesktopRelease = "0.16.1"
	tablet := newTester(t, false, render, 768, 1024)
	refresh(s, tablet)
	saveSettingsSnapshot(t, "updates-768", tablet)
	if err := tablet.Click("Version details"); err != nil || tablet.HasText("Repair Web Shell") {
		t.Fatalf("update should take precedence over repair: %v, %v", err, tablet.Texts())
	}
	s.Helpers.Busy, s.Helpers.Operation = true, "download"
	refresh(s, tablet)
	if !tablet.HasText("Downloading…") || tablet.HasText("Update Web Shell") || action != "" {
		t.Fatalf("active download: %q, %v", action, tablet.Texts())
	}
	s.Helpers.Busy, s.Helpers.Error = false, "Could not download the release. Check your connection."
	refresh(s, tablet)
	if !tablet.HasText(s.Helpers.Error) || !tablet.HasText("Update Web Shell") {
		t.Fatalf("download error has no recovery: %v", tablet.Texts())
	}
	saveSettingsSnapshot(t, "updates-error", tablet)
	s.Helpers.Error, s.Helpers.Available, s.DesktopReady = "", s.Helpers.Installed, true
	wide := newTester(t, true, render, 1440, 900)
	refresh(s, wide)
	saveSettingsSnapshot(t, "updates-1440", wide)
	if err := wide.Click("Restart GOrca"); err != nil || action != "relaunch" {
		t.Fatalf("installed application should relaunch: %v, %q", err, action)
	}
	// A 375px content column is narrower than the native minimum window.
	narrow := newTester(t, true, func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Gap(theme.Space5), style.Background(theme.Colors.BgPanel)).Children(func() {
			newView(s, func() state.RuntimeStatus { return rt }, theme.Colors, cb).updatesPage()
		})
	}, 375, 812)
	refresh(s, narrow)
	saveSettingsSnapshot(t, "updates-375", narrow)
	if err := narrow.Click("Repair Web Shell"); err != nil || action != "install" {
		t.Fatalf("repair unreachable in a narrow column: %v, %v", err, narrow.Texts())
	}
}

func TestUpdatesKeepsDesktopAndHelperActionsSeparate(t *testing.T) {
	s := NewState()
	var checks int
	tester := newTester(t, true, func() {
		Render(s, rx.Const(state.RuntimeStatus{}), theme.Colors, Callbacks{OnCheckAppUpdates: func() { checks++ }})
	}, 820, 620)
	if err := tester.Click("Updates"); err != nil {
		t.Fatal(err)
	}
	if !tester.HasText("GOrca desktop") || !tester.HasText("Orca Web Shell") {
		t.Fatalf("Updates must show both components: %v", tester.Texts())
	}
	if err := tester.Click("Check for updates…"); err != nil || checks != 1 {
		t.Fatalf("manual desktop update check: calls=%d, err=%v", checks, err)
	}
}

func TestShareThisMachineRoutePreviewFeedbackAndInboundFilter(t *testing.T) {
	now := int64(1733560000000)
	s := NewState()
	s.ActiveTab = TabHosts
	s.shareMachineOpen.Set(true)
	s.HostTailscaleIP = "100.99.209.25"
	s.HostLANIP = "192.168.1.42"
	s.SavedRemotes = []orcarpc.SavedRemoteSummary{
		{ID: "win-pc", Name: "Windows Workstation", Host: "100.101.61.8:6768"},
	}
	s.InboundDevices = []orcarpc.SanitizedPairedDevice{
		{DeviceID: "gorca-local", Name: "Local Desktop Client", Scope: "runtime", PairedAt: now, LastSeenAt: &now},
		{DeviceID: "macbook", Name: "MacBook Pro", Scope: "runtime", PairedAt: now, LastSeenAt: &now},
		{DeviceID: "pending-ticket", Name: "Remote Desktop 12/7/2026", Scope: "runtime", PairedAt: now},
	}

	var switchedBind orcad.BindMode
	var openedQR bool
	createdReach := "none"
	rt := state.RuntimeStatus{Connected: true, Owned: true, BindMode: string(orcad.BindModeAuto)}
	tester := newTester(t, true, func() {
		Render(s, func() state.RuntimeStatus { return rt }, theme.Colors, Callbacks{
			OnCreateRemoteLink: func(_, reach string) {
				createdReach = reach
				s.SetRemoteLink(&orcarpc.CreatePairingOfferResult{PairingURL: "orca://pair?code=fixture", DeviceID: "pending-ticket", ExpiresAt: time.Now().Add(time.Hour).UnixMilli()})
			},
			OnCopyRemoteLink:    func() { s.RemoteLinkCopied = true },
			OnOpenMobilePairing: func() { openedQR = true },
			OnChangeBindMode:    func(m orcad.BindMode) { switchedBind = m },
			OnInboundAccess:     func(string) {},
			MachineProbeStatus:  func(string) string { return "" },
		})
	}, 860, 760)
	refresh(s, tester)
	saveSettingsSnapshot(t, "settings-share-machine-dark", tester)

	if !tester.HasText("Tailscale Direct · 100.99.209.25") {
		t.Fatalf("expected live detected host Tailscale preview, got %v", tester.Texts())
	}
	if tester.HasText("Local Desktop Client") || !tester.HasText("MacBook Pro") || !tester.HasText("Unused link") {
		t.Fatalf("expected internal gorca-local filtered and pending ticket shown, got %v", tester.Texts())
	}
	if err := tester.Click("Mobile QR"); err != nil || !openedQR {
		t.Fatalf("Mobile QR button failed: err=%v opened=%v", err, openedQR)
	}
	if tester.HasText("Copy link") {
		t.Fatal("a link is offered before one was made")
	}
	if err := tester.Click("Create link"); err != nil || createdReach != "" || !tester.HasText("orca://pair?code=fixture") {
		t.Fatalf("Create link: err=%v reach=%q %v", err, createdReach, tester.Texts())
	}
	if err := tester.Click("Copy link"); err != nil || !tester.HasText("Copied") {
		t.Fatalf("Copy link feedback failed: %v", err)
	}
	saveSettingsSnapshot(t, "settings-share-machine-link-dark", tester)

	// Loopback bind policy surfaces an inline recovery banner inside Share this computer.
	rt.BindMode = string(orcad.BindModeLoopback)
	s.RemoteShareError = "Tailscale is disconnected on this host."
	tester.SetDark(false)
	refresh(s, tester)
	tester.Advance(300 * time.Millisecond)
	refresh(s, tester)
	saveSettingsSnapshot(t, "settings-share-machine-loopback-light", tester)
	if err := tester.Click("Switch to Automatic"); err != nil || switchedBind != orcad.BindModeAuto {
		t.Fatalf("expected Switch to Automatic to invoke OnChangeBindMode(auto): err=%v mode=%q", err, switchedBind)
	}
	if err := tester.Click("Dismiss"); err != nil || s.RemoteShareError != "" {
		t.Fatalf("expected Dismiss to clear RemoteShareError: err=%v errStr=%q", err, s.RemoteShareError)
	}

	// Verify responsive layout at narrow Settings page width (700x560) with Custom address open.
	s.RemoteReach.Set("custom")
	s.RemoteAddress.Set("mac-studio.team.ts.net")
	rt.BindMode = string(orcad.BindModeAuto)
	tester.Resize(700, 560)
	refresh(s, tester)
	tester.Advance(300 * time.Millisecond)
	refresh(s, tester)
	saveSettingsSnapshot(t, "settings-share-machine-custom-compact-light", tester)
	if err := tester.Click("Create link"); err != nil || createdReach != "custom" {
		t.Fatalf("Create link for a custom address: err=%v reach=%q", err, createdReach)
	}
	refresh(s, tester)
	saveSettingsSnapshot(t, "settings-share-machine-link-compact-light", tester)
	if box, ok := tester.Find("Copy link"); !ok || box.X+box.W > 700 {
		t.Fatalf("Copy link overflows at 700px: %+v", box)
	}
	// Used, it no longer expires; expired or revoked, it is gone.
	used := int64(1)
	s.RemoteLinkExpiresAt = time.Now().Add(-time.Minute).UnixMilli()
	refresh(s, tester)
	if tester.HasText("Copy link") || !tester.HasText("Link expired") {
		t.Fatalf("an expired link is still offered: %v", tester.Texts())
	}
	s.RemoteLinkExpiresAt = time.Now().Add(time.Hour).UnixMilli()
	s.SetInboundDevices([]orcarpc.SanitizedPairedDevice{{DeviceID: "pending-ticket", Scope: "runtime", LastSeenAt: &used}})
	if s.remoteLinkExpiry(time.Now()) != "" || s.RemoteLink == "" {
		t.Fatal("a used link still says it expires")
	}
	s.SetInboundDevices(nil)
	if s.RemoteLink != "" {
		t.Fatal("a revoked link is still offered")
	}
}

func TestMachinesRenameShowsCustomNameAndSavedName(t *testing.T) {
	s := NewState()
	s.ActiveTab, s.SavedRemotes = TabHosts, []orcarpc.SavedRemoteSummary{{ID: "studio", Name: "Studio", Host: "studio.ts.net:6768"}}
	var gotID, gotLabel string
	tester := newTester(t, false, func() {
		Render(s, rx.Const(state.RuntimeStatus{Connected: true}), theme.Colors, Callbacks{
			OnRenameMachine: func(id, label string) {
				gotID, gotLabel = id, label
				s.MachineNames = map[string]string{id: label}
			},
		})
	}, 820, 620)
	if err := tester.Click("Rename machine Studio"); err != nil {
		t.Fatal(err)
	}
	refresh(s, tester)
	if !tester.HasText("Rename machine") {
		t.Fatalf("rename dialog did not open: %v", tester.Texts())
	}
	s.machineRename.Draft.Set("Build box")
	refresh(s, tester)
	if err := tester.Click("Save"); err != nil {
		t.Fatal(err)
	}
	refresh(s, tester)
	if gotID != "studio" || gotLabel != "Build box" {
		t.Fatalf("renamed %q to %q", gotID, gotLabel)
	}
	if !tester.HasText("Build box") || !tester.HasText("Orca link · studio.ts.net:6768 · Saved as Studio") {
		t.Fatalf("row must show the new name and keep the saved one visible: %v", tester.Texts())
	}
}

func TestSettingsEscapeDismissesSelectBeforeLeaving(t *testing.T) {
	s := NewState()
	s.ActiveTab = TabHosts
	s.BeginAddMachine()
	backed := false
	tt := newTester(t, true, func() {
		Render(s, rx.Const(state.RuntimeStatus{Connected: true}), theme.Colors, Callbacks{
			OnBack: func() { backed = true }, OnAddRemoteLink: func(string) {}, OnAddSSH: func(orcarpc.SSHTarget) {},
		})
	}, 820, 720)
	refresh(s, tt)
	if err := tt.Click("Connection method: Orca link"); err != nil {
		t.Fatal(err)
	}
	if _, ok := tt.Find("SSH host"); !ok {
		t.Fatal("select did not open")
	}
	tt.Key(0, ui.KeyEscape)
	if _, ok := tt.Find("SSH host"); backed || ok {
		t.Fatalf("first Escape must only close select, back=%v", backed)
	}
	tt.Key(0, ui.KeyEscape)
	if !backed {
		t.Fatal("second Escape did not leave Settings")
	}
}

func TestStartAtLoginIsOfferedOnlyWhereTheSystemHasIt(t *testing.T) {
	render := func(cb Callbacks) *ui.Tester {
		st := NewState()
		st.ActiveTab = TabRuntime
		return newTester(t, true, func() {
			Render(st, rx.Const(state.RuntimeStatus{Connected: true, Owned: true}), theme.Colors, cb)
		}, 860, 900)
	}
	if render(Callbacks{}).HasText("Start at login") {
		t.Fatal("Start at login is offered where the system has no such setting")
	}

	on, fail := false, error(nil)
	cb := Callbacks{
		LaunchAtLogin:         func() bool { return on },
		OnChangeLaunchAtLogin: func(enabled bool) error { on = enabled && fail == nil; return fail },
	}
	for _, c := range []struct {
		cb    Callbacks
		found bool
	}{{Callbacks{}, false}, {cb, true}} {
		tester := render(c.cb)
		if err := tester.Click("Search Settings"); err != nil {
			t.Fatal(err)
		}
		tester.Type("autostart")
		if found := !tester.HasText("No matching settings"); found != c.found {
			t.Fatalf("searching for autostart found a page: %v, want %v", found, c.found)
		}
	}
	st := NewState()
	st.ActiveTab = TabRuntime
	tester := newTester(t, true, func() {
		Render(st, rx.Const(state.RuntimeStatus{Connected: true, Owned: true}), theme.Colors, cb)
	}, 860, 900)
	if !tester.HasText("Start at login") || !tester.HasText("Off") {
		t.Fatalf("Start at login is not shown off by default: %v", tester.Texts())
	}
	if err := tester.Click("Start GOrca at login"); err != nil {
		t.Fatal(err)
	}
	refresh(st, tester)
	if !on || !tester.HasText("On") {
		t.Fatalf("turning it on did not reach the system (on=%v): %v", on, tester.Texts())
	}
	if err := tester.Click("Start GOrca at login"); err != nil {
		t.Fatal(err)
	}
	refresh(st, tester)
	if on || !tester.HasText("Off") {
		t.Fatalf("turning it off did not reach the system (on=%v)", on)
	}

	fail = errors.New("permission denied")
	if err := tester.Click("Start GOrca at login"); err != nil {
		t.Fatal(err)
	}
	refresh(st, tester)
	if on || !tester.HasText("Could not change Start at login") || !tester.HasText("permission denied") {
		t.Fatalf("a refused change did not stay off and say why (on=%v): %v", on, tester.Texts())
	}
}

func TestMachinesOfferRemoveForAnUnusableLinkOnlyInGOrcasOwnCatalog(t *testing.T) {
	for _, shared := range []bool{false, true} {
		s := NewState()
		s.ActiveTab, s.SavedRemotes = TabHosts, []orcarpc.SavedRemoteSummary{{ID: "laptop", Name: "Laptop", Unavailable: "This link needs an Orca-managed transport"}}
		var removed string
		tester := newTester(t, false, func() {
			Render(s, rx.Const(state.RuntimeStatus{Connected: true}), theme.Colors, Callbacks{
				SharedRemoteCatalog: rx.Const(shared), OnRemoveRemote: func(id string) { removed = id },
			})
		}, 820, 620)
		err := tester.Click("Remove machine Laptop")
		if shared {
			if err == nil {
				t.Fatal("offered to remove a link that Orca Desktop manages in a shared catalog")
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := tester.Click("Remove machine"); err != nil || removed != "laptop" {
			t.Fatalf("removed %q: %v", removed, err)
		}
	}
}
