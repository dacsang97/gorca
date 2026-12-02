package editorpane

import (
	"testing"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestEditorDocDirtyGoToAndBinaryGuard(t *testing.T) {
	doc := NewDocState("wt-1", "main.go", "package main\n\nfunc main() {}\n", "h1", 100, false, 30)
	if doc.Dirty() {
		t.Fatalf("fresh doc should not be dirty")
	}
	doc.GoTo(2, 5)
	doc.State.Insert("// edited ")
	if !doc.Dirty() {
		t.Fatalf("edited doc should be dirty")
	}
	doc.MarkSaved("h2", 200)
	if doc.Dirty() {
		t.Fatalf("saved doc should not be dirty")
	}

	tester := ui.NewTester(func(c *ui.Context) {
		Render(c, doc, Callbacks{Palette: theme.Dark})
	}, 800, 600)
	tester.Frame()

	// Oversized file must trigger binary/large guard
	big := NewDocState("wt-1", "big.bin", "", "", 0, false, MaxEditableBytes+1)
	if !big.IsBinary {
		t.Fatalf("expected oversized file to set IsBinary guard")
	}
}
