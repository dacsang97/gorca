package bots

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestProjectSkillsReviewRequiresExplicitApproval(t *testing.T) {
	b := Bot{ID: "bot", Name: "Scout"}
	s := NewState()
	d := &Detail{}
	s.Details[b.ID] = d
	project := SkillProjectView{RepoID: "project", Name: "Release", Status: "local"}
	d.Skills = &SkillScan{Available: []SkillProjectView{project}}
	var review SkillProjectReview
	if err := json.Unmarshal([]byte(`{"repoId":"project","name":"Release","digest":"reviewed-digest","skills":[{"name":"Deploy","path":".agents/skills/deploy/SKILL.md","body":"Read the release checklist."}]}`), &review); err != nil {
		t.Fatal(err)
	}
	var writes []string
	cb := Callbacks{
		OnReviewSkillProject: func(_ Bot, repo string, done func(*SkillProjectReview, error)) {
			if repo != project.RepoID {
				t.Fatalf("wrong review: %s", repo)
			}
			done(&review, nil)
		},
		OnChangeSkillProject: func(_ Bot, repo, digest string, done func(error)) {
			writes = append(writes, repo+":"+digest)
			done(nil)
		},
	}
	tester := ui.NewTester(func(c *ui.Context) {
		c.SetTheme(theme.Dark.UITheme())
		ui.Column(c).FillWidth().Children(func() { renderSkillsSection(c, s, b, theme.Dark, cb) })
	}, 900, 820)
	tester.Frame()
	click := func(label string) {
		t.Helper()
		if err := tester.Click(label); err != nil {
			t.Fatalf("%s: %v\n%s", label, err, strings.Join(tester.Texts(), "\n"))
		}
		tester.Frame()
	}
	click("Review skills from Release")
	if text := strings.Join(tester.Texts(), "\n"); !strings.Contains(text, "Read the release checklist.") || len(writes) != 0 {
		t.Fatalf("review did not show the approved text before saving: %v %s", writes, text)
	}
	click("Cancel")
	if len(writes) != 0 {
		t.Fatalf("review cancellation wrote: %v", writes)
	}
	click("Review skills from Release")
	click("Approve these skills")
	if len(writes) != 1 || writes[0] != "project:reviewed-digest" {
		t.Fatalf("wrong review approved: %v", writes)
	}
	d.Skills.Projects = []SkillProjectView{project}
	tester.Frame()
	click("Unlink Release")
	click("Unlink project")
	if len(writes) != 2 || writes[1] != "project:" {
		t.Fatalf("wrong project unlinked: %v", writes)
	}
}

func TestSkillsSectionNamesTheBoundProject(t *testing.T) {
	b := Bot{ID: "bot", Name: "Scout", ProjectID: "project"}
	s := NewState()
	s.Details[b.ID] = &Detail{Skills: &SkillScan{Available: []SkillProjectView{{RepoID: "project", Name: "Release", Status: "local", Bound: true}}}}
	tester := ui.NewTester(func(c *ui.Context) {
		c.SetTheme(theme.Dark.UITheme())
		ui.Column(c).FillWidth().Children(func() {
			renderSkillsSection(c, s, b, theme.Dark, Callbacks{
				OnReviewSkillProject: func(Bot, string, func(*SkillProjectReview, error)) {},
				OnChangeSkillProject: func(Bot, string, string, func(error)) {},
			})
		})
	}, 900, 600)
	tester.Frame()
	if text := strings.Join(tester.Texts(), "\n"); !strings.Contains(text, "Bound project") || !strings.Contains(text, "after you review") {
		t.Fatalf("bound project not named as a review-first skill source:\n%s", text)
	}
}
