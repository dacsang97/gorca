package orcadserver

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func TestProjectHostSetupMutations(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git not installed")
	}
	ctx := context.Background()
	server, _ := newTestParityServer(t)
	putProjectHostTestProject(t, server, "project-1")

	repoPath := filepath.Join(t.TempDir(), "repo")
	initTestGitRepo(t, repoPath)
	created := projectHostTestCall(t, server, "projectHostSetup.setupExistingFolder", map[string]any{
		"projectId": "project-1", "hostId": "local", "path": repoPath, "kind": "git",
	})
	result := projectHostTestMap(t, created["result"])
	setup := projectHostTestMap(t, result["setup"])
	repo := projectHostTestMap(t, result["repo"])
	if setup["projectId"] != "project-1" || setup["repoId"] != repo["id"] || setup["setupState"] != "ready" {
		t.Fatalf("setup result = %#v", setup)
	}
	if repo["path"] != repoPath {
		t.Fatalf("registered repo path = %#v", repo["path"])
	}

	updatedProjectResult := projectHostTestCall(t, server, "project.update", map[string]any{
		"projectId": "project-1",
		"updates":   map[string]any{"displayName": "  Updated Project ", "shortCode": " prj ", "members": []any{}},
	})
	updatedProject := projectHostTestMap(t, updatedProjectResult["project"])
	if updatedProject["displayName"] != "Updated Project" || updatedProject["shortCode"] != "PRJ" {
		t.Fatalf("project update result = %#v", updatedProject)
	}
	var persistedProject map[string]any
	projectRaw, err := server.catalog.currentStore().ReadRawDomain(ctx, "projects")
	if err != nil {
		t.Fatalf("read projects: %v", err)
	}
	var persistedProjects []map[string]any
	if err := json.Unmarshal(projectRaw, &persistedProjects); err != nil {
		t.Fatal(err)
	}
	if len(persistedProjects) != 1 {
		t.Fatalf("persisted projects = %#v", persistedProjects)
	}
	persistedProject = persistedProjects[0]
	if persistedProject["customField"] != "preserved" || persistedProject["shortCode"] != "PRJ" {
		t.Fatalf("project update lost profile data: %#v", persistedProject)
	}

	if _, rpcErr := server.dispatchProjectHostMutation(ctx, localrpc.Request{
		Method: "projectHostSetup.update",
		Params: mustJSON(map[string]any{"setupId": setup["id"], "hostId": "local", "updates": map[string]any{"path": filepath.Join(t.TempDir(), "other")}}),
	}); rpcErr == nil || rpcErr.Code != "invalid_argument" {
		t.Fatalf("repo-backed path edit error = %#v, want invalid_argument", rpcErr)
	}
	updatedSetupResult := projectHostTestCall(t, server, "projectHostSetup.update", map[string]any{
		"setupId": setup["id"], "hostId": "local", "updates": map[string]any{"displayName": "Renamed Repo"},
	})
	updatedResult := projectHostTestMap(t, updatedSetupResult["result"])
	updatedRepo := projectHostTestMap(t, updatedResult["repo"])
	if updatedRepo["displayName"] != "Renamed Repo" {
		t.Fatalf("repo-backed setup update = %#v", updatedRepo)
	}
	_, err = server.catalog.currentStore().MutateDomains(ctx, []string{"worktreeMeta"}, func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		var metadata map[string]json.RawMessage
		if len(cur["worktreeMeta"]) > 0 {
			if err := json.Unmarshal(cur["worktreeMeta"], &metadata); err != nil {
				return nil, err
			}
		}
		if metadata == nil {
			metadata = map[string]json.RawMessage{}
		}
		metadata[repo["id"].(string)+"::main"] = json.RawMessage(`{"hostId":"local","instanceId":"main"}`)
		encoded, err := json.Marshal(metadata)
		if err != nil {
			return nil, err
		}
		return map[string]json.RawMessage{"worktreeMeta": encoded}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	_, rpcErr := server.dispatchProjectHostMutation(ctx, localrpc.Request{
		Method: "projectHostSetup.delete",
		Params: mustJSON(map[string]any{"setupId": setup["id"], "hostId": "local", "force": false}),
	})
	if rpcErr == nil || rpcErr.Code != "runtime_error" {
		t.Fatalf("delete with saved workspace metadata error = %#v, want runtime_error", rpcErr)
	}

	deleteResult := projectHostTestCall(t, server, "projectHostSetup.delete", map[string]any{"setupId": setup["id"], "hostId": "local"})
	if projectHostTestMap(t, deleteResult["result"])["repo"] == nil {
		t.Fatalf("delete result omitted removed repo: %#v", deleteResult)
	}
	if _, err := os.Stat(repoPath); err != nil {
		t.Fatalf("deleting a setup removed the project folder: %v", err)
	}
	for _, domain := range []string{"repos", "projectHostSetups"} {
		raw, err := server.catalog.currentStore().ReadRawDomain(ctx, domain)
		if err != nil {
			t.Fatal(err)
		}
		var rows []map[string]any
		if err := json.Unmarshal(raw, &rows); err != nil {
			t.Fatal(err)
		}
		if len(rows) != 0 {
			t.Fatalf("%s after delete = %#v", domain, rows)
		}
	}
}

