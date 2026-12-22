package editorpane

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
)

const MaxEditableBytes = 5 * 1024 * 1024 // 5 MiB safety guard

// DocState holds one open editable file buffer in a split-tree tab.
type DocState struct {
	WorktreeID   string
	FilePath     string
	State        editor.State
	ExpectedHash string
	ExpectedMtm  int64
	IsBinary     bool
	SizeBytes    int64
	ConflictOpen bool
	LoadError    string
	hasUTF8BOM   bool
	savedVersion atomic.Uint64

	// Rev tells the view that the fields above changed: the hash, the
	// conflict or a load error. Edits of the text and the switches below
	// need no touch.
	Rev rx.Rev

	// ReadOnly marks a file read through a terminal grant (outside every
	// workspace): it shows and copies but has no Save.
	ReadOnly bool
	// Image is set for image files, which have no text buffer.
	Image           ui.ImageSource
	ImageW, ImageH  float32
	ImageActualSize *ui.Signal[bool]
	// MarkdownPreview shows a Markdown file rendered instead of its source.
	MarkdownPreview *ui.Signal[bool]
	MD              markdown.Options
}

func NewDocState(worktreeID, filePath, content, hash string, mtimeMs int64, isBinary bool, sizeBytes int64) *DocState {
	doc := &DocState{
		WorktreeID:   worktreeID,
		FilePath:     filePath,
		ExpectedHash: hash,
		ExpectedMtm:  mtimeMs,
		IsBinary:     isBinary || sizeBytes > MaxEditableBytes,
		SizeBytes:    sizeBytes,
		// As in Orca, Markdown opens rendered; the toolbar switches to source.
		MarkdownPreview: ui.NewSignal(IsMarkdownPath(filePath)),
		MD:              markdown.Options{Theme: theme.MarkdownTheme},
	}
	if !doc.IsBinary {
		content, doc.hasUTF8BOM = strings.CutPrefix(content, "\ufeff")
		buf := editor.NewBuffer(content)
		languagePath := filePath
		switch strings.ToLower(filepath.Ext(filePath)) {
		case ".bazel", ".bzl", ".star":
			// Starlark is a Python dialect; use the existing Python lexer.
			languagePath = "starlark.py"
		}
		lang := editor.LanguageForText(languagePath, content)
		if lang == nil && hasUVShebang(content) {
			lang = editor.LanguageFor("script.py")
		}
		if lang != nil {
			buf.SetLanguage(lang)
		}
		doc.State = editor.State{
			Buffer: buf,
		}
		doc.savedVersion.Store(buf.Version())
	}
	return doc
}

func hasUVShebang(content string) bool {
	line, _, _ := strings.Cut(content, "\n")
	line, ok := strings.CutPrefix(line, "#!")
	if !ok {
		return false
	}
	args := strings.Fields(line)
	if len(args) == 0 {
		return false
	}
	if filepath.Base(args[0]) != "env" {
		return filepath.Base(args[0]) == "uv"
	}
	for _, arg := range args[1:] {
		if !strings.HasPrefix(arg, "-") && !strings.Contains(arg, "=") {
			return filepath.Base(arg) == "uv"
		}
	}
	return false
}

// SetReadOnly makes the doc view-only (no editing, no Save).
func (d *DocState) SetReadOnly() {
	d.ReadOnly = true
	d.State.ReadOnly = true
}

func (d *DocState) Dirty() bool {
	if d == nil || d.State.Buffer == nil || d.IsBinary || d.ReadOnly {
		return false
	}
	return d.State.Buffer.Version() != d.savedVersion.Load()
}

// WatchDirty is Dirty for a binding, which it has follow edits and saves.
func (d *DocState) WatchDirty() bool {
	if d == nil || d.State.Buffer == nil {
		return false
	}
	d.Rev.Track()
	d.State.Version()
	return d.Dirty()
}

// FileText returns the on-disk text, keeping the loaded BOM out of caret positions and edits.
func (d *DocState) FileText() string {
	text := d.State.Buffer.String()
	if d.hasUTF8BOM && text != "" {
		return "\ufeff" + text
	}
	return text
}

func (d *DocState) MarkSaved(newHash string, newMtimeMs int64) {
	if d == nil || d.State.Buffer == nil {
		return
	}
	d.savedVersion.Store(d.State.Buffer.Version())
	d.ExpectedHash = newHash
	d.ExpectedMtm = newMtimeMs
	d.ConflictOpen = false
}

// GoTo jumps the editor caret to 0-based line/col via st.GoTo(editor.Pos{Line, Col}).
func (d *DocState) GoTo(line, col int) {
	if d == nil || d.State.Buffer == nil || d.IsBinary {
		return
	}
	if line < 0 {
		line = 0
	}
	if col < 0 {
		col = 0
	}
	d.State.GoTo(editor.Pos{Line: line, Col: col})
}

type Callbacks struct {
	Palette  theme.Palette
	OnSave   func(doc *DocState, forceOverwrite bool)
	OnReload func(doc *DocState)
}

