package shell

import (
	"context"
	"errors"
	"slices"

	"github.com/dacsang97/gorca/internal/ui/bots"
)

// setBotPermission asks orcad to change a bot's permission mode. A raise to Full access waits on
// orcad's own confirmation on this computer, so it gets the confirmation deadline; the request is
// cancelled if the owner moves to another bot meanwhile. Whatever the answer, the bot is read back
// before anything is reported: a lost reply after orcad saved the change is a success.
func (a *App) setBotPermission(b bots.Bot, mode string) {
	if a.Bots.PermPending == nil {
		a.Bots.PermPending = map[string]string{}
	}
	if _, busy := a.Bots.PermPending[b.ID]; busy || mode == b.PermissionMode {
		return
	}
	timeout := botsCallTimeout
	if mode == bots.FullAccess {
		timeout = botsConfirmTimeout
	}
	if a.Client() == nil && a.ConnectMachine == nil {
		a.PostToast("Changing permissions failed: " + errBotsNotHere.Error())
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	a.Bots.PermPending[b.ID] = mode
	if a.botsMeta.permCancel == nil {
		a.botsMeta.permCancel = map[string]context.CancelFunc{}
	}
	a.botsMeta.permCancel[b.ID] = cancel
	a.Bots.ActionError = ""
	go func() {
		defer cancel()
		var out map[string]any
		callErr := a.callBotRPCOn(ctx, b.MachineID, "bots.update", map[string]any{"botId": b.ID, "updates": map[string]any{"permissionMode": mode}}, &out)
		cancelled := errors.Is(ctx.Err(), context.Canceled)
		a.refreshBots(false, b.ID) // its answer is applied before the report below
		a.postUI(func() {
			delete(a.Bots.PermPending, b.ID)
			delete(a.botsMeta.permCancel, b.ID)
			now := a.botByID(b.ID)
			saved := now != nil && now.PermissionMode == mode && now.PermissionRevision > b.PermissionRevision
			switch {
			case saved:
				// Saved, whether or not the reply arrived.
			case cancelled:
				a.PostToast("Permission change cancelled")
			case callErr != nil:
				a.Bots.ActionError = callErr.Error()
				a.PostToast("Changing permissions failed: " + callErr.Error())
			}
			a.InvalidateViews()
		})
	}()
}

// cancelOtherBotPermissions ends a permission request still waiting for a bot the owner has left.
func (a *App) cancelOtherBotPermissions(shown ...string) {
	for id, cancel := range a.botsMeta.permCancel {
		if !slices.Contains(shown, id) {
			cancel()
			delete(a.botsMeta.permCancel, id)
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
