package explorer

import (
	"errors"
	"testing"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestQuickOpenEnterUsesOnlyCurrentResults(t *testing.T) {
	s := NewSearchState()
	var requests []SearchRequest
	var opened string
	s.OpenQuickOpen()
	tester := ui.NewTester(func() {
		RenderQuickOpenModal(s, SearchCallbacks{
			Palette:          theme.Colors,
			WorktreeID:       rx.Const("workspace"),
			OnSearchPaths:    func(request SearchRequest) { requests = append(requests, request) },
			OnOpenFileAtLine: func(file string, _, _ int) { opened = file },
		})
	}, 800, 600)
	tester.Frame()
	if len(requests) != 1 || requests[0].Query != "" || !tester.HasText("Searching…") {
		t.Fatalf("quick open did not load an initial file list: requests=%v, text=%v", requests, tester.Texts())
	}
	s.CompletePaths(requests[0], []string{"old.go"}, nil)
	tester.Frame()
	if !tester.HasText("old.go") {
		t.Fatalf("initial result not visible: %v", tester.Texts())
	}
	if err := tester.Click("Quick open file query"); err != nil {
		t.Fatal(err)
	}
	tester.Type("new")
	tester.Key(0, ui.KeyEnter)
	tester.Frame()
	if opened != "" || !s.QuickOpenVisible.Peek() || !tester.HasText("Searching…") || tester.HasText("old.go") {
		t.Fatalf("pending search allowed a stale result: opened=%q, text=%v", opened, tester.Texts())
	}
	if len(requests) != 2 || requests[1].Query != "new" {
		t.Fatalf("new query did not reach search: %v", requests)
	}
	s.CompletePaths(requests[1], []string{"new.go"}, nil)
	tester.Frame()
	tester.Key(0, ui.KeyEnter)
	if opened != "new.go" || s.QuickOpenVisible.Peek() {
		t.Fatalf("Enter did not open the current result: opened=%q, visible=%v", opened, s.QuickOpenVisible.Peek())
	}
}

func TestRefreshContentSearchReplacesRenamedResults(t *testing.T) {
	s := NewSearchState()
	s.ContentQuery.Set("needle")
	var requests []SearchRequest
	tester := ui.NewTester(func() {
		RenderContentSearchPanel(s, SearchCallbacks{
			Palette:         theme.Colors,
			WorktreeID:      rx.Const("workspace-a"),
			OnSearchContent: func(request SearchRequest) { requests = append(requests, request) },
		})
	}, 400, 500)
	tester.Frame()
	before := []orcarpc.SearchMatch{{Path: "before.go", Line: 1, Text: "needle"}}
	s.CompleteContent(requests[0], before, nil)
	tester.Frame()
	if !tester.HasText("before.go") {
		t.Fatalf("initial match missing: %v", tester.Texts())
	}

	for range 2 {
		if err := tester.Click("Refresh search results"); err != nil {
			t.Fatal(err)
		}
	}
	if len(requests) != 3 || requests[2].WorktreeID != "workspace-a" || requests[2].Query != "needle" {
		t.Fatalf("refresh did not repeat the current search: %v", requests)
	}
	if s.CompleteContent(requests[1], before, nil) {
		t.Fatal("an earlier refresh overwrote the latest search")
	}
	s.CompleteContent(requests[2], []orcarpc.SearchMatch{{Path: "after.go", Line: 1, Text: "needle"}}, nil)
	tester.Frame()
	if tester.HasText("before.go") || !tester.HasText("after.go") {
		t.Fatalf("refresh did not replace the renamed result: %v", tester.Texts())
	}
}

func TestContentSearchRejectsLateRepliesAndDistinguishesStates(t *testing.T) {
	s := NewSearchState()
	s.ContentQuery.Set("needle")
	worktreeID := ui.NewSignal("workspace-a")
	var requests []SearchRequest
	tester := ui.NewTester(func() {
		RenderContentSearchPanel(s, SearchCallbacks{
			Palette:         theme.Colors,
			WorktreeID:      worktreeID.Get,
			OnSearchContent: func(request SearchRequest) { requests = append(requests, request) },
		})
	}, 400, 500)
	tester.Frame()
	s.ContentQuery.Set("different")
	tester.Frame()
	s.ContentQuery.Set(" needle ")
	tester.Frame()
	if len(requests) != 3 || requests[2].Query != "needle" {
		t.Fatalf("repeat query did not start a fresh search: %v", requests)
	}
	stale := []orcarpc.SearchMatch{{Path: "stale.go", Line: 1, Text: "needle"}}
	if s.CompleteContent(requests[0], stale, nil) {
		t.Fatal("accepted an older generation of the same workspace and query")
	}
	worktreeID.Set("workspace-b")
	tester.Frame()
	if len(requests) != 4 || requests[3].WorktreeID != worktreeID.Peek() {
		t.Fatalf("query did not rerun for the new workspace: %v", requests)
	}
	if s.CompleteContent(requests[2], stale, nil) || !tester.HasText("Searching…") {
		t.Fatalf("previous workspace interrupted current search: %v", tester.Texts())
	}
	s.CompleteContent(requests[3], nil, errors.New("connection lost"))
	tester.Frame()
	if !tester.HasText("Search failed") || !tester.HasText("connection lost") || tester.HasText("No matches found") {
		t.Fatalf("search error was not shown separately from no results: %v", tester.Texts())
	}
	if err := tester.Click("Retry"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if len(requests) != 5 || !tester.HasText("Searching…") {
		t.Fatalf("retry did not return to pending: requests=%v, text=%v", requests, tester.Texts())
	}
	s.ContentQuery.Set(" ")
	tester.Frame()
	if s.CompleteContent(requests[4], stale, nil) || len(requests) != 5 || !tester.HasText("Search across files") {
		t.Fatalf("cleared query did not return to idle: requests=%v, text=%v", requests, tester.Texts())
	}
	s.ContentQuery.Set("missing")
	tester.Frame()
	if len(requests) != 6 {
		t.Fatalf("missing query did not search: %v", requests)
	}
	s.CompleteContent(requests[5], nil, nil)
	tester.Frame()
	if !tester.HasText("No matches found") || tester.HasText("Search failed") {
		t.Fatalf("successful empty result not shown: %v", tester.Texts())
	}
}
