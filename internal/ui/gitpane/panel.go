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
	WorktreeID string
	HostKind   string
	Status     *orcarpc.GitStatusResult
	Branches   []string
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

type PanelCallbacks struct {
	Palette          theme.Palette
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

func RenderPanel(c *ui.Context, s *PanelState, cb PanelCallbacks) {
	p := cb.Palette
	if s.CommitMsg == nil {
		s.CommitMsg = ui.NewTextBuffer("")
	}

	ui.Column(c).Fill().Background(p.BgPanel).Children(func() {
		branch := "HEAD"
		ahead, behind := 0, 0
		if s.Status != nil {
			if s.Status.Branch != "" {
				branch = s.Status.Branch
			}
			ahead = s.Status.AheadCount()
			behind = s.Status.BehindCount()
		}

		uikit.Toolbar(c, p, func() {
			brBtn := ui.ButtonBase(c).Height(24).PaddingX(8).Radius(theme.RadiusSM).
				Background(p.FillTertiary).Border(1, p.BorderSubtle).
				Label("Switch branch " + branch).Cursor(ui.CursorPointer).Transition(theme.ButtonTransition)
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
				Variant: uikit.BtnGhost,
				Size:    theme.SizeSM,
				Icon:    icons.Download,
			}).Clicked() && cb.OnPull != nil {
				cb.OnPull(s.WorktreeID)
			}
			if uikit.Button(c, "Push", p, uikit.ButtonProps{
				Variant: uikit.BtnGhost,
				Size:    theme.SizeSM,
				Icon:    icons.Upload,
			}).Clicked() && cb.OnPush != nil {
				cb.OnPush(s.WorktreeID)
			}
		})

		var entries []orcarpc.GitStatusEntry
		if s.Status != nil {
			entries = s.Status.Entries
		}
		if len(entries) == 0 {
			ui.Box(c).Fill().Children(func() {
				uikit.EmptyState(c, icons.Check, "Working tree clean", "Modified and untracked files will appear here.", "", p, nil)
			})
		} else {
			s.ListState.Key = func(i int) any { return entries[i].Area + ":" + entries[i].Path }
			ui.List(c, &s.ListState, len(entries), func(i int) {
				e := entries[i]
				staged := e.Area == "staged"
				mark := e.ShortMark()

				rowWrap := ui.Row(c).FillWidth().PaddingX(6).PaddingY(1)
				rowWrap.Children(func() {
					row := ui.Row(c).FillWidth().Height(28).PaddingX(7).Radius(theme.RadiusSM).
						Gap(6).AlignItems(ui.Center).Transition(theme.MenuItemTransition)
					hovered := row.Hovered()
					if hovered {
						row.Background(p.FillTertiary)
					}
					openBtn := ui.ButtonBase(c.Key("open-" + e.Area + ":" + e.Path)).Grow(1).MinWidth(0).Height(26).
						Label(e.Path).Tooltip(e.Path).Cursor(ui.CursorPointer)
					openBtn.Children(func() {
						ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
							ui.Image(c, icons.FileSVG(e.Path, p.IsDark)).Size(14, 14).Shrink(0)
							ui.Text(c, e.Path).FontSize(theme.FontSM + 0.5).TextColor(p.TextPrimary).
								SingleLine().Grow(1).MinWidth(0).Ellipsis("…")
						})
					})
					if openBtn.Clicked() && cb.OnOpenDiff != nil {
						cb.OnOpenDiff(s.WorktreeID, e.Path, staged)
					}

					row.Children(func() {
						if hovered {
							if staged {
								if uikit.ActionIcon(c.Key("unstage-"+e.Path), icons.Minus, p, uikit.ActionIconProps{
									BoxSize:   20,
									GlyphSize: 11.5,
									Title:     "Unstage " + e.Path,
								}).Clicked() && cb.OnUnstage != nil {
									cb.OnUnstage(s.WorktreeID, e.Path)
								}
							} else {
								if uikit.ActionIcon(c.Key("stage-"+e.Path), icons.Plus, p, uikit.ActionIconProps{
									BoxSize:   20,
									GlyphSize: 11.5,
									Title:     "Stage " + e.Path,
								}).Clicked() && cb.OnStage != nil {
									cb.OnStage(s.WorktreeID, e.Path)
								}
								if uikit.ActionIcon(c.Key("discard-"+e.Path), icons.RotateCcw, p, uikit.ActionIconProps{
									BoxSize:   20,
									GlyphSize: 11.5,
									Title:     "Discard " + e.Path,
									Danger:    true,
								}).Clicked() && cb.OnDiscard != nil {
									cb.OnDiscard(s.WorktreeID, e.Path)
								}
							}
						}
						badge := mark
						if staged {
							badge = "S·" + mark
						}
						uikit.Tag(c, badge, p, uikit.TagProps{
							Tone:    gitStatusTone(mark),
							Tabular: true,
						})
					})
				})
			}).Fill()
		}

		theme.HDivider(c, p.BorderSubtle)
		ui.Column(c).FillWidth().Padding(8, 10, 10, 10).Shrink(0).Background(p.BgPanel).Children(func() {
			card := ui.Column(c).FillWidth().Padding(8, 10).Gap(6).Radius(theme.RadiusMD).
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
						Variant: uikit.BtnGhost,
						Size:    theme.SizeSM,
						Icon:    icons.Sparkles,
					}).Clicked() && cb.OnGenerateCommit != nil {
						cb.OnGenerateCommit(s.WorktreeID)
					}
					ui.Box(c).FillWidth()
					if uikit.Button(c, "Commit", p, uikit.ButtonProps{
						Variant:  uikit.BtnPrimary,
						Size:     theme.SizeSM,
						Icon:     icons.GitCommit,
						Disabled: !hasMsg,
					}).Clicked() && hasMsg && cb.OnCommit != nil {
						msg := strings.TrimSpace(s.CommitMsg.String())
						cb.OnCommit(s.WorktreeID, msg)
						s.CommitMsg.Set("")
					}
				})
			})
			if msgFocused {
				card.Border(1, p.BorderFocus).Shadow(0, 0, 0, 2, p.AccentSoft)
			}
		})
	})

	if s.BranchOpen {
		curBranch := ""
		if s.Status != nil {
			curBranch = s.Status.Branch
		}
		uikit.Modal(c, &s.BranchOpen, p, uikit.ModalProps{
			Title:    fmt.Sprintf("Branches (%d)", len(s.Branches)),
			Width:    400,
			NoFooter: true,
		}, func() {
			if len(s.Branches) == 0 {
				ui.Text(c, "No local branches found.").FontSize(theme.FontSM).TextColor(p.TextMuted)
			} else {
				ui.Column(c).FillWidth().Gap(2).Children(func() {
					for _, b := range s.Branches {
						br := b
						active := br == curBranch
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
								cb.OnSwitchBranch(s.WorktreeID, br)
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
						cb.OnCreateBranch(s.WorktreeID, nb)
					}
					s.NewBranch = ""
					s.BranchOpen = false
				}
			})
		})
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
