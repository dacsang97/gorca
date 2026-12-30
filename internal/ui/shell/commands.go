package shell

import (
	"fmt"
	"runtime"
	"sync"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/command"
)

// Enabled probes the installation directory; don't repeat it on palette redraws.
var appUpdatesEnabled = sync.OnceValue(mygo.Updater.Enabled)

func buildCommandPaletteItems(snap state.Snapshot) []command.Item {
	items := []command.Item{
		{
			ID:       "project.open",
			Title:    "Open Project Folder…",
			Detail:   "Browse a local git repository or project folder and add it to Orca",
			Keywords: "open folder browse project repo add directory",
			Shortcut: command.Shortcut{Mods: ui.Cmd, Key: ui.KeyO},
		},
		{
			ID:       "term.new",
			Title:    "New Terminal",
			Detail:   "Create a live orcad PTY terminal in the active worktree",
			Keywords: "shell bash zsh pty terminal",
			Shortcut: command.Shortcut{Mods: ui.Cmd, Key: ui.KeyT},
		},
		{
			ID:       "tab.reopen",
			Title:    "Reopen Closed Tab",
			Detail:   "Reopen the last closed tab or thread in its original workspace",
			Keywords: "undo close restore thread chat editor browser terminal",
			Shortcut: command.Shortcut{Mods: ui.Cmd | ui.Shift, Key: ui.KeyT},
		},
		{
			ID:       "chat.new",
			Title:    "New Structured Agent Chat",
			Detail:   "Open Claude / Codex / ACP native chat pane",
			Keywords: "ai agent claude codex chat",
		},
		{
			ID:       "pane.split.right",
			Title:    "Split Pane Right",
			Detail:   "Horizontal split in recursive split-tree",
			Keywords: "split horizontal pane",
			Shortcut: command.Shortcut{Mods: ui.Cmd, Key: ui.KeyD},
		},
		{
			ID:       "pane.split.down",
			Title:    "Split Pane Down",
			Detail:   "Vertical split in recursive split-tree",
			Keywords: "split vertical pane",
			Shortcut: command.Shortcut{Mods: ui.Cmd | ui.Shift, Key: ui.KeyD},
		},
		{
			ID:       "pane.zoom",
			Title:    "Toggle Pane Zoom",
			Detail:   "Maximize or restore the focused pane",
			Keywords: "zoom maximize focus",
		},
		{
			ID:       "file.quickopen",
			Title:    "Quick Open File",
			Detail:   "Fuzzy jump to workspace file via files.searchPaths",
			Keywords: "open file search",
			Shortcut: command.Shortcut{Mods: ui.Cmd, Key: ui.KeyP},
		},
		{
			ID:       "file.search",
			Title:    "Search in Workspace",
			Detail:   "Ripgrep search across active worktree",
			Keywords: "grep find search content",
			Shortcut: command.Shortcut{Mods: ui.Cmd | ui.Shift, Key: ui.KeyF},
		},
		{
			ID:       "sidebar.search",
			Title:    "Search Sidebar",
			Detail:   "Filter projects, spaces and agents by name",
			Keywords: "filter find projects spaces agents machines",
			Shortcut: command.Shortcut{Mods: ui.Cmd | ui.Alt, Key: ui.KeyF},
		},
		{
			ID:       "sidebar.toggle",
			Title:    "Toggle Left Sidebar",
			Detail:   "Show or collapse Projects / Agents split sidebar",
			Keywords: "sidebar projects agents",
			Shortcut: command.Shortcut{Mods: ui.Cmd, Key: ui.KeyBackslash},
		},
		{
			ID:       "rightpanel.toggle",
			Title:    "Toggle Right Panel (Files / Git / Search)",
			Detail:   "Show or hide right-side explorer & git source control",
			Keywords: "explorer git diff panel",
		},
		{
			ID:       "automations.open",
			Title:    "Open Automations",
			Detail:   "View and manage 24/7 scheduled workspace automations across machines",
			Keywords: "automations cron schedule recurring rrule agent",
		},
		{
			ID:       "automations.new",
			Title:    "New Automation…",
			Detail:   "Create a scheduled coding agent automation in an existing space or git worktree",
			Keywords: "new create automation cron schedule agent",
		},
		{
			ID:       "workspaces.open",
			Title:    "Open Workspaces",
			Detail:   "Return to the main coding workspaces workbench",
			Keywords: "workspaces editor terminal tabs workbench",
		},
		{
			ID:       "pairing.open",
			Title:    "Pair Orca Mobile App (QR)",
			Detail:   "Open E2EE v2 Mobile Pairing QR modal (Tailscale-first + Cloud Relay)",
			Keywords: "mobile qr pair phone tailscale relay",
		},
	}
	if runtime.GOOS == "darwin" {
		items = append(items, command.Item{
			ID:       "permissions.guide",
			Title:    "macOS Permissions Guide…",
			Detail:   "Drag-and-drop guide to grant Accessibility & Screen Recording to GOrca",
			Keywords: "macos permissions accessibility screen recording tcc privacy guide",
		})
	}
	items = append(items, command.Item{
		ID:       "settings.open",
		Title:    "Open Settings",
		Detail:   "Appearance, SSH/WSL hosts, Keybindings, and orcad runtime info",
		Keywords: "preferences theme ssh wsl runtime",
		Shortcut: command.Shortcut{Mods: ui.Cmd, Key: ui.KeyComma},
	})
	if appUpdatesEnabled() {
		items = append(items, command.Item{
			ID: "updates.check", Title: "Check for App Updates…",
			Detail: "Check for a new version of GOrca", Keywords: "upgrade software release version",
		})
	}

	for _, wt := range snap.Worktrees {
		if wt.Archived {
			continue
		}
		items = append(items, command.Item{
			ID:       "wt:" + wt.ID,
			Title:    fmt.Sprintf("Switch Worktree: %s (%s)", wt.Name, wt.Branch),
			Detail:   wt.Path,
			Keywords: wt.RepoName + " " + wt.Branch + " " + wt.HostKind,
		})
	}
	return items
}
