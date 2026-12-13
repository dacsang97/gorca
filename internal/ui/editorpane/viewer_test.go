package editorpane

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

func TestStarlarkDocumentsUsePythonHighlighting(t *testing.T) {
	python := editor.LanguageFor("main.py")
	if python == nil {
		t.Fatal("Python lexer unavailable")
	}
	for _, name := range []string{"BUILD.bazel", "MODULE.bazel", "WORKSPACE.bazel", "rules.bzl", "script.STAR"} {
		t.Run(name, func(t *testing.T) {
			doc := NewDocState("wt", name, "def rule(): pass", "", 0, false, 16)
			if got := doc.State.Buffer.Language(); got != python {
				t.Fatalf("%s did not get the Python lexer: %v", name, got)
			}
		})
	}
	if got := NewDocState("wt", "bin/workspace", "#!/bin/sh", "", 0, false, 9).State.Buffer.Language(); got == python {
		t.Fatal("extensionless workspace script got the Python lexer")
	}
}

func TestScriptShebangHighlighting(t *testing.T) {
	for _, tc := range []struct{ path, line, lexer string }{
		{"bin/tool", "#!/usr/bin/env -S uv run --with sh --script", "script.py"},
		{"bin/tool", "#!/opt/bin/uv run --script", "script.py"},
		{"bin/tool", "#!/usr/bin/env Rscript", "script.r"},
		{"bin/tool", "#!/usr/bin/env python3", "script.py"},
		{"bin/tool", "#!/usr/bin/env unknown uv", ""},
		{"script.sh", "#!/usr/bin/env -S uv run --script", "script.sh"},
	} {
		t.Run(tc.path+"/"+tc.line, func(t *testing.T) {
			content := tc.line + "\n"
			doc := NewDocState("wt", tc.path, content, "", 0, false, int64(len(content)))
			want := editor.LanguageFor(tc.lexer)
			if tc.lexer != "" && want == nil {
				t.Fatalf("missing lexer for %s", tc.lexer)
			}
			if got := doc.State.Buffer.Language(); got != want {
				t.Fatalf("lexer = %v, want %v", got, want)
			}
		})
	}
}

func testPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func renderDoc(doc *DocState) *ui.Tester {
	tester := ui.NewTester(func(c *ui.Context) {
		Render(c, doc, Callbacks{Palette: theme.Dark})
	}, 800, 600)
	tester.Frame()
	return tester
}

func TestImageDocDecodesAndShowsViewer(t *testing.T) {
	doc := NewImageDocState("wt-1", "/tmp/shot.png", testPNG(t, 40, 30))
	if doc.LoadError != "" || doc.Image == nil {
		t.Fatalf("png not decoded: %q", doc.LoadError)
	}
	if doc.ImageW != 40 || doc.ImageH != 30 {
		t.Fatalf("size = %vx%v, want 40x30", doc.ImageW, doc.ImageH)
	}
	doc.ReadOnly = true
	tester := renderDoc(doc)
	for _, want := range []string{"40 × 30", "Read-only", "Actual Size"} {
		if !tester.HasText(want) {
			t.Fatalf("image viewer missing %q: %v", want, tester.Texts())
		}
	}
	if err := tester.Click("Actual Size"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if !doc.ImageActualSize || !tester.HasText("Fit") {
		t.Fatalf("Actual Size toggle did not switch: %v", tester.Texts())
	}
}

func TestImageDocSVGAndUndecodableBytes(t *testing.T) {
	svg := NewImageDocState("wt-1", "logo.svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="12"><rect width="24" height="12"/></svg>`))
	if svg.Image == nil || svg.ImageW != 24 || svg.ImageH != 12 {
		t.Fatalf("svg not parsed: err=%q size=%vx%v", svg.LoadError, svg.ImageW, svg.ImageH)
	}
	bad := NewImageDocState("wt-1", "broken.png", []byte("not an image"))
	if bad.Image != nil || bad.LoadError == "" {
		t.Fatalf("undecodable image must be a load error, got image=%v err=%q", bad.Image, bad.LoadError)
	}
}

func TestMarkdownOpensInPreviewAndTogglesSource(t *testing.T) {
	doc := NewDocState("wt-1", "README.md", "# Title\n\nSome **bold** text.\n", "h", 0, false, 30)
	if !doc.MarkdownPreview {
		t.Fatalf("markdown should open rendered, as in Orca")
	}
	tester := renderDoc(doc)
	if !tester.HasText("Source") || tester.HasText("# Title") {
		t.Fatalf("preview should render markdown, not its source: %v", tester.Texts())
	}
	if err := tester.Click("Source"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if doc.MarkdownPreview || !tester.HasText("Preview") {
		t.Fatalf("Source toggle did not switch: %v", tester.Texts())
	}
	if plain := NewDocState("wt-1", "main.go", "package main\n", "h", 0, false, 13); plain.MarkdownPreview {
		t.Fatalf("non-markdown files must open as source")
	}
}

func TestReadOnlyDocHasNoSaveAndNeverDirty(t *testing.T) {
	doc := NewDocState("wt-1", "/tmp/notes.txt", "hello\n", "", 0, false, 6)
	doc.SetReadOnly()
	doc.State.Insert("x")
	if doc.Dirty() {
		t.Fatalf("read-only doc must not become dirty")
	}
	tester := renderDoc(doc)
	if tester.HasText("Save") || !tester.HasText("Read-only") {
		t.Fatalf("read-only toolbar wrong: %v", tester.Texts())
	}
}
