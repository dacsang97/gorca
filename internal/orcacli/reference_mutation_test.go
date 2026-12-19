package orcacli

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestParseCLIReferenceURLAndIdentity(t *testing.T) {
	first, err := parseCLIReferenceURL("https://www.github.com/Acme/App/pull/42?tab=files#diff", "")
	if err != nil {
		t.Fatal(err)
	}
	second, err := parseCLIReferenceURL("https://github.com/acme/app/pull/42", "")
	if err != nil {
		t.Fatal(err)
	}
	if first.Provider != "github" || first.Type != "pr" || first.Number != 42 || first.URL != "https://github.com/Acme/App/pull/42" {
		t.Fatalf("parsed reference = %+v", first)
	}
	if cliReferenceIdentity(first) != cliReferenceIdentity(second) {
		t.Fatalf("equivalent URLs differ: %s vs %s", cliReferenceIdentity(first), cliReferenceIdentity(second))
	}
	if !strings.Contains(cliReferenceIdentity(first), `"github"`) || !strings.Contains(cliReferenceIdentity(first), `"/acme/app/pull/42"`) {
		t.Fatalf("unexpected identity %q", cliReferenceIdentity(first))
	}
	jira, err := parseCLIReferenceURL("https://tracker.example/jira/browse/eng-9", "jira")
	if err != nil || jira.Provider != "jira" || jira.Identifier != "ENG-9" || jira.Number != 0 {
		t.Fatalf("parsed Jira reference = %+v, error %v", jira, err)
	}
}

func TestRunReferenceMutationAddsAndRemovesOnTemporaryWorkspace(t *testing.T) {
	ctx := context.Background()
	var stored []cliReferenceAttachment
	worktree := map[string]any{"id": "repo::/tmp/temporary-reference-repo", "kind": "worktree"}
	updates := 0
	tr := &cliTransport{runtimeID: "runtime-test"}
	tr.callFn = func(_ context.Context, method string, params any) (json.RawMessage, string, *CLIError) {
		switch method {
		case "status.get":
			return mustJSON(map[string]any{"capabilities": []string{"worktree.linked-items-delta.v1"}}), tr.runtimeID, nil
		case "reference.list":
			references := make([]cliReferenceEntry, 0, len(stored))
			for _, item := range stored {
				references = append(references, cliReferenceEntry{cliReferenceAttachment: item, Key: cliReferenceIdentity(item)})
			}
			return mustJSON(map[string]any{"worktree": worktree, "references": references}), tr.runtimeID, nil
		case "worktree.set":
			updates++
			encoded := mustJSON(params)
			var request struct {
				Worktree                    string                   `json:"worktree"`
				LinkedItems                 []cliReferenceAttachment `json:"linkedItems"`
				LinkedItemsBase             []cliReferenceAttachment `json:"linkedItemsBase"`
				LinkedItemsSelectionChanged *bool                    `json:"linkedItemsSelectionChanged"`
			}
			if json.Unmarshal(encoded, &request) != nil || request.Worktree != "id:"+worktree["id"].(string) {
				return nil, tr.runtimeID, newCLIError("test_failure", "invalid worktree.set request", nil)
			}
			if request.LinkedItemsSelectionChanged == nil || *request.LinkedItemsSelectionChanged || len(request.LinkedItemsBase) != len(stored) {
				return nil, tr.runtimeID, newCLIError("test_failure", "linked-items delta fields were not sent", nil)
			}
			stored = request.LinkedItems
			return mustJSON(map[string]any{"ok": true}), tr.runtimeID, nil
		default:
			return nil, tr.runtimeID, newCLIError("test_failure", "unexpected RPC "+method, nil)
		}
	}

	added, runtimeID, cliErr := runReferenceMutation(ctx, tr, "reference add", map[string]any{
		"worktree": "id:" + worktree["id"].(string),
		"url":      []string{"https://github.com/acme/app/pull/42?x=1"},
	})
	if cliErr != nil || runtimeID != tr.runtimeID || updates != 1 || len(stored) != 1 {
		t.Fatalf("reference add failed: id=%q updates=%d stored=%+v err=%v", runtimeID, updates, stored, cliErr)
	}
	var addResult struct {
		Changes []struct {
			Changed bool `json:"changed"`
		} `json:"changes"`
	}
	if json.Unmarshal(added, &addResult) != nil || len(addResult.Changes) != 1 || !addResult.Changes[0].Changed {
		t.Fatalf("add result = %s", added)
	}

	removed, runtimeID, cliErr := runReferenceMutation(ctx, tr, "reference remove", map[string]any{
		"worktree": "id:" + worktree["id"].(string),
		"key":      []string{cliReferenceIdentity(stored[0])},
	})
	if cliErr != nil || runtimeID != tr.runtimeID || updates != 2 || len(stored) != 0 {
		t.Fatalf("reference remove failed: id=%q updates=%d stored=%+v err=%v", runtimeID, updates, stored, cliErr)
	}
	var removeResult struct {
		Changes []struct {
			Changed bool `json:"changed"`
		} `json:"changes"`
	}
	if json.Unmarshal(removed, &removeResult) != nil || len(removeResult.Changes) != 1 || !removeResult.Changes[0].Changed {
		t.Fatalf("remove result = %s", removed)
	}
}
