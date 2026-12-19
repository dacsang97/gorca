package orcadserver

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/profile"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func TestReferenceListAndFindUseStoredWorkspaceMetadata(t *testing.T) {
	repoPath := t.TempDir()
	worktreeID := "repo::" + repoPath
	linked := referenceAttachment{Provider: "github", Type: "pr", Number: 42, URL: "https://github.com/acme/app/pull/42"}
	metaPayload := mustJSON(map[string]any{
		"linkedItems": []referenceAttachment{linked},
		"linkedIssue": 17,
	})
	server := runtimeServer{catalog: catalog{
		repos: []orcarpc.RepoInfo{{ID: "repo", Path: repoPath, DisplayName: "Temporary repo", Kind: "folder"}},
		imported: profile.Workspace{
			WorktreeMeta: map[string]profile.WorktreeMeta{
				worktreeID: {Payload: metaPayload},
			},
		},
	}}

	listed, rpcErr, handled := server.dispatchReferenceDomain(context.Background(), localrpc.Request{
		Method: "reference.list",
		Params: mustJSON(map[string]any{"worktree": "id:" + worktreeID}),
	})
	if !handled || rpcErr != nil {
		t.Fatalf("reference.list failed: handled=%v error=%v", handled, rpcErr)
	}
	var list struct {
		Worktree struct {
			ID          string                `json:"id"`
			Kind        string                `json:"kind"`
			LinkedItems []referenceAttachment `json:"linkedItems"`
		} `json:"worktree"`
		References []struct {
			Provider string `json:"provider"`
			Type     string `json:"type"`
			Number   int64  `json:"number"`
			Key      string `json:"key"`
			Selected bool   `json:"selected"`
		} `json:"references"`
	}
	if err := json.Unmarshal(mustJSON(listed), &list); err != nil {
		t.Fatalf("decode reference.list: %v", err)
	}
	if list.Worktree.ID != worktreeID || list.Worktree.Kind != "worktree" || len(list.Worktree.LinkedItems) != 2 {
		t.Fatalf("reference workspace = %+v", list.Worktree)
	}
	if len(list.References) != 2 || list.References[0].Key != referenceIdentity(linked) {
		t.Fatalf("reference entries = %+v", list.References)
	}
	if list.References[1].Provider != "github" || list.References[1].Type != "issue" || list.References[1].Number != 17 || !list.References[1].Selected {
		t.Fatalf("legacy reference entry = %+v", list.References[1])
	}

	found, rpcErr, handled := server.dispatchReferenceDomain(context.Background(), localrpc.Request{
		Method: "reference.find",
		Params: mustJSON(map[string]any{"query": "https://github.com/acme/app/pull/42?ignored=yes"}),
	})
	if !handled || rpcErr != nil {
		t.Fatalf("reference.find failed: handled=%v error=%v", handled, rpcErr)
	}
	var result struct {
		Kind    string `json:"kind"`
		Matches []struct {
			Reference struct {
				Key string `json:"key"`
			} `json:"reference"`
			Workspace struct {
				ID string `json:"id"`
			} `json:"workspace"`
			Agents []any `json:"agents"`
		} `json:"matches"`
	}
	if err := json.Unmarshal(mustJSON(found), &result); err != nil {
		t.Fatalf("decode reference.find: %v", err)
	}
	if result.Kind != "reference_matches" || len(result.Matches) != 1 || result.Matches[0].Reference.Key != referenceIdentity(linked) || result.Matches[0].Workspace.ID != worktreeID || result.Matches[0].Agents == nil {
		t.Fatalf("reference.find result = %+v", result)
	}
}

func TestReferenceAttachmentDeltaPreservesConcurrentLinks(t *testing.T) {
	baseItem := referenceAttachment{Provider: "github", Type: "issue", Number: 1, URL: "https://github.com/acme/app/issues/1"}
	concurrentItem := referenceAttachment{Provider: "github", Type: "issue", Number: 2, URL: "https://github.com/acme/app/issues/2"}
	newItem := referenceAttachment{Provider: "github", Type: "issue", Number: 3, URL: "https://github.com/acme/app/issues/3"}
	current, err := json.Marshal([]referenceAttachment{baseItem, concurrentItem})
	if err != nil {
		t.Fatal(err)
	}
	base, _ := json.Marshal([]referenceAttachment{baseItem})
	requested, _ := json.Marshal([]referenceAttachment{baseItem, newItem})
	result, rpcErr := applyWorkspaceAttachmentMutation(
		map[string]json.RawMessage{"linkedItems": current},
		map[string]json.RawMessage{
			"linkedItemsBase":             base,
			"linkedItems":                 requested,
			"linkedItemsSelectionChanged": json.RawMessage("false"),
		},
	)
	if rpcErr != nil {
		t.Fatalf("merge linked items: %v", rpcErr)
	}
	var merged []referenceAttachment
	if err := json.Unmarshal(result, &merged); err != nil {
		t.Fatal(err)
	}
	if len(merged) != 3 || !slicesContainsMatchingAttachment(merged, baseItem) || !slicesContainsMatchingAttachment(merged, concurrentItem) || !slicesContainsMatchingAttachment(merged, newItem) {
		t.Fatalf("merged items = %+v", merged)
	}
}

