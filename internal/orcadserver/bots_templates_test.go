package orcadserver

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestBotsTemplateCatalogPortedFromOrca(t *testing.T) {
	catalog := botTemplates()
	if len(catalog) != 22 {
		t.Fatalf("catalog has %d entries, want 22", len(catalog))
	}
	if len(botTemplateCategories) != 6 {
		t.Fatalf("categories = %d, want 6", len(botTemplateCategories))
	}
	seen := map[string]bool{}
	for _, tpl := range catalog {
		if tpl.ID == "" || seen[tpl.ID] {
			t.Errorf("duplicate or empty template id %q", tpl.ID)
		}
		seen[tpl.ID] = true
		for name, v := range map[string]string{
			"name": tpl.Name, "line": tpl.Line, "firstChat": tpl.FirstChat, "mascot": tpl.Mascot,
			"watches": tpl.Watches, "does": tpl.Does, "reports": tpl.Reports,
			"example[0]": tpl.Example[0], "example[1]": tpl.Example[1],
		} {
			if strings.TrimSpace(v) == "" {
				t.Errorf("%s: missing %s", tpl.ID, name)
			}
		}
		if botTemplateCategoryLabels[tpl.Category] == "" {
			t.Errorf("%s: unknown category %q", tpl.ID, tpl.Category)
		}
		if tpl.Connectors == nil || tpl.Schedules == nil || tpl.Events == nil || tpl.Skills == nil {
			t.Errorf("%s: empty JSON arrays must be non-nil", tpl.ID)
		}
		for _, s := range tpl.Schedules {
			if s.ID == "" || s.When == "" || s.What == "" || s.RRule == "" || s.Prompt == "" {
				t.Errorf("%s: incomplete schedule %+v", tpl.ID, s)
			}
		}
		for _, e := range tpl.Events {
			if e.ID == "" || e.Name == "" || e.Source == "" || e.Event == "" || e.Prompt == "" {
				t.Errorf("%s: incomplete event %+v", tpl.ID, e)
			}
		}
	}
	for id := range map[string]bool{
		"pr-review": true, "release": true, "support": true, "briefing": true,
		"incident-notes": true, "followup": true,
	} {
		if !seen[id] {
			t.Errorf("catalog missing %s", id)
		}
	}
}

func TestBotsTemplatesListAndSuggest(t *testing.T) {
	e := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	out := e.mustCall(t, "bots.templates.list", nil)
	groups := out["groups"].([]any)
	if len(groups) != 6 {
		t.Fatalf("groups = %d, want 6", len(groups))
	}
	first := groups[0].(map[string]any)
	if first["category"] != "coding" || first["label"] != "Coding" || len(first["templates"].([]any)) != 6 {
		t.Fatalf("first group = %v", first)
	}
	if len(out["templates"].([]any)) != 22 {
		t.Fatalf("templates = %d, want 22", len(out["templates"].([]any)))
	}

	all := e.mustCall(t, "bots.templates.suggest", nil)
	if len(all["templates"].([]any)) != 22 {
		t.Fatalf("empty query returned %d templates", len(all["templates"].([]any)))
	}
	hit := e.mustCall(t, "bots.templates.suggest", map[string]any{"query": "pull request"})
	list := hit["templates"].([]any)
	if len(list) == 0 {
		t.Fatal("query returned no templates")
	}
	names := map[string]bool{}
	for _, entry := range list {
		names[entry.(map[string]any)["id"].(string)] = true
	}
	for _, want := range []string{"pr-review", "security-check", "release-notes"} {
		if !names[want] {
			t.Errorf("query 'pull request' did not include %s: %v", want, names)
		}
	}
	exact := e.mustCall(t, "bots.templates.suggest", map[string]any{"query": "release notes"})
	if got := exact["templates"].([]any)[0].(map[string]any)["id"]; got != "release-notes" {
		t.Fatalf("best match for 'release notes' = %v", got)
	}
	limited := e.mustCall(t, "bots.templates.suggest", map[string]any{"query": "release", "limit": 2})
	if len(limited["templates"].([]any)) != 2 {
		t.Fatalf("limit ignored: %v", limited)
	}
	none := e.mustCall(t, "bots.templates.suggest", map[string]any{"query": "zzzz-no-such-template"})
	if len(none["templates"].([]any)) != 0 {
		t.Fatalf("unknown query matched: %v", none)
	}
	e.wantErr(t, "bots.templates.suggest", map[string]any{"query": 5}, "invalid_argument")
}

