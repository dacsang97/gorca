package explorer

import (
	"path"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

type TreeCallbacks struct {
	Palette        theme.Palette
	ActiveFile     string
	OnLoadDir      func(worktreeID, dirPath string, reload bool)
	OnOpenFile     func(worktreeID, filePath string)
	OnBrowseFolder func()
	OnCreateFile   func(worktreeID, relPath string)
	OnCreateDir    func(worktreeID, relPath string)
	OnDeletePath   func(worktreeID, relPath string)
}

func RenderTree(c *ui.Context, t *TreeState, cb TreeCallbacks) {
	p := cb.Palette
	view := t.view()
	wtID := view.worktreeID
	if t.renderedScope != view.scope {
		t.outline = ui.OutlineState[treeItem]{}
		t.selected = -1
		t.NewItemModalOpen = false
		t.renderedScope = view.scope
	}

	ui.Column(c).Fill().Background(p.BgPanel).Children(func() {
		ui.Row(c).FillWidth().Height(32).PaddingX(12).Gap(6).AlignItems(ui.Center).Children(func() {
			title := rootName(view.path)
			if title == "" {
				title = view.label
			}
			if title == "" {
				title = "Files"
			}
			ui.Text(c, title).FontSize(11).FontWeight(700).TextColor(p.TextMuted).
				SingleLine().Ellipsis("…").MinWidth(0).Grow(1).Tooltip(view.path)
			if wtID != "" {
				inspectorIconButton(c, icons.Plus, "New file or folder", p).PopoverMenuButton(func(m *ui.Menu) {
					file := m.Item("New File").Chosen()
					dir := m.Item("New Folder").Chosen()
					if file || dir {
						t.NewItemIsDir = dir
						t.NewItemPath = ""
						t.NewItemModalOpen = true
					}
				})
				if inspectorIconButton(c, icons.Refresh, "Refresh files", p).Clicked() && cb.OnLoadDir != nil {
					cb.OnLoadDir(wtID, "", true)
					for i := range t.outline.Rows() {
						item := t.outline.Item(i)
						if item.kind == folderItem && t.outline.Open.Has(item) {
							cb.OnLoadDir(wtID, item.path, true)
						}
					}
				}
			}
		})

		if wtID == "" {
			// Empty state: direct native folder browser CTA
			ui.Column(c).Fill().Padding(16).Gap(10).Children(func() {
				ui.Text(c, "No folder open").FontSize(13).FontWeight(600).TextColor(p.TextPrimary)
				ui.Text(c, "Open any local git repository or project directory to browse files, edit code, and inspect git diffs.").
					FontSize(11).TextColor(p.TextMuted)
				if ui.PrimaryButton(c, "Open Project Folder…").FillWidth().Clicked() && cb.OnBrowseFolder != nil {
					cb.OnBrowseFolder()
				}
			})
			return
		}

		if len(view.root.entries) == 0 {
			ui.Column(c).FillWidth().Padding(9, 12).Gap(6).Children(func() {
				dirMessage(c, view.root, p)
				if view.root.err != "" && cb.OnLoadDir != nil && ui.Button(c, "Retry").Clicked() {
					cb.OnLoadDir(wtID, "", true)
				}
			})
			return
		}

		o := &t.outline
		o.Generation = view.revision
		o.List.Selected = &t.selected
		o.List.Label = func(i int) string {
			item := o.Item(i)
			if item.kind == statusItem {
				return ""
			}
			return path.Base(item.path)
		}
		o.List.SelectionColor = p.BgActive
		o.Prefix = func(r ui.OutlineRow) {
			ui.Box(c).Width(5 + 12*float32(r.Depth)).Shrink(0)
			arrow := r.Arrow().Size(17, 26).Shrink(0).AlignItems(ui.Center).Justify(ui.Center)
			if r.Branch {
				glyph := icons.ChevronRight
				if r.Open {
					glyph = icons.ChevronDown
				}
				arrow.Children(func() {
					ui.Icon(c, glyph).Size(10, 10).TextColor(p.TextMuted)
				})
			}
		}
		ui.Outline(c.Key("file-tree"), o, view.root.entries, func(item treeItem) []treeItem {
			if item.kind != folderItem {
				return nil
			}
			dir, _ := t.directory(view.scope, item.path)
			if len(dir.entries) != 0 {
				return dir.entries
			}
			if !o.Open.Has(item) {
				return []treeItem{} // non-nil makes unloaded folders expandable by keyboard
			}
			if !dir.loaded && !dir.loading && dir.err == "" && cb.OnLoadDir != nil {
				cb.OnLoadDir(wtID, item.path, false)
			}
			return []treeItem{{path: item.path, kind: statusItem}}
		}, func(item treeItem) {
			dir, mark := t.directory(view.scope, item.path)
			if item.kind == statusItem {
				if dir.err != "" && cb.OnLoadDir != nil {
					retry := ui.ButtonBase(c).Height(26).MinWidth(0).FillWidth().Label("Retry " + path.Base(item.path)).Tooltip(dir.err)
					retry.Children(func() {
						ui.Text(c, "Could not load · Retry").FontSize(11).TextColor(p.Danger).SingleLine().Ellipsis("…").MinWidth(0)
					})
					if retry.Clicked() {
						cb.OnLoadDir(wtID, item.path, true)
					}
				} else {
					ui.Row(c).Height(26).AlignItems(ui.Center).Children(func() { dirMessage(c, dir, p) })
				}
				return
			}
			base := path.Base(item.path)
			row := ui.Row(c).FillWidth().MinWidth(0).Height(26).Padding(0, 7, 0, 4).
				Gap(5).AlignItems(ui.Center).Tooltip(item.path)
			// The outline paints hover and keyboard selection for the whole row.
			active := item.kind == fileItem && item.path == cb.ActiveFile
			row.Children(func() {
				nameColor := p.TextPrimary
				var glyph *ui.SVG
				if item.kind == folderItem {
					glyph = icons.FolderSVG(base, o.Open.Has(item), p.IsDark)
					nameColor = p.TextSecondary
				} else {
					glyph = icons.FileSVG(base, p.IsDark)
				}
				ui.Image(c, glyph).Size(16, 16).Shrink(0)
				name := ui.Text(c, base).FontSize(12).TextColor(nameColor).SingleLine().Ellipsis("…").MinWidth(0).Grow(1)
				if active {
					name.FontWeight(600).TextColor(p.Accent)
				}
				if mark != "" {
					ui.Text(c, mark).FontSize(10).FontWeight(600).TextColor(gitMarkColor(mark, p)).Shrink(0)
				}
			})
			if row.Clicked() {
				if item.kind == folderItem {
					if o.Open.Has(item) {
						o.Open.Remove(item)
					} else {
						o.Open.Add(item)
					}
				} else if cb.OnOpenFile != nil {
					cb.OnOpenFile(wtID, item.path)
				}
			}
		}).Fill().MinHeight(0).Padding(3, 5)
	})

	if t.NewItemModalOpen {
		ui.Modal(c, &t.NewItemModalOpen, func() {
			title := "New File"
			if t.NewItemIsDir {
				title = "New Folder"
			}
			ui.Column(c).Width(400).Padding(18).Gap(12).Background(p.BgPanel).Border(1, p.BorderStrong).Radius(10).Children(func() {
				ui.Text(c, title).FontSize(14).FontWeight(600).TextColor(p.TextPrimary)
				ui.TextInput(c, &t.NewItemPath).Placeholder("relative/path/to/item").FillWidth()
				ui.Row(c).Gap(8).Children(func() {
					ui.Box(c).FillWidth()
					if ui.Button(c, "Cancel").Clicked() {
						t.NewItemModalOpen = false
					}
					if ui.PrimaryButton(c, "Create").Clicked() {
						rel := strings.TrimSpace(t.NewItemPath)
						if rel != "" {
							if t.NewItemIsDir && cb.OnCreateDir != nil {
								cb.OnCreateDir(wtID, rel)
							} else if !t.NewItemIsDir && cb.OnCreateFile != nil {
								cb.OnCreateFile(wtID, rel)
							}
						}
						t.NewItemModalOpen = false
					}
				})
			})
		})
	}
}

func rootName(root string) string {
	trimmed := strings.TrimRight(root, `/\`)
	if trimmed == "" {
		return root
	}
	return trimmed[strings.LastIndexAny(trimmed, `/\`)+1:]
}

func dirMessage(c *ui.Context, dir directory, p theme.Palette) {
	message, color := "Loading…", p.TextMuted
	switch {
	case dir.err != "":
		message, color = dir.err, p.Danger
	case dir.loaded && !dir.loading:
		message = "Empty folder"
	}
	ui.Text(c, message).FontSize(11).TextColor(color).Wrap()
}

func inspectorIconButton(c *ui.Context, svg *ui.SVG, label string, p theme.Palette) ui.Element {
	b := ui.ButtonBase(c.Key(label)).Size(26, 26).Shrink(0).Radius(6).Label(label).Tooltip(label)
	if b.Hovered() {
		b.Background(p.BgHover)
	}
	b.Children(func() { ui.Icon(c, svg).Size(14, 14).TextColor(p.TextMuted) })
	return b
}

func gitMarkColor(mark string, p theme.Palette) ui.Color {
	switch mark {
	case "M":
		return p.Warning
	case "A", "?":
		return p.Success
	case "D", "U":
		return p.Danger
	default:
		return p.TextMuted
	}
}
