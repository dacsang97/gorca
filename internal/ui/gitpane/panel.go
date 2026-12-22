package gitpane

import (
	"fmt"
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// PanelState holds Source Control right-panel state for the active worktree.
type PanelState struct {
	CommitMsg  *ui.TextBuffer
	NewBranch  *ui.Signal[string]
	BranchOpen *ui.Signal[bool]
}

func NewPanelState() *PanelState {
	return &PanelState{
		CommitMsg:  ui.NewTextBuffer(""),
		NewBranch:  ui.NewSignal(""),
		BranchOpen: ui.NewSignal(false),
	}
}

// PanelData is the latest status snapshot for the selected worktree.
type PanelData struct {
	WorktreeID  string
	Status      *orcarpc.GitStatusResult
	StatusError string
	Branches    []string
}

type PanelCallbacks struct {
	Palette          theme.Palette
	OnRefresh        func(worktreeID string)
	OnOpenDiff       func(worktreeID, relPath string, staged bool)
	OnStage          func(worktreeID, relPath string)
	OnUnstage        func(worktreeID, relPath string)
	OnDiscard        func(worktreeID, relPath string)
	OnCommit         func(worktreeID, msg string)
	OnGenerateCommit func(worktreeID string)
	OnPush           func(worktreeID string)
	OnPull           func(worktreeID string)
	OnSwitchBranch   func(worktreeID, branch string)
	OnCreateBranch   func(worktreeID, branch string)
}

// panelHead is what the panel shows around the list of files.
type panelHead struct {
	worktreeID, err, branch string
	loaded, clean           bool
	ahead, behind           int
}

func headOf(d PanelData) panelHead {
	h := panelHead{worktreeID: d.WorktreeID, err: d.StatusError, branch: "Branch"}
	if st := d.Status; st != nil {
		h.loaded, h.clean = true, len(st.Entries) == 0
		h.branch = "HEAD"
		if st.Branch != "" {
			h.branch = st.Branch
		}
		h.ahead, h.behind = st.AheadCount(), st.BehindCount()
	}
	return h
}

// RenderPanel follows data, which tracks the model it reads.
func RenderPanel(st *PanelState, data func() PanelData, cb PanelCallbacks) {
	p := cb.Palette
	head := rx.Derive(func() panelHead { return headOf(data()) })
	// The actions are for the worktree on screen as they are clicked.
	wtID := func() string { return head.Peek().worktreeID }
	run := func(fn func(string)) func() {
		return func() {
			if fn != nil {
				fn(wtID())
			}
		}
	}
	unloaded := func() bool { return !head.Get().loaded }

	ui.Show(func() bool { return head.Get().worktreeID == "" }, func() {
		uikit.EmptyState(icons.Diff, "No worktree selected", "Select a worktree to see its Git changes.", "", p, nil)
	}, func() {
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(p.BgPanel)).Children(func() {
			uikit.Toolbar(p, func() {
				branch := func() string { return head.Get().branch }
				active := style.Of(style.Background(p.FillSecondary), style.BorderColor(p.Border))
				ui.ButtonBase().Style(style.Height(24), style.Padding(0, 8, 0, 8), style.Radius(theme.RadiusSM), style.Background(p.FillTertiary), style.BorderWidth(1), style.BorderColor(p.BorderSubtle), style.Cursor(style.CursorPointer),
					theme.ButtonTransition, style.Hover(active), style.Focused(active)).
					Label(func() string { return "Switch branch " + branch() }).Disabled(unloaded).
					OnClick(func() { st.BranchOpen.Set(true) }).
					Children(func() {
						ui.Row().Style(style.Gap(5), style.Align(style.Center)).Children(func() {
							ui.Icon(icons.Branch).Style(style.Width(12), style.Height(12), style.TextColor(p.TextSecondary), style.NoShrink(true))
							ui.Text(branch).Style(style.FontSize(theme.FontXS+0.5), style.FontWeight(style.Weight(theme.WeightSemibold)), style.TextColor(p.TextPrimary), style.SingleLine(true), style.MaxWidth(112), style.Ellipsis("…"))
							ui.Icon(icons.ChevronDown).Style(style.Width(10), style.Height(10), style.TextColor(p.TextMuted), style.NoShrink(true))
						})
					})
				count := func(format string, tone uikit.Tone, n func() int) {
					ui.Show(func() bool { return n() > 0 }, func() {
						uikit.Tag(func() string { return fmt.Sprintf(format, n()) }, p, uikit.TagProps{Tone: tone, Tabular: true})
					})
				}
				count("+%d", uikit.ToneSuccess, func() int { return head.Get().ahead })
				count("-%d", uikit.ToneWarning, func() int { return head.Get().behind })
				ui.Box().Style(style.Width(style.Fill))
				uikit.Button("Pull", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM, Icon: icons.Download, Disabled: unloaded}).OnClick(run(cb.OnPull))
				uikit.Button("Push", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM, Icon: icons.Upload, Disabled: unloaded}).OnClick(run(cb.OnPush))
			})

			type body struct {
				err           string
				loaded, clean bool
			}
			ui.DynamicOn(func() body { h := head.Get(); return body{h.err, h.loaded, h.clean} }, func(b body) {
				switch {
				case b.err != "":
					var retry func()
					if cb.OnRefresh != nil {
						retry = run(cb.OnRefresh)
					}
					uikit.EmptyState(icons.CircleX, "Could not load Git status", b.err, "Retry", p, retry)
				case !b.loaded:
					uikit.EmptyState(icons.LoaderCircle, "Loading Git status…", "", "", p, nil)
				case b.clean:
					uikit.EmptyState(icons.Check, "Working tree clean", "Modified and untracked files will appear here.", "", p, nil)
				default:
					renderFiles(data, cb)
				}
			})

			theme.HDivider(p.BorderSubtle)
			renderCommit(st, cb, unloaded, wtID)
		})
		renderBranches(st, data, cb, wtID)
	})
}