// Render shows doc for as long as it is the tab's document: a file loaded
// again is another DocState, which the caller shows in this one's place.
func Render(doc *DocState, cb Callbacks) {
	p := cb.Palette
	fill := s.Of(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.BgPanel))
	if doc == nil {
		ui.Column().Style(fill).Children(func() {
			uikit.EmptyState(icons.File, "No file open", "Select a file from Explorer or press Cmd/Ctrl+P to Quick Open.", "", p, nil)
		})
		return
	}
	loadError := rx.Derive(func() string { return doc.LoadError }, &doc.Rev)
	ui.Show(func() bool { return loadError.Get() != "" }, func() {
		ui.Column().Style(fill, s.Padding(20)).Children(func() {
			uikit.Alert("Could not load "+doc.FilePath, p, uikit.AlertProps{
				Tone:        uikit.ToneDanger,
				Description: loadError.Get,
				Actions: func() {
					if cb.OnReload != nil {
						uikit.Button("Retry", p, uikit.ButtonProps{
							Variant: uikit.BtnDefault,
							Size:    theme.SizeSM,
							Icon:    icons.Refresh,
						}).OnClick(func() { cb.OnReload(doc) })
					}
				},
			})
		})
	}, func() {
		switch {
		case doc.Image != nil:
			renderImage(doc, p)
		case doc.IsBinary:
			ui.Column().Style(fill).Children(func() {
				uikit.EmptyState(icons.File, doc.FilePath,
					fmt.Sprintf("Binary or large file (%d bytes). Text editing is disabled to keep the workspace responsive.", doc.SizeBytes),
					"", p, nil)
			})
		default:
			renderText(doc, cb)
		}
	})
}

func renderText(doc *DocState, cb Callbacks) {
	p := cb.Palette
	save := func() {
		if cb.OnSave != nil {
			cb.OnSave(doc, false)
		}
	}
	if !doc.ReadOnly {
		ui.Shortcut(ui.Cmd, ui.KeyS, save)
	}
	dirty := rx.Derive(doc.WatchDirty)
	conflict := rx.Derive(func() bool { return doc.ConflictOpen }, &doc.Rev)
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.BgPanel)).Children(func() {
		uikit.Toolbar(p, func() {
			fileTitle(doc.FilePath, p)
			ui.Show(dirty, func() {
				uikit.Tag("Modified", p, uikit.TagProps{Tone: uikit.ToneWarning})
			})
			if IsMarkdownPath(doc.FilePath) {
				toggle(doc.MarkdownPreview, "Source", "Preview", p)
			}
			if doc.ReadOnly {
				uikit.Tag("Read-only", p, uikit.TagProps{})
				return
			}
			ui.DynamicOn(dirty.Get, func(dirty bool) {
				variant := uikit.BtnGhost
				if dirty {
					variant = uikit.BtnFilled
				}
				uikit.Button("Save", p, uikit.ButtonProps{Variant: variant, Size: theme.SizeSM, Hotkey: "mod+s"}).OnClick(save)
			})
		})

		ui.Show(conflict, func() {
			uikit.Alert("File changed on disk since open", p, uikit.AlertProps{
				Tone:        uikit.ToneDanger,
				Description: rx.Const("Reload from disk or overwrite to avoid silent data loss."),
				Flush:       true,
				Actions: func() {
					uikit.Button("Reload from Disk", p, uikit.ButtonProps{Variant: uikit.BtnDefault, Size: theme.SizeSM}).OnClick(func() {
						if cb.OnReload != nil {
							cb.OnReload(doc)
						}
					})
					uikit.Button("Overwrite", p, uikit.ButtonProps{Variant: uikit.BtnDanger, Size: theme.SizeSM}).OnClick(func() {
						if cb.OnSave != nil {
							cb.OnSave(doc, true)
						}
					})
				},
			})
		})

		ui.Show(func() bool { return doc.MarkdownPreview.Get() && IsMarkdownPath(doc.FilePath) }, func() {
			ui.ScrollView().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(20, 28)).Children(func() {
					markdown.View(doc.State.Buffer.String, &doc.MD).Style(s.Width(s.Fill))
				})
			})
		}, func() {
			editor.View(&doc.State).Style(s.Width(s.Fill), s.Height(s.Fill))
		})
	})
}

func fileTitle(path string, p theme.Palette) {
	ui.Icon(icons.FileSVG(path, false)).Style(s.TextColor(p.TextMuted), s.Width(15), s.Height(15), s.NoShrink(true))
	ui.Text(path).Style(s.FontSize(theme.FontSM), s.TextColor(p.TextSecondary), s.SingleLine(true), s.Grow(1), s.MinWidth(0), s.Ellipsis("…"))
}

// toggle is a toolbar button switching on, named for what a click shows.
func toggle(on *ui.Signal[bool], whenOn, whenOff string, p theme.Palette) {
	uikit.Button(func() string {
		if on.Get() {
			return whenOn
		}
		return whenOff
	}, p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).OnClick(func() { on.Set(!on.Peek()) })
}
