package explorer

import (
	"fmt"
	"path"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type SearchState struct {
	QuickOpenVisible *ui.Signal[bool]
	QuickOpenQuery   *ui.Signal[string]
	ContentQuery     *ui.Signal[string]

	rev rx.Rev // Of the results, which only the UI thread changes

	paths   searchResults[string]
	content searchResults[orcarpc.SearchMatch]
}

func NewSearchState() *SearchState {
	return &SearchState{QuickOpenVisible: ui.NewSignal(false), QuickOpenQuery: ui.NewSignal(""), ContentQuery: ui.NewSignal("")}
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

// searchStatus is what shows in place of the results; the zero value is the results.
type searchStatus struct {
	title, description string
	pending, failed    bool
}

// status tells what shows, idle being what no search or no result says.
func (s *searchResults[T]) status(title, description string) searchStatus {
	switch {
	case s.pending:
		return searchStatus{title: "Searching…", pending: true}
	case s.err != nil:
		return searchStatus{title: "Search failed", description: s.err.Error(), failed: true}
	case len(s.items) > 0:
		return searchStatus{}
	}
	return searchStatus{title: title, description: description}
}

func renderResults(p theme.Palette, status func() searchStatus, retry, results func()) {
	ui.DynamicOn(rx.Derive(status).Get, func(st searchStatus) {
		switch {
		case st == searchStatus{}:
			results()
		case st.failed:
			uikit.EmptyState(icons.Search, st.title, st.description, "Retry", p, retry)
		case st.pending:
			uikit.EmptyState(icons.LoaderCircle, st.title, "", "", p, nil)
		default:
			uikit.EmptyState(icons.Search, st.title, st.description, "", p, nil)
		}
	})
}

// numbered tells results apart that name the same place.
type numbered[T any] struct {
	index int
	item  T
}

func number[T any](items []T) []numbered[T] {
	out := make([]numbered[T], len(items))
	for i, item := range items {
		out[i] = numbered[T]{i, item}
	}
	return out
}

func (s *SearchState) OpenQuickOpen() {
	if !s.QuickOpenVisible.Peek() {
		s.paths.reset()
		s.rev.Touch()
		s.QuickOpenVisible.Set(true)
	}
}

// ResetResults invalidates in-flight searches without discarding either query.
func (s *SearchState) ResetResults() {
	s.paths.reset()
	s.content.reset()
	s.rev.Touch()
}

func (s *SearchState) CompletePaths(request SearchRequest, paths []string, err error) bool {
	return s.touched(strings.TrimSpace(s.QuickOpenQuery.Peek()) == request.Query && s.paths.complete(request, paths, err))
}

func (s *SearchState) CompleteContent(request SearchRequest, matches []orcarpc.SearchMatch, err error) bool {
	return s.touched(strings.TrimSpace(s.ContentQuery.Peek()) == request.Query && s.content.complete(request, matches, err))
}

func (s *SearchState) touched(changed bool) bool {
	if changed {
		s.rev.Touch()
	}
	return changed
}

// SearchCallbacks configures the searches, which follow the function fields
// that return a value; nil is false, or none.
type SearchCallbacks struct {
	Palette          theme.Palette
	WorktreeID       func() string
	CanToggleScope   func() bool
	ScopeIsActive    func() bool
	OnToggleScope    func()
	OnSearchPaths    func(SearchRequest)
	OnSearchContent  func(SearchRequest)
	OnOpenFileAtLine func(relPath string, line, col int)
}

// searchKey is what a search depends on. The generation has a search whose results were reset run again.
type searchKey struct {
	worktreeID, query string
	generation        uint64
}

func RenderQuickOpenModal(s *SearchState, cb SearchCallbacks) {
	p := cb.Palette
	open := func(file string) {
		s.QuickOpenVisible.Set(false)
		if cb.OnOpenFileAtLine != nil {
			cb.OnOpenFileAtLine(file, 0, 0)
		}
	}
	query := func() string { return strings.TrimSpace(s.QuickOpenQuery.Get()) }
	uikit.Modal(s.QuickOpenVisible, p, uikit.ModalProps{
		Title:    "Quick Open File",
		Width:    560,
		Height:   400,
		NoFooter: true,
	}, func() {
		ui.Watch(func() searchKey {
			s.rev.Track()
			return searchKey{cb.WorktreeID(), query(), s.paths.request.generation}
		}, func(k, _ searchKey) {
			s.paths.update(k.worktreeID, k.query, cb.OnSearchPaths)
			s.rev.Touch()
		})
		ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
			uikit.Input(s.QuickOpenQuery, p, uikit.InputProps{
				Prefix:      icons.Search,
				Placeholder: "Type a file path…",
				Label:       "Quick open file query",
				Clearable:   true,
				Grow:        true,
			}).OnSubmit(func() {
				if s.paths.request.Query == strings.TrimSpace(s.QuickOpenQuery.Peek()) && len(s.paths.items) > 0 {
					open(s.paths.items[0])
				}
			})
			renderScopeToggle(p, cb)
		})
		renderResults(p, func() searchStatus {
			s.rev.Track()
			switch {
			case cb.WorktreeID() == "":
				return s.paths.status("Choose a workspace", "Open a workspace to jump to its files.")
			case query() == "":
				return s.paths.status("No files to show", "")
			}
			return s.paths.status("No matching files", "Try another file name or directory fragment.")
		}, func() {
			s.paths.start(s.paths.request.WorktreeID, s.paths.request.Query, cb.OnSearchPaths)
			s.rev.Touch()
		}, func() {
			files := rx.DeriveDeep(func() []numbered[string] { return number(s.paths.items) }, &s.rev)
			ui.List(files, func(f numbered[string]) int { return f.index }, func(f numbered[string], _ ui.ListRow) {
				file := f.item
				base, dir := path.Base(file), path.Dir(file)
				hint := style.Background(p.FillTertiary)
				ui.ButtonBase().Style(style.Width(style.Fill), style.Height(32), style.Padding(0, 10, 0, 10), style.Radius(theme.RadiusSM), style.Cursor(style.CursorPointer), theme.MenuItemTransition,
					style.Hover(hint), style.Focused(hint)).Label(file).OnClick(func() { open(file) }).Children(func() {
					ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Align(style.Center)).Children(func() {
						ui.Icon(icons.FileSVG(base, false)).Style(style.TextColor(p.TextMuted), style.Width(15), style.Height(15), style.NoShrink(true))
						ui.Text(base).Style(style.FontSize(theme.FontBase), style.FontWeight(style.Weight(theme.WeightMedium)), style.TextColor(p.TextPrimary), style.SingleLine(true))
						if dir != "." {
							ui.Text(dir).Style(style.FontSize(theme.FontXS+0.5), style.TextColor(p.TextMuted), style.SingleLine(true), style.Grow(1), style.MinWidth(0), style.Ellipsis("…"))
						}
					})
				})
			}).Style(style.Width(style.Fill), style.Height(style.Fill))
		})
	})
}

