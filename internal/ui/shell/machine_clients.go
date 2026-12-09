package shell

import (
	"context"
	"errors"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
)

// machineActionTimeout bounds work run on a machine through a client of its own.
const machineActionTimeout = 30 * time.Second

// worktreeRemoveWait is how long the app waits for a worktree removal: longer
// than the runtime lets git run, so the answer is git's, never our timeout.
const worktreeRemoveWait = 16 * time.Minute

// withMachineClient runs fn on machine id ("" is this computer): through the
// active client when id is the active machine, otherwise through a client of
// its own that is closed afterwards. Which machine is active never limits
// what can be done on another one.
func (a *App) withMachineClient(ctx context.Context, id string, fn func(context.Context, *orcarpc.Client) error) error {
	a.mu.RLock()
	cl := a.client
	active := cl != nil && id == a.activeMachineID
	a.mu.RUnlock()
	if active {
		return fn(ctx, cl)
	}
	if a.ConnectMachine == nil {
		return errors.New("this machine cannot be reached from here")
	}
	own, err := a.ConnectMachine(ctx, id)
	if err != nil {
		return err
	}
	defer own.Close()
	return fn(ctx, own)
}

// isActiveMachine reports whether id is the machine whose workspace is open.
func (a *App) isActiveMachine(id string) bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.client != nil && id == a.activeMachineID
}

// changeMachineCatalog runs a project or space change on machine id and
// reloads the list that shows that machine: the workspace's for the active
// machine, the machine catalogs for any other.
func (a *App) changeMachineCatalog(id, failure string, change func(context.Context, *orcarpc.Client) error) {
	a.changeMachineCatalogWithin(id, failure, machineActionTimeout, change)
}

// changeMachineCatalogWithin is changeMachineCatalog for a change that may
// take longer than an ordinary catalog edit.
func (a *App) changeMachineCatalogWithin(id, failure string, wait time.Duration, change func(context.Context, *orcarpc.Client) error) {
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	err := a.withMachineClient(ctx, id, change)
	cancel()
	if err != nil {
		a.PostToast(failure + ": " + err.Error())
	}
	if a.isActiveMachine(id) {
		a.RefreshInitialData(context.Background())
	} else {
		a.requestMachineCatalogRefresh()
	}
}

// localRuntimeStatus is this computer's runtime as Settings shows it: the
// live status while its workspace is open, otherwise what the supervisor
// knows of it, and whether the background probe reaches it.
func (a *App) localRuntimeStatus(snap state.Snapshot) state.RuntimeStatus {
	a.mu.RLock()
	localOpen := a.activeMachineID == ""
	a.mu.RUnlock()
	if localOpen {
		return snap.Runtime // The store's runtime is this computer's.
	}
	rt := state.RuntimeStatus{SafeStorageWarn: snap.Runtime.SafeStorageWarn}
	if a.Supervisor != nil {
		if info := a.Supervisor.Info(); info != nil {
			rt.Owned, rt.Bundled, rt.PID = info.Owned, info.Bundled, info.PID
			rt.UserDataDir, rt.BindHost, rt.BindMode = info.UserDataDir, info.BindHost, string(info.BindMode)
			if info.Metadata != nil {
				rt.RuntimeID = info.Metadata.RuntimeID
			}
		}
	}
	switch a.machineProbeStatus("") {
	case "", "Connected":
		rt.Connected = true
	}
	return rt
}
