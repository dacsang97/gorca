package shell

import (
	"context"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/bots"
	"github.com/dacsang97/gorca/internal/ui/explorer"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// botFilesPanel is the folder of the bot on screen.
type botFilesPanel struct {
	tree   *explorer.TreeState
	search *explorer.SearchState
	mode   *ui.Signal[int] // 0 browses, 1 searches
}

func newBotFilesPanel() botFilesPanel {
	return botFilesPanel{tree: explorer.NewTreeState(), search: explorer.NewSearchState(), mode: ui.NewSignal(0)}
}

func (f *botFilesPanel) reset() {
	f.search.ResetResults()
	f.search.ContentQuery.Set("")
	f.search.QuickOpenQuery.Set("")
	f.search.QuickOpenVisible.Set(false)
	f.mode.Set(0)
}

func (a *App) renderBotFiles(b bots.Bot, p theme.Palette) {
	ui.DynamicOn(func() *orcarpc.Client {
		a.rev.Track()
		if b.WorkspaceID == "" {
			return nil
		}
		if cl := a.cachedBotClient(b.MachineID); cl != nil {
			return cl
		}
		a.ensureBotClientAsync(b.MachineID)
		return nil
	}, func(cl *orcarpc.Client) {
		if cl == nil {
			uikit.EmptyState(icons.Folder, "Bot folder unavailable", "Reconnect to this computer to browse files.", "", p, nil)
			return
		}
		a.renderBotFolder(cl, b, p)
	})
}

func (a *App) renderBotFolder(cl *orcarpc.Client, b bots.Bot, p theme.Palette) {
	f := &a.botsMeta.files
	folder := rx.Derive(func() string { return a.botWorkspacePath(b) })
	ui.Watch(folder.Get, func(folder, _ string) {
		if f.tree.ConfigureWorkspaceScope(cl, b.WorkspaceID, b.Name, folder, "") {
			f.reset()
		}
		f.tree.Rev.Touch()
	})
	hasFolder := func() bool { return folder.Get() != "" }
	ui.Column().Key("bot-files-"+b.ID).Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Padding(theme.Space2), s.Align(s.Center), s.Gap(theme.Space1)).Children(func() {
			uikit.Segmented(f.mode, []string{"Browse", "Search"}, p, uikit.SegmentedProps{Size: theme.SizeSM}).Key("file-mode")
			ui.Box().Style(s.Grow(1))
			uikit.ActionIcon(icons.File, p, uikit.ActionIconProps{Title: "Find bot file", Tooltip: "Find file by name", BoxSize: theme.ControlSM}).Key("quick-open").OnClick(f.search.OpenQuickOpen)
			ui.Show(func() bool { return hasFolder() && b.MachineID == "" }, func() {
				uikit.ActionIcon(icons.Folder, p, uikit.ActionIconProps{Title: "Reveal bot folder", Tooltip: "Show in file manager", BoxSize: theme.ControlSM}).Key("reveal").OnClick(func() {
					mygo.Shell.ShowItemInFolder(folder.Peek())
				})
			})
		})
		search := explorer.SearchCallbacks{
			Palette: p, WorktreeID: rx.Const(b.WorkspaceID),
			OnOpenFileAtLine: func(file string, line, col int) { a.openBotFileAt(b, file, line, col) },
			OnSearchContent: func(r explorer.SearchRequest) {
				go func() {
					ctx, cancel := context.WithTimeout(context.Background(), botsCallTimeout)
					defer cancel()
					matches, err := cl.FilesSearch(ctx, r.WorktreeID, r.Query, 100)
					a.postUI(func() {
						if a.cachedBotClient(b.MachineID) == cl {
							f.search.CompleteContent(r, matches, err)
						}
					})
				}()
			},
			OnSearchPaths: func(r explorer.SearchRequest) {
				go func() {
					ctx, cancel := context.WithTimeout(context.Background(), botsCallTimeout)
					defer cancel()
					paths, err := cl.FilesSearchPaths(ctx, r.WorktreeID, r.Query, 32)
					a.postUI(func() {
						if a.cachedBotClient(b.MachineID) == cl {
							f.search.CompletePaths(r, paths, err)
						}
					})
				}()
			},
		}
		ui.Show(func() bool { return f.mode.Get() == 1 }, func() {
			explorer.RenderContentSearchPanel(f.search, search)
		}, func() {
			explorer.RenderTree(f.tree, explorer.TreeCallbacks{
				BrowseOnly: true, CanReveal: func() bool { return hasFolder() && b.MachineID == "" }, OnRevealPath: mygo.Shell.ShowItemInFolder, Palette: p,
				ActiveFile: func() string { a.Bots.Rev.Track(); return a.Bots.Editing },
				OnLoadDir:  func(id, dir string, reload bool) { go a.loadTreeDirFor(cl, f.tree, id, dir, reload) },
				OnOpenFile: func(id, file string) {
					if id == b.WorkspaceID {
						a.openBotFile(b, file)
					}
				},
			})
		})
		explorer.RenderQuickOpenModal(f.search, search)
	})
}
