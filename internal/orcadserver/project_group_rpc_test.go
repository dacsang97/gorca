package orcadserver

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func TestProjectGroupCRUDMoveAndUpdateMany(t *testing.T) {
	server, _ := newTestParityServer(t)
	server.catalog.server = server
	call := spaceRPCCaller(t, server)
	groupID := func(value any) string {
		t.Helper()
		group, ok := value.(map[string]json.RawMessage)
		if !ok {
			t.Fatalf("group result type = %T", value)
		}
		var id string
		if json.Unmarshal(group["id"], &id) != nil || id == "" {
			t.Fatalf("missing group ID in %+v", group)
		}
		return id
	}
	parent := groupID(call("projectGroup.create", map[string]any{"name": "Parent"}).(map[string]any)["group"])
	child := groupID(call("projectGroup.create", map[string]any{"name": "Child", "parentGroupId": parent}).(map[string]any)["group"])
	third := groupID(call("projectGroup.create", map[string]any{"name": "Third"}).(map[string]any)["group"])

	updated := call("projectGroup.update", map[string]any{
		"groupId": child,
		"updates": map[string]any{"name": "Renamed child", "isCollapsed": true, "rootProjectOrder": 4},
	}).(map[string]any)["group"].(map[string]json.RawMessage)
	var updatedName string
	_ = json.Unmarshal(updated["name"], &updatedName)
	if updatedName != "Renamed child" {
		t.Fatalf("updated group name = %q", updatedName)
	}

	batch := call("projectGroup.updateMany", map[string]any{"mutations": []any{
		map[string]any{"groupId": child, "updates": map[string]any{"tabOrder": 2}},
		map[string]any{"groupId": third, "updates": map[string]any{"color": "#abcdef"}},
	}}).(map[string]any)["groups"]
	if rows, ok := batch.([]any); !ok || len(rows) != 2 {
		t.Fatalf("updateMany result = %#v", batch)
	}
	missing := call("projectGroup.updateMany", map[string]any{"mutations": []any{
		map[string]any{"groupId": child, "updates": map[string]any{"name": "Must not apply"}},
		map[string]any{"groupId": "missing", "updates": map[string]any{"name": "Missing"}},
	}}).(map[string]any)["groups"]
	if missing != nil {
		t.Fatalf("missing group update should be an atomic no-op, got %#v", missing)
	}

	repoPath := filepath.Join(t.TempDir(), "folder")
	if err := os.Mkdir(repoPath, 0o755); err != nil {
		t.Fatal(err)
	}
	repo := call("repo.add", map[string]any{"path": repoPath, "kind": "folder"}).(map[string]any)["repo"].(orcarpc.RepoInfo)
	movedRaw := call("projectGroup.moveProject", map[string]any{"repo": "id:" + repo.ID, "groupId": child, "order": 3}).(map[string]any)["repo"].(map[string]json.RawMessage)
	var moved orcarpc.RepoInfo
	if json.Unmarshal(mustJSON(movedRaw), &moved) != nil {
		t.Fatalf("move result = %+v", movedRaw)
	}
	if moved.ProjectGroupID != child || moved.ProjectGroupOrder != 3 {
		t.Fatalf("move result = %+v", moved)
	}
	if _, rpcErr := server.dispatchLocal(context.Background(), localrpc.Request{
		ID: "group-delete", Method: "projectGroup.delete", Params: mustJSON(map[string]string{"groupId": parent}),
	}); rpcErr != nil {
		t.Fatal(rpcErr)
	}
	for _, remaining := range server.catalog.currentRepos() {
		if remaining.ID == repo.ID && remaining.ProjectGroupID != "" {
			t.Fatalf("deleting a group subtree left repo grouped: %+v", remaining)
		}
	}
}

