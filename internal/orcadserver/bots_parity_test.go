package orcadserver

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/bottemplates"
)

// fakeOrcaBotFolder lays out an Orca bot home under the fake ~/.orca/bots.
func fakeOrcaBotFolder(t *testing.T, e *botsTestEnv, folder string, files map[string]string) string {
	t.Helper()
	old := importHome
	importHome = func() (string, error) { return filepath.Dir(e.orcaHome), nil }
	t.Cleanup(func() { importHome = old })
	dir := filepath.Join(e.orcaHome, "bots", folder)
	for rel, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

var orcaBotFolderFiles = map[string]string{
	"SOUL.md":                   "# OverLord\n\nLeads the platform team and splits the work.\n",
	"MEMORY.md":                 "# Memory\n\n- fact one\n",
	"memory/notes.md":           "notes\n",
	"skills/triage/SKILL.md":    "---\nname: triage\ndescription: Triage issues\n---\nbody\n",
	"memory/.env":               "TOKEN=abc\n",
	"memory/api-token.md":       "nothing\n",
	"bot.json":                  `{"id":"orca-1","name":"OverLord","agent":"codex","permissionMode":"bypassPermissions"}`,
	"AGENTS.md":                 "generated\n",
	"credentials/key.txt":       "secret\n",
	"memory/leak.md":            "key sk-ant-api03-abcdefghijklmnopqrstuvwxyz0123456789\n",
	"skills/triage/id_rsa":      "private\n",
	"skills/triage/run.sh":      "echo hi\n",
	"unrelated/other-thing.txt": "x\n",
}

func TestOrcaBotFolderIsAnImportSource(t *testing.T) {
	e := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	src := fakeOrcaBotFolder(t, e, "over-lord", orcaBotFolderFiles)
	before := snapshotTree(t, e.orcaHome)

	out := e.mustCall(t, "bots.import.sources", nil)
	var found map[string]any
	for _, s := range out["sources"].([]any) {
		if s.(map[string]any)["app"] == "orca" {
			found = s.(map[string]any)
		}
	}
	if found == nil {
		t.Fatalf("bots.import.sources lists no Orca source: %v", out)
	}
	bots := found["bots"].([]any)
	if len(bots) != 1 || bots[0].(map[string]any)["agent"] != "over-lord" || bots[0].(map[string]any)["name"] != "OverLord" ||
		bots[0].(map[string]any)["absolutePath"] != src {
		t.Fatalf("Orca source bots: %v", bots)
	}

	res := e.mustCall(t, "bots.create", map[string]any{"importedFrom": map[string]any{"app": "orca", "path": src}})
	created := res["bot"].(map[string]any)
	if created["name"] != "OverLord" || created["agent"] != "codex" || created["folder"] != "over-lord" {
		t.Fatalf("created: %v", created)
	}
	if _, ok := created["permissionMode"]; ok {
		t.Fatalf("the old bot's mode came over: %v", created["permissionMode"])
	}
	if created["status"] == "imported" || created["paused"] != false {
		t.Fatalf("an import from a folder is a normal GOrca bot: %v", created)
	}
	root, _ := e.srv.botsRoot()
	home := filepath.Join(root, "over-lord")
	for rel, want := range map[string]string{
		"SOUL.md": orcaBotFolderFiles["SOUL.md"], "MEMORY.md": orcaBotFolderFiles["MEMORY.md"],
		"memory/notes.md": "notes\n", "skills/triage/run.sh": "echo hi\n", "skills/triage/SKILL.md": orcaBotFolderFiles["skills/triage/SKILL.md"],
	} {
		got, err := os.ReadFile(filepath.Join(home, filepath.FromSlash(rel)))
		if err != nil || string(got) != want {
			t.Errorf("%s: %q, %v", rel, got, err)
		}
	}
	for _, rel := range []string{"memory/.env", "memory/api-token.md", "memory/leak.md", "credentials", "skills/triage/id_rsa", "unrelated"} {
		if _, err := os.Lstat(filepath.Join(home, filepath.FromSlash(rel))); err == nil {
			t.Errorf("%s came over", rel)
		}
	}
	if agents, _ := os.ReadFile(filepath.Join(home, "AGENTS.md")); string(agents) == "generated\n" {
		t.Error("AGENTS.md was copied, not generated")
	}
	if after := snapshotTree(t, e.orcaHome); !reflect.DeepEqual(before, after) {
		t.Fatal("the import wrote into the Orca folder")
	}
	if sf := anyStrings(res["imported"].(map[string]any)["skillFiles"]); len(sf) != 1 || sf[0] != "skills/triage/run.sh" {
		t.Errorf("skill files not reported: %v", sf)
	}
	// The source now says which bot it became.
	for _, s := range e.srv.importSources(context.Background()) {
		if s.App == "orca" && (s.Bots[0].ImportedAs == nil || s.Bots[0].ImportedAs["botId"] != created["id"]) {
			t.Fatalf("importedAs: %+v", s.Bots[0])
		}
	}
	// Roster purpose is the imported soul's first paragraph.
	roster := e.mustCall(t, "bots.roster", nil)["bots"].([]any)
	if roster[0].(map[string]any)["specialty"] != "Leads the platform team and splits the work." {
		t.Fatalf("roster: %v", roster)
	}
}

func TestOrcaBotFolderImportRefusesWhatIsNotAnOrcaBotHome(t *testing.T) {
	e := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	fakeOrcaBotFolder(t, e, "over-lord", orcaBotFolderFiles)
	outside := t.TempDir()
	_ = os.WriteFile(filepath.Join(outside, "SOUL.md"), []byte("# X\n\nx\n"), 0o600)
	link := filepath.Join(e.orcaHome, "bots", "linked")
	if err := os.Symlink(outside, link); err != nil {
		t.Skip("no symlinks")
	}
	for _, from := range []map[string]any{
		{"app": "orca", "path": outside},
		{"app": "orca", "path": link},
		{"app": "orca", "path": filepath.Join(e.orcaHome, "bots", "..", "bots", "over-lord", "memory")},
		{"app": "orca", "path": filepath.Join(e.orcaHome, "bots", "nobody")},
		{"app": "orca", "agent": "nobody"},
	} {
		if _, err := e.call(t, "bots.create", map[string]any{"name": "X", "importedFrom": from}); err == nil {
			t.Errorf("imported from %v", from)
		}
	}
}

func TestOrcaBotFolderImportAgentSelectsTheFolderOrTheRuntime(t *testing.T) {
	e := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	fakeOrcaBotFolder(t, e, "over-lord", orcaBotFolderFiles)
	fakeOrcaBotFolder(t, e, "reviewer", map[string]string{"SOUL.md": "# Reviewer\n\nReviews PRs.\n", "bot.json": `{"name":"Reviewer","agent":"claude"}`})
	// import-agent names the source bot: the folder it is.
	b := e.mustCall(t, "bots.create", map[string]any{"importedFrom": map[string]any{"app": "orca", "agent": "reviewer"}})["bot"].(map[string]any)
	if b["name"] != "Reviewer" || b["agent"] != "claude" {
		t.Fatalf("by folder: %v", b)
	}
	// It may instead name the agent the new bot runs on; --agent still wins.
	b = e.mustCall(t, "bots.create", map[string]any{"name": "Two", "importedFrom": map[string]any{"app": "orca", "path": filepath.Join(e.orcaHome, "bots", "over-lord"), "agent": "omp"}})["bot"].(map[string]any)
	if b["agent"] != "omp" {
		t.Fatalf("by runtime: %v", b)
	}
	b = e.mustCall(t, "bots.create", map[string]any{"name": "Three", "agent": "claude", "importedFrom": map[string]any{"app": "orca", "path": filepath.Join(e.orcaHome, "bots", "over-lord"), "agent": "omp"}})["bot"].(map[string]any)
	if b["agent"] != "claude" {
		t.Fatalf("--agent: %v", b)
	}
}

func TestBotsRunOnOmp(t *testing.T) {
	e := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	b := e.mustCall(t, "bots.create", map[string]any{"name": "Pi", "agent": "omp"})["bot"].(map[string]any)
	if b["agent"] != "omp" {
		t.Fatalf("created: %v", b)
	}
	e.mustCall(t, "bots.update", map[string]any{"botId": b["id"], "updates": map[string]any{"agent": "codex"}})
	e.mustCall(t, "bots.update", map[string]any{"botId": b["id"], "updates": map[string]any{"agent": "omp"}})
	e.wantErr(t, "bots.create", map[string]any{"name": "Nope", "agent": "gemini"}, "invalid_argument")
}

func TestBotFolderSplitsWordsLikeOrca(t *testing.T) {
	for name, want := range map[string]string{
		"OverLord":              "over-lord",
		"Over Lord":             "over-lord",
		"CI Guard":              "ci-guard",
		"DB Specialist":         "db-specialist",
		"HTTPServer":            "http-server",
		"Workspace cleanup":     "workspace-cleanup",
		"agentPlatformEngineer": "agent-platform-engineer",
		"Nerdings":              "nerdings",
		"v2Bot":                 "v2-bot",
		"!!!":                   "bot",
	} {
		if got := botFolderSlug(name); got != want {
			t.Errorf("botFolderSlug(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestBotPurposeIsLikeOrcas(t *testing.T) {
	long := strings.Repeat("word ", 40)
	for name, tc := range map[string]struct{ soul, want string }{
		"first paragraph": {"# A\n\nLeads the team.\n\nSecond.\n", "Leads the team."},
		"lines joined":    {"# A\n\nLeads\nthe   team.\n", "Leads the team."},
		"starter":         {starterSoul("A"), ""},
		"capped":          {"# A\n\n" + long + "\n", strings.TrimSpace(strings.Repeat("word ", 23)) + "…"},
	} {
		if got := soulSpecialty(tc.soul); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
	if n := len([]rune(soulSpecialty("# A\n\n" + strings.Repeat("x", 300) + "\n"))); n != 120 {
		t.Errorf("an unbroken paragraph is cut to 120 characters with an ellipsis, got %d", n)
	}
}

func TestBotListCarriesPurposeFromSoul(t *testing.T) {
	e := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	e.mustCall(t, "bots.create", map[string]any{"name": "Helper", "purpose": "Reviews pull requests."})
	e.mustCall(t, "bots.create", map[string]any{"name": "Blank"})
	got := map[string]any{}
	for _, b := range e.mustCall(t, "bots.list", nil)["bots"].([]any) {
		m := b.(map[string]any)
		got[m["name"].(string)] = m["specialty"]
	}
	if got["Helper"] != "Reviews pull requests." || got["Blank"] != nil {
		t.Fatalf("bots.list purposes: %v", got)
	}
}

func TestOrcaImportNeverCopiesTheOldBotsPermissionMode(t *testing.T) {
	e := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	fakeOrcaBotFolder(t, e, "planner", map[string]string{"SOUL.md": "# Planner\n\nPlans.\n", "bot.json": `{"name":"Planner","permissionMode":"plan"}`})
	out := e.mustCall(t, "bots.create", map[string]any{"importedFrom": map[string]any{"app": "orca", "agent": "planner"}})
	if _, ok := out["bot"].(map[string]any)["permissionMode"]; ok {
		t.Fatalf("copied: %v", out["bot"])
	}
	if !strings.Contains(strings.Join(anyStrings(out["imported"].(map[string]any)["skipped"]), "\n"), "permissionMode") {
		t.Fatalf("not reported: %v", out["imported"])
	}
}

func anyStrings(v any) []string {
	var out []string
	for _, x := range v.([]any) {
		out = append(out, x.(string))
	}
	return out
}

func TestPurposeOnImportKeepsOneHeadingAndOneLine(t *testing.T) {
	e := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	fakeOrcaBotFolder(t, e, "over-lord", orcaBotFolderFiles)
	e.mustCall(t, "bots.create", map[string]any{"name": "Boss", "purpose": "Leads\n  the   team " + strings.Repeat("x ", 100), "importedFrom": map[string]any{"app": "orca", "agent": "over-lord"}})
	root, _ := e.srv.botsRoot()
	soul, _ := os.ReadFile(filepath.Join(root, "boss", "SOUL.md"))
	lines := strings.Split(string(soul), "\n")
	if lines[0] != "# Boss" || strings.Count(string(soul), "\n# ") != 0 || strings.HasPrefix(lines[2], "Leads the team") == false || len([]rune(lines[2])) > botPurposeMax {
		t.Fatalf("SOUL.md:\n%s", soul)
	}
	if !strings.Contains(string(soul), "Leads the platform team and splits the work.") {
		t.Fatalf("old soul lost:\n%s", soul)
	}
}

func TestOrcaImportAgentNamedLikeARuntimeIsNotGuessed(t *testing.T) {
	e := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	fakeOrcaBotFolder(t, e, "claude", map[string]string{"SOUL.md": "# Claude\n\nx\n"})
	fakeOrcaBotFolder(t, e, "other", map[string]string{"SOUL.md": "# Other\n\nx\n"})
	// A folder named like an agent: --import-agent alone is ambiguous, and so is another folder's path.
	e.wantErr(t, "bots.create", map[string]any{"name": "A", "importedFrom": map[string]any{"app": "orca", "agent": "claude"}}, "invalid_argument")
	e.wantErr(t, "bots.create", map[string]any{"name": "B", "importedFrom": map[string]any{"app": "orca", "path": filepath.Join(e.orcaHome, "bots", "other"), "agent": "claude"}}, "invalid_argument")
	// Its own path settles it.
	b := e.mustCall(t, "bots.create", map[string]any{"name": "C", "importedFrom": map[string]any{"app": "orca", "path": filepath.Join(e.orcaHome, "bots", "claude"), "agent": "claude"}})["bot"].(map[string]any)
	if b["importedFrom"].(map[string]any)["agent"] != "claude" {
		t.Fatalf("%v", b["importedFrom"])
	}
}

func TestLinkedOrcaBotsFolderIsNoSource(t *testing.T) {
	e := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	real := t.TempDir()
	_ = os.MkdirAll(filepath.Join(real, "x"), 0o700)
	_ = os.WriteFile(filepath.Join(real, "x", "SOUL.md"), []byte("# X\n\nx\n"), 0o600)
	if err := os.MkdirAll(e.orcaHome, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, filepath.Join(e.orcaHome, "bots")); err != nil {
		t.Skip("no symlinks")
	}
	old := importHome
	importHome = func() (string, error) { return filepath.Dir(e.orcaHome), nil }
	t.Cleanup(func() { importHome = old })
	for _, s := range e.srv.importSources(context.Background()) {
		if s.App == "orca" {
			t.Fatalf("a linked bots folder is a source: %+v", s)
		}
	}
}

func TestPurposeReadsOnlyTheStartOfSoul(t *testing.T) {
	e := setupBotsTestServer(t, map[string]string{"settings": botsOn}, nil)
	b := e.mustCall(t, "bots.create", map[string]any{"name": "Big", "purpose": "Does big things."})["bot"].(map[string]any)
	root, _ := e.srv.botsRoot()
	f, err := os.OpenFile(filepath.Join(root, b["folder"].(string), "SOUL.md"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("\n" + strings.Repeat("filler line\n", 300<<10/12*3))
	_ = f.Close()
	got := e.mustCall(t, "bots.roster", nil)["bots"].([]any)[0].(map[string]any)["specialty"]
	if got != "Does big things." {
		t.Fatalf("roster purpose: %v", got)
	}
	if d, err := readHomeFilePrefix(root, filepath.Join(root, b["folder"].(string)), "SOUL.md", botSpecialtyReadMax); err != nil || len(d) != botSpecialtyReadMax {
		t.Fatalf("prefix read: %d %v", len(d), err)
	}
}

func TestPurposeSoulIsOneCappedLine(t *testing.T) {
	got := purposeSoul("A", "Reviews\n\n  pull   requests. "+strings.Repeat("word ", 60))
	line := strings.Split(got, "\n")[2]
	if strings.Contains(line, "  ") || len([]rune(line)) > botPurposeMax || !strings.HasPrefix(line, "Reviews pull requests. word") || !strings.HasSuffix(line, "…") {
		t.Fatalf("%q", got)
	}
	if strings.Count(got, "\n") != 3 {
		t.Fatalf("lines: %q", got)
	}
}

func TestNewBotKeepsFullIdentityAndShortPreview(t *testing.T) {
	e := setupBotsTestServer(t, nil, nil)
	purpose := strings.Repeat("Review the current change. ", 8) + "\n\nAsk before editing."
	e.mustCall(t, "bots.create", map[string]any{"name": "Scout", "purpose": purpose})
	root, _ := e.srv.botsRoot()
	soul, err := os.ReadFile(filepath.Join(root, "scout", "SOUL.md"))
	if err != nil || string(soul) != "# Scout\n\n"+purpose+"\n" {
		t.Fatalf("identity: %q %v", soul, err)
	}
	if preview := soulSpecialty(string(soul)); len([]rune(preview)) > botPurposeMax || !strings.HasSuffix(preview, "…") {
		t.Fatal(preview)
	}
	e.wantErr(t, "bots.create", map[string]any{"name": "Long", "purpose": strings.Repeat("界", 1001)}, "invalid_argument")
}

func TestLocalBotTemplatePackages(t *testing.T) {
	for _, tmpl := range bottemplates.Catalog {
		for _, schedule := range tmpl.Schedules {
			if _, err := ValidateAutomationScheduleInput(schedule.RRule, time.Now().UnixMilli()); err != nil {
				t.Errorf("%s: %v", tmpl.ID, err)
			}
		}
		if tmpl.Skill != "" {
			data, err := tmpl.SkillText()
			if _, ok := cleanSkillFile(data); err != nil || !ok {
				t.Errorf("%s skill rejected: %v", tmpl.ID, err)
			}
		}
	}
	e := setupBotsTestServer(t, nil, nil)
	root, _ := e.srv.botsRoot()
	for _, name := range []string{"review", "plain"} {
		e.mustCall(t, "bots.create", map[string]any{"name": name, "templateId": "pr-review", "omitSkill": name == "plain"})
		data, err := os.ReadFile(filepath.Join(root, name, "skills", "pr-review-checklist", "SKILL.md"))
		if name == "review" && (err != nil || !strings.Contains(string(data), "pr-review-checklist")) {
			t.Fatalf("skill not installed: %v", err)
		}
		if name == "plain" && !os.IsNotExist(err) {
			t.Fatal("removed skill was installed")
		}
	}
	e.wantErr(t, "bots.create", map[string]any{"templateId": "../other"}, "invalid_argument")
}
