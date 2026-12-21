package shell

import (
	"context"

	"github.com/dacsang97/gorca/internal/ui/bots"
	"github.com/dacsang97/gorca/internal/ui/explorer"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

type botFilesPanel struct {
	tree   *explorer.TreeState
	search explorer.SearchState
	mode   int
}

func (a *App) renderBotFiles(c *ui.Context, b bots.Bot, p theme.Palette) {
	cl := a.Client()
	if b.WorkspaceID == "" || cl == nil || cl.Local == nil {
		uikit.EmptyState(c, icons.Folder, "Bot folder unavailable", "Reconnect to this computer to browse files.", "", p, nil)
		return
	}
	f := &a.botsMeta.files
	if f.tree == nil {
		f.tree = explorer.NewTreeState()
	}
	tree := f.tree
	folder := a.Store.Snapshot().WorktreeByID[b.WorkspaceID].Path
	if tree.ConfigureWorkspaceScope(cl, b.WorkspaceID, b.Name, folder, "") {
		f.search.ResetResults()
		f.search.ContentQuery, f.search.QuickOpenQuery, f.search.QuickOpenVisible, f.mode = "", "", false, 0
	}
	ui.Column(c.Key("bot-files-" + b.ID)).Fill().Children(func() {
		ui.Row(c).FillWidth().Padding(theme.Space2).AlignItems(ui.Center).Gap(theme.Space1).Children(func() {
			uikit.Segmented(c.Key("file-mode"), &f.mode, []string{"Browse", "Search"}, p, uikit.SegmentedProps{Size: theme.SizeSM})
			ui.Box(c).Grow(1)
			if uikit.ActionIcon(c.Key("quick-open"), icons.File, p, uikit.ActionIconProps{Title: "Find bot file", Tooltip: "Find file by name", BoxSize: theme.ControlSM}).Clicked() {
				f.search.OpenQuickOpen()
			}
			if folder != "" && uikit.ActionIcon(c.Key("reveal"), icons.Folder, p, uikit.ActionIconProps{Title: "Reveal bot folder", Tooltip: "Show in file manager", BoxSize: theme.ControlSM}).Clicked() {
				mygo.Shell.ShowItemInFolder(folder)
			}
		})
		search := explorer.SearchCallbacks{
			Palette: p, WorktreeID: b.WorkspaceID,
			OnOpenFileAtLine: func(file string, line, col int) { a.openBotFileAt(b, file, line, col) },
			OnSearchContent: func(r explorer.SearchRequest) {
				go func() {
					ctx, cancel := context.WithTimeout(context.Background(), botsCallTimeout)
					defer cancel()
					matches, err := cl.FilesSearch(ctx, r.WorktreeID, r.Query, 100)
					a.postUI(func() {
						if a.Client() == cl && f.search.CompleteContent(r, matches, err) {
							a.InvalidateViews()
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
						if a.Client() == cl && f.search.CompletePaths(r, paths, err) {
							a.InvalidateViews()
						}
					})
				}()
			},
		}
		if f.mode == 1 {
			explorer.RenderContentSearchPanel(c, &f.search, search)
		} else {
			explorer.RenderTree(c, tree, explorer.TreeCallbacks{
				BrowseOnly: true, CanReveal: folder != "", OnRevealPath: mygo.Shell.ShowItemInFolder, Palette: p, ActiveFile: a.Bots.Editing,
				OnLoadDir: func(id, dir string, reload bool) { go a.loadTreeDir(tree, id, dir, reload) },
				OnOpenFile: func(id, file string) {
					if id == b.WorkspaceID {
						a.openBotFile(b, file)
					}
				},
			})
		}
		explorer.RenderQuickOpenModal(c, &f.search, search)
	})
}
