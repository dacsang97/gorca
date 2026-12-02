package explorer

import (
	"fmt"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/theme"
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
	ui.Modal(c, &s.QuickOpenVisible, func() {
		ui.Column(c).Width(560).Height(380).Padding(12).Gap(8).Background(p.BgPanel).Border(1, p.BorderStrong).Radius(8).Children(func() {
			ui.Text(c, "Quick Open File").FontSize(13).FontWeight(600).TextColor(p.TextPrimary)
			inp := ui.TextInput(c, &s.QuickOpenQuery).Placeholder("Type a file path...").FillWidth()
			if inp.Changed() && cb.OnSearchPaths != nil {
				cb.OnSearchPaths(strings.TrimSpace(s.QuickOpenQuery))
			}
			ui.List(c, &s.QuickOpenList, len(s.QuickOpenPaths), func(i int) {
				fp := s.QuickOpenPaths[i]
				row := ui.Row(c).FillWidth().PaddingX(8).PaddingY(5).Radius(4)
				row.Children(func() {
					ui.Text(c, fp).FontSize(12).TextColor(p.TextPrimary).SingleLine()
				})
				if row.Clicked() {
					s.QuickOpenVisible = false
					if cb.OnOpenFileAtLine != nil {
						cb.OnOpenFileAtLine(fp, 0, 0)
					}
				}
			}).Fill()
		})
	})
}

func RenderContentSearchPanel(c *ui.Context, s *SearchState, cb SearchCallbacks) {
	p := cb.Palette
	ui.Column(c).Fill().Background(p.BgSidebar).Padding(8).Gap(6).Children(func() {
		ui.Text(c, "SEARCH IN WORKSPACE").FontSize(11).FontWeight(600).TextColor(p.TextMuted)
		inp := ui.TextInput(c, &s.ContentQuery).Placeholder("Ripgrep search...").FillWidth()
		if inp.Changed() && cb.OnSearchContent != nil {
			cb.OnSearchContent(strings.TrimSpace(s.ContentQuery))
		}
		ui.List(c, &s.ContentList, len(s.ContentMatches), func(i int) {
			m := s.ContentMatches[i]
			row := ui.Column(c).FillWidth().PaddingX(6).PaddingY(5).Radius(4).Gap(2)
			row.Children(func() {
				ui.Text(c, fmt.Sprintf("%s:%d", m.Path, m.Line)).FontSize(11).FontWeight(600).TextColor(p.Accent).SingleLine()
				ui.Text(c, strings.TrimSpace(m.Text)).FontSize(11).TextColor(p.TextSecondary).SingleLine()
			})
			if row.Clicked() && cb.OnOpenFileAtLine != nil {
				line := max(m.Line-1, 0)
				col := max(m.Column-1, 0)
				cb.OnOpenFileAtLine(m.Path, line, col)
			}
		}).Fill()
	})
}
