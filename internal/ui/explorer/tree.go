package explorer

import (
	"path"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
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
		uikit.Toolbar(c, p, func() {
			title := rootName(view.path)
			if title == "" {
				title = view.label
			}
			if title == "" {
				title = "Files"
			}
			ui.Text(c, title).FontSize(theme.FontXS + 0.5).FontWeight(theme.WeightSemibold).TextColor(p.TextMuted).
				SingleLine().Ellipsis("…").MinWidth(0).Grow(1).Tooltip(view.path)
			if wtID != "" {
				plusBtn := ui.ButtonBase(c.Key("New file or folder"))
				uikit.StyleActionIcon(c, plusBtn, icons.Plus, p, uikit.ActionIconProps{
					BoxSize:   24,
					GlyphSize: 13.5,
					Title:     "New file or folder",
				}).PopoverMenuButton(func(m *ui.Menu) {
					file := m.Item("New File").Chosen()
					dir := m.Item("New Folder").Chosen()
					if file || dir {
						t.NewItemIsDir = dir
						t.NewItemPath = ""
						t.NewItemModalOpen = true
					}
				})
				if uikit.ActionIcon(c.Key("Refresh files"), icons.Refresh, p, uikit.ActionIconProps{
					BoxSize:   24,
					GlyphSize: 13.5,
					Title:     "Refresh files",
				}).Clicked() && cb.OnLoadDir != nil {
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
			uikit.EmptyState(
				c,
				icons.FolderPlus,
				"No folder open",
				"Open any local git repository or project directory to browse files, edit code, and inspect diffs.",
				"Open Project Folder…",
				p,
				cb.OnBrowseFolder,
			)
			return
		}

		if len(view.root.entries) == 0 {
			ui.Column(c).FillWidth().Padding(12).Gap(8).Children(func() {
				dirMessage(c, view.root, p)
				if view.root.err != "" && cb.OnLoadDir != nil {
					ui.Row(c).Children(func() {
						if uikit.Button(c, "Retry", p, uikit.ButtonProps{
							Variant: uikit.BtnDefault,
							Size:    theme.SizeSM,
							Icon:    icons.Refresh,
						}).Clicked() {
							cb.OnLoadDir(wtID, "", true)
						}
					})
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
		o.List.SelectionColor = p.FillSecondary
		o.Prefix = func(r ui.OutlineRow) {
			ui.Box(c).Width(5 + 12*float32(r.Depth)).Shrink(0)
			arrow := r.Arrow().Size(17, 26).Shrink(0).AlignItems(ui.Center).Justify(ui.Center)
			if r.Branch {
				glyph := icons.ChevronRight
				if r.Open {
					glyph = icons.ChevronDown
				}
				arrow.Children(func() {
					ui.Icon(c, glyph).Size(11, 11).TextColor(p.TextMuted)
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
				return []treeItem{}
			}
			if !dir.loaded && !dir.loading && dir.err == "" && cb.OnLoadDir != nil {
				cb.OnLoadDir(wtID, item.path, false)
			}
			return []treeItem{{path: item.path, kind: statusItem}}
		}, func(item treeItem) {
			dir, mark := t.directory(view.scope, item.path)
			if item.kind == statusItem {
				if dir.err != "" && cb.OnLoadDir != nil {
					retry := ui.ButtonBase(c).Height(26).MinWidth(0).FillWidth().PaddingX(6).Radius(theme.RadiusXS).
						Label("Retry " + path.Base(item.path)).Tooltip(dir.err).Cursor(ui.CursorPointer)
					if retry.Hovered() || retry.Focused() {
						retry.Background(p.DangerSoft)
					}
					retry.Children(func() {
						ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
							ui.Icon(c, icons.Refresh).Size(11, 11).TextColor(p.Danger).Shrink(0)
							ui.Text(c, "Could not load · Retry").FontSize(theme.FontXS + 0.5).TextColor(p.Danger).SingleLine().Ellipsis("…").MinWidth(0)
						})
					})
					if retry.Clicked() {
						cb.OnLoadDir(wtID, item.path, true)
					}
				} else {
					ui.Row(c).Height(26).PaddingX(4).AlignItems(ui.Center).Children(func() { dirMessage(c, dir, p) })
				}
				return
			}
			base := path.Base(item.path)
			row := ui.Row(c).FillWidth().MinWidth(0).Height(26).Padding(0, 7, 0, 4).
				Gap(6).AlignItems(ui.Center).Tooltip(item.path)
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
				ui.Image(c, glyph).Size(15, 15).Shrink(0)
				name := ui.Text(c, base).FontSize(theme.FontSM + 0.5).TextColor(nameColor).SingleLine().Ellipsis("…").MinWidth(0).Grow(1)
				if active {
					name.FontWeight(theme.WeightSemibold).TextColor(p.TextPrimary)
				}
				if mark != "" {
					ui.Text(c, mark).FontSize(theme.FontXS).FontWeight(theme.WeightSemibold).FontFeatures("tnum").
						TextColor(gitMarkColor(mark, p)).Shrink(0)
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
		}).Fill().MinHeight(0).Padding(4, 5)
	})

	if t.NewItemModalOpen {
		title := "New File"
		hint := "Enter a workspace-relative file path (e.g. internal/app/handler.go)."
		if t.NewItemIsDir {
			title = "New Folder"
			hint = "Enter a workspace-relative directory path (e.g. internal/app)."
		}
		trimmed := strings.TrimSpace(t.NewItemPath)
		var submit bool
		if uikit.Modal(c, &t.NewItemModalOpen, p, uikit.ModalProps{
			Title:      title,
			Width:      420,
			OkText:     "Create",
			OkDisabled: trimmed == "",
		}, func() {
			uikit.Field(c, "Relative path", hint, "", p, func() {
				inp := uikit.Input(c, &t.NewItemPath, p, uikit.InputProps{
					Placeholder: "relative/path/to/item",
					Label:       title + " path",
					Clearable:   true,
				})
				if inp.Submitted() && strings.TrimSpace(t.NewItemPath) != "" {
					submit = true
				}
			})
		}) {
			submit = true
		}
		if submit {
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
	switch {
	case dir.err != "":
		ui.Text(c, dir.err).FontSize(theme.FontXS + 0.5).TextColor(p.Danger).Wrap()
	case dir.loaded && !dir.loading:
		ui.Text(c, "Empty folder").FontSize(theme.FontXS + 0.5).TextColor(p.TextMuted).Wrap()
	default:
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			uikit.Spinner(c, 11, p.TextMuted)
			ui.Text(c, "Loading…").FontSize(theme.FontXS + 0.5).TextColor(p.TextMuted)
		})
	}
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
