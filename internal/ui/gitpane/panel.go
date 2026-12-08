package gitpane

import (
	"fmt"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// PanelState holds Source Control right-panel state for the active worktree.
type PanelState struct {
	CommitMsg  *ui.TextBuffer
	ListState  ui.ListState
	NewBranch  string
	BranchOpen bool
}

func NewPanelState() *PanelState {
	return &PanelState{
		CommitMsg: ui.NewTextBuffer(""),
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

func RenderPanel(c *ui.Context, s *PanelState, data PanelData, cb PanelCallbacks) {
	p := cb.Palette
	wtID, status := data.WorktreeID, data.Status
	if wtID == "" {
		uikit.EmptyState(c, icons.Diff, "No worktree selected", "Select a worktree to see its Git changes.", "", p, nil)
		return
	}
	if s.CommitMsg == nil {
		s.CommitMsg = ui.NewTextBuffer("")
	}

	ui.Column(c).Fill().Background(p.BgPanel).Children(func() {
		branch := "Branch"
		ahead, behind := 0, 0
		if status != nil {
			branch = "HEAD"
			if status.Branch != "" {
				branch = status.Branch
			}
			ahead = status.AheadCount()
			behind = status.BehindCount()
		}

		uikit.Toolbar(c, p, func() {
			brBtn := ui.ButtonBase(c).Height(24).PaddingX(8).Radius(theme.RadiusSM).
				Background(p.FillTertiary).Border(1, p.BorderSubtle).
				Label("Switch branch " + branch).Disabled(status == nil).Cursor(ui.CursorPointer).
				Transition(theme.ButtonTransition)
			if brBtn.Hovered() || brBtn.Focused() {
				brBtn.Background(p.FillSecondary).Border(1, p.Border)
			}
			brBtn.Children(func() {
				ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
					ui.Icon(c, icons.Branch).Size(12, 12).TextColor(p.TextSecondary).Shrink(0)
					ui.Text(c, branch).FontSize(theme.FontXS + 0.5).FontWeight(theme.WeightSemibold).
						TextColor(p.TextPrimary).SingleLine().MaxWidth(112).Ellipsis("…")
					ui.Icon(c, icons.ChevronDown).Size(10, 10).TextColor(p.TextMuted).Shrink(0)
				})
			})
			if brBtn.Clicked() {
				s.BranchOpen = true
			}
			if ahead > 0 {
				uikit.Tag(c, fmt.Sprintf("+%d", ahead), p, uikit.TagProps{Tone: uikit.ToneSuccess, Tabular: true})
			}
			if behind > 0 {
				uikit.Tag(c, fmt.Sprintf("-%d", behind), p, uikit.TagProps{Tone: uikit.ToneWarning, Tabular: true})
			}
			ui.Box(c).FillWidth()
			if uikit.Button(c, "Pull", p, uikit.ButtonProps{
				Variant:  uikit.BtnGhost,
				Size:     theme.SizeSM,
				Icon:     icons.Download,
				Disabled: status == nil,
			}).Clicked() && cb.OnPull != nil {
				cb.OnPull(wtID)
			}
			if uikit.Button(c, "Push", p, uikit.ButtonProps{
				Variant:  uikit.BtnGhost,
				Size:     theme.SizeSM,
				Icon:     icons.Upload,
				Disabled: status == nil,
			}).Clicked() && cb.OnPush != nil {
				cb.OnPush(wtID)
			}
		})

		switch {
		case data.StatusError != "":
			var retry func()
			if cb.OnRefresh != nil {
				retry = func() { cb.OnRefresh(wtID) }
			}
			uikit.EmptyState(c, icons.CircleX, "Could not load Git status", data.StatusError, "Retry", p, retry)
		case status == nil:
			uikit.EmptyState(c, icons.LoaderCircle, "Loading Git status…", "", "", p, nil)
		case len(status.Entries) == 0:
			uikit.EmptyState(c, icons.Check, "Working tree clean", "Modified and untracked files will appear here.", "", p, nil)
		default:
			s.ListState.Key = func(i int) any {
				e := status.Entries[i]
				return [3]string{wtID, e.Area, e.Path}
			}
			ui.List(c, &s.ListState, len(status.Entries), func(i int) {
				renderFileRow(c, wtID, status.Entries[i], cb)
			}).Fill()
		}

		theme.HDivider(c, p.BorderSubtle)
		ui.Column(c).FillWidth().Padding(8, 10, 10, 10).Shrink(0).Background(p.BgPanel).Children(func() {
			// Outer card RadiusLG (12) − inner Padding (6..8) = inner button RadiusSM (6).
			card := ui.Column(c).FillWidth().Padding(8, 8, 6, 8).Gap(6).Radius(theme.RadiusLG).
				Background(p.BgSurface).Border(1, p.Border).Transition(theme.FieldTransition)
			var msgFocused bool
			card.Children(func() {
				ta := uikit.TextAreaBuffer(c, s.CommitMsg, p, uikit.TextAreaProps{
					Variant:     uikit.FieldBorderless,
					Placeholder: "Commit message…",
					Label:       "Commit message",
					Height:      52,
				})
				msgFocused = ta.Focused()
				hasMsg := strings.TrimSpace(s.CommitMsg.String()) != ""
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					if uikit.Button(c, "AI Msg", p, uikit.ButtonProps{
						Variant:  uikit.BtnGhost,
						Size:     theme.SizeSM,
						Icon:     icons.Sparkles,
						Disabled: status == nil,
					}).Clicked() && cb.OnGenerateCommit != nil {
						cb.OnGenerateCommit(wtID)
					}
					ui.Box(c).FillWidth()
					if uikit.Button(c, "Commit", p, uikit.ButtonProps{
						Variant:  uikit.BtnPrimary,
						Size:     theme.SizeSM,
						Icon:     icons.GitCommit,
						Disabled: !hasMsg || status == nil,
					}).Clicked() && hasMsg && cb.OnCommit != nil {
						msg := strings.TrimSpace(s.CommitMsg.String())
						cb.OnCommit(wtID, msg)
						s.CommitMsg.Set("")
					}
				})
			})
			if msgFocused {
				card.Border(1, p.BorderFocus).Shadow(0, 0, 0, 2, p.AccentSoft)
			}
		})
	})

	if s.BranchOpen && status != nil {
		uikit.Modal(c, &s.BranchOpen, p, uikit.ModalProps{
			Title:    fmt.Sprintf("Branches (%d)", len(data.Branches)),
			Width:    400,
			NoFooter: true,
		}, func() {
			if len(data.Branches) == 0 {
				ui.Text(c, "No local branches found.").FontSize(theme.FontSM).TextColor(p.TextMuted)
			} else {
				ui.Column(c).FillWidth().Gap(2).Children(func() {
					for _, b := range data.Branches {
						br := b
						active := br == status.Branch
						bRow := ui.ButtonBase(c.Key("branch-" + br)).FillWidth().Height(30).PaddingX(10).Radius(theme.RadiusSM).
							Label(br).Selected(active).Cursor(ui.CursorPointer).Transition(theme.MenuItemTransition)
						if active {
							bRow.Background(p.FillSecondary)
						} else if bRow.Hovered() || bRow.Focused() {
							bRow.Background(p.FillTertiary)
						}
						bRow.Children(func() {
							ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
								ui.Icon(c, icons.Branch).Size(13, 13).TextColor(p.TextSecondary).Shrink(0)
								ui.Text(c, br).FontSize(theme.FontBase).FontWeight(theme.WeightMedium).
									TextColor(p.TextPrimary).SingleLine().Grow(1).MinWidth(0).Ellipsis("…")
								if active {
									ui.Icon(c, icons.Check).Size(13, 13).TextColor(p.Accent).Shrink(0)
								}
							})
						})
						if bRow.Clicked() {
							if cb.OnSwitchBranch != nil {
								cb.OnSwitchBranch(wtID, br)
							}
							s.BranchOpen = false
						}
					}
				})
			}
			theme.HDivider(c, p.BorderSubtle)
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				inp := uikit.Input(c, &s.NewBranch, p, uikit.InputProps{
					Size:        theme.SizeSM,
					Prefix:      icons.Branch,
					Placeholder: "new-branch-name",
					Label:       "New branch name",
					Grow:        true,
				})
				nb := strings.TrimSpace(s.NewBranch)
				if (uikit.Button(c, "Create", p, uikit.ButtonProps{
					Variant:  uikit.BtnPrimary,
					Size:     theme.SizeSM,
					Disabled: nb == "",
				}).Clicked() || inp.Submitted()) && nb != "" {
					if cb.OnCreateBranch != nil {
						cb.OnCreateBranch(wtID, nb)
					}
					s.NewBranch = ""
					s.BranchOpen = false
				}
			})
		})
	}
}