// TestBotsTemplateCatalogExactParity pins each Orca catalog entry's category, mascot and part
// counts, so drift from src/shared/bots/bot-template-catalog/*.ts fails loudly.
func TestBotsTemplateCatalogExactParity(t *testing.T) {
	type want struct {
		category, mascot              string
		connectors, schedules, events int
		skills                        int
	}
	expected := []struct {
		id string
		w  want
	}{
		{"pr-review", want{"coding", "B1", 1, 0, 1, 1}},
		{"bug-investigation", want{"coding", "H1", 1, 0, 0, 1}},
		{"dependency-updates", want{"coding", "M1", 1, 1, 0, 1}},
		{"unreviewed-work", want{"coding", "K2", 0, 1, 0, 0}},
		{"workspace-cleanup", want{"coding", "J1", 1, 1, 0, 1}},
		{"security-check", want{"coding", "N1", 1, 1, 1, 1}},
		{"release", want{"releases", "D1", 1, 1, 0, 1}},
		{"release-notes", want{"releases", "E1", 1, 0, 0, 1}},
		{"ci-failures", want{"releases", "G1", 1, 1, 1, 1}},
		{"deploy-watch", want{"releases", "I1", 1, 0, 1, 0}},
		{"support", want{"support", "A1", 0, 1, 0, 1}},
		{"feedback", want{"support", "F1", 0, 1, 0, 1}},
		{"bug-intake", want{"support", "Q1", 0, 0, 0, 1}},
		{"issue-triage", want{"support", "R3", 1, 0, 1, 1}},
		{"briefing", want{"planning", "G1", 1, 1, 0, 1}},
		{"docs-upkeep", want{"planning", "L2", 1, 1, 0, 0}},
		{"spec-drafts", want{"planning", "T1", 0, 0, 0, 1}},
		{"backlog-cleanup", want{"planning", "P3", 0, 1, 0, 1}},
		{"incident-notes", want{"ops", "H2", 0, 0, 0, 1}},
		{"oncall-handoff", want{"ops", "B1", 0, 1, 0, 1}},
		{"followup", want{"personal", "E1", 0, 1, 0, 0}},
		{"standup", want{"personal", "O1", 1, 1, 0, 1}},
	}
	catalog := botTemplates()
	if len(catalog) != len(expected) {
		t.Fatalf("catalog = %d entries, want %d", len(catalog), len(expected))
	}
	for i, exp := range expected {
		got := catalog[i]
		if got.ID != exp.id || got.Category != exp.w.category || got.Mascot != exp.w.mascot ||
			len(got.Connectors) != exp.w.connectors || len(got.Schedules) != exp.w.schedules ||
			len(got.Events) != exp.w.events || len(got.Skills) != exp.w.skills {
			t.Fatalf("entry %d = %+v, want id=%s category=%s mascot=%s counts=%d/%d/%d/%d",
				i, got, exp.id, exp.w.category, exp.w.mascot, exp.w.connectors, exp.w.schedules, exp.w.events, exp.w.skills)
		}
	}
	// Every template skill has a ported SKILL.md file.
	seenSkills := map[string]bool{}
	for _, tpl := range catalog {
		for _, sk := range tpl.Skills {
			if seenSkills[sk] {
				continue
			}
			seenSkills[sk] = true
			if _, ok := botTemplateSkillText(sk); !ok {
				t.Errorf("template skill %s has no embedded SKILL.md", sk)
			}
		}
	}
	if labels := []string{"Coding", "Releases & CI", "Support & triage", "Planning & docs", "Ops", "Personal assistant"}; len(botTemplateCategories) != len(labels) {
		t.Fatalf("categories = %d", len(botTemplateCategories))
	} else {
		for i, label := range labels {
			if botTemplateCategories[i].Label != label {
				t.Errorf("category %d label = %q, want %q", i, botTemplateCategories[i].Label, label)
			}
		}
	}
}

