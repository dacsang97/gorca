package settings

import (
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestBotsSettingsPaneTogglesDefaultsSharedLinksAndBotLinks(t *testing.T) {
	st := NewState()
	st.ActiveTab = TabBots
	st.BotsEnabled = true
	st.BotsFollowUps = false
	st.BotsDefaultPermission = "default"
	st.BotsDefaultLookAround = false
	st.BotsDefaultTidyUp = true
	st.BotsHostMcp = false
	st.Bots = []BotLink{{ID: "b1", Name: "Alpha", Agent: "claude"}}

	var calls []string
	sharedRendered := false
	tester := ui.NewTester(func(c *ui.Context) {
		Render(c, st, state.RuntimeStatus{Connected: true, Owned: true}, theme.Dark, Callbacks{
			OnSetBotsEnabled:           func(on bool) { calls = append(calls, "enabled") },
			OnSetBotsFollowUps:         func(q bool) { calls = append(calls, "followups") },
			OnSetBotsDefaultPermission: func(m string) { calls = append(calls, "perm:"+m) },
			OnSetBotsDefaultLookAround: func(on bool) { calls = append(calls, "look") },
			OnSetBotsDefaultTidyUp:     func(on bool) { calls = append(calls, "tidy") },
			OnSetBotsHostMcp:           func(on bool) { calls = append(calls, "hostmcp") },
			OnOpenBotSettings:          func(id string) { calls = append(calls, "open:"+id) },
			RenderSharedLinks: func(c *ui.Context, p theme.Palette) {
				sharedRendered = true
				ui.Text(c, "Shared links for Alpha").FontSize(theme.FontSM).TextColor(p.TextPrimary)
			},
		})
	}, 900, 1200)
	tester.Frame()
	all := strings.Join(tester.Texts(), "\n")
	for _, want := range []string{
		"Bots", "Enable bots", "Queue follow-ups while a bot works", "Defaults for new bots",
		"Permission mode", "default", "acceptEdits", "plan", "fullAccess", "Look around", "Tidy up memory",
		"Host MCP servers", "Shared links for Alpha", "Bot settings", "Alpha", "claude",
	} {
		if !strings.Contains(all, want) {
			t.Fatalf("Bots settings pane missing %q:\n%s", want, all)
		}
	}
	if !sharedRendered {
		t.Fatal("shared links renderer was not called")
	}
	if len(calls) != 0 {
		t.Fatalf("render fired callbacks: %v", calls)
	}
	click := func(label string) {
		t.Helper()
		if err := tester.Click(label); err != nil {
			t.Fatalf("Click(%s): %v", label, err)
		}
		tester.Frame()
	}
	click("Toggle enable bots")
	click("Toggle queue follow-ups")
	click("Toggle default Look around")
	click("Toggle default tidy-up")
	click("Toggle default host MCP servers")
	click("fullAccess")
	click("Open bot settings")
	want := []string{"enabled", "followups", "look", "tidy", "hostmcp", "perm:fullAccess", "open:b1"}
	for _, w := range want {
		found := false
		for _, g := range calls {
			if g == w {
				found = true
			}
		}
		if !found {
			t.Fatalf("missing callback %q; got %v", w, calls)
		}
	}
}

func TestBotsSettingsPageSearchable(t *testing.T) {
	for _, word := range []string{"bots", "tidy up", "shared links", "follow-ups", "host mcp"} {
		if !matchesPage(pages[TabBots], []string{word}) {
			t.Fatalf("Bots page search did not match %q", word)
		}
	}
}
