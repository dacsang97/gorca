package editorpane

import (
	"bytes"
	"fmt"
	"image"
	"path"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"golang.org/x/image/bmp"
	"golang.org/x/image/webp"
)

// IsImagePath reports whether a file is an image the viewer decodes: PNG,
// JPEG, GIF's first frame, WebP, BMP and SVG.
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
	doc := &DocState{WorktreeID: worktreeID, FilePath: filePath, SizeBytes: int64(len(data)), ImageActualSize: ui.NewSignal(false)}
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
	bm, err := decodeBitmap(data)
	if err != nil {
		doc.LoadError = "Could not decode image: " + err.Error()
		return doc
	}
	w, h := bm.Size()
	doc.Image = bm
	doc.ImageW, doc.ImageH = float32(w), float32(h)
	return doc
}

// decodeBitmap adds the formats ui.DecodeBitmap does not read, WebP and BMP.
func decodeBitmap(data []byte) (*ui.Bitmap, error) {
	var img image.Image
	var err error
	switch {
	case len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP":
		img, err = webp.Decode(bytes.NewReader(data))
	case bytes.HasPrefix(data, []byte("BM")):
		img, err = bmp.Decode(bytes.NewReader(data))
	default:
		return ui.DecodeBitmap(data)
	}
	if err != nil {
		return nil, err
	}
	return ui.NewBitmap(img), nil
}

func renderImage(doc *DocState, p theme.Palette) {
	source := func() ui.ImageSource { return doc.Image }
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.BgPanel)).Children(func() {
		uikit.Toolbar(p, func() {
			fileTitle(doc.FilePath, p)
			if doc.ImageW > 0 && doc.ImageH > 0 {
				uikit.Tag(fmt.Sprintf("%.0f × %.0f", doc.ImageW, doc.ImageH), p, uikit.TagProps{Tabular: true})
			}
			if doc.ReadOnly {
				uikit.Tag("Read-only", p, uikit.TagProps{})
			}
			toggle(doc.ImageActualSize, "Fit", "Actual Size", p)
		})
		ui.Show(doc.ImageActualSize, func() {
			ui.ScrollView().Style(s.Overflow(s.ScrollBoth), s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				ui.Column().Style(s.Padding(16)).Children(func() {
					ui.Image(source).Style(s.Width(doc.ImageW), s.Height(doc.ImageH), s.NoShrink(true))
				})
			})
		}, func() {
			// ScaleDown keeps small screenshots at their own size and fits large ones.
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				ui.Image(source).Fit(ui.ScaleDown).Style(s.Width(s.Fill), s.Height(s.Fill))
			})
		})
	})
}
