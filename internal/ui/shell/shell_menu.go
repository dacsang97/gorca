package shell

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/dacsang97/gorca/internal/ui/tabstrip"
)

type shellChoiceInventory struct {
	choices []orcarpc.TerminalShellChoice
	checked time.Time
	loading bool
}

func clientSupportsTerminalShellChoices(cl *orcarpc.Client) bool {
	if cl == nil {
		return false
	}
	if slices.Contains(cl.Capabilities, orcarpc.SessionTabsTerminalShellChoicesCapability) {
		return true
	}
	if cl.InitialStatus != nil && slices.Contains(cl.InitialStatus.Capabilities, orcarpc.SessionTabsTerminalShellChoicesCapability) {
		return true
	}
	return false
}

// terminalShellActions are the New Tab popover's terminal rows: one per shell
// the host detected, else a single Terminal.
func (a *App) terminalShellActions(pane *splittree.Node, worktreeID string) []tabstrip.LauncherAction {
	paneID := pane.PaneID
	cleanWT := strings.TrimPrefix(strings.TrimSpace(worktreeID), "id:")
	_, inv := a.terminalShellChoicesInventory(cleanWT)
	if len(inv.choices) == 0 {
		return []tabstrip.LauncherAction{{
			ID: "terminal", Label: "Terminal", Icon: icons.Terminal, Hotkey: "mod+t",
			Run: func() { a.createTerminalTabAsync(paneID, worktreeID) },
		}}
	}
	groupID := paneGroupID(pane)
	actions := make([]tabstrip.LauncherAction, 0, len(inv.choices))
	for i, ch := range inv.choices {
		shellTarget := ch.Shell
		if shellTarget == "" {
			shellTarget = ch.ID
		}
		action := tabstrip.LauncherAction{
			ID: "shell:" + ch.ID, Label: "Terminal: " + ch.Label, Shell: shellTarget,
			Run: func() { a.createTerminalTabWithShellAsync(paneID, worktreeID, groupID, shellTarget) },
		}
		if i == 0 {
			action.Hotkey = "mod+t"
		}
		actions = append(actions, action)
	}
	return actions
}

// paneGroupID is the host tab group a pane shows: server-backed leaves
// encode it in the pane ID.
func paneGroupID(pane *splittree.Node) string {
	if pane.ID == "leaf-"+pane.PaneID {
		return strings.TrimPrefix(pane.PaneID, "pane-")
	}
	return ""
}

// terminalShellChoicesInventory caches host-detected terminal shell choices per worktree
// briefly so opening the + menu is instant without retaining stale host state indefinitely.
func (a *App) terminalShellChoicesInventory(worktreeID string) (*orcarpc.Client, shellChoiceInventory) {
	a.mu.Lock()
	defer a.mu.Unlock()
	cl := a.client
	inv := a.shellInventory[worktreeID]
	if !clientSupportsTerminalShellChoices(cl) || inv.loading || time.Since(inv.checked) < 15*time.Second {
		return cl, inv
	}
	if a.shellInventory == nil {
		a.shellInventory = make(map[string]shellChoiceInventory)
	}
	inv.loading = true
	a.shellInventory[worktreeID] = inv
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		res, err := cl.SessionTabsTerminalShellChoices(ctx, worktreeID)
		var choices []orcarpc.TerminalShellChoice
		if err == nil && res != nil {
			choices = res.MenuChoices()
		}
		a.mu.Lock()
		if a.client != cl {
			a.mu.Unlock()
			return
		}
		if a.shellInventory == nil {
			a.shellInventory = make(map[string]shellChoiceInventory)
		}
		a.shellInventory[worktreeID] = shellChoiceInventory{
			choices: choices,
			checked: time.Now(),
		}
		a.mu.Unlock()
		if a.Invalidate != nil {
			a.Invalidate()
		}
	}()
	return cl, inv
}