func renderFileRow(c *ui.Context, wtID string, e orcarpc.GitStatusEntry, cb PanelCallbacks) {
	p := cb.Palette
	staged := e.Area == "staged"
	mark := e.ShortMark()
	badge, label := mark, "Open diff for "+e.Path
	if staged {
		badge, label = "S·"+mark, "Open staged diff for "+e.Path
	}
	ui.Row(c).FillWidth().PaddingX(5).PaddingY(1).Children(func() {
		row := ui.Row(c).FillWidth().Height(theme.ControlMD).PaddingRight(5).Radius(theme.RadiusSM).
			AlignItems(ui.Center).Transition(theme.MenuItemTransition)
		revealed := row.Hovered() || row.FocusWithin()
		if revealed {
			row.Background(p.FillTertiary)
		}
		row.Children(func() {
			open := ui.ButtonBase(c.Key("open")).Grow(1).MinWidth(0).Height(theme.ControlMD).
				PaddingLeft(7).PaddingRight(3).Radius(theme.RadiusSM).FocusRing(true).FocusRingOffset(-2).
				Label(label).Tooltip(e.Path).Cursor(ui.CursorPointer)
			open.Children(func() {
				ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Image(c, icons.FileSVG(e.Path, p.IsDark)).Size(14, 14).Shrink(0)
					ui.Text(c, e.Path).FontSize(theme.FontSM + 0.5).TextColor(p.TextPrimary).
						SingleLine().Grow(1).MinWidth(0).TruncateMiddle()
				})
			})
			if open.Clicked() && cb.OnOpenDiff != nil {
				cb.OnOpenDiff(wtID, e.Path, staged)
			}
			if staged {
				gitFileAction(c, wtID, e.Path, "Unstage", icons.Minus, false, revealed, p, cb.OnUnstage)
				ui.Box(c).Size(theme.ControlXS, theme.ControlMD).Shrink(0)
			} else {
				gitFileAction(c, wtID, e.Path, "Stage", icons.Plus, false, revealed, p, cb.OnStage)
				gitFileAction(c, wtID, e.Path, "Discard", icons.RotateCcw, true, revealed, p, cb.OnDiscard)
			}
			ui.Row(c).Width(38).PaddingLeft(2).Justify(ui.End).AlignItems(ui.Center).Shrink(0).Children(func() {
				uikit.Tag(c, badge, p, uikit.TagProps{Tone: gitStatusTone(mark), Tabular: true})
			})
		})
	})
}

