package editorpane

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync/atomic"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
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

	// ReadOnly marks a file read through a terminal grant (outside every
	// workspace): it shows and copies but has no Save.
	ReadOnly bool
	// Image is set for image files, which have no text buffer.
	Image           ui.ImageSource
	ImageW, ImageH  float32
	ImageActualSize bool
	// MarkdownPreview shows a Markdown file rendered instead of its source.
	MarkdownPreview bool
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
		MarkdownPreview: IsMarkdownPath(filePath),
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

func Render(c *ui.Context, doc *DocState, cb Callbacks) {
	p := cb.Palette
	if doc == nil {
		ui.Column(c).Fill().Background(p.BgPanel).Children(func() {
			uikit.EmptyState(c, icons.File, "No file open", "Select a file from Explorer or press Cmd/Ctrl+P to Quick Open.", "", p, nil)
		})
		return
	}

	if doc.LoadError != "" {
		ui.Column(c).Fill().Padding(20).Background(p.BgPanel).Children(func() {
			uikit.Alert(c, "Could not load "+doc.FilePath, p, uikit.AlertProps{
				Tone:        uikit.ToneDanger,
				Description: doc.LoadError,
				Actions: func() {
					if cb.OnReload != nil && uikit.Button(c, "Retry", p, uikit.ButtonProps{
						Variant: uikit.BtnDefault,
						Size:    theme.SizeSM,
						Icon:    icons.Refresh,
					}).Clicked() {
						cb.OnReload(doc)
					}
				},
			})
		})
		return
	}

	if doc.Image != nil {
		renderImage(c, doc, p)
		return
	}

	if doc.IsBinary {
		ui.Column(c).Fill().Background(p.BgPanel).Children(func() {
			uikit.EmptyState(
				c,
				icons.File,
				doc.FilePath,
				fmt.Sprintf("Binary or large file (%d bytes). Text editing is disabled to keep the workspace responsive.", doc.SizeBytes),
				"",
				p,
				nil,
			)
		})
		return
	}

	if !doc.ReadOnly && c.Shortcut(ui.Cmd, ui.KeyS) && cb.OnSave != nil {
		cb.OnSave(doc, false)
	}

	ui.Column(c).Fill().Background(p.BgPanel).Children(func() {
		dirty := doc.Dirty()
		uikit.Toolbar(c, p, func() {
			ui.Icon(c, icons.FileSVG(doc.FilePath, p.IsDark)).TextColor(p.TextMuted).Size(15, 15).Shrink(0)
			ui.Text(c, doc.FilePath).FontSize(theme.FontSM).TextColor(p.TextSecondary).
				SingleLine().Grow(1).MinWidth(0).Ellipsis("…")
			if dirty {
				uikit.Tag(c, "Modified", p, uikit.TagProps{Tone: uikit.ToneWarning})
			}
			if IsMarkdownPath(doc.FilePath) {
				markdownModeToggle(c, doc, p)
			}
			if doc.ReadOnly {
				uikit.Tag(c, "Read-only", p, uikit.TagProps{})
				return
			}
			saveVariant := uikit.BtnGhost
			if dirty {
				saveVariant = uikit.BtnFilled
			}
			if uikit.Button(c, "Save", p, uikit.ButtonProps{
				Variant: saveVariant,
				Size:    theme.SizeSM,
				Hotkey:  "mod+s",
			}).Clicked() && cb.OnSave != nil {
				cb.OnSave(doc, false)
			}
		})

		if doc.ConflictOpen {
			uikit.Alert(c, "File changed on disk since open", p, uikit.AlertProps{
				Tone:        uikit.ToneDanger,
				Description: "Reload from disk or overwrite to avoid silent data loss.",
				Flush:       true,
				Actions: func() {
					if uikit.Button(c, "Reload from Disk", p, uikit.ButtonProps{
						Variant: uikit.BtnDefault,
						Size:    theme.SizeSM,
					}).Clicked() && cb.OnReload != nil {
						cb.OnReload(doc)
					}
					if uikit.Button(c, "Overwrite", p, uikit.ButtonProps{
						Variant: uikit.BtnDanger,
						Size:    theme.SizeSM,
					}).Clicked() && cb.OnSave != nil {
						cb.OnSave(doc, true)
					}
				},
			})
		}

		if doc.MarkdownPreview && IsMarkdownPath(doc.FilePath) {
			ui.Scroll(c).Fill().Children(func() {
				ui.Column(c).FillWidth().Padding(20, 28).Children(func() {
					doc.MD.Theme = p.MarkdownTheme()
					markdown.View(c, doc.State.Buffer.String(), &doc.MD).FillWidth()
				})
			})
			return
		}
		editor.View(c, &doc.State).Fill()
	})
}
