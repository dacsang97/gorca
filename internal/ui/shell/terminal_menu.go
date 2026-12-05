package shell

import (
	"context"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

type terminalRenameState struct {
	paneID, tabID, name string
	open                bool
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
			a.terminalRename = &terminalRenameState{paneID: paneID, tabID: tabID, name: tab.Title, open: true}
		case "Split Right", "Split Down":
			axis := splittree.AxisHorizontal
			if action == "Split Down" {
				axis = splittree.AxisVertical
			}
			a.splitTerminalPane(paneID, tab, axis)
		case "Close":
			a.closePaneTab(paneID, i)
		}
		return
	}
}

func (a *App) splitTerminalPane(paneID string, tab splittree.Tab, axis splittree.Axis) {
	cl := a.Client()
	if cl == nil {
		a.PostToast("orcad is not connected yet")
		return
	}
	if tab.RemoteTabID != "" && tab.WorktreeID != "" {
		go func() {
			if err := cl.SessionTabsSplitTerminal(context.Background(), tab.WorktreeID, tab.RemoteTabID, string(axis)); err != nil {
				a.PostToast("Could not split terminal: " + err.Error())
				return
			}
			a.syncWorktreeSessionTabs(context.Background(), cl, tab.WorktreeID)
		}()
	} else if newPaneID, ok := a.Layout.SplitPane(paneID, axis, splittree.Tab{Kind: splittree.TabTerminal, Title: "Terminal", WorktreeID: tab.WorktreeID}); ok {
		a.persistLayoutAsync()
		a.createTerminalInPaneAsync(newPaneID, tab.WorktreeID, true)
	}
}

func (a *App) renderTerminalRename(c *ui.Context, p theme.Palette) {
	s := a.terminalRename
	if s == nil {
		return
	}
	if !s.open {
		a.terminalRename = nil
		return
	}
	name := strings.TrimSpace(s.name)
	var submitted bool
	confirmed := uikit.Modal(c, &s.open, p, uikit.ModalProps{
		Title:      "Rename terminal",
		Width:      380,
		OkText:     "Rename",
		OkDisabled: name == "",
	}, func() {
		input := uikit.Input(c, &s.name, p, uikit.InputProps{
			Label:       "Terminal name",
			Placeholder: "Enter tab title…",
		})
		submitted = input.Submitted()
	})
	if (confirmed || submitted) && name != "" {
		if pane := a.Layout.FindPane(s.paneID); pane != nil {
			for i := range pane.Tabs {
				tab := &pane.Tabs[i]
				if tab.ID == s.tabID {
					tab.Title, tab.CustomTitle = name, name
					a.persistLayoutAsync()
					break
				}
			}
		}
		s.open = false
	}
}

func titleFromAgentPrompt(prompt string) string {
	if len(prompt) > 1024 {
		prompt = prompt[:1024]
	}
	prompt = strings.TrimSpace(prompt)
	if n := strings.IndexAny(prompt, "\n\r.!?;。！？；"); n >= 0 {
		prompt = prompt[:n]
	}
	title := strings.Join(strings.Fields(theme.CleanDisplayText(prompt)), " ")
	if runes := []rune(title); len(runes) > 56 {
		title = strings.TrimSpace(string(runes[:55])) + "…"
	}
	return title
}

func restoreCustomTabTitles(root *splittree.Node, old []splittree.Tab) {
	type labels struct{ custom, generated string }
	var names map[string]labels
	for _, tab := range old {
		if tab.CustomTitle != "" || tab.GeneratedTitle != "" {
			if names == nil {
				names = make(map[string]labels)
			}
			names[tab.ID] = labels{tab.CustomTitle, tab.GeneratedTitle}
		}
	}
	if len(names) == 0 {
		return
	}
	var restore func(*splittree.Node)
	restore = func(n *splittree.Node) {
		if n == nil {
			return
		}
		for i := range n.Tabs {
			tab := &n.Tabs[i]
			name := names[tab.ID]
			if name.custom != "" {
				tab.Title, tab.CustomTitle = name.custom, name.custom
			} else if name.generated != "" && tab.CustomTitle == "" {
				tab.Title, tab.GeneratedTitle = name.generated, name.generated
			}
		}
		restore(n.First)
		restore(n.Second)
	}
	restore(root)
}