func TestProjectGroupNestedPathAndImportModes(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git not installed")
	}
	server, _ := newTestParityServer(t)
	server.catalog.server = server
	call := spaceRPCCaller(t, server)
	base := t.TempDir()
	groupRoot := filepath.Join(base, "group-root")
	firstPath := filepath.Join(groupRoot, "area", "first")
	secondPath := filepath.Join(groupRoot, "area", "second")
	initNestedGitRepoTest(t, firstPath)
	initNestedGitRepoTest(t, secondPath)

	scan := call("projectGroup.scanNested", map[string]any{"path": groupRoot}).(map[string]any)
	if scan["selectedPathKind"] != "non_git_folder" {
		t.Fatalf("scan selected path kind = %#v", scan["selectedPathKind"])
	}
	repos, ok := scan["repos"].([]map[string]any)
	if !ok || len(repos) != 2 || repos[0]["depth"] != 2 {
		t.Fatalf("nested path scan result = %#v", scan["repos"])
	}

	groupImport := call("projectGroup.importNested", map[string]any{
		"parentPath": groupRoot, "groupName": "Nested", "projectPaths": []string{firstPath, secondPath}, "mode": "group",
	}).(map[string]any)
	rootGroup := groupImport["group"].(map[string]json.RawMessage)
	var rootGroupID string
	_ = json.Unmarshal(rootGroup["id"], &rootGroupID)
	if rootGroupID == "" || groupImport["importedCount"] != 2 {
		t.Fatalf("group import result = %#v", groupImport)
	}
	var scopeGroupID string
	for _, group := range server.catalog.currentWorkspace().ProjectGroups {
		if group.ID != rootGroupID && group.ParentGroupID != nil && *group.ParentGroupID == rootGroupID {
			scopeGroupID = group.ID
			break
		}
	}
	if scopeGroupID == "" {
		t.Fatal("group import did not create the nested folder scope")
	}
	for _, repo := range server.catalog.currentRepos() {
		if slices.Contains([]string{firstPath, secondPath}, repo.Path) && repo.ProjectGroupID != scopeGroupID {
			t.Fatalf("nested repo group = %q, want %q", repo.ProjectGroupID, scopeGroupID)
		}
	}

	separateRoot := filepath.Join(base, "separate-root")
	separateRepo := filepath.Join(separateRoot, "repo")
	initNestedGitRepoTest(t, separateRepo)
	separate := call("projectGroup.importNested", map[string]any{
		"parentPath": separateRoot, "projectPaths": []string{separateRepo}, "mode": "separate",
	}).(map[string]any)
	if separate["importedCount"] != 1 {
		t.Fatalf("separate import result = %#v", separate)
	}
	registered, found := server.findRegisteredProjectRepo(separateRepo)
	if !found || registered.ProjectGroupID != "" {
		t.Fatalf("separate import registered project = %+v, found=%v", registered, found)
	}

	projectRoot := filepath.Join(base, "project-root")
	projectRepo := filepath.Join(projectRoot, "repo")
	initNestedGitRepoTest(t, projectRepo)
	projectImport := call("projectGroup.importNested", map[string]any{
		"parentPath": projectRoot, "groupName": "Bundle", "projectPaths": []string{projectRepo}, "mode": "project",
	}).(map[string]any)
	if projectImport["importedCount"] != 1 {
		t.Fatalf("project import result = %#v", projectImport)
	}
	projectRows := server.catalog.currentWorkspace().Projects
	if len(projectRows) != 1 || len(projectRows[0].SourceRepoIDs) != 1 {
		t.Fatalf("project mode did not persist a folder-rooted project: %+v", projectRows)
	}
	projectRaw, err := server.catalog.currentStore().ReadRawDomain(context.Background(), "projects")
	if err != nil {
		t.Fatal(err)
	}
	var projectPayloads []map[string]json.RawMessage
	if json.Unmarshal(projectRaw, &projectPayloads) != nil || len(projectPayloads) != 1 {
		t.Fatalf("project rows = %s", projectRaw)
	}
	var members []map[string]json.RawMessage
	_ = json.Unmarshal(projectPayloads[0]["members"], &members)
	if len(members) != 2 {
		t.Fatalf("project mode members = %+v", members)
	}
}
