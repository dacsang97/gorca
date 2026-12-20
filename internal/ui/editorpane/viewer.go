package editorpane

import (
	"fmt"
	"path"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/ui"
)

// IsImagePath reports whether a file is an image the viewer decodes: the
// formats ui.DecodeBitmap reads (PNG, JPEG, GIF's first frame, WebP, BMP) and SVG.
func IsImagePath(filePath string) bool {
	switch strings.ToLower(path.Ext(filePath)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp", ".svg":
		return true
	}
	return false
}

// IsMarkdownPath reports whether a file opens with the Markdown preview.
func IsMarkdownPath(filePath string) bool {
	switch strings.ToLower(path.Ext(filePath)) {
	case ".md", ".markdown", ".mdx":
		return true
	}
	return false
}

// NewImageDocState decodes image bytes once for the viewer. A file that does
// not decode becomes a load error, not a text buffer of its bytes.
func NewImageDocState(worktreeID, filePath string, data []byte) *DocState {
	doc := &DocState{WorktreeID: worktreeID, FilePath: filePath, SizeBytes: int64(len(data))}
	if strings.EqualFold(path.Ext(filePath), ".svg") {
		svg, err := ui.ParseSVG(data)
		if err != nil {
			doc.LoadError = "Could not read SVG: " + err.Error()
			return doc
		}
		doc.Image = svg
		doc.ImageW, doc.ImageH = svg.Size()
		return doc
	}
	bm, err := ui.DecodeBitmap(data)
	if err != nil {
		doc.LoadError = "Could not decode image: " + err.Error()
		return doc
	}
	w, h := bm.Size()
	doc.Image = bm
	doc.ImageW, doc.ImageH = float32(w), float32(h)
	return doc
}

func renderImage(c *ui.Context, doc *DocState, p theme.Palette) {
	ui.Column(c).Fill().Background(p.BgPanel).Children(func() {
		uikit.Toolbar(c, p, func() {
			ui.Icon(c, icons.FileSVG(doc.FilePath, p.IsDark)).TextColor(p.TextMuted).Size(15, 15).Shrink(0)
			ui.Text(c, doc.FilePath).FontSize(theme.FontSM).TextColor(p.TextSecondary).
				SingleLine().Grow(1).MinWidth(0).Ellipsis("…")
			if doc.ImageW > 0 && doc.ImageH > 0 {
				uikit.Tag(c, fmt.Sprintf("%.0f × %.0f", doc.ImageW, doc.ImageH), p, uikit.TagProps{Tabular: true})
			}
			if doc.ReadOnly {
				uikit.Tag(c, "Read-only", p, uikit.TagProps{})
			}
			label := "Actual Size"
			if doc.ImageActualSize {
				label = "Fit"
			}
			if uikit.Button(c, label, p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() {
				doc.ImageActualSize = !doc.ImageActualSize
			}
		})
		if doc.ImageActualSize {
			ui.ScrollBoth(c).Fill().Children(func() {
				ui.Column(c).Padding(16).Children(func() {
					ui.Image(c, doc.Image).Size(doc.ImageW, doc.ImageH).Shrink(0)
				})
			})
			return
		}
		// ScaleDown keeps small screenshots at their own size and fits large ones.
		ui.Column(c).Fill().Padding(16).Center().Children(func() {
			ui.Image(c, doc.Image).Fill().Fit(ui.ScaleDown)
		})
	})
}

func markdownModeToggle(c *ui.Context, doc *DocState, p theme.Palette) {
	label := "Preview"
	if doc.MarkdownPreview {
		label = "Source"
	}
	if uikit.Button(c, label, p, uikit.ButtonProps{Variant: uikit.BtnGhost, Size: theme.SizeSM}).Clicked() {
		doc.MarkdownPreview = !doc.MarkdownPreview
	}
}
