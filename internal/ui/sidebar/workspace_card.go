package sidebar

import (
	"path/filepath"
	"strconv"
	"strings"

	"github.com/dacsang97/gorca/internal/state"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var workspaceStatuses = []optionChoice{{"No status", ""}, {"Todo", "todo"}, {"In progress", "in-progress"}, {"In review", "in-review"}, {"Done", "completed"}}

func workspaceStatusLabel(id string) string {
	for _, item := range workspaceStatuses {
		if item.value == id {
			return item.label
		}
	}
	return id
}

// WorkspaceTitle is the name a workspace goes by in the sidebar.
func WorkspaceTitle(project state.Project, wt state.Worktree) string {
	title := strings.TrimSpace(wt.Name)
	mainWorktreeName := title == project.Name || title == filepath.Base(wt.Path)
	if wt.Branch != "" && (title == "" || wt.IsMain && mainWorktreeName) {
		return wt.Branch
	}
	if title != "" {
		return title
	}
	if wt.Path != "" {
		return filepath.Base(wt.Path)
	}
	return wt.ID
}

func (s *State) workspaceFilterActive() bool {
	return strings.TrimSpace(s.FilterQuery) != "" || s.FilterRunning || s.FilterAttention
}

type cardGlyph uint8

const (
	glyphBranch cardGlyph = iota
	glyphDetached
	glyphFolder
)

func (g cardGlyph) icon() *ui.SVG {
	switch g {
	case glyphDetached:
		return icons.GitCommit
	case glyphFolder:
		return icons.Folder
	}
	return icons.Branch
}

// cardView is what a Space row shows.
type cardView struct {
	title, meta, path string
	glyph             cardGlyph
	inset             float32
	children          int
	attention         attention
	open              bool
	active            bool
	asleep            bool
	pinned            bool
}

func childrenKey(r projectRow) string { return r.machine.key() + "/children:" + r.worktree.ID }

func (l *projectList) cardView(key string) cardView {
	r, ok := l.model.Get().rows[key]
	if !ok {
		return cardView{}
	}
	st, wt := l.s, r.worktree
	c := cardView{
		title: WorkspaceTitle(r.project, wt), path: wt.Path, children: r.children, attention: worktreeAttention(wt),
		open:   !st.collapsedProjects[childrenKey(r)] || st.workspaceFilterActive(),
		active: workspaceVisible(l.cb) && wt.Active, asleep: wt.Sleeping && !wt.Active, pinned: wt.IsPinned,
		inset: float32(10 + 14*min(6, r.projectDepth) + 18*min(6, r.depth)),
	}
	if st.WorkspaceGroup == "" && !r.pinned {
		c.inset += 10
	}
	var meta []string
	if (r.pinned || st.WorkspaceGroup != "") && r.project.Name != "" {
		meta = append(meta, r.project.Name)
	}
	switch {
	case wt.Detached:
		c.glyph = glyphDetached
		meta = append(meta, "Detached HEAD")
	case wt.Branch == "":
		c.glyph = glyphFolder
		if wt.Path != "" {
			meta = append(meta, filepath.Base(wt.Path))
		}
	case wt.Branch != c.title:
		meta = append(meta, wt.Branch)
	case wt.IsMain:
		meta = append(meta, "Main worktree")
	}
	if wt.CreatedByAutomation {
		meta = append(meta, "Automation")
	}
	if wt.CreatedByCLI {
		meta = append(meta, "CLI")
	}
	if wt.Comment != "" {
		meta = append(meta, wt.Comment)
	}
	if wt.WorkspaceStatus != "" && st.WorkspaceGroup != "Status" {
		meta = append(meta, workspaceStatusLabel(wt.WorkspaceStatus))
	}
	if wt.PRState != "" && st.WorkspaceGroup != "PR" {
		meta = append(meta, wt.PRState)
	}
	c.meta = strings.Join(meta, " · ")
	return c
}

// cardLead is what a card shows before its title: its fold button, what its
// agents need, or its kind.
type cardLead struct {
	folds bool
	mark  attention
}

func (l *projectList) workspaceCard(key string) {
	l.withWorkspaceRows(key, l.workspaceHeading)
}

func (l *projectList) workspaceHeaderCard(key string) {
	l.withWorkspaceRows(key, l.headerRow)
}

func (l *projectList) withWorkspaceRows(key string, heading func(string)) {
	if l.cb.ThreadTabs == nil && l.threads == nil {
		heading(key)
		return
	}
	ui.Column().Style(fillWidth).Children(func() {
		heading(key)
		// A project's stable header key may begin or cease to represent
		// a single workspace as spaces are added or removed.
		ui.DynamicOn(track(l.view, func() string {
			if l.s.LegacySidebar || l.s.ThreadsView {
				return ""
			}
			return l.model.Get().rows[key].worktree.ID
		}), func(workspaceID string) {
			if workspaceID == "" {
				return
			}
			r, ok := l.row(key)
			if !ok {
				return
			}
			if l.threads != nil {
				l.workspaceThreads(key, r.machine.ID, workspaceID)
			}
			l.inlineThreadTabs(r.machine.ID, workspaceID)
		})
	})
}

func (l *projectList) workspaceHeading(key string) {
	st, p, cb := l.s, l.p, l.cb
	now := ui.NewMemo(func() cardView { return l.cardView(key) })
	title := func() string { return now.Get().title }
	active := func() bool { return now.Get().active }
	hasMeta := func() bool { return now.Get().meta != "" }
	parent := func() bool { return now.Get().children > 0 }
	menuOpen := ui.NewSignal(false)
	ui.Row().Style(fillWidth, style.PaddingX(4), style.PaddingY(1)).Children(func() {
		btn := ui.ButtonBase()
		hovered := hot(btn)
		btn.Label(title).Selected(active).Tooltip(func() string {
			if c := now.Get(); c.path != "" {
				return c.title + " · " + c.path
			}
			return ""
		}).Style(fillWidth, style.Height(30), style.When(hasMeta, style.Height(46)), style.PaddingLeft(func() float32 { return now.Get().inset }), style.PaddingRight(7),
			style.Radius(8), pointer, hoverFill(p.BgHover), style.When(func() bool { return l.cursor.Is(key) }, fill(p.BgHover)), chosen(active, p))
		btn.OnClick(func() {
			if r, ok := l.row(key); ok {
				selectProjectRow(cb, r)
			}
		})
		btn.Children(func() {
			ui.Row().Style(fillWidth, style.Gap(6), style.Align(style.Center)).Children(func() {
				ui.DynamicOn(func() cardLead {
					c := now.Get()
					if c.children > 0 {
						return cardLead{folds: true}
					}
					return cardLead{mark: c.attention}
				}, func(lead cardLead) {
					switch {
					case lead.folds:
						uikit.ActionIcon(nil, p, uikit.ActionIconProps{
							BoxSize: 16, GlyphSize: 12, Glyph: chevronGlyph(func() bool { return now.Get().open }),
							TitleFunc: func() string { return "Toggle child workspaces of " + title() },
						}).OnClick(func() {
							if r, ok := l.row(key); ok {
								st.toggleProjectSection(childrenKey(r))
							}
						})
					case lead.mark != attentionNone:
						attentionMark(lead.mark, p)
					default:
						ui.Icon(func() *ui.SVG { return now.Get().glyph.icon() }).Style(size(14, 14), style.NoShrink(true),
							style.TextColor(p.TextMuted), style.When(active, style.TextColor(p.Accent)))
					}
				})
				ui.Column().Style(grow, style.Gap(2)).Children(func() {
					ui.Text(title).Style(style.FontSize(13), weight(theme.WeightMedium), fillWidth, oneLine, style.TextColor(p.TextPrimary),
						style.When(func() bool { return now.Get().asleep }, style.TextColor(p.TextMuted)))
					ui.Show(hasMeta, func() {
						ui.Text(func() string { return now.Get().meta }).Style(style.FontSize(11), style.TextColor(p.TextMuted), fillWidth, oneLine)
					})
				})
				ui.Show(parent, func() {
					ui.Text(func() string { return strconv.Itoa(now.Get().children) }).Style(style.FontSize(11), style.TextColor(p.TextMuted))
					ui.DynamicOn(func() attention { return now.Get().attention }, func(a attention) { attentionMark(a, p) })
				})
				ui.Show(func() bool { return now.Get().pinned }, func() { pinMark(p) })
				ui.Show(func() bool { return now.Get().asleep }, func() {
					ui.Icon(icons.Clock).Style(size(12, 12), style.TextColor(p.TextMuted))
				})
				if cb.OnWorkspaceAction != nil {
					ui.Show(func() bool { return menuOpen.Get() || hovered() }, func() { l.workspaceActions(menuOpen, title, key) })
				}
			})
		})
		l.spaceContextMenu(btn, func() (menuSpace, bool) {
			r, ok := l.row(key)
			if !ok {
				return menuSpace{}, false
			}
			return menuSpace{r.machine.ID, r.machine.Status, r.project, r.worktree, WorkspaceTitle(r.project, r.worktree)}, true
		})
	})
}

// workspaceActions opens a terminal or an agent in a Space.
func (l *projectList) workspaceActions(open *ui.Signal[bool], title func() string, key string) {
	p := l.p
	menu := rowMenuTrigger(open, func() string { return "Workspace actions for " + title() }, func() string { return "New terminal or agent" }, icons.Plus, 13, p)
	menu.Popup(func(panel ui.Element) {
		uikit.StyleMenuPopup(panel, 184, p)
		for _, item := range []struct {
			icon          *ui.SVG
			label, action string
		}{{icons.Terminal, "New terminal", "terminal"}, {icons.Sparkles, "New agent", "agent"}} {
			uikit.MenuRow(menu, item.icon, item.label, "", false, nil, p).OnClick(func() {
				if r, ok := l.row(key); ok {
					l.cb.OnWorkspaceAction(r.machine.ID, r.worktree, item.action)
				}
			})
		}
	})
}
