package explorer

import (
	"cmp"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// TreeCallbacks configures the tree, which follows the function fields that
// return a value; nil is false, or none.
type TreeCallbacks struct {
	BrowseOnly        bool // Hide filesystem mutation actions when only browsing and opening files.
	Palette           theme.Palette
	CanReveal         func() bool
	ActiveFile        func() string
	ActiveFolder      func() string
	CanToggleScope    func() bool
	OnToggleScope     func()
	OnLoadDir         func(worktreeID, dirPath string, reload bool)
	OnOpenFile        func(worktreeID, filePath string)
	OnBrowseFolder    func()
	OnCreateFile      func(worktreeID, relPath string)
	OnCreateDir       func(worktreeID, relPath string)
	OnDeletePath      func(worktreeID, relPath string)
	OnRenamePath      func(worktreeID, oldPath, newPath string)
	CanRename         func() bool // nil: whenever OnRenamePath is set
	OnRevealPath      func(absolutePath string)
	CanAddAsWorkspace func(worktreeID, relPath string) bool
	OnAddAsWorkspace  func(worktreeID, relPath string)
}

// treeRoot is what the panel shows around the tree.
type treeRoot struct {
	worktreeID, label, path string
	scope                   uint64
	empty                   bool // The root lists nothing, or not yet
}

func RenderTree(t *TreeState, cb TreeCallbacks) {
	p := cb.Palette
	root := rx.Derive(func() treeRoot {
		v := t.view()
		return treeRoot{v.worktreeID, v.label, v.path, v.scope, len(v.root.entries) == 0}
	}, &t.Rev)
	ui.Watch(func() uint64 { return root.Get().scope }, func(scope, _ uint64) { t.syncOutline(scope) })
	loads := rx.DeriveDeep(t.pendingLoads, &t.Rev)
	ui.WatchFunc(loads.Get, func(pending, _ []dirLoad) {
		if cb.OnLoadDir == nil {
			return
		}
		wtID := t.CurrentWorktreeID()
		for _, dir := range pending {
			cb.OnLoadDir(wtID, dir.path, false)
		}
	}, slices.Equal)
	hasWorktree := func() bool { return root.Get().worktreeID != "" }
	rootMenu := func(m *ui.Menu) {
		if root.Peek().worktreeID != "" {
			t.pathMenu(m, treeItem{}, cb)
		}
	}

	panel := ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.BgBase))
	panel.ContextMenu(func(m *ui.Menu) {
		// Below the rows of a tree there is no menu.
		if root.Peek().empty {
			rootMenu(m)
		}
	})
	panel.Children(func() {
		uikit.Toolbar(p, func() {
			ui.Text(func() string {
				r := root.Get()
				return cmp.Or(rootName(r.path), r.label, "Files")
			}).Style(s.FontSize(theme.FontXS+0.5), s.FontWeight(s.Weight(theme.WeightSemibold)), s.TextColor(p.TextMuted), s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0), s.Grow(1)).
				Tooltip(func() string { return root.Get().path }).ContextMenu(rootMenu)
			ui.Show(hasWorktree, func() {
				if !cb.BrowseOnly {
					uikit.StyleActionIcon(ui.ButtonBase(), icons.Plus, p, uikit.ActionIconProps{
						BoxSize:   theme.ControlXS,
						GlyphSize: 13.5,
						Title:     "New file or folder",
					}).PopoverMenuButton(func(m *ui.Menu) {
						t.createMenu(m, "", true, false)
					})
				}
				uikit.ActionIcon(icons.Refresh, p, uikit.ActionIconProps{
					BoxSize:   theme.ControlXS,
					GlyphSize: 13.5,
					Title:     "Refresh files",
				}).OnClick(func() { t.reload(cb.OnLoadDir) })
				if cb.OnToggleScope != nil {
					ui.Show(func() bool { return rx.On(cb.CanToggleScope) }, func() {
						scopeToggle(p, func() bool { t.Rev.Track(); return t.ActiveWorkspaceScope() }, "Browse", cb.OnToggleScope)
					})
				}
			})
		})

		ui.Show(hasWorktree, func() {
			// Another scope is another tree: it starts at its top.
			ui.DynamicOn(func() uint64 { return root.Get().scope }, func(uint64) {
				ui.Show(func() bool { return root.Get().empty }, func() { t.renderEmptyRoot(cb) }, func() { t.renderRows(cb) })
			})
		}, func() {
			uikit.EmptyState(icons.FolderPlus, "No folder open",
				"Open any local git repository or project directory to browse files, edit code, and inspect diffs.",
				"Open Project Folder…", p, cb.OnBrowseFolder)
		})
	})
	t.renderPathDialog(cb)
}