func TestProjectHostSetupSyntheticMutationUsesVisibleProject(t *testing.T) {
	ctx := context.Background()
	server, _ := newTestParityServer(t)
	folder := t.TempDir()
	added, rpcErr := server.catalog.repoAdd(ctx, mustJSON(map[string]any{"path": folder, "kind": "folder"}))
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	repoID := added.(map[string]any)["repo"].(orcarpc.RepoInfo).ID
	putProjectHostTestProject(t, server, "project-1")
	_, err := server.catalog.currentStore().MutateDomains(ctx, []string{"projects"}, func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		projects, err := projectHostRows(cur["projects"], "projects")
		if err != nil {
			return nil, err
		}
		project := findProjectHostRow(projects, "project-1")
		project["sourceRepoIds"], _ = json.Marshal([]string{repoID})
		encoded, err := json.Marshal(projects)
		if err != nil {
			return nil, err
		}
		return map[string]json.RawMessage{"projects": encoded}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	listed, rpcErr := server.dispatchLocal(ctx, localrpc.Request{Method: "projectHostSetup.list", Params: json.RawMessage(`{}`)})
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	listing := projectHostTestMap(t, listed)
	setups := projectHostTestMap(t, map[string]any{"setups": listing["setups"]})["setups"].([]any)
	var setupID string
	for _, entry := range setups {
		setup := projectHostTestMap(t, entry)
		if setup["repoId"] == repoID {
			if setup["projectId"] != "project-1" {
				t.Fatalf("listed synthetic setup projectId = %#v", setup["projectId"])
			}
			setupID = setup["id"].(string)
		}
	}
	if setupID == "" {
		t.Fatalf("synthetic setup missing from list: %#v", listing["setups"])
	}
	updated := projectHostTestCall(t, server, "projectHostSetup.update", map[string]any{
		"setupId": setupID, "hostId": "local", "updates": map[string]any{"displayName": "Updated Folder"},
	})
	result := projectHostTestMap(t, updated["result"])
	project := projectHostTestMap(t, result["project"])
	if project["id"] != "project-1" {
		t.Fatalf("synthetic setup mutation returned wrong project: %#v", project)
	}
}

func TestProjectHostSetupCloneAndUnsupportedRemote(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git not installed")
	}
	server, _ := newTestParityServer(t)
	putProjectHostTestProject(t, server, "project-1")
	source := filepath.Join(t.TempDir(), "source")
	initTestGitRepo(t, source)
	destination := filepath.Join(t.TempDir(), "checkouts")
	out := projectHostTestCall(t, server, "projectHostSetup.clone", map[string]any{
		"projectId": "project-1", "hostId": "local", "url": source, "destination": destination,
	})
	target := filepath.Join(destination, "source")
	if _, err := os.Stat(filepath.Join(target, ".git")); err != nil {
		t.Fatalf("clone did not create a Git checkout: %v", err)
	}
	if projectHostTestMap(t, projectHostTestMap(t, out["result"])["setup"])["setupMethod"] != "cloned" {
		t.Fatalf("clone result = %#v", out)
	}

	remotePath := filepath.Join(t.TempDir(), "remote-clone")
	_, rpcErr := server.dispatchProjectHostMutation(context.Background(), localrpc.Request{
		Method: "projectHostSetup.clone",
		Params: mustJSON(map[string]any{
			"projectId": "project-1", "hostId": "ssh:other", "url": source, "destination": filepath.Dir(remotePath), "folderName": filepath.Base(remotePath),
		}),
	})
	if rpcErr == nil || rpcErr.Code != "unsupported" {
		t.Fatalf("remote clone error = %#v, want unsupported", rpcErr)
	}
	if _, err := os.Stat(remotePath); !os.IsNotExist(err) {
		t.Fatalf("unsupported remote clone touched destination: %v", err)
	}
}