func TestLinkedItemsPersistForWorktreeAndFolderUpdates(t *testing.T) {
	ctx := context.Background()
	source := t.TempDir()
	candidate := t.TempDir()
	folderPath := t.TempDir()
	worktreeID := "repo::" + folderPath
	seed := map[string]any{
		"schemaVersion": 1,
		"repos":         []any{},
		"folderWorkspaces": []any{map[string]any{
			"id": "folder-1", "name": "Folder", "folderPath": folderPath,
		}},
		"worktreeMeta": map[string]any{
			worktreeID: map[string]any{"linkedItems": []referenceAttachment{}},
		},
	}
	if err := os.WriteFile(filepath.Join(source, "orca-data.json"), mustJSON(seed), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := profile.ImportFromOrcaSource(ctx, profile.ImportOptions{SourceRoot: source, CandidateRoot: candidate}); err != nil {
		t.Fatalf("import temporary profile: %v", err)
	}
	store, err := profile.OpenManagedStore(ctx, candidate)
	if err != nil {
		t.Fatalf("open temporary profile: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	cat := catalog{state: &catalogState{store: store}}

	worktreeLinks := []referenceAttachment{{Provider: "github", Type: "issue", Number: 21, URL: "https://github.com/acme/app/issues/21"}}
	worktreeUpdates := map[string]json.RawMessage{
		"worktree":                    mustJSON("id:" + worktreeID),
		"linkedItemsBase":             mustJSON([]referenceAttachment{}),
		"linkedItems":                 mustJSON(worktreeLinks),
		"linkedItemsSelectionChanged": mustJSON(false),
	}
	if _, rpcErr := cat.patchWorkspace(ctx, worktreeID, worktreeUpdates, false); rpcErr != nil {
		t.Fatalf("update worktree links: %v", rpcErr)
	}
	workspace := store.Workspace()
	var storedWorktree map[string]json.RawMessage
	if json.Unmarshal(workspace.WorktreeMeta[worktreeID].Payload, &storedWorktree) != nil || !jsonEqual(storedWorktree["linkedItems"], mustJSON(worktreeLinks)) {
		t.Fatalf("worktree linkedItems were not projected: %s", workspace.WorktreeMeta[worktreeID].Payload)
	}

	folderLinks := []referenceAttachment{{Provider: "github", Type: "pr", Number: 22, URL: "https://github.com/acme/app/pull/22"}}
	folderUpdates := map[string]json.RawMessage{
		"folderWorkspaceId": mustJSON("folder-1"),
		"updates": mustJSON(map[string]any{
			"linkedItemsBase":             []referenceAttachment{},
			"linkedItems":                 folderLinks,
			"linkedItemsSelectionChanged": false,
		}),
	}
	if _, rpcErr := cat.updateFolderWorkspace(ctx, store, folderUpdates); rpcErr != nil {
		t.Fatalf("update folder workspace links: %v", rpcErr)
	}
	workspace = store.Workspace()
	var storedFolder map[string]json.RawMessage
	if json.Unmarshal(workspace.FolderWorkspaces[0].Payload, &storedFolder) != nil || !jsonEqual(storedFolder["linkedItems"], mustJSON(folderLinks)) {
		t.Fatalf("folder linkedItems were not projected: %s", workspace.FolderWorkspaces[0].Payload)
	}
}

func TestReferenceListSelectsFolderWorkspace(t *testing.T) {
	repoPath := t.TempDir()
	server := runtimeServer{catalog: catalog{
		imported: profile.Workspace{
			FolderWorkspaces: []profile.FolderWorkspace{{ID: "folder-1", Name: "Folder space", FolderPath: repoPath, ProjectGroupID: "group-1"}},
			ProjectGroups:    []profile.ProjectGroup{{ID: "group-1", Name: "Project group"}},
		},
	}}
	out, rpcErr, handled := server.dispatchReferenceDomain(context.Background(), localrpc.Request{
		Method: "reference.list",
		Params: mustJSON(map[string]any{"worktree": "id:folder:folder-1"}),
	})
	if !handled || rpcErr != nil {
		t.Fatalf("reference.list failed: handled=%v error=%v", handled, rpcErr)
	}
	var result struct {
		Worktree struct {
			Kind string `json:"kind"`
			Name string `json:"name"`
			Repo string `json:"repo"`
		} `json:"worktree"`
	}
	if err := json.Unmarshal(mustJSON(out), &result); err != nil {
		t.Fatal(err)
	}
	if result.Worktree.Kind != "folder" || result.Worktree.Name != "Folder space" || result.Worktree.Repo != "Project group" {
		t.Fatalf("folder reference workspace = %+v", result.Worktree)
	}
}