// reload lists the root and every folder expanded again.
func (t *TreeState) reload(load func(worktreeID, dirPath string, reload bool)) {
	if load == nil {
		return
	}
	wtID := t.CurrentWorktreeID()
	folders := []string{""}
	for i := 0; i < len(folders); i++ {
		dir, _ := t.directory(t.view().scope, folders[i])
		for _, item := range dir.entries {
			if item.kind == folderItem && t.open.PeekHas(item) {
				folders = append(folders, item.path)
			}
		}
	}
	for _, folder := range folders {
		load(wtID, folder, true)
	}
}

func scopeToggle(p theme.Palette, active func() bool, verb string, onToggle func()) {
	pick := func(on, off string) func() string {
		return func() string {
			if active() {
				return on
			}
			return off
		}
	}
	uikit.Button(pick("Parent", "Active"), p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).
		Tooltip(pick(verb+" the parent workspace", verb+" the active workspace")).OnClick(onToggle)
}

func (t *TreeState) renderEmptyRoot(cb TreeCallbacks) {
	p := cb.Palette
	root := t.follow("")
	ui.Column().Style(s.Width(s.Fill), s.Padding(12), s.Gap(8)).Children(func() {
		dirMessage(root.Get, p)
		if cb.OnLoadDir == nil {
			return
		}
		ui.Show(func() bool { return root.Get().err != "" }, func() {
			ui.Row().Children(func() {
				uikit.Button("Retry", p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM, Icon: icons.Refresh}).
					OnClick(func() { cb.OnLoadDir(t.CurrentWorktreeID(), "", true) })
			})
		})
	})
}

func (t *TreeState) renderRows(cb TreeCallbacks) {
	// The rows change with the listings, which bump the revision; a badge or
	// a folder that starts loading concerns its own row.
	revision := rx.Derive(func() uint64 { return t.view().revision }, &t.Rev)
	entries := func(dir string) []treeItem {
		revision.Get()
		t.mu.RLock()
		defer t.mu.RUnlock()
		return t.dirs[dir].entries
	}
	marks := rx.DeriveDeep(func() map[string]string {
		t.mu.RLock()
		defer t.mu.RUnlock()
		return maps.Clone(t.gitMarks)
	}, &t.Rev)
	tree := ui.TreeBase(func() []treeItem { return entries("") }, func(item treeItem) treeItem { return item }, func(item treeItem) []treeItem {
		if item.kind != folderItem {
			return nil
		}
		if kids := entries(item.path); len(kids) != 0 {
			return kids
		}
		return []treeItem{{path: item.path, kind: statusItem}}
	}, func(item treeItem, r ui.TreeRow) {
		ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Radius(theme.RadiusXS), s.When(r.Selected, s.Background(cb.Palette.FillSecondary))).Children(func() {
			ui.Box().Style(s.Width(func() float32 { return 5 + 12*float32(r.Depth()) }), s.NoShrink(true))
			arrow := s.Of(s.Width(17), s.Height(26), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center))
			if item.kind == folderItem {
				r.Arrow().Style(arrow).Children(func() {
					ui.Icon(func() *ui.SVG {
						if r.Expanded() {
							return icons.ChevronDown
						}
						return icons.ChevronRight
					}).Style(s.Width(11), s.Height(11), s.TextColor(cb.Palette.TextMuted))
				})
			} else {
				ui.Box().Style(arrow)
			}
			ui.Row().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
				if item.kind == statusItem {
					t.renderStatusRow(item, cb)
				} else {
					t.renderItem(item, r, func() string { return marks.Get()[item.path] }, cb)
				}
			})
		})
	}).Expanded(t.open).Select(t.selected).RowLabel(func(item treeItem) string {
		if item.kind == statusItem {
			return ""
		}
		return path.Base(item.path)
	}).Style(s.Width(s.Fill), s.Height(s.Fill), s.MinHeight(0), s.Padding(4, 5))

	// Reveal a folder once it and the folders around it are listed.
	ui.Watch(func() int { return t.revealRow(entries) }, func(row, _ int) {
		if row < 0 {
			return
		}
		tree.ScrollTo(row, s.Center)
		t.revealFolder.Set("")
	})
}

// revealRow returns the row of the folder to reveal among those showing, or -1.
func (t *TreeState) revealRow(entries func(string) []treeItem) int {
	target := t.revealFolder.Get()
	if target == "" {
		return -1
	}
	row, found := 0, false
	var visit func(dir string)
	visit = func(dir string) {
		for _, item := range entries(dir) {
			if item.kind == folderItem && item.path == target {
				found = true
				return
			}
			row++
			if item.kind == folderItem && t.open.Has(item) {
				if len(entries(item.path)) == 0 {
					row++ // Its status row
				}
				if visit(item.path); found {
					return
				}
			}
		}
	}
	if visit(""); !found {
		return -1
	}
	return row
}

