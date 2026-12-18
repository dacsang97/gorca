package main

import (
	"errors"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/shell"
	"github.com/dacsang97/gorca/internal/ui/terminalpane"
)

// A failed local startup still owns a local workspace, even without a client.
// Keep that intent separate from connectivity when restarting runtime helpers.
type helperWorkspaceRestart struct {
	app      *shell.App
	previous *orcarpc.Client
	local    bool
}

func captureHelperWorkspaceRestart(app *shell.App, initialRemoteID string) helperWorkspaceRestart {
	previous := app.Client()
	local := app.Store.Snapshot().Runtime.BindMode != "paired"
	if previous != nil {
		local = local && previous.Local != nil
	} else {
		local = local && initialRemoteID == ""
	}
	return helperWorkspaceRestart{app: app, previous: previous, local: local}
}

func (w helperWorkspaceRestart) changed() bool { return w.app.Client() != w.previous }

// adopt runs on the UI thread. A helper restart may repair the local workspace,
// but must never take over a paired workspace or a newer machine selection.
func (w helperWorkspaceRestart) adopt(client *orcarpc.Client, terms *terminalpane.Manager, status state.RuntimeStatus) (bool, error) {
	if !w.local {
		_ = client.Close()
		w.app.RefreshMachineCatalogs()
		return false, nil
	}
	if w.changed() {
		_ = client.Close()
		return false, errors.New("active host changed while restarting Orcad")
	}
	terms.RebindClient(client)
	w.app.SetClient(client)
	status.Connected, status.LastError = true, ""
	w.app.Store.Enqueue(state.Event{Kind: state.EventRuntimeStatus, Runtime: status})
	return true, nil
}