func RenderContentSearchPanel(s *SearchState, cb SearchCallbacks) {
	p := cb.Palette
	query := func() string { return strings.TrimSpace(s.ContentQuery.Get()) }
	// An empty query is a state of its own, not a search.
	search := func(query string) func(SearchRequest) {
		if query == "" {
			return nil
		}
		return cb.OnSearchContent
	}
	again := func(worktreeID, query string) {
		s.content.start(worktreeID, query, search(query))
		s.rev.Touch()
	}
	ui.Watch(func() searchKey {
		s.rev.Track()
		return searchKey{cb.WorktreeID(), query(), s.content.request.generation}
	}, func(k, _ searchKey) {
		s.content.update(k.worktreeID, k.query, search(k.query))
		s.rev.Touch()
	})
	ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(p.BgBase)).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Height(theme.ToolbarH), style.Padding(0, 10, 0, 10), style.Align(style.Center), style.NoShrink(true)).Children(func() {
			uikit.Input(s.ContentQuery, p, uikit.InputProps{
				Size:        theme.SizeSM,
				Prefix:      icons.Search,
				Placeholder: "Search workspace files…",
				Label:       "Search in workspace",
				Clearable:   true,
				Grow:        true,
			})
			ui.Show(func() bool { return cb.WorktreeID() != "" && cb.OnSearchContent != nil && query() != "" }, func() {
				uikit.ActionIcon(icons.Refresh, p, uikit.ActionIconProps{
					BoxSize:   theme.ControlXS,
					GlyphSize: 13.5,
					Title:     "Refresh search results",
				}).OnClick(func() { again(cb.WorktreeID(), strings.TrimSpace(s.ContentQuery.Peek())) })
			})
			renderScopeToggle(p, cb)
		})
		theme.HDivider(p.BorderSubtle)

		renderResults(p, func() searchStatus {
			s.rev.Track()
			switch {
			case cb.WorktreeID() == "":
				return s.content.status("Choose a workspace", "Open a workspace to search its files.")
			case query() == "":
				return s.content.status("Search across files", "Type to find text in the current workspace.")
			}
			return s.content.status("No matches found", "No lines matched the current search query.")
		}, func() { again(s.content.request.WorktreeID, s.content.request.Query) }, func() {
			matches := rx.DeriveDeep(func() []numbered[orcarpc.SearchMatch] { return number(s.content.items) }, &s.rev)
			ui.List(matches, func(m numbered[orcarpc.SearchMatch]) int { return m.index }, func(m numbered[orcarpc.SearchMatch], _ ui.ListRow) {
				renderMatch(m.item, cb)
			}).Style(style.Width(style.Fill), style.Height(style.Fill))
		})
	})
}

