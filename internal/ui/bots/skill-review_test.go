package bots

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestProjectSkillsNeedExplicitApprovalOfTheExactText(t *testing.T) {
	b := Bot{ID: "bot", Name: "Scout", Agent: "claude", WorkspaceID: "folder:bot", ProjectID: "project"}
	project := SkillProjectView{RepoID: "project", Name: "Release", Status: "local", ReviewStatus: "needsReview", Bound: true}
	scan := SkillScan{Available: []SkillProjectView{project}}
	var review SkillProjectReview
	if err := json.Unmarshal([]byte(`{"repoId":"project","name":"Release","digest":"reviewed-digest","skills":[{"name":"Deploy","path":".agents/skills/deploy/SKILL.md","body":"Read the release checklist."}]}`), &review); err != nil {
		t.Fatal(err)
	}
	var writes []string
	cb := Callbacks{
		Palette:       theme.Dark,
		LoadSkillScan: func(_ Bot, done func(SkillScan, error)) { done(scan, nil) },
		LoadSkills:    func(_ Bot, done func([]string, error)) { done(nil, nil) },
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
	s := NewState()
	s.SetBots([]Bot{b})
	s.Panel.openPreferences(b, "Skills")
	tt := ui.NewTester(func(c *ui.Context) {
		c.SetTheme(cb.Palette.UITheme())
		ui.Column(c).Fill().Children(func() { renderSettings(c, s, b, cb.Palette, cb) })
	}, 900, 900)
	tt.Frame()
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("%s: %v\n%s", label, err, strings.Join(tt.Texts(), "\n"))
		}
		tt.Frame()
	}
	if text := strings.Join(tt.Texts(), "\n"); !strings.Contains(text, "Bound project") || !strings.Contains(text, "after you review") || !strings.Contains(text, "Needs review") {
		t.Fatalf("the bound project is not named as a review-first skill source:\n%s", text)
	}
	click("Review")
	if !tt.HasText("Read the release checklist.") || len(writes) != 0 {
		t.Fatalf("the review did not show the text before saving: %v %v", writes, tt.Texts())
	}
	click("Cancel")
	if len(writes) != 0 {
		t.Fatalf("cancelling wrote: %v", writes)
	}
	click("Review")
	click("Approve these skills")
	if len(writes) != 1 || writes[0] != "project:reviewed-digest" {
		t.Fatalf("wrong review approved: %v", writes)
	}
	scan.Projects = []SkillProjectView{project}
	s.Panel.prefs.scan = nil // the host's next scan lists it as linked
	tt.Frame()
	click("Unlink")
	if len(writes) != 1 {
		t.Fatal("unlinking wrote before it was confirmed")
	}
	click("Unlink project")
	if len(writes) != 2 || writes[1] != "project:" {
		t.Fatalf("wrong project unlinked: %v", writes)
	}
}

func TestProjectSkillReviewFailureStaysInTheDialog(t *testing.T) {
	b := Bot{ID: "bot", Name: "Scout", Agent: "claude"}
	scan := SkillScan{Available: []SkillProjectView{{RepoID: "p", Name: "Release", Status: "local"}}}
	cb := Callbacks{
		Palette:       theme.Dark,
		LoadSkillScan: func(_ Bot, done func(SkillScan, error)) { done(scan, nil) },
		OnReviewSkillProject: func(_ Bot, _ string, done func(*SkillProjectReview, error)) {
			done(&SkillProjectReview{RepoID: "p", Digest: "d", Skills: []struct{ Name, Path, Body string }{{Name: "x", Path: "x", Body: "y"}}}, nil)
		},
		OnChangeSkillProject: func(Bot, string, string, func(error)) {},
	}
	var finish func(error)
	cb.OnChangeSkillProject = func(_ Bot, _, _ string, done func(error)) { finish = done }
	s := NewState()
	s.SetBots([]Bot{b})
	s.Panel.openPreferences(b, "Skills")
	tt := ui.NewTester(func(c *ui.Context) {
		c.SetTheme(cb.Palette.UITheme())
		ui.Column(c).Fill().Children(func() { renderSettings(c, s, b, cb.Palette, cb) })
	}, 900, 900)
	tt.Frame()
	for _, label := range []string{"Review", "Approve these skills"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err, tt.Texts())
		}
		tt.Frame()
	}
	finish(errTest("The project skills changed after review."))
	tt.Frame()
	if !tt.HasText("The project skills changed after review.") || s.Panel.prefs.scan.review == nil {
		t.Fatalf("a failed save must keep the dialog open with its reason: %v", tt.Texts())
	}
}

type errTest string

func (e errTest) Error() string { return string(e) }
