package shell

import (
	"context"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

type terminalRenameState struct {
	paneID, tabID string
	name          *ui.Signal[string]
	open          *ui.Signal[bool]
}

func (a *App) terminalMenuAction(paneID, tabID, action string) {
	pane := a.Layout.FindPane(paneID)
	if pane == nil {
		return
	}
	for i, tab := range pane.Tabs {
		if tab.ID != tabID || tab.Kind != splittree.TabTerminal {
			continue
		}
		switch action {
		case "Rename":
			r := &a.terminalRename
			r.paneID, r.tabID = paneID, tabID
			r.name.Set(tab.Title)
			r.open.Set(true)
		case "Split Right", "Split Down":
			axis := splittree.AxisHorizontal
			if action == "Split Down" {
				axis = splittree.AxisVertical
			}
			a.splitTerminalPane(tab, axis)
		case "Continue in chat":
			a.continueInChat(tab)
		case "Close":
			a.closePaneTab(paneID, i)
		}
		return
	}
}

func (a *App) splitTerminalPane(tab splittree.Tab, axis splittree.Axis) {
	cl := a.Client()
	if cl == nil {
		a.PostToast("orcad is not connected yet")
		return
	}
	parent, _, _ := strings.Cut(tab.RemoteTabID, "::")
	if parent == "" {
		parent = tab.TerminalHandle
	}
	leaf := tab.LeafID
	if leaf == "" {
		leaf = tab.TerminalHandle
	}
	if tab.WorktreeID == "" || parent == "" || leaf == "" {
		a.PostToast("Open a workspace terminal before splitting its pane")
		return
	}
	go func() {
		if err := cl.SessionTabsSplitPane(context.Background(), tab.WorktreeID, parent, leaf, string(axis)); err != nil {
			a.PostToast("Could not split terminal: " + err.Error())
			return
		}
		a.syncWorktreeSessionTabs(context.Background(), cl, tab.WorktreeID)
	}()
}

func (a *App) renderTerminalRename(p theme.Palette) {
	r := &a.terminalRename
	uikit.Modal(r.open, p, uikit.ModalProps{
		Title:      "Rename terminal",
		Width:      380,
		OkText:     "Rename",
		OkDisabled: func() bool { return strings.TrimSpace(r.name.Get()) == "" },
		OnOk:       a.renameTerminal,
	}, func() {
		uikit.Input(r.name, p, uikit.InputProps{
			Label:       "Terminal name",
			Placeholder: "Enter tab title…",
		}).OnSubmit(a.renameTerminal)
	})
}

// renameTerminal gives the terminal of the open dialog the name typed.
func (a *App) renameTerminal() {
	r := &a.terminalRename
	name := strings.TrimSpace(r.name.Peek())
	if name == "" {
		return
	}
	var handle string
	a.Layout.Lock()
	if pane := a.Layout.FindPane(r.paneID); pane != nil {
		for i := range pane.Tabs {
			tab := &pane.Tabs[i]
			if tab.ID == r.tabID {
				tab.Title, tab.CustomTitle = name, name
				handle = tab.TerminalHandle
				break
			}
		}
	}
	a.Layout.Unlock()
	a.layoutChanged()
	if handle != "" {
		if cl := a.Client(); cl != nil {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				_ = cl.TerminalRename(ctx, handle, name)
			}()
		}
	}
	r.open.Set(false)
}

func titleFromAgentPrompt(prompt string) string {
	return orcarpc.PromptDerivedTitle(prompt)
}

func restoreCustomTabTitles(root *splittree.Node, old []splittree.Tab, localTitles map[string]string, liveAgents map[string]bool) {
	type savedMeta struct{ custom, generated, shell, agent string }
	var metaByID map[string]savedMeta
	for _, tab := range old {
		if tab.CustomTitle != "" || tab.GeneratedTitle != "" || tab.Shell != "" {
			if metaByID == nil {
				metaByID = make(map[string]savedMeta)
			}
			metaByID[tab.ID] = savedMeta{tab.CustomTitle, tab.GeneratedTitle, tab.Shell, tab.Agent}
		}
	}
	if len(metaByID) == 0 {
		return
	}
	var restore func(*splittree.Node)
	restore = func(n *splittree.Node) {
		if n == nil {
			return
		}
		for i := range n.Tabs {
			tab := &n.Tabs[i]
			m := metaByID[tab.ID]
			if m.custom != "" {
				tab.Title, tab.CustomTitle = m.custom, m.custom
			} else if m.generated != "" && tab.CustomTitle == "" && tab.Agent == m.agent && localTitles[tab.TerminalHandle] == "" && liveAgents[tab.ID] {
				// Keep the first prompt across follow-up snapshots for this active agent.
				tab.Title, tab.GeneratedTitle = m.generated, m.generated
			}
			if tab.Shell == "" && m.shell != "" {
				tab.Shell = m.shell
			}
		}
		restore(n.First)
		restore(n.Second)
	}
	restore(root)
}