func gitFileAction(c *ui.Context, wtID, path, action string, icon *ui.SVG, danger, revealed bool, p theme.Palette, onClick func(string, string)) {
	button := ui.ButtonBase(c.Key(action)).Size(theme.ControlXS, theme.ControlMD).
		AlignItems(ui.Center).Justify(ui.Center).
		Label(action + " " + path).Tooltip(action + " " + path).
		FocusRing(true).FocusRingOffset(-2).Cursor(ui.CursorPointer)
	if !revealed {
		button.Opacity(0)
	}
	active := button.Hovered() || button.Focused()
	pressed := button.Pressed()
	var pillBg ui.Color
	ink := p.TextMuted
	switch {
	case danger && (active || pressed):
		pillBg = p.DangerSoft
		ink = p.Danger
	case pressed:
		pillBg = p.Fill
		ink = p.TextPrimary
	case active:
		pillBg = p.FillSecondary
		ink = p.TextPrimary
	}
	button.Children(func() {
		pill := ui.Row(c).Size(22, 22).Radius(theme.RadiusXS).
			AlignItems(ui.Center).Justify(ui.Center).Transition(theme.ButtonTransition)
		if pillBg.A > 0 {
			pill.Background(pillBg)
		}
		pill.Children(func() {
			ui.Icon(c, icon).Size(12.5, 12.5).TextColor(ink)
		})
	})
	if button.Clicked() && onClick != nil {
		onClick(wtID, path)
	}
}

func gitStatusTone(mark string) uikit.Tone {
	switch mark {
	case "A", "?":
		return uikit.ToneSuccess
	case "D", "U":
		return uikit.ToneDanger
	default:
		return uikit.ToneWarning
	}
}
