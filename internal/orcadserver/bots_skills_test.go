package orcadserver

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func TestReviewedBotProjectSkillsReachOnlyCurrentLinkedTurns(t *testing.T) {
	e := newBotChatEnv(t)
	project, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	write := func(root, rel, content string) {
		t.Helper()
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	skill := func(name, text string) string {
		return "---\nname: " + name + "\ndescription: Release process\n---\n" + text + "\n"
	}
	write(project, ".agents/skills/release/SKILL.md", skill("Release", "approved-project-checklist"))
	write(project, ".agents/skills/second/SKILL.md", skill("release", "duplicate-must-not-arrive"))
	write(project, ".agents/skills/release/script.sh", "project-script-must-not-arrive")
	write(project, ".agents/skills/unsafe/SKILL.md", "---\nname: Unsafe\ndescription: test\nhooks: dangerous\n---\nhook-must-not-arrive\n")
	write(project, "AGENTS.md", "project-instructions-must-not-arrive")
	write(project, ".claude/settings.json", `{"sentinel":"settings-must-not-arrive"}`)
	if err := os.Symlink(filepath.Join(project, "AGENTS.md"), filepath.Join(project, ".agents/skills/unsafe", "LINK.md")); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(project, ".agents", "skills", "linked")
	if err := os.Symlink(filepath.Join(project, ".agents", "skills", "release"), link); err != nil {
		t.Fatal(err)
	}
	result, addErr := e.srv.dispatchLocal(context.Background(), localrpc.Request{Method: "repo.add", Params: mustJSON(map[string]string{"path": project, "kind": "folder"})})
	if addErr != nil {
		t.Fatal(addErr)
	}
	repoID := result.(map[string]any)["repo"].(orcarpc.RepoInfo).ID
	create := func(name string) (any, string) {
		bot := e.mustCall(t, "bots.create", map[string]any{"name": name})["bot"].(map[string]any)
		id := bot["id"]
		sid := e.mustCall(t, "bots.chat.open", map[string]any{"botId": id})["sessionId"].(string)
		return id, sid
	}
	id, sid := create("Release")
	_, otherSID := create("Other")
	send := func(sid, message string) string {
		t.Helper()
		e.send(t, context.Background(), sid, message)
		text := e.lastSend(t).text
		e.claude(sid, claudeInit, claudeResult("done", "result-"+message))
		return text
	}
	if text := send(sid, "before"); strings.Contains(text, "approved-project-checklist") {
		t.Fatal("an unapproved registered project reached the agent")
	}
	params := map[string]any{"botId": id, "reviewRepoId": repoID}
	e.wantErr(t, "bots.skillProjects.scan", map[string]any{"botId": id, "reviewRepoId": repoID, "callerInAgentSession": true}, "forbidden")
	review := e.mustCall(t, "bots.skillProjects.scan", params)["review"].(map[string]any)
	if docs := review["skills"].([]any); len(docs) != 1 || docs[0].(map[string]any)["body"] != "approved-project-checklist" {
		t.Fatalf("wrong review contents: %v", docs)
	}
	grant := map[string]any{"skillProjectReview": map[string]any{"repoId": repoID, "digest": review["digest"]}}
	e.wantErr(t, "bots.update", map[string]any{"botId": id, "updates": grant, "callerInAgentSession": true}, "forbidden")
	e.mustCall(t, "bots.update", map[string]any{"botId": id, "updates": grant})
	text := send(sid, "approved")
	if strings.Count(text, "approved-project-checklist") != 1 || !strings.Contains(text, "reviewed project") {
		t.Fatalf("approved skill did not reach this turn exactly once: %s", text)
	}
	if repeated := send(sid, "unchanged"); strings.Contains(repeated, botSkillsHeader) {
		t.Fatal("unchanged project skills repeated")
	}
	for _, bad := range []string{"duplicate-must-not-arrive", "hook-must-not-arrive", "project-script-must-not-arrive", "project-instructions-must-not-arrive", "settings-must-not-arrive", project} {
		if strings.Contains(text, bad) {
			t.Fatalf("non-skill material reached the provider: %s", bad)
		}
	}
	if text := send(otherSID, "other"); strings.Contains(text, "approved-project-checklist") {
		t.Fatal("the project leaked to a different bot")
	}
	write(project, ".agents/skills/release/SKILL.md", skill("Release", "unreviewed-mutation"))
	e.wantErr(t, "bots.update", map[string]any{"botId": id, "updates": grant}, "skill_project_changed")
	if text := send(sid, "changed"); strings.Contains(text, "unreviewed-mutation") || strings.Contains(text, "approved-project-checklist") || !strings.Contains(text, "review it again in Skills") {
		t.Fatalf("a changed source was not safely omitted: %s", text)
	}
	review = e.mustCall(t, "bots.skillProjects.scan", params)["review"].(map[string]any)
	grant["skillProjectReview"] = map[string]any{"repoId": repoID, "digest": review["digest"]}
	e.mustCall(t, "bots.update", map[string]any{"botId": id, "updates": grant})
	if text := send(sid, "reapproved"); !strings.Contains(text, "unreviewed-mutation") {
		t.Fatal("a newly reviewed skill did not reach the chat")
	}
	e.mustCall(t, "bots.update", map[string]any{"botId": id, "updates": map[string]any{"skillProjectUnlink": repoID}})
	if text := send(sid, "unlinked"); strings.Contains(text, "unreviewed-mutation") || !strings.Contains(text, "replaces any such list") {
		t.Fatalf("unlink did not revoke the next turn's skill refs: %s", text)
	}
}

func TestBotProjectSkillSourceRejectsLinkedRootsAndCapsScan(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	repo := orcarpc.RepoInfo{ID: "review", Path: filepath.Join(root, "repo")}
	if err := os.Mkdir(repo.Path, 0o700); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "elsewhere")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	agent := filepath.Join(repo.Path, ".agents")
	if err := os.Symlink(dir, agent); err != nil {
		t.Fatal(err)
	}
	botsRoot := filepath.Join(root, "profile", "bots")
	if _, err := readBotSkillProject(context.Background(), repo, botsRoot); err == nil {
		t.Fatal("linked .agents root accepted")
	}
	if err := os.Remove(agent); err != nil {
		t.Fatal(err)
	}
	skills := filepath.Join(agent, "skills")
	if err := os.MkdirAll(skills, 0o700); err != nil {
		t.Fatal(err)
	}
	for n := 0; n <= botLinkedScanLimit; n++ {
		f, err := os.CreateTemp(skills, "entry-")
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := readBotSkillProject(context.Background(), repo, botsRoot); err == nil || botsRPCError(err).Code != "skill_project_too_large" {
		t.Fatalf("scan did not enforce its entry budget: %v", err)
	}
}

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
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, ".agents", "skills", "deploy")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: Deploy\ndescription: Ship safely.\n---\nCheck tests.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	review, err := readBotSkillProject(context.Background(), orcarpc.RepoInfo{ID: "deploy", Path: root}, filepath.Join(t.TempDir(), "bots"))
	if err != nil || len(review.Skills) != 1 || review.Skills[0].Name != "Deploy" || review.Digest == "" {
		t.Fatalf("skills: %+v %v", review, err)
	}
	off := setupBotsTestServer(t, nil, nil)
	out := off.mustCall(t, "bots.skillProjects.scan", map[string]any{"repoIds": []string{"missing"}})
	if _, hasOwn := out["own"]; hasOwn {
		t.Fatalf("own without botId: %+v", out)
	}
}
