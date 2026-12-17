package orcadserver

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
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

	created := e.mustCall(t, "bots.create", map[string]any{"importedFrom": map[string]any{"app": "orca", "path": src}})["bot"].(map[string]any)
	if created["name"] != "OverLord" || created["agent"] != "codex" || created["folder"] != "over-lord" {
		t.Fatalf("created: %v", created)
	}
	if _, ok := created["permissionMode"]; ok {
		t.Fatalf("a bypass mode came over from the source: %v", created["permissionMode"])
	}
	if created["status"] == "imported" || created["paused"] != false {
		t.Fatalf("an import from a folder is a normal GOrca bot: %v", created)
	}
	root, _ := e.srv.botsRoot()
	home := filepath.Join(root, "over-lord")
	for rel, want := range map[string]string{
		"SOUL.md": orcaBotFolderFiles["SOUL.md"], "MEMORY.md": orcaBotFolderFiles["MEMORY.md"],
		"memory/notes.md": "notes\n", "skills/triage/SKILL.md": orcaBotFolderFiles["skills/triage/SKILL.md"],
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