type fileRow struct {
	worktreeID string
	entry      orcarpc.GitStatusEntry
}

func renderFiles(data func() PanelData, cb PanelCallbacks) {
	rows := rx.DeriveDeep(func() []fileRow {
		d := data()
		if d.Status == nil {
			return nil
		}
		out := make([]fileRow, len(d.Status.Entries))
		for i, e := range d.Status.Entries {
			out[i] = fileRow{d.WorktreeID, e}
		}
		return out
	})
	ui.List(rows, func(r fileRow) [3]string { return [3]string{r.worktreeID, r.entry.Area, r.entry.Path} }, func(r fileRow, _ ui.ListRow) {
		renderFileRow(r.worktreeID, r.entry, cb)
	}).Style(style.Width(style.Fill), style.Height(style.Fill))
}

func renderCommit(st *PanelState, cb PanelCallbacks, unloaded func() bool, wtID func() string) {
	p := cb.Palette
	message := func() string { return strings.TrimSpace(st.CommitMsg.String()) }
	noMessage := rx.Derive(func() bool { return message() == "" })
	ui.Column().Style(style.Width(style.Fill), style.Padding(8, 10, 10, 10), style.NoShrink(true), style.Background(p.BgPanel)).Children(func() {
		// Outer card RadiusLG (12) − inner Padding (6..8) = inner button RadiusSM (6).
		card := ui.Column().Style(style.Width(style.Fill), style.Padding(8, 8, 6, 8), style.Gap(6), style.Radius(theme.RadiusLG), style.Background(p.BgSurface), style.BorderWidth(1), style.BorderColor(p.Border), theme.FieldTransition)
		card.Children(func() {
			text := uikit.TextAreaBuffer(st.CommitMsg, p, uikit.TextAreaProps{
				Variant:     uikit.FieldBorderless,
				Placeholder: "Commit message…",
				Label:       "Commit message",
				Height:      52,
			})
			card.Style(style.When(text.Focused, style.BorderColor(p.BorderFocus), style.Shadow(style.BoxShadow{Spread: 2, Color: p.AccentSoft})))
			ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
				uikit.Button("AI Msg", p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM, Icon: icons.Sparkles, Disabled: unloaded}).OnClick(func() {
					if cb.OnGenerateCommit != nil {
						cb.OnGenerateCommit(wtID())
					}
				})
				ui.Box().Style(style.Width(style.Fill))
				uikit.Button("Commit", p, uikit.ButtonProps{
					Variant:  uikit.BtnPrimary,
					Size:     theme.SizeSM,
					Icon:     icons.GitCommit,
					Disabled: func() bool { return noMessage.Get() || unloaded() },
				}).OnClick(func() {
					if msg := message(); msg != "" && cb.OnCommit != nil {
						cb.OnCommit(wtID(), msg)
						st.CommitMsg.Set("")
					}
				})
			})
		})
	})
}