func TestProjectHostSetupCreateUpdateDeleteIndependent(t *testing.T) {
	server, _ := newTestParityServer(t)
	putProjectHostTestProject(t, server, "project-1")
	created := projectHostTestCall(t, server, "projectHostSetup.create", map[string]any{
		"projectId": "project-1", "hostId": "local", "displayName": "Build host", "path": "/srv/project",
	})
	result := projectHostTestMap(t, created["result"])
	setup := projectHostTestMap(t, result["setup"])
	if setup["repoId"] != "" || setup["setupState"] != "not-set-up" || setup["setupMethod"] != "provisioned" {
		t.Fatalf("created independent setup = %#v", setup)
	}
	updated := projectHostTestCall(t, server, "projectHostSetup.update", map[string]any{
		"setupId": setup["id"], "hostId": "local",
		"updates": map[string]any{"displayName": "Builder", "worktreeBasePath": "/srv/worktrees", "gitUsername": "builder"},
	})
	updatedSetup := projectHostTestMap(t, projectHostTestMap(t, updated["result"])["setup"])
	if updatedSetup["displayName"] != "Builder" || updatedSetup["worktreeBasePath"] != "/srv/worktrees" || updatedSetup["gitUsername"] != "builder" {
		t.Fatalf("independent setup update = %#v", updatedSetup)
	}
	deleted := projectHostTestCall(t, server, "projectHostSetup.delete", map[string]any{"setupId": setup["id"], "hostId": "local", "force": false})
	if projectHostTestMap(t, projectHostTestMap(t, deleted["result"])["setup"])["id"] != setup["id"] {
		t.Fatalf("independent setup delete = %#v", deleted)
	}
}

func putProjectHostTestProject(t *testing.T, server *runtimeServer, id string) {
	t.Helper()
	ctx := context.Background()
	project, err := json.Marshal(map[string]any{
		"id": id, "displayName": "Project", "badgeColor": "#123456", "kind": "folder",
		"isStandalone": true, "sourceRepoIds": []string{}, "createdAt": 1, "updatedAt": 1,
		"customField": "preserved",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := server.catalog.currentStore().MutateDomains(ctx, []string{"projects"}, func(cur map[string]json.RawMessage) (map[string]json.RawMessage, error) {
		rows, err := projectHostRows(cur["projects"], "projects")
		if err != nil {
			return nil, err
		}
		var row map[string]json.RawMessage
		if err := json.Unmarshal(project, &row); err != nil {
			return nil, err
		}
		rows = append(rows, row)
		encoded, err := json.Marshal(rows)
		if err != nil {
			return nil, err
		}
		return map[string]json.RawMessage{"projects": encoded}, nil
	}); err != nil {
		t.Fatal(err)
	}
}

func projectHostTestCall(t *testing.T, server *runtimeServer, method string, params any) map[string]any {
	t.Helper()
	paramsJSON, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	out, rpcErr := server.dispatchProjectHostMutation(context.Background(), localrpc.Request{Method: method, Params: paramsJSON})
	if rpcErr != nil {
		t.Fatalf("%s failed: %s: %s", method, rpcErr.Code, rpcErr.Message)
	}
	data, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	return decoded
}

func projectHostTestMap(t *testing.T, value any) map[string]any {
	t.Helper()
	if value == nil {
		t.Fatal("expected object, got nil")
	}
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("expected object: %v", err)
	}
	return decoded
}
