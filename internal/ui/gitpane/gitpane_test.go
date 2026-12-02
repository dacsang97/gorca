package gitpane

import (
	"testing"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func TestGitDiffReviewTextBinaryAndInlineComments(t *testing.T) {
	res := &orcarpc.GitDiffResult{
		Kind:            "text",
		OriginalContent: "line 1\nline 2\nline 3\n",
		ModifiedContent: "line 1\nline 2 changed\nline 3\n",
	}
	comments := []ReviewComment{
		NewReviewComment("wt-1", "main.go", "unstaged", 1, "Check error handling"),
	}
	st := NewDiffReviewState("wt-1", "local", "main.go", false, res, comments)
	if st.IsBinary || st.Diff.Old == nil || st.Diff.New == nil {
		t.Fatalf("expected valid text diff buffers")
	}
	if len(st.Diff.Annotations) != 1 || st.Diff.Annotations[0].Line != 1 {
		t.Fatalf("expected 1 inline annotation on 0-based line 1, got %+v", st.Diff.Annotations)
	}

	tester := ui.NewTester(func(c *ui.Context) {
		RenderDiffReview(c, st, DiffCallbacks{Palette: theme.Dark})
	}, 900, 600)
	tester.Frame()

	// Switch to Unified mode and re-render
	st.Diff.Layout = editor.DiffUnified
	tester.Frame()

	// Binary / tooLargeForConnection guard
	st.ApplyDiffResult(&orcarpc.GitDiffResult{Kind: "binary", TooLargeForConnection: true, SizeBytes: 9_000_000})
	if !st.IsBinary || !st.TooLargeForConnection {
		t.Fatalf("expected binary tooLargeForConnection guard")
	}
	tester.Frame()
}