// dirStatus is what the row of a folder without entries says.
type dirStatus struct {
	err   string
	empty bool // Listed, and nothing in it
}

func (t *TreeState) follow(dir string) *ui.Memo[dirStatus] {
	return rx.Derive(func() dirStatus {
		t.mu.RLock()
		defer t.mu.RUnlock()
		d := t.dirs[dir]
		return dirStatus{d.err, d.loaded && !d.loading}
	}, &t.Rev)
}

func (t *TreeState) renderStatusRow(item treeItem, cb TreeCallbacks) {
	p := cb.Palette
	status := t.follow(item.path)
	ui.Show(func() bool { return status.Get().err != "" && cb.OnLoadDir != nil }, func() {
		tint := s.Background(p.DangerSoft)
		ui.ButtonBase().Style(s.Height(26), s.MinWidth(0), s.Width(s.Fill), s.Padding(0, 6, 0, 6), s.Radius(theme.RadiusXS), s.Cursor(s.CursorPointer), s.Hover(tint), s.Focused(tint)).
			Label("Retry " + path.Base(item.path)).Tooltip(func() string { return status.Get().err }).
			OnClick(func() { cb.OnLoadDir(t.CurrentWorktreeID(), item.path, true) }).
			Children(func() {
				ui.Row().Style(s.Gap(5), s.Align(s.Center)).Children(func() {
					ui.Icon(icons.Refresh).Style(s.Width(11), s.Height(11), s.TextColor(p.Danger), s.NoShrink(true))
					ui.Text("Could not load · Retry").Style(s.FontSize(theme.FontXS+0.5), s.TextColor(p.Danger), s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0))
				})
			})
	}, func() {
		ui.Row().Style(s.Height(26), s.Padding(0, 4, 0, 4), s.Align(s.Center)).Children(func() { dirMessage(status.Get, p) })
	})
}

func (t *TreeState) renderItem(item treeItem, r ui.TreeRow, mark func() string, cb TreeCallbacks) {
	p := cb.Palette
	is := func(current func() string, kind itemKind) func() bool {
		return func() bool { return item.kind == kind && current != nil && current() == item.path }
	}
	base := path.Base(item.path)
	ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Height(26), s.Padding(0, 7, 0, 4), s.Gap(6), s.Align(s.Center),
		s.When(is(cb.ActiveFolder, folderItem), s.Background(p.FillSecondary))).
		Tooltip(item.path).
		ContextMenu(func(m *ui.Menu) { t.pathMenu(m, item, cb) }).
		OnClick(func() {
			if item.kind == folderItem {
				r.Toggle()
			} else if cb.OnOpenFile != nil {
				cb.OnOpenFile(t.CurrentWorktreeID(), item.path)
			}
		}).
		Children(func() {
			ink, glyph := p.TextPrimary, func() *ui.SVG { return icons.FileSVG(base, false) }
			if item.kind == folderItem {
				ink, glyph = p.TextSecondary, func() *ui.SVG { return icons.FolderSVG(base, r.Expanded(), false) }
			}
			ui.Icon(glyph).Style(s.TextColor(p.TextMuted), s.Width(15), s.Height(15), s.NoShrink(true))
			ui.Text(base).Style(s.FontSize(theme.FontSM+0.5), s.TextColor(ink), s.SingleLine(true), s.Ellipsis("…"), s.MinWidth(0), s.Grow(1),
				s.When(is(cb.ActiveFile, fileItem), s.FontWeight(s.Weight(theme.WeightSemibold)), s.TextColor(p.TextPrimary)))
			ui.Show(func() bool { return mark() != "" }, func() {
				ui.Text(mark).Style(s.FontSize(theme.FontXS), s.FontWeight(s.Weight(theme.WeightSemibold)), s.FontFeatures("tnum"), s.TextColor(func() s.Color { return p.GitDecoration(mark()) }), s.NoShrink(true))
			})
		})
}

func rootName(root string) string {
	trimmed := strings.TrimRight(root, `/\`)
	if trimmed == "" {
		return root
	}
	return trimmed[strings.LastIndexAny(trimmed, `/\`)+1:]
}

func dirMessage(status func() dirStatus, p theme.Palette) {
	ui.DynamicOn(status, func(st dirStatus) {
		switch {
		case st.err != "":
			ui.Text(st.err).Style(s.FontSize(theme.FontXS+0.5), s.TextColor(p.Danger))
		case st.empty:
			ui.Text("Empty folder").Style(s.FontSize(theme.FontXS+0.5), s.TextColor(p.TextMuted))
		default:
			ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
				uikit.Spinner(11, p.TextMuted)
				ui.Text("Loading…").Style(s.FontSize(theme.FontXS+0.5), s.TextColor(p.TextMuted))
			})
		}
	})
}
