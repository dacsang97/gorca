package settings

import (
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestBotsSettingsHostAccessSwitchesAndComputers(t *testing.T) {
	st := NewState()
	st.ActiveTab = TabBots
	st.BotsEnabled = true
	st.BotsDefaultPermission = "default"
	st.BotHostAccess = []BotHostAccess{
		{DeviceID: "dev_1", Name: "Studio", Allowed: false},
		{DeviceID: "dev_2", Name: "Laptop", Allowed: true},
	}
	var calls []string
	computersRendered := false
	tester := ui.NewTester(func(c *ui.Context) {
		Render(c, st, state.RuntimeStatus{Connected: true, Owned: true}, theme.Dark, Callbacks{
			OnSetBotsHostAccess: func(deviceID string, allowed bool) {
				calls = append(calls, deviceID+":"+map[bool]string{true: "on", false: "off"}[allowed])
			},
			RenderComputers: func(c *ui.Context, p theme.Palette) {
				computersRendered = true
				ui.Text(c, "Computers picker for tests").FontSize(theme.FontSM).TextColor(p.TextPrimary)
			},
		})
	}, 1000, 1600)
	tester.Frame()
	all := strings.Join(tester.Texts(), "\n")
	for _, want := range []string{
		"Bots", "Computers picker for tests", "Bot access from paired computers",
		"Studio", "Laptop", "Allow Studio to manage bots on this computer",
	} {
		if !strings.Contains(all, want) {
			t.Fatalf("Bots settings missing %q:\n%s", want, all)
		}
	}
	if !computersRendered {
		t.Fatal("RenderComputers was not called")
	}
	if len(calls) != 0 {
		t.Fatalf("render fired host access callback: %v", calls)
	}
	if err := tester.Click("Toggle Studio bot access"); err != nil {
		t.Fatalf("Click(Studio switch): %v", err)
	}
	tester.Frame()
	if len(calls) != 1 || calls[0] != "dev_1:on" {
		t.Fatalf("host access calls = %v", calls)
	}
}

func TestBotsSettingsHostAccessSearchable(t *testing.T) {
	for _, word := range []string{"computers", "paired", "access switches", "reconnect"} {
		if !matchesPage(pages[TabBots], []string{word}) {
			t.Fatalf("Bots page search did not match %q", word)
		}
	}
}
