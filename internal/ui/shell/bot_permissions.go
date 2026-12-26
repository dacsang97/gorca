package shell

import (
	"context"

	"github.com/dacsang97/gorca/internal/ui/bots"
)

// setBotPermission has orcad change a bot's permission mode; the owner's pick is all it takes.
// An empty mode ("") sends null to reset the bot to Default (inheriting Settings -> Agents).
func (a *App) setBotPermission(b bots.Bot, mode string) {
	if a.Bots.PermPending == nil {
		a.Bots.PermPending = map[string]string{}
	}
	if _, busy := a.Bots.PermPending[b.ID]; busy || mode == b.PermissionMode {
		return
	}
	if a.Client() == nil && a.ConnectMachine == nil {
		notice := bots.FormatActionProblem(&b, "Changing permissions", errBotsNotHere.Error())
		a.PostToast(notice.Toast)
		return
	}
	a.Bots.PermPending[b.ID] = mode
	a.Bots.ActionError = ""
	var wireMode any
	if mode != "" {
		wireMode = mode
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), botsCallTimeout)
		defer cancel()
		var out map[string]any
		callErr := a.callBotRPCOn(ctx, b.MachineID, "bots.update", map[string]any{"botId": b.ID, "updates": map[string]any{"permissionMode": wireMode}}, &out)
		a.refreshBots(false, b.ID) // its answer is applied before the report below
		a.postUI(func() {
			delete(a.Bots.PermPending, b.ID)
			now := a.botByID(b.ID)
			saved := now != nil && now.PermissionMode == mode && now.PermissionRevision > b.PermissionRevision
			if !saved && callErr != nil {
				target := b
				if now != nil {
					target = *now
				}
				notice := bots.FormatActionProblem(&target, "Changing permissions", callErr.Error())
				if notice.OwnerLocked {
					a.markMachineOwnerAppLocked(b.MachineID)
				}
				a.Bots.ActionError = callErr.Error()
				a.Bots.Rev.Touch()
				a.PostToast(notice.Toast)
			}
			a.InvalidateViews()
		})
	}()
}

// markMachineOwnerAppLocked records that a host refused an owner-app call (useful when connected to
// an older remote gorcad that does not emit isOwnerApp in bots.list yet).
func (a *App) markMachineOwnerAppLocked(machineID string) {
	if a.botsMeta.ownerLockedMachines == nil {
		a.botsMeta.ownerLockedMachines = map[string]bool{}
	}
	a.botsMeta.ownerLockedMachines[machineID] = true
	for i := range a.Bots.Bots {
		if a.Bots.Bots[i].MachineID == machineID && a.Bots.Bots[i].IsOwnerApp == nil {
			locked := false
			a.Bots.Bots[i].IsOwnerApp = &locked
		}
	}
}

func (a *App) botByID(id string) *bots.Bot {
	for i := range a.Bots.Bots {
		if a.Bots.Bots[i].ID == id {
			return &a.Bots.Bots[i]
		}
	}
	return nil
}