func renderMatch(m orcarpc.SearchMatch, cb SearchCallbacks) {
	p := cb.Palette
	hint := style.Background(p.FillTertiary)
	ui.Box().Style(style.Width(style.Fill), style.Padding(2, 6)).Children(func() {
		ui.ButtonBase().Style(style.Width(style.Fill), style.Padding(6, 8), style.Radius(theme.RadiusSM), style.Cursor(style.CursorPointer), theme.MenuItemTransition,
			style.Hover(hint), style.Focused(hint)).
			Label(fmt.Sprintf("%s:%d", m.Path, m.Line)).
			OnClick(func() {
				if cb.OnOpenFileAtLine != nil {
					cb.OnOpenFileAtLine(m.Path, max(m.Line-1, 0), max(m.Column-1, 0))
				}
			}).
			Children(func() {
				ui.Column().Style(style.Width(style.Fill), style.Gap(3)).Children(func() {
					ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Align(style.Center)).Children(func() {
						ui.Icon(icons.FileSVG(m.Path, false)).Style(style.TextColor(p.TextMuted), style.Width(13), style.Height(13), style.NoShrink(true))
						ui.Text(m.Path).Style(style.FontSize(theme.FontXS+0.5), style.FontWeight(style.Weight(theme.WeightSemibold)), style.TextColor(p.TextPrimary), style.SingleLine(true), style.Grow(1), style.MinWidth(0), style.Ellipsis("…"))
						uikit.Tag(fmt.Sprintf(":%d", m.Line), p, uikit.TagProps{Tone: uikit.ToneNeutral, Tabular: true})
					})
					ui.Text(strings.TrimSpace(m.Text)).Style(style.FontSize(theme.FontXS+0.5), style.TextColor(p.TextSecondary), style.SingleLine(true), style.Ellipsis("…"))
				})
			})
	})
}

func renderScopeToggle(p theme.Palette, cb SearchCallbacks) {
	if cb.OnToggleScope == nil {
		return
	}
	ui.Show(func() bool { return rx.On(cb.CanToggleScope) }, func() {
		scopeToggle(p, func() bool { return rx.On(cb.ScopeIsActive) }, "Search", cb.OnToggleScope)
	})
}
