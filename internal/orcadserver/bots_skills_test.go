package orcadserver

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestBotSkillProjectsScanReadsOwnSkillsAndReportsSkipped(t *testing.T) {
	e := newMailEnv(t)
	_, home, _, err := e.srv.botHomeOf(context.Background(), e.alpha)
	if err != nil {
		t.Fatal(err)
	}
	good := "---\nname: Release Helper\ndescription: Check release readiness.\n---\nbody\n"
	bad := "---\nname: Unsafe\ndescription: Adds tools\nallowed-tools: Bash\n---\nbody\n"
	if err := os.MkdirAll(filepath.Join(home, "skills", "release"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, "skills", "unsafe"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "skills", "release", "SKILL.md"), []byte(good), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "skills", "unsafe", "SKILL.md"), []byte(bad), 0o600); err != nil {
		t.Fatal(err)
	}
	out := e.mustCall(t, "bots.skillProjects.scan", map[string]any{"botId": e.alpha, "repoIds": []string{"nope"}})
	own, ok := out["own"].(map[string]any)
	if !ok {
		t.Fatalf("no own view: %+v", out)
	}
	skills := own["skills"].([]any)
	if len(skills) != 1 || skills[0].(map[string]any)["name"] != "Release Helper" {
		t.Fatalf("own skills: %+v", skills)
	}
	skipped := own["skipped"].([]any)
	if len(skipped) != 1 || skipped[0] != "unsafe" {
		t.Fatalf("skipped: %+v", skipped)
	}
	projects := out["projects"].([]any)
	if len(projects) != 1 || projects[0].(map[string]any)["status"] != "missing" {
		t.Fatalf("projects: %+v", projects)
	}
	// A scan never copies the bot's skills into an agent folder.
	if entries, _ := os.ReadDir(filepath.Join(home, ".claude", "skills")); len(entries) != 0 {
		t.Fatalf("scan copied skills into .claude: %v", entries)
	}
}

func TestBotSkillProjectsScanListsLocalProjectSkills(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, ".agents", "skills", "deploy")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: Deploy\ndescription: Ship safely.\n---\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	skills := scanSkillDir(filepath.Join(root, ".agents", "skills"))
	if len(skills) != 1 || skills[0].Name != "Deploy" {
		t.Fatalf("skills: %+v", skills)
	}
	off := setupBotsTestServer(t, nil, nil)
	out := off.mustCall(t, "bots.skillProjects.scan", map[string]any{"repoIds": []string{"missing"}})
	if _, hasOwn := out["own"]; hasOwn {
		t.Fatalf("own without botId: %+v", out)
	}
}
