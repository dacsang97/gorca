package orcaskills

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLookupOrchestrationGuide(t *testing.T) {
	g, err := Lookup("orchestration")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(g.Markdown, "# Orca orchestration") || g.Description == "" {
		t.Fatalf("unexpected guide: %q / %q", g.Description, g.Markdown[:80])
	}
	names, err := g.ReferenceNames()
	if err != nil || len(names) == 0 {
		t.Fatalf("references: %v %v", names, err)
	}
	ref, err := g.Reference("references/parallel-start.md")
	if err != nil || ref.Name != "parallel-start" {
		t.Fatalf("reference: %+v %v", ref, err)
	}
	if _, err := g.Reference("nope"); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("unknown reference error = %v", err)
	}
	if full := g.Full(); !strings.Contains(full, "<!-- bundled-reference: references/parallel-start.md -->") {
		t.Fatal("full guide misses references")
	}
}

func TestLookupUnknownTopicListsTopics(t *testing.T) {
	_, err := Lookup("nope")
	if !errors.Is(err, ErrInvalidArgument) || !strings.Contains(err.Error(), "orchestration") {
		t.Fatalf("err = %v", err)
	}
}

func TestHostCapabilityBlocksAreWithheld(t *testing.T) {
	g, err := Lookup("orca-cli")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(g.Markdown, "host-capability") {
		t.Fatal("host-gated block was served")
	}
}

func TestInstallStatusRemove(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	env := Env{Home: home}
	detected := []string{"claude", "codex", "aider"}

	st := env.GetStatus(detected)
	if st.Installed || len(st.Roots) != 2 {
		t.Fatalf("fresh status = %+v", st)
	}
	st, err := env.Install(detected)
	if err != nil || !st.Installed || !st.Current {
		t.Fatalf("install = %+v, %v", st, err)
	}
	for _, p := range []string{".agents/skills/orchestration/SKILL.md", ".claude/skills/orca-cli/SKILL.md"} {
		if _, err := os.Stat(filepath.Join(home, p)); err != nil {
			t.Fatalf("missing %s: %v", p, err)
		}
	}
	for _, a := range st.Agents {
		switch a.Agent {
		case "aider":
			if !a.Unsupported || a.Installed {
				t.Fatalf("aider = %+v", a)
			}
		default:
			if !a.Installed {
				t.Fatalf("%s not installed: %+v", a.Agent, a)
			}
		}
	}
	st, err = env.Remove(detected)
	if err != nil || st.Installed {
		t.Fatalf("remove = %+v, %v", st, err)
	}
	if _, err := os.Stat(filepath.Join(home, ".agents/skills/orchestration")); !os.IsNotExist(err) {
		t.Fatalf("folder left behind: %v", err)
	}
}

func TestInstallCodeBuddySkills(t *testing.T) {
	for _, mode := range []string{"custom", "relative", "unset"} {
		t.Run(mode, func(t *testing.T) {
			home := t.TempDir()
			config := filepath.Join(home, ".codebuddy")
			var override string
			switch mode {
			case "custom":
				config = t.TempDir()
				override = config
			case "relative":
				override = "relative-config"
			}
			if err := os.MkdirAll(config, 0o755); err != nil {
				t.Fatal(err)
			}
			env := Env{Home: home, Getenv: func(key string) string {
				if key == "CODEBUDDY_CONFIG_DIR" {
					return override
				}
				return ""
			}}
			if _, err := env.Install(nil); err != nil {
				t.Fatal(err)
			}
			status := env.GetStatus([]string{"codebuddy"})
			path := filepath.Join(config, "skills")
			if len(status.Agents) != 1 || status.Agents[0].Path != path || !status.Agents[0].Installed {
				t.Fatalf("CodeBuddy status = %+v, want skills installed in %s", status.Agents, path)
			}
			stub := filepath.Join(path, "orchestration", "SKILL.md")
			if _, err := os.Stat(stub); err != nil {
				t.Fatalf("CodeBuddy skill missing: %v", err)
			}
			if _, err := env.Remove(nil); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(stub); !os.IsNotExist(err) {
				t.Fatalf("CodeBuddy skill still present after removal: %v", err)
			}
		})
	}
}

func TestInstallLeavesForeignSkillAlone(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".agents", "skills", "orchestration")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: orchestration\n---\nmine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	env := Env{Home: home}
	if _, err := env.Install(nil); err == nil {
		t.Fatal("expected a conflict error")
	}
	b, _ := os.ReadFile(filepath.Join(dir, "SKILL.md"))
	if !strings.Contains(string(b), "mine") {
		t.Fatal("foreign skill was overwritten")
	}
	if _, err := env.Remove(nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "SKILL.md")); err != nil {
		t.Fatal("foreign skill was removed")
	}
}

func TestInstallRefreshesOrcaStub(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".agents", "skills", "orchestration")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	old := "---\nname: orchestration\n---\nThis discovery stub loads the version-matched guide from the Orca executable used for this session.\n"
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := Env{Home: home}.Install(nil)
	if err != nil || !st.Current {
		t.Fatalf("install = %+v, %v", st, err)
	}
}

func TestDebugSkillInstallsSeparatelyAndServesGuide(t *testing.T) {
	home := t.TempDir()
	env := Env{Home: home}
	st, err := env.InstallSkills(DebugSkills, nil)
	if err != nil || !st.Installed || !st.Current {
		t.Fatalf("install debug skill: %+v %v", st, err)
	}
	if env.GetStatus(nil).Installed {
		t.Fatal("installing the debug skill must not install the Orchestrator skills")
	}
	if _, err := env.RemoveSkills(DebugSkills, nil); err != nil || env.SkillsStatus(DebugSkills, nil).Installed {
		t.Fatalf("remove debug skill: %v", err)
	}
	g, err := Lookup("gorca-debug")
	if err != nil || !strings.Contains(g.Markdown, "ORCA debug log") {
		t.Fatalf("gorca-debug guide: %v", err)
	}
}
