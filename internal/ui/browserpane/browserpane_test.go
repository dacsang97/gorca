package browserpane

import (
	"errors"
	"testing"

	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

// clean fails the test for what a retained view must not do.
func clean(t *testing.T, tt *ui.Tester) {
	t.Helper()
	for what, found := range map[string][]string{
		"untracked reads": tt.Untracked(), "owned writes": tt.OwnedWrites(),
		"static effects": tt.StaticEffects(), "disposed memos": tt.DisposedMemos(),
	} {
		if len(found) > 0 {
			t.Errorf("%s: %v", what, found)
		}
	}
}

func TestWorkspaceDocumentEmptyReadIsReady(t *testing.T) {
	st := NewFromTab(splittree.Tab{WorktreeID: "worktree", DocFilePath: "empty.md"})
	path, request := st.BeginDocumentLoad(false)
	if path != "empty.md" || request == 0 {
		t.Fatalf("initial read = (%q, %d), want empty.md", path, request)
	}
	tester := ui.NewTester(func() { Render(st, Callbacks{Palette: theme.Colors}) }, 600, 360)
	defer func() { clean(t, tester) }()
	const loading = "Loading workspace document…"
	if !tester.HasText(loading) {
		t.Fatalf("pending read did not show loading: %v", tester.Texts())
	}
	if _, duplicate := st.BeginDocumentLoad(false); duplicate != 0 {
		t.Fatal("pending read started a duplicate request")
	}
	st.CompleteDocumentLoad(request, "", nil)
	st.Rev.Touch()
	tester.Frame()
	if tester.HasText(loading) || !tester.HasText("This document is empty.") {
		t.Fatalf("empty result should be ready: %v", tester.Texts())
	}
	if _, duplicate := st.BeginDocumentLoad(false); duplicate != 0 {
		t.Fatal("empty result was fetched again")
	}
}

func TestWorkspaceDocumentIgnoresOldSelectionAndRetriesExplicitly(t *testing.T) {
	st := NewFromTab(splittree.Tab{
		WorktreeID: "worktree", ActivePageID: "a", DocFilePath: "a.md",
		BrowserPages: []splittree.BrowserPage{
			{ID: "a", Title: "Page A", DocFilePath: "a.md"},
			{ID: "b", Title: "Page B", DocFilePath: "b.md"},
		},
	})
	_, first := st.BeginDocumentLoad(false)
	var retry uint64
	tester := ui.NewTester(func() {
		Render(st, Callbacks{Palette: theme.Colors, OnRetryDocument: func() {
			_, retry = st.BeginDocumentLoad(true)
		}})
	}, 600, 360)
	defer func() { clean(t, tester) }()
	click := func(label string) {
		t.Helper()
		if err := tester.Click(label); err != nil {
			t.Fatal(err)
		}
	}

	click("Page B")
	path, second := st.BeginDocumentLoad(false)
	if path != "b.md" || second == 0 {
		t.Fatalf("next read = (%q, %d), want b.md", path, second)
	}
	click("Page A")
	path, current := st.BeginDocumentLoad(false)
	if path != "a.md" || current == 0 {
		t.Fatalf("returning read = (%q, %d), want a.md", path, current)
	}
	if st.CompleteDocumentLoad(first, "stale A", nil) || st.CompleteDocumentLoad(second, "stale B", nil) {
		t.Fatal("a superseded reply updated the selected document")
	}
	st.CompleteDocumentLoad(current, "", errors.New("workspace disconnected"))
	st.Rev.Touch()
	tester.Frame()
	if !tester.HasText("Could not load document: workspace disconnected") {
		t.Fatalf("failed read did not show an error: %v", tester.Texts())
	}
	if _, automatic := st.BeginDocumentLoad(false); automatic != 0 {
		t.Fatal("a failed read retried on redraw")
	}
	click("Retry")
	if retry == 0 {
		t.Fatal("retry did not start a read")
	}
	st.CompleteDocumentLoad(retry, "Recovered document", nil)
	st.Rev.Touch()
	tester.Frame()
	if tester.HasText("Retry") || !tester.HasText("Recovered document") {
		t.Fatalf("successful retry did not replace the error: %v", tester.Texts())
	}
}