func renderBranches(st *PanelState, data func() PanelData, cb PanelCallbacks, wtID func() string) {
	p := cb.Palette
	branches := rx.DeriveDeep(func() []string { return slices.Clone(data().Branches) })
	current := rx.Derive(func() string {
		if status := data().Status; status != nil {
			return status.Branch
		}
		return ""
	})
	create := func() {
		name := strings.TrimSpace(st.NewBranch.Peek())
		if name == "" {
			return
		}
		if cb.OnCreateBranch != nil {
			cb.OnCreateBranch(wtID(), name)
		}
		st.NewBranch.Set("")
		st.BranchOpen.Set(false)
	}
	uikit.Modal(st.BranchOpen, p, uikit.ModalProps{
		TitleFunc: func() string { return fmt.Sprintf("Branches (%d)", len(branches.Get())) },
		Width:     400,
		NoFooter:  true,
	}, func() {
		ui.Show(func() bool { return len(branches.Get()) == 0 }, func() {
			ui.Text("No local branches found.").Style(style.FontSize(theme.FontSM), style.TextColor(p.TextMuted))
		}, func() {
			ui.Column().Style(style.Width(style.Fill), style.Gap(2)).Children(func() {
				ui.For(branches, func(name string) string { return name }, func(name string) {
					active := func() bool { return current.Get() == name }
					hint := style.Background(p.FillTertiary)
					ui.ButtonBase().Style(style.Width(style.Fill), style.Height(30), style.Padding(0, 10, 0, 10), style.Radius(theme.RadiusSM), style.Cursor(style.CursorPointer), theme.MenuItemTransition,
						style.Hover(hint), style.Focused(hint), style.When(active, chosenBranch(p))).
						Label(name).Selected(active).
						OnClick(func() {
							if cb.OnSwitchBranch != nil {
								cb.OnSwitchBranch(wtID(), name)
							}
							st.BranchOpen.Set(false)
						}).
						Children(func() {
							ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center)).Children(func() {
								ui.Icon(icons.Branch).Style(style.Width(13), style.Height(13), style.TextColor(p.TextSecondary), style.NoShrink(true))
								ui.Text(name).Style(style.FontSize(theme.FontBase), style.FontWeight(style.Weight(theme.WeightMedium)), style.TextColor(p.TextPrimary), style.SingleLine(true), style.Grow(1), style.MinWidth(0), style.Ellipsis("…"))
								ui.Show(active, func() {
									ui.Icon(icons.Check).Style(style.Width(13), style.Height(13), style.TextColor(p.Accent), style.NoShrink(true))
								})
							})
						})
				})
			})
		})
		theme.HDivider(p.BorderSubtle)
		ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center)).Children(func() {
			uikit.Input(st.NewBranch, p, uikit.InputProps{
				Size:        theme.SizeSM,
				Prefix:      icons.Branch,
				Placeholder: "new-branch-name",
				Label:       "New branch name",
				Grow:        true,
			}).OnSubmit(create)
			uikit.Button("Create", p, uikit.ButtonProps{
				Variant:  uikit.BtnPrimary,
				Size:     theme.SizeSM,
				Disabled: func() bool { return strings.TrimSpace(st.NewBranch.Get()) == "" },
			}).OnClick(create)
		})
	})
}

// chosenBranch keeps the branch checked out tinted alike under the pointer.
func chosenBranch(p theme.Palette) style.Attr {
	tint := style.Background(p.FillSecondary)
	return style.Of(tint, style.Hover(tint), style.Focused(tint))
}

