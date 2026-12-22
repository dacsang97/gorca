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
	ContentQuery     string

	paths   searchResults[string]
	content searchResults[orcarpc.SearchMatch]
}

// SearchRequest identifies one dispatch, including repeat searches for the same query.
type SearchRequest struct {
	WorktreeID string
	Query      string
	generation uint64
}

type searchResults[T any] struct {
	request SearchRequest
	pending bool
	err     error
	items   []T
	list    ui.ListState
}

func (s *searchResults[T]) reset() {
	*s = searchResults[T]{request: SearchRequest{generation: s.request.generation + 1}}
}

func (s *searchResults[T]) start(worktreeID, query string, search func(SearchRequest)) {
	s.reset()
	s.request.WorktreeID, s.request.Query = worktreeID, query
	if worktreeID != "" && search != nil {
		s.pending = true
		search(s.request)
	}
}

func (s *searchResults[T]) update(worktreeID, query string, search func(SearchRequest)) {
	if s.request.WorktreeID != worktreeID || s.request.Query != query {
		s.start(worktreeID, query, search)
	}
}

func (s *searchResults[T]) complete(request SearchRequest, items []T, err error) bool {
	if !s.pending || s.request != request {
		return false
	}
	s.pending, s.err = false, err
	if err == nil {
		s.items = items
	}
	return true
}

func (s *searchResults[T]) renderStatus(c *ui.Context, p theme.Palette, title, description string, search func(SearchRequest)) bool {
	icon := icons.Search
	switch {
	case s.pending:
		icon = icons.LoaderCircle
		title, description = "Searching…", ""
	case s.err != nil:
		uikit.EmptyState(c, icons.Search, "Search failed", s.err.Error(), "Retry", p, func() {
			s.start(s.request.WorktreeID, s.request.Query, search)
			c.Invalidate()
		})
		return true
	case len(s.items) > 0:
		return false
	}
	uikit.EmptyState(c, icon, title, description, "", p, nil)
	return true
}

func (s *SearchState) OpenQuickOpen() {
	if !s.QuickOpenVisible {
		s.paths.reset()
		s.QuickOpenVisible = true
	}
}

// ResetResults invalidates in-flight searches without discarding either query.
func (s *SearchState) ResetResults() {
	s.paths.reset()
	s.content.reset()
}

func (s *SearchState) CompletePaths(request SearchRequest, paths []string, err error) bool {
	return strings.TrimSpace(s.QuickOpenQuery) == request.Query && s.paths.complete(request, paths, err)
}

func (s *SearchState) CompleteContent(request SearchRequest, matches []orcarpc.SearchMatch, err error) bool {
	return strings.TrimSpace(s.ContentQuery) == request.Query && s.content.complete(request, matches, err)
}

type SearchCallbacks struct {
	Palette          theme.Palette
	WorktreeID       string
	CanToggleScope   bool
	ScopeIsActive    bool
	OnToggleScope    func()
	OnSearchPaths    func(SearchRequest)
	OnSearchContent  func(SearchRequest)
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
		var inp ui.Element
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			inp = uikit.Input(c, &s.QuickOpenQuery, p, uikit.InputProps{
				Prefix:      icons.Search,
				Placeholder: "Type a file path…",
				Label:       "Quick open file query",
				Clearable:   true,
			}).Grow(1).MinWidth(0)
			renderScopeToggle(c, p, cb)
		})
		query := strings.TrimSpace(s.QuickOpenQuery)
		s.paths.update(cb.WorktreeID, query, cb.OnSearchPaths)
		if inp.Submitted() && len(s.paths.items) > 0 {
			first := s.paths.items[0]
			s.QuickOpenVisible = false
			if cb.OnOpenFileAtLine != nil {
				cb.OnOpenFileAtLine(first, 0, 0)
			}
			return
		}
		title, description := "No matching files", "Try another file name or directory fragment."
		switch {
		case cb.WorktreeID == "":
			title, description = "Choose a workspace", "Open a workspace to jump to its files."
		case query == "":
			title, description = "No files to show", ""
		}
		if s.paths.renderStatus(c, p, title, description, cb.OnSearchPaths) {
			return
		}
		ui.List(c, &s.paths.list, len(s.paths.items), func(i int) {
			fp := s.paths.items[i]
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
					ui.Icon(c, icons.FileSVG(base, p.IsDark)).TextColor(p.TextMuted).Size(15, 15).Shrink(0)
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
	var refresh bool
	ui.Column(c).Fill().Background(p.BgBase).Children(func() {
		ui.Row(c).FillWidth().Height(theme.ToolbarH).PaddingX(10).AlignItems(ui.Center).Shrink(0).Children(func() {
			uikit.Input(c, &s.ContentQuery, p, uikit.InputProps{
				Size:        theme.SizeSM,
				Prefix:      icons.Search,
				Placeholder: "Search workspace files…",
				Label:       "Search in workspace",
				Clearable:   true,
			}).Grow(1).MinWidth(0)
			if cb.WorktreeID != "" && cb.OnSearchContent != nil && strings.TrimSpace(s.ContentQuery) != "" {
				refresh = uikit.ActionIcon(c.Key("Refresh search results"), icons.Refresh, p, uikit.ActionIconProps{
					BoxSize:   theme.ControlXS,
					GlyphSize: 13.5,
					Title:     "Refresh search results",
				}).Clicked()
			}
			renderScopeToggle(c, p, cb)
		})
		theme.HDivider(c, p.BorderSubtle)

		query := strings.TrimSpace(s.ContentQuery)
		search := cb.OnSearchContent
		if query == "" {
			search = nil
		}
		if refresh {
			s.content.start(cb.WorktreeID, query, search)
		} else {
			s.content.update(cb.WorktreeID, query, search)
		}

		title, description := "No matches found", "No lines matched the current search query."
		switch {
		case cb.WorktreeID == "":
			title, description = "Choose a workspace", "Open a workspace to search its files."
		case query == "":
			title, description = "Search across files", "Type to find text in the current workspace."
		}
		if s.content.renderStatus(c, p, title, description, search) {
			return
		}

		ui.List(c, &s.content.list, len(s.content.items), func(i int) {
			m := s.content.items[i]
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
							ui.Icon(c, icons.FileSVG(m.Path, p.IsDark)).TextColor(p.TextMuted).Size(13, 13).Shrink(0)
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

func renderScopeToggle(c *ui.Context, p theme.Palette, cb SearchCallbacks) {
	if !cb.CanToggleScope || cb.OnToggleScope == nil {
		return
	}
	label, tooltip := "Active", "Search the active workspace"
	if cb.ScopeIsActive {
		label, tooltip = "Parent", "Search the parent workspace"
	}
	if uikit.Button(c, label, p, uikit.ButtonProps{
		Variant: uikit.BtnGhost, Size: theme.SizeSM, Tooltip: tooltip,
	}).Clicked() {
		cb.OnToggleScope()
	}
}
