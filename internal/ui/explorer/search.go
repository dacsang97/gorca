package explorer

import (
	"fmt"
	"path"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

type SearchState struct {
	QuickOpenVisible bool
	QuickOpenQuery   string
	QuickOpenPaths   []string
	QuickOpenList    ui.ListState

	ContentVisible bool
	ContentQuery   string
	ContentMatches []orcarpc.SearchMatch
	ContentList    ui.ListState
}

type SearchCallbacks struct {
	Palette          theme.Palette
	OnSearchPaths    func(query string)
	OnSearchContent  func(query string)
	OnOpenFileAtLine func(relPath string, line, col int)
}

func RenderQuickOpenModal(c *ui.Context, s *SearchState, cb SearchCallbacks) {
	if !s.QuickOpenVisible {
		return
	}
	p := cb.Palette
	uikit.Modal(c, &s.QuickOpenVisible, p, uikit.ModalProps{
		Title:    "Quick Open File",
		Width:    560,
		Height:   400,
		NoFooter: true,
	}, func() {
		inp := uikit.Input(c, &s.QuickOpenQuery, p, uikit.InputProps{
			Prefix:      icons.Search,
			Placeholder: "Type a file path…",
			Label:       "Quick open file query",
			Clearable:   true,
		})
		if inp.Changed() && cb.OnSearchPaths != nil {
			cb.OnSearchPaths(strings.TrimSpace(s.QuickOpenQuery))
		}
		if inp.Submitted() && len(s.QuickOpenPaths) > 0 {
			first := s.QuickOpenPaths[0]
			s.QuickOpenVisible = false
			if cb.OnOpenFileAtLine != nil {
				cb.OnOpenFileAtLine(first, 0, 0)
			}
			return
		}
		if len(s.QuickOpenPaths) == 0 {
			uikit.EmptyState(c, icons.Search, "No matching files", "Try another file name or directory fragment.", "", p, nil)
			return
		}
		ui.List(c, &s.QuickOpenList, len(s.QuickOpenPaths), func(i int) {
			fp := s.QuickOpenPaths[i]
			base := path.Base(fp)
			dir := path.Dir(fp)
			if dir == "." {
				dir = ""
			}
			row := ui.ButtonBase(c.Key(fp)).FillWidth().Height(32).PaddingX(10).Radius(theme.RadiusSM).
				Label(fp).Cursor(ui.CursorPointer).Transition(theme.MenuItemTransition)
			if row.Hovered() || row.Focused() {
				row.Background(p.FillTertiary)
			}
			row.Children(func() {
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Image(c, icons.FileSVG(base, p.IsDark)).Size(15, 15).Shrink(0)
					ui.Text(c, base).FontSize(theme.FontBase).FontWeight(theme.WeightMedium).TextColor(p.TextPrimary).SingleLine()
					if dir != "" {
						ui.Text(c, dir).FontSize(theme.FontXS + 0.5).TextColor(p.TextMuted).
							SingleLine().Grow(1).MinWidth(0).Ellipsis("…")
					}
				})
			})
			if row.Clicked() {
				s.QuickOpenVisible = false
				if cb.OnOpenFileAtLine != nil {
					cb.OnOpenFileAtLine(fp, 0, 0)
				}
			}
		}).Fill()
	})
}

func RenderContentSearchPanel(c *ui.Context, s *SearchState, cb SearchCallbacks) {
	p := cb.Palette
	ui.Column(c).Fill().Background(p.BgPanel).Children(func() {
		ui.Column(c).FillWidth().Padding(8, 10).Shrink(0).Children(func() {
			inp := uikit.Input(c, &s.ContentQuery, p, uikit.InputProps{
				Size:        theme.SizeSM,
				Prefix:      icons.Search,
				Placeholder: "Search in workspace (ripgrep)…",
				Label:       "Search in workspace",
				Clearable:   true,
			})
			if inp.Changed() && cb.OnSearchContent != nil {
				cb.OnSearchContent(strings.TrimSpace(s.ContentQuery))
			}
		})
		theme.HDivider(c, p.BorderSubtle)

		if len(s.ContentMatches) == 0 {
			title := "Search across files"
			desc := "Type a query above to search workspace files with ripgrep."
			if strings.TrimSpace(s.ContentQuery) != "" {
				title = "No matches found"
				desc = "No lines matched the current search query."
			}
			uikit.EmptyState(c, icons.Search, title, desc, "", p, nil)
			return
		}

		ui.List(c, &s.ContentList, len(s.ContentMatches), func(i int) {
			m := s.ContentMatches[i]
			rowWrap := ui.Box(c).FillWidth().Padding(2, 6)
			rowWrap.Children(func() {
				row := ui.ButtonBase(c).FillWidth().Padding(6, 8).Radius(theme.RadiusSM).
					Label(fmt.Sprintf("%s:%d", m.Path, m.Line)).Cursor(ui.CursorPointer).Transition(theme.MenuItemTransition)
				if row.Hovered() || row.Focused() {
					row.Background(p.FillTertiary)
				}
				row.Children(func() {
					ui.Column(c).FillWidth().Gap(3).Children(func() {
						ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
							ui.Image(c, icons.FileSVG(m.Path, p.IsDark)).Size(13, 13).Shrink(0)
							ui.Text(c, m.Path).FontSize(theme.FontXS + 0.5).FontWeight(theme.WeightSemibold).
								TextColor(p.TextPrimary).SingleLine().Grow(1).MinWidth(0).Ellipsis("…")
							uikit.Tag(c, fmt.Sprintf(":%d", m.Line), p, uikit.TagProps{
								Tone:    uikit.ToneNeutral,
								Tabular: true,
							})
						})
						ui.Text(c, strings.TrimSpace(m.Text)).FontSize(theme.FontXS + 0.5).
							TextColor(p.TextSecondary).SingleLine().Ellipsis("…")
					})
				})
				if row.Clicked() && cb.OnOpenFileAtLine != nil {
					line := max(m.Line-1, 0)
					col := max(m.Column-1, 0)
					cb.OnOpenFileAtLine(m.Path, line, col)
				}
			})
		}).Fill()
	})
}
