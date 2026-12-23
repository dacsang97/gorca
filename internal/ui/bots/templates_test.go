package bots

import (
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/bottemplates"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func galleryTester(t *testing.T, onImport func()) (*State, *ui.Tester, func(string)) {
	t.Helper()
	s := NewState()
	s.StartNewBot()
	s.NewBot.Panel = "template"
	cb := Callbacks{Palette: theme.Dark, LocalActions: LocalActions{OnImport: onImport}}
	tt := ui.NewTester(func() { RenderNewBot(s, cb, func() map[string]bool { return map[string]bool{"claude": true} }) }, 1100, 800)
	t.Cleanup(func() { checkReactive(t, tt) })
	tt.Frame()
	return s, tt, func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err, tt.Texts())
		}
		tt.Frame()
	}
}

func TestTemplatesSayWhichNeedSetupAndWhichConnectorsTheyUse(t *testing.T) {
	_, tt, click := galleryTester(t, nil)
	setup := map[string]bool{}
	for _, tmpl := range bottemplates.Catalog {
		if tmpl.Needs().Setup != "" {
			setup[tmpl.ID] = true
		}
	}
	if len(setup) != 3 || !setup["ci-failures"] || !setup["deploy-watch"] || !setup["oncall-handoff"] {
		t.Fatalf("the templates that need setup are not the ones the catalog says: %v", setup)
	}
	chips := 0
	for _, text := range tt.Texts() {
		if text == "Needs setup" {
			chips++
		}
	}
	if chips == 0 || chips > len(setup) {
		t.Fatalf("%d chips on the list for %d templates: %v", chips, len(setup), tt.Texts())
	}
	click("Pull request review")
	if !tt.HasText("GitHub · Set up after creation") {
		t.Fatalf("a GitHub template does not name GitHub: %v", tt.Texts())
	}
	click("Releases")
	click("Deploy watch")
	for _, want := range []string{"Webhooks · Set up after creation", "No deploy-tool connector"} {
		found := false
		for _, text := range tt.Texts() {
			found = found || strings.Contains(text, want)
		}
		if !found {
			t.Errorf("%q missing from the Deploy watch detail: %v", want, tt.Texts())
		}
	}
	for _, tmpl := range bottemplates.Catalog {
		for _, source := range tmpl.Needs().Sources() {
			if source != "github" && source != "discord" && source != "webhook" {
				t.Errorf("%s uses %s, which GOrca does not connect", tmpl.ID, source)
			}
		}
	}
}

func TestFromALinkFillsTheDraftWithoutFetchingAnything(t *testing.T) {
	imported := 0
	s, tt, click := galleryTester(t, func() { imported++ })
	click("From a link")
	click("Template link or bot config")
	tt.Type("gorca://template/pr-review")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	d := s.NewBot
	if d.Template == nil || d.Template.ID != "pr-review" || d.Panel != "" || d.Name != "Pull request review" {
		t.Fatalf("the template link did not fill the draft: panel=%q template=%v name=%q", d.Panel, d.Template, d.Name)
	}
}

func TestFromALinkRefusesWhatItCannotUseAndSaysWhy(t *testing.T) {
	d := &NewBotDraft{}
	for raw, want := range map[string]string{
		"":                                    "Paste a template link",
		"https://app.orca.dev/bots/share/abc": "does not download",
		"orca://bots/share/abc":               "does not download",
		"https://example.com/x":               "not a template link",
		"nonexistent-template":                "No built-in template is named nonexistent-template",
		`{"templateId": "nope"}`:              "No built-in template is named nope",
		`{"mascot": "ZZ", "name": "x"}`:       "No mascot is named ZZ",
		`{"name": ""}`:                        "needs a name, a purpose or a templateId",
		`{"name": `:                           "not valid JSON",
	} {
		if got := d.applyLink(raw); !strings.Contains(got, want) {
			t.Errorf("%q: %q", raw, got)
		}
	}
	if d.Template != nil || d.Name != "" {
		t.Fatalf("a refused link changed the draft: %+v", d)
	}
}

func TestFromALinkTakesABotConfig(t *testing.T) {
	d := &NewBotDraft{}
	if got := d.applyLink(`{"name": "Triage", "purpose": "Sort new issues.", "templateId": "issue-triage", "mascot": "E1"}`); got != "" {
		t.Fatal(got)
	}
	if d.Template == nil || d.Template.ID != "issue-triage" || d.Name != "Triage" || d.Avatar != "mascot:E1" || !strings.Contains(d.Purpose.String(), "Sort new issues.") {
		t.Fatalf("config not applied: %+v purpose=%q", d, d.Purpose.String())
	}
	plain := &NewBotDraft{}
	if got := plain.applyLink(`{"name": "Notes", "purpose": "Keep notes."}`); got != "" || plain.Template != nil || plain.Name != "Notes" {
		t.Fatalf("a config without a template: %q %+v", got, plain)
	}
}

func TestTemplateLinksNameOnlyWhatIsInTheCatalog(t *testing.T) {
	for raw, want := range map[string]struct {
		id    string
		cloud bool
	}{
		"pr-review":                                 {"pr-review", false},
		"gorca://template/pr-review":                {"pr-review", false},
		"orca://template/release":                   {"release", false},
		"https://app.orca.dev/templates/support":    {"support", false},
		"https://app.orca.dev/bots/share/xyz":       {"", true},
		"orca://bots/share/xyz":                     {"", true},
		"https://evil.example/templates/support":    {"", false},
		"https://user@app.orca.dev/templates/ci":    {"", false},
		"gorca://template/../etc":                   {"", false},
		"https://app.orca.dev:8443/templates/other": {"", false},
	} {
		if id, cloud := templateLinkTarget(raw); id != want.id || cloud != want.cloud {
			t.Errorf("%q: %q %v", raw, id, cloud)
		}
	}
}
