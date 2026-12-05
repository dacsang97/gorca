package settings

import (
	"testing"

	"github.com/dacsang97/gorca/internal/agenthooks"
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
