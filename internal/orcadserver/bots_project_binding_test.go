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

func TestBotProjectBindingClearsGrantsOnChangeAndTellsTheAgent(t *testing.T) {
	e := newBotChatEnv(t)
	addRepo := func() string {
		dir, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		res, rpcErr := e.srv.dispatchLocal(context.Background(), localrpc.Request{Method: "repo.add", Params: mustJSON(map[string]string{"path": dir, "kind": "folder"})})
		if rpcErr != nil {
			t.Fatal(rpcErr)
		}
		return res.(map[string]any)["repo"].(orcarpc.RepoInfo).ID
	}
	one, two := addRepo(), addRepo()
	bot := e.mustCall(t, "bots.create", map[string]any{"name": "Binder"})["bot"].(map[string]any)
	id := bot["id"]
	sid := e.mustCall(t, "bots.chat.open", map[string]any{"botId": id})["sessionId"].(string)
	get := func() botRecord {
		bots, err := e.srv.readBots(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		_, b := findBot(bots, id.(string))
		if b == nil {
			t.Fatal("bot missing")
		}
		return b
	}
	listed := func() map[string]any {
		for _, b := range e.mustCall(t, "bots.list", nil)["bots"].([]any) {
			if m := b.(map[string]any); m["id"] == id {
				return m
			}
		}
		return nil
	}
	e.wantErr(t, "bots.update", map[string]any{"botId": id, "updates": map[string]any{"projectId": "no-such-repo"}}, "invalid_argument")
	e.mustCall(t, "bots.update", map[string]any{"botId": id, "updates": map[string]any{"projectId": one, "projectSecretGrants": []string{"API_KEY"}}})
	if b := get(); b["projectId"] != one || len(b["projectSecretGrants"].([]any)) != 1 {
		t.Fatalf("binding not stored with its grants: %v", b)
	}
	if l := listed(); l["projectSecretGrantCount"] != float64(1) || l["projectSecretGrants"] != nil {
		t.Fatalf("list should show a count, never the names: %v", l)
	}
	e.mustCall(t, "bots.update", map[string]any{"botId": id, "updates": map[string]any{"projectId": one}})
	if b := get(); len(b["projectSecretGrants"].([]any)) != 1 {
		t.Fatal("rebinding the same project cleared the grants")
	}
	e.mustCall(t, "bots.update", map[string]any{"botId": id, "updates": map[string]any{"projectId": two}})
	if b := get(); b["projectId"] != two || b["projectSecretGrants"] != nil {
		t.Fatalf("changing the project kept the grants: %v", b)
	}
	e.mustCall(t, "bots.update", map[string]any{"botId": id, "updates": map[string]any{"projectSecretGrants": []string{"X"}}})
	e.mustCall(t, "bots.update", map[string]any{"botId": id, "updates": map[string]any{"projectId": nil}})
	if b := get(); b["projectId"] != nil || b["projectSecretGrants"] != nil {
		t.Fatalf("unbinding left project data: %v", b)
	}
	e.mustCall(t, "bots.update", map[string]any{"botId": id, "updates": map[string]any{"projectId": two}})
	e.send(t, context.Background(), sid, "hello")
	if text := e.lastSend(t).text; !strings.Contains(text, "bound to the project") {
		t.Fatalf("first turn after binding lacks the project note:\n%s", text)
	}
}

func TestBoundProjectIsMarkedAsASkillSourceButNeverLoadsUnreviewed(t *testing.T) {
	e := newBotChatEnv(t)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	skill := filepath.Join(dir, ".agents", "skills", "ship")
	if err := os.MkdirAll(skill, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skill, "SKILL.md"), []byte("---\nname: Ship\ndescription: Ship it\n---\nbound-project-skill-body\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	res, rpcErr := e.srv.dispatchLocal(context.Background(), localrpc.Request{Method: "repo.add", Params: mustJSON(map[string]string{"path": dir, "kind": "folder"})})
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	repoID := res.(map[string]any)["repo"].(orcarpc.RepoInfo).ID
	bot := e.mustCall(t, "bots.create", map[string]any{"name": "Shipper"})["bot"].(map[string]any)
	id := bot["id"]
	sid := e.mustCall(t, "bots.chat.open", map[string]any{"botId": id})["sessionId"].(string)
	e.mustCall(t, "bots.update", map[string]any{"botId": id, "updates": map[string]any{"projectId": repoID}})
	scan := e.mustCall(t, "bots.skillProjects.scan", map[string]any{"botId": id})
	avail := scan["availableProjects"].([]any)
	if len(avail) != 1 || avail[0].(map[string]any)["bound"] != true {
		t.Fatalf("the bound project should be marked in the skill sources: %v", avail)
	}
	e.send(t, context.Background(), sid, "hello")
	if text := e.lastSend(t).text; strings.Contains(text, "bound-project-skill-body") {
		t.Fatal("binding a project loaded its skills without the owner's review")
	}
}
