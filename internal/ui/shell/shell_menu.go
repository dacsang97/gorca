package shell

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/egoist/mygo/ui"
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

func menuItemWithShellIcon(m *ui.Menu, label, id, shell string) *ui.MenuItem {
	item := m.Item(label)
	if id != "" {
		item.ID(id)
	}
	item.Content(func(content ui.MenuItemContent) {
		c := content.Context
		ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
			icons.RenderShell(c, shell, 14, content.Text, 1)
			ui.Text(c, label).TextColor(content.Text).SingleLine()
		})
	})
	return item
}

func (a *App) buildTerminalShellMenuItems(m *ui.Menu, pane *splittree.Node, worktreeID string) {
	paneID := pane.PaneID
	cleanWT := strings.TrimPrefix(strings.TrimSpace(worktreeID), "id:")
	_, inv := a.terminalShellChoicesInventory(cleanWT)
	if len(inv.choices) == 0 {
		if menuItemWithIcon(m, "Terminal", icons.Terminal).Shortcut(ui.Cmd, ui.KeyT).Chosen() {
			a.createTerminalTabAsync(paneID, worktreeID)
		}
		return
	}
	// Server-backed leaves encode the tab-group ID in the pane ID.
	groupID := ""
	if pane.ID == "leaf-"+pane.PaneID {
		groupID = strings.TrimPrefix(pane.PaneID, "pane-")
	}
	for i, ch := range inv.choices {
		label := "Terminal: " + ch.Label
		shellTarget := ch.Shell
		if shellTarget == "" {
			shellTarget = ch.ID
		}
		item := menuItemWithShellIcon(m, label, "shell:"+cleanWT+":"+ch.ID, shellTarget)
		if i == 0 {
			item.Shortcut(ui.Cmd, ui.KeyT)
		}
		if item.Chosen() {
			a.createTerminalTabWithShellAsync(paneID, worktreeID, groupID, shellTarget)
		}
	}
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
