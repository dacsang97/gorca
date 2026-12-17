package orcadserver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBotsTemplateCatalogPortedFromOrca(t *testing.T) {
	catalog := botTemplates()
	if len(catalog) != 24 {
		t.Fatalf("catalog has %d entries, want 24", len(catalog))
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
	if len(out["templates"].([]any)) != 24 {
		t.Fatalf("templates = %d, want 24", len(out["templates"].([]any)))
	}

	all := e.mustCall(t, "bots.templates.suggest", nil)
	if len(all["templates"].([]any)) != 24 {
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
