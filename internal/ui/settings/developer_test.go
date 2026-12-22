package settings

import (
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/orcaskills"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
)

func TestDeveloperSettingsTogglesModeAndDebugSkill(t *testing.T) {
	st := NewState()
	st.ActiveTab = TabDeveloper
	st.Developer = &orcarpc.DeveloperStatus{Build: "development"}
	var patches []orcarpc.DeveloperPatch
	copied := map[string]string{}
	tester := newTester(t, true, func() {
		Render(st, rx.Const(state.RuntimeStatus{Connected: true, Owned: true}), theme.Colors, Callbacks{
			OnConfigureDeveloper: func(p orcarpc.DeveloperPatch) { patches = append(patches, p) },
			OnCopyText:           func(what, text string) { copied[what] = text },
		})
	}, 860, 900)

	if !tester.HasText("Expose settings for development and debugging.") || tester.HasText("Debug Skill") {
		t.Fatalf("Developer Mode off should show only its switch: %v", tester.Texts())
	}
	if err := tester.Click("Toggle Developer Mode"); err != nil {
		t.Fatal(err)
	}
	if len(patches) != 1 || patches[0].DeveloperMode == nil || !*patches[0].DeveloperMode {
		t.Fatalf("Developer Mode switch patches = %+v", patches)
	}

	st.Developer = &orcarpc.DeveloperStatus{
		DeveloperMode: true, Build: "development",
		Logs:       []orcarpc.DeveloperLogFile{{Name: "orcad", Path: "/p/orcad-go.log", Size: 2048}},
		DebugSkill: &orcaskills.Status{Skills: orcaskills.DebugSkills},
	}
	refresh(st, tester)
	tester.Advance(time.Second)
	refresh(st, tester)
	saveSettingsSnapshot(t, "developer-debug-skill", tester)
	for _, want := range []string{"Debug Skill", "gorca-debug skill", "Remote Debugging", "orcad · 2 KB"} {
		if !tester.HasText(want) {
			t.Fatalf("Developer page missing %q: %v", want, tester.Texts())
		}
	}
	for _, gone := range []string{"Local MCP Server", "Access token", "MCP URL"} {
		if tester.HasText(gone) {
			t.Fatalf("Developer page still shows %q", gone)
		}
	}
	if err := tester.Click("Install debug skill"); err != nil {
		t.Fatal(err)
	}
	last := patches[len(patches)-1]
	if last.DebugSkillInstalled == nil || !*last.DebugSkillInstalled {
		t.Fatalf("debug skill switch patch = %+v", last)
	}
	if err := tester.Click("Copy debug prompt"); err != nil {
		t.Fatal(err)
	}
	if copied["debug prompt"] != DebugSkillPrompt {
		t.Fatalf("copied prompt = %q", copied["debug prompt"])
	}
}

func TestDeveloperSettingsSearchFindsDebugSkill(t *testing.T) {
	if !matchesPage(pages[TabDeveloper], []string{"gorca-debug"}) || !matchesPage(pages[TabDeveloper], []string{"logs"}) {
		t.Fatal("Developer page should match debug skill and logs searches")
	}
}