func renderFileRow(wtID string, e orcarpc.GitStatusEntry, cb PanelCallbacks) {
	p := cb.Palette
	staged := e.Area == "staged"
	mark := e.ShortMark()
	badge, label := mark, "Open diff for "+e.Path
	if staged {
		badge, label = "S·"+mark, "Open staged diff for "+e.Path
	}
	tint := style.Background(p.FillTertiary)
	ui.Row().Style(style.Width(style.Fill), style.Padding(1, 5, 1, 5)).Children(func() {
		// The row's actions show while it is hovered or holds the focus.
		ui.Row().Group().Style(style.Width(style.Fill), style.Height(theme.ControlMD), style.Padding(0, 5, 0, 0), style.Radius(theme.RadiusSM), style.Align(style.Center), theme.MenuItemTransition,
			style.Hover(tint), style.FocusWithin(tint)).Children(func() {
			ui.ButtonBase().Style(style.Grow(1), style.MinWidth(0), style.Height(theme.ControlMD), style.Padding(0, 3, 0, 7), style.Radius(theme.RadiusSM), style.Cursor(style.CursorPointer)).FocusRing(true).FocusRingOffset(-2).
				Label(label).Tooltip(e.Path).
				OnClick(func() {
					if cb.OnOpenDiff != nil {
						cb.OnOpenDiff(wtID, e.Path, staged)
					}
				}).
				Children(func() {
					ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
						ui.Icon(icons.FileSVG(e.Path, false)).Style(style.TextColor(p.TextMuted), style.Width(14), style.Height(14), style.NoShrink(true))
						ui.Text(e.Path).Style(style.FontSize(theme.FontSM+0.5), style.TextColor(p.TextPrimary), style.SingleLine(true), style.Grow(1), style.MinWidth(0)).TruncateMiddle()
					})
				})
			if staged {
				gitFileAction(wtID, e.Path, "Unstage", icons.Minus, false, p, cb.OnUnstage)
				ui.Box().Style(style.Width(theme.ControlXS), style.Height(theme.ControlMD), style.NoShrink(true))
			} else {
				gitFileAction(wtID, e.Path, "Stage", icons.Plus, false, p, cb.OnStage)
				gitFileAction(wtID, e.Path, "Discard", icons.RotateCcw, true, p, cb.OnDiscard)
			}
			ui.Row().Style(style.Width(38), style.Padding(0, 0, 0, 2), style.Justify(style.End), style.Align(style.Center), style.NoShrink(true)).Children(func() {
				ui.Text(badge).Style(style.FontSize(theme.FontXS), style.FontWeight(style.Weight(theme.WeightSemibold)), style.FontFeatures("tnum"), style.TextColor(p.GitDecoration(mark)), style.SingleLine(true))
			})
		})
	})
}

func gitFileAction(wtID, path, action string, icon *ui.SVG, danger bool, p theme.Palette, onClick func(string, string)) {
	hover, press, ink := p.FillSecondary, p.Fill, p.TextPrimary
	if danger {
		hover, press, ink = p.DangerSoft, p.DangerSoft, p.Danger
	}
	shown := style.Opacity(1)
	// The button is the group of its pill and glyph, which follow it.
	ui.ButtonBase().Group().Style(style.Width(theme.ControlXS), style.Height(theme.ControlMD), style.Align(style.Center), style.Justify(style.Center), style.Cursor(style.CursorPointer),
		style.Opacity(0), style.GroupHover(shown), style.GroupFocusWithin(shown)).
		Label(action + " " + path).Tooltip(action + " " + path).
		FocusRing(true).FocusRingOffset(-2).
		OnClick(func() {
			if onClick != nil {
				onClick(wtID, path)
			}
		}).
		Children(func() {
			ui.Row().Style(style.Width(22), style.Height(22), style.Radius(theme.RadiusXS), style.Align(style.Center), style.Justify(style.Center), theme.ButtonTransition,
				style.GroupHover(style.Background(hover)), style.GroupFocusWithin(style.Background(hover)), style.GroupPressed(style.Background(press))).Children(func() {
				inked := style.TextColor(ink)
				ui.Icon(icon).Style(style.Width(12.5), style.Height(12.5), style.TextColor(p.TextMuted), style.GroupHover(inked), style.GroupFocusWithin(inked), style.GroupPressed(inked))
			})
		})
}
