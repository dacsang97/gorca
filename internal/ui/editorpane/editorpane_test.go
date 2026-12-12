package editorpane

import (
	"testing"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestEditorDocPreservesBOMOnFirstLineEdit(t *testing.T) {
	const bom = "\ufeff"
	for _, prefix := range []string{"", bom} {
		doc := NewDocState("wt", "file.txt", prefix+"first\nsecond", "hash", 1, false, 12+int64(len(prefix)))
		if got := doc.State.Buffer.Line(0); got != "first" {
			t.Fatalf("editable first line = %q", got)
		}
		doc.GoTo(0, 0)
		doc.State.Insert("new ")
		if got, want := doc.FileText(), prefix+"new first\nsecond"; got != want {
			t.Fatalf("edited file text = %q, want %q", got, want)
		}
		doc.State.Buffer.Set("")
		if got := doc.FileText(); got != "" {
			t.Fatalf("empty file text = %q", got)
		}
	}
}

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
