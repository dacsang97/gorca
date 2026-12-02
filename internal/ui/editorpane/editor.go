package editorpane

import (
	"fmt"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

const MaxEditableBytes = 5 * 1024 * 1024 // 5 MiB safety guard

// DocState holds one open editable file buffer in a split-tree tab.
type DocState struct {
	WorktreeID   string
	FilePath     string
	State        editor.State
	SavedVersion uint64
	ExpectedHash string
	ExpectedMtm  int64
	IsBinary     bool
	SizeBytes    int64
	ConflictOpen bool
	LoadError    string
}

func NewDocState(worktreeID, filePath, content, hash string, mtimeMs int64, isBinary bool, sizeBytes int64) *DocState {
	doc := &DocState{
		WorktreeID:   worktreeID,
		FilePath:     filePath,
		ExpectedHash: hash,
		ExpectedMtm:  mtimeMs,
		IsBinary:     isBinary || sizeBytes > MaxEditableBytes,
		SizeBytes:    sizeBytes,
	}
	if !doc.IsBinary {
		buf := editor.NewBuffer(content)
		if lang := editor.LanguageFor(filePath); lang != nil {
			buf.SetLanguage(lang)
		}
		doc.State = editor.State{
			Buffer: buf,
		}
		doc.SavedVersion = buf.Version()
	}
	return doc
}

func (d *DocState) Dirty() bool {
	if d == nil || d.State.Buffer == nil || d.IsBinary {
		return false
	}
	return d.State.Buffer.Version() != d.SavedVersion
}

func (d *DocState) MarkSaved(newHash string, newMtimeMs int64) {
	if d == nil || d.State.Buffer == nil {
		return
	}
	d.SavedVersion = d.State.Buffer.Version()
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
	Palette     theme.Palette
	OnSave      func(doc *DocState, forceOverwrite bool)
	OnReload    func(doc *DocState)
}

func Render(c *ui.Context, doc *DocState, cb Callbacks) {
	p := cb.Palette
	if doc == nil {
		ui.Column(c).Fill().Padding(16).Background(p.BgPanel).Children(func() {
			ui.Text(c, "No file open").FontSize(13).TextColor(p.TextMuted)
		})
		return
	}

	if doc.LoadError != "" {
		ui.Column(c).Fill().Padding(16).Gap(8).Background(p.BgPanel).Children(func() {
			ui.Text(c, "Could not load "+doc.FilePath).FontSize(13).FontWeight(600).TextColor(p.Danger)
			ui.Text(c, doc.LoadError).FontSize(12).TextColor(p.TextSecondary)
		})
		return
	}

	if doc.IsBinary {
		ui.Column(c).Fill().Padding(20).Gap(8).Background(p.BgPanel).Children(func() {
			ui.Text(c, doc.FilePath).FontSize(14).FontWeight(600).TextColor(p.TextPrimary)
			ui.Text(c, fmt.Sprintf("Binary or large file (%d bytes) — text editing disabled to keep UI responsive.", doc.SizeBytes)).
				FontSize(12).TextColor(p.TextMuted)
		})
		return
	}

	if c.Shortcut(ui.Cmd, ui.KeyS) && cb.OnSave != nil {
		cb.OnSave(doc, false)
	}

	ui.Column(c).Fill().Background(p.BgPanel).Children(func() {
		// Breadcrumb & save bar (clean hairline instead of 4-sided box border)
		ui.Row(c).FillWidth().Height(30).PaddingX(12).Gap(8).Background(p.BgPanel).Children(func() {
			ui.Text(c, doc.FilePath).FontSize(11.5).TextColor(p.TextMuted).SingleLine().FillWidth()
			if doc.Dirty() {
				ui.Box(c).PaddingX(6).PaddingY(2).Radius(4).Background(p.WarningSoft).Children(func() {
					ui.Text(c, "Modified").FontSize(10).FontWeight(600).TextColor(p.Warning)
				})
			}
			saveBtn := ui.ButtonBase(c).PaddingX(8).PaddingY(3).Radius(5)
			if doc.Dirty() {
				saveBtn.Background(p.AccentSoft)
			} else if saveBtn.Hovered() {
				saveBtn.Background(p.BgHover)
			}
			saveBtn.Children(func() {
				col := p.TextSecondary
				if doc.Dirty() {
					col = p.Accent
				}
				ui.Text(c, "Save ⌘S").FontSize(11).FontWeight(500).TextColor(col)
			})
			if saveBtn.Clicked() && cb.OnSave != nil {
				cb.OnSave(doc, false)
			}
		})
		theme.HDivider(c, p.BorderSubtle)

		// Conflict banner if files.writeIfUnchanged detected concurrent disk edit (e.g. by an agent)
		if doc.ConflictOpen {
			ui.Row(c).FillWidth().Padding(8).Gap(8).Background(p.BgSurfaceAlt).Border(1, p.Danger).Children(func() {
				ui.Text(c, "File changed on disk since open — choose Reload or Overwrite to avoid silent data loss.").
					FontSize(11).TextColor(p.Danger).FillWidth()
				if ui.Button(c, "Reload from Disk").Clicked() && cb.OnReload != nil {
					cb.OnReload(doc)
				}
				if ui.PrimaryButton(c, "Overwrite").Clicked() && cb.OnSave != nil {
					cb.OnSave(doc, true)
				}
			})
		}

		editor.View(c, &doc.State).Fill()
	})
}