func TestBotsCreateFromTemplateWritesSkillsAndSoul(t *testing.T) {
	e := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	root, _ := e.srv.botsRoot()

	// Full template package: kept skill file, soul seed, origin id.
	bot := e.mustCall(t, "bots.create", map[string]any{
		"name": "Reviewer", "agent": "claude",
		"fromTemplate": map[string]any{"id": "pr-review", "skills": []any{"pr-review-checklist", "issue-triage"}},
	})["bot"].(map[string]any)
	if bot["templateId"] != "pr-review" {
		t.Fatalf("templateId = %v", bot["templateId"])
	}
	home := filepath.Join(root, bot["folder"].(string))
	raw, err := os.ReadFile(filepath.Join(home, "skills", "pr-review-checklist", "SKILL.md"))
	if err != nil || !strings.Contains(string(raw), "name: pr-review-checklist") || !strings.Contains(string(raw), "Reviewing a pull request") {
		t.Fatalf("template skill file: %v\n%s", err, raw)
	}
	if _, err := os.Stat(filepath.Join(home, "skills", "issue-triage")); !os.IsNotExist(err) {
		t.Fatalf("skill outside the template was written: %v", err)
	}
	soul, err := os.ReadFile(filepath.Join(home, "SOUL.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"# Reviewer",
		"Reviews pull requests you’re asked to review and lists risky changes.",
		"## How I work",
		"- Watches: Pull requests waiting on your review, in the repos you pick",
		"- Started from the Pull request review template.",
		"I start by reading and reporting only.",
	} {
		if !strings.Contains(string(soul), want) {
			t.Errorf("soul missing %q:\n%s", want, soul)
		}
	}

	// An empty kept list writes none of the template skills.
	empty := e.mustCall(t, "bots.create", map[string]any{
		"name":         "EmptySkills",
		"fromTemplate": map[string]any{"id": "security-check", "skills": []any{}},
	})["bot"].(map[string]any)
	emptyHome := filepath.Join(root, empty["folder"].(string))
	if _, err := os.Stat(filepath.Join(emptyHome, "skills", "security-checklist")); !os.IsNotExist(err) {
		t.Fatalf("skill written for an empty kept list: %v", err)
	}

	// Legacy templateId-only create writes all of the template's skills.
	all := e.mustCall(t, "bots.create", map[string]any{"name": "Legacy", "templateId": "support"})["bot"].(map[string]any)
	allHome := filepath.Join(root, all["folder"].(string))
	if _, err := os.Stat(filepath.Join(allHome, "skills", "issue-triage", "SKILL.md")); err != nil {
		t.Fatalf("legacy template skill missing: %v", err)
	}
}

func TestBotsCreateFromTemplateStoresDisabledSchedulesAndSetup(t *testing.T) {
	e := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	root, err := e.srv.botsRoot()
	if err != nil {
		t.Fatal(err)
	}
	tpl := botTemplateByID("ci-failures")
	bot := e.mustCall(t, "bots.create", map[string]any{
		"name": "CI watcher", "fromTemplate": map[string]any{"id": tpl.ID, "skills": []string{}},
	})["bot"].(map[string]any)
	legacy := e.mustCall(t, "bots.create", map[string]any{
		"name": "Second watcher", "templateId": tpl.ID,
	})["bot"].(map[string]any)
	autos, runs, err := loadAutomationSnapshotFromStore(context.Background(), e.srv.catalog.currentStore())
	if err != nil || len(autos) != 2 || len(runs) != 0 {
		t.Fatalf("want two saved schedules and no runs, got %d schedules, %d runs: %v", len(autos), len(runs), err)
	}
	name := "CI failures: Flaky checks"
	for i, created := range []map[string]any{bot, legacy} {
		a := autos[i]
		if target := a.botTarget(); target == nil || target.BotID != created["id"] {
			t.Fatalf("schedule attached to wrong bot: %+v", target)
		}
		wantRule, err := ValidateAutomationScheduleInput(tpl.Schedules[0].RRule, a.DTStart)
		if err != nil || a.Name != name || a.Enabled || rawJSONSet(a.On) || a.RRule != wantRule || a.NextRunAt <= a.DTStart || a.Prompt != tpl.Schedules[0].Prompt {
			t.Fatalf("not a disabled copy of the template schedule: %+v (%v)", a, err)
		}
		note, err := os.ReadFile(filepath.Join(root, created["folder"].(string), "import", "shared-setup.json"))
		if err != nil {
			t.Fatal(err)
		}
		var setup botTemplateSetup
		if err := json.Unmarshal(note, &setup); err != nil {
			t.Fatal(err)
		}
		event := tpl.Events[0]
		wantEvents := []botSetupEvent{{event.Name, event.Source, event.Event, event.Prompt}}
		if setup.Template != tpl.Name || setup.FirstSteps != tpl.FirstChat || setup.SharerNote != tpl.NeedsSetup ||
			!slices.Equal(setup.Connectors, []string{"github"}) || !slices.Equal(setup.SchedulesOff, []string{name}) ||
			!slices.Equal(setup.EventsSuggested, wantEvents) || len(setup.ToolsToSignIn) != 0 {
			t.Fatalf("wrong setup content:\n%s", note)
		}
	}
}

func TestBotTemplateCatalogSchedulesCanBeSaved(t *testing.T) {
	for _, tpl := range botTemplates() {
		if _, _, err := botTemplateArtifacts(tpl, botRecord{"id": "bot_fixture", "agent": "claude"}); err != nil {
			t.Error(err)
		}
	}
}

func TestBotsUpdatePurposeRewritesSoul(t *testing.T) {
	e := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	bot := e.mustCall(t, "bots.create", map[string]any{"name": "Scout", "purpose": "Old purpose."})["bot"].(map[string]any)
	id := bot["id"].(string)
	root, _ := e.srv.botsRoot()
	home := filepath.Join(root, bot["folder"].(string))

	readSoul := func() string {
		b, err := os.ReadFile(filepath.Join(home, "SOUL.md"))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if got := readSoul(); got != "# Scout\n\nOld purpose.\n" {
		t.Fatalf("created soul = %q", got)
	}
	e.mustCall(t, "bots.update", map[string]any{"botId": id, "updates": map[string]any{"purpose": "New purpose."}})
	if got := readSoul(); got != "# Scout\n\nNew purpose.\n" {
		t.Fatalf("updated soul = %q", got)
	}
	if _, ok := e.mustCall(t, "bots.list", nil)["bots"].([]any)[0].(map[string]any)["purpose"]; ok {
		t.Fatal("purpose leaked into the record")
	}
	// Other soul paragraphs survive a purpose edit.
	if err := os.WriteFile(filepath.Join(home, "SOUL.md"), []byte("# Scout\n\nOld.\n\nKeep this detail.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.mustCall(t, "bots.update", map[string]any{"botId": id, "updates": map[string]any{"purpose": "Fresh  purpose."}})
	if got := readSoul(); got != "# Scout\n\nFresh purpose.\n\nKeep this detail.\n" {
		t.Fatalf("soul kept paragraphs = %q", got)
	}
	list := e.mustCall(t, "bots.list", nil)["bots"].([]any)[0].(map[string]any)
	if list["specialty"] != "Fresh purpose." {
		t.Fatalf("specialty = %v", list["specialty"])
	}
	if list["homePath"] != home {
		t.Fatalf("homePath = %v, want %s", list["homePath"], home)
	}
	// Clearing removes the purpose paragraph, keeping the heading.
	e.mustCall(t, "bots.update", map[string]any{"botId": id, "updates": map[string]any{"purpose": nil}})
	if got := readSoul(); got != "# Scout\n\nKeep this detail.\n" {
		t.Fatalf("cleared soul = %q", got)
	}
	e.wantErr(t, "bots.update", map[string]any{"botId": id, "updates": map[string]any{"purpose": 4}}, "invalid_argument")
}

func TestSoulWithPurposeKeepsHeadingAndStarterReplaced(t *testing.T) {
	starter := starterSoul("Helper")
	if got := soulWithPurpose(starter, "Helper", "Reviews PRs."); got != "# Helper\n\nReviews PRs.\n" {
		t.Fatalf("starter replaced = %q", got)
	}
	if got := soulWithPurpose("", "Helper", ""); got != starter {
		t.Fatalf("empty soul = %q", got)
	}
	if got := soulWithPurpose("# Helper\n", "Helper", "What it does."); got != "# Helper\n\nWhat it does.\n" {
		t.Fatalf("heading-only soul = %q", got)
	}
}
