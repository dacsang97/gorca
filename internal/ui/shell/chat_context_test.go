package shell

import (
	"context"
	"testing"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/chatpane"
	"github.com/dacsang97/gorca/internal/ui/sidebar"
)

func TestChatTabShowsItsWorkspaceMachineFolderAndBranch(t *testing.T) {
	snap := state.Snapshot{
		Runtime: state.RuntimeStatus{Connected: true},
		Projects: []state.Project{
			{ID: "repo", Name: "gorca", Kind: "git", Path: "/code/gorca"},
			{ID: "notes", Name: "notes", Kind: "folder", Path: "/docs/notes"},
		},
		Worktrees: []state.Worktree{
			{ID: "main", RepoID: "repo", Name: "gorca", Branch: "main", Path: "/code/gorca", IsMain: true},
			{ID: "topic", RepoID: "repo", Name: "Retry loop", Branch: "feat/retry", Path: "/code/worktrees/retry"},
			{ID: "notes-wt", RepoID: "notes", Name: "notes", Path: "/docs/notes", IsMain: true},
		},
	}
	app := NewApp(state.NewStore(nil), nil, "")
	app.client = &orcarpc.Client{}
	app.LoadMachineCatalog = func(context.Context, string, func(sidebar.MachineCatalog)) error { return nil }
	app.machineOrder = []string{"", "studio"}
	app.machineCatalogs = map[string]sidebar.MachineCatalog{"": {Name: "Evan's Mac"}, "studio": {ID: "studio", Name: "Studio"}}

	for wtID, want := range map[string]chatpane.Context{
		"main":     {Machine: "Evan's Mac", Folder: "gorca / main", FolderPath: "/code/gorca", Branch: "main"},
		"topic":    {Machine: "Evan's Mac", Folder: "gorca / Retry loop", FolderPath: "/code/worktrees/retry", Branch: "feat/retry"},
		"notes-wt": {Machine: "Evan's Mac", Folder: "notes", FolderPath: "/docs/notes"},
		"gone":     {},
	} {
		if got := app.chatContext(snap, wtID); got != want {
			t.Errorf("chat of %q: %+v, want %+v", wtID, got, want)
		}
	}

	// A chat on a remote machine names it as the sidebar does: by the
	// name the user gave it.
	app.activeMachineID = "studio"
	app.setMachineNames(map[string]string{"studio": "Build box"})
	if got := app.chatContext(snap, "topic").Machine; got != "Build box" {
		t.Fatalf("remote machine = %q, want the renamed one", got)
	}
}

func TestChatTerminalResumeCommand(t *testing.T) {
	for _, tc := range []struct {
		agent, sid, want string
	}{
		{"claude", "abc-123", "claude --resume 'abc-123'"},
		{"omp", "01a297eb-b235", "omp --resume '01a297eb-b235'"},
		{"codex", "thr_9", "codex resume 'thr_9'"},
		{"pi", "/tmp/s.jsonl", "pi --session '/tmp/s.jsonl'"},
		{"claude", "a'b", `claude --resume 'a'\''b'`},
		{"unknown", "x", ""},
		{"claude", "", ""},
	} {
		if got := chatTerminalResumeCommand(tc.agent, tc.sid); got != tc.want {
			t.Errorf("chatTerminalResumeCommand(%q, %q) = %q, want %q", tc.agent, tc.sid, got, tc.want)
		}
	}
}
