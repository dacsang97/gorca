package chatpane

import (
	"bytes"
	"errors"
	"image"
	"io"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	_ "golang.org/x/image/webp" // DecodeBitmap
)

const (
	// sentPictureSize and draftPictureSize are Orca's tiles in a message and in the composer.
	sentPictureSize  float32 = 80
	draftPictureSize float32 = 56
	// thumbnailSide is the longer side a tile's picture is kept at, which fills it at 2x up to an
	// aspect of 2.4; viewerSide is the viewer's.
	thumbnailSide = 384
	viewerSide    = 4096
	// keptPictures is how many thumbnails a chat keeps for rows that come back into view.
	keptPictures = 64
	// maxPictureBytes is the host's limit on an attachment.
	maxPictureBytes = 50 << 20
	// maxPicturePixels keeps a small file that claims a huge picture from taking the memory.
	maxPicturePixels = 100_000_000
)

// isPicture says a file shows as a thumbnail: the types an agent reads inline.
func isPicture(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp":
		return !strings.Contains(name, "://")
	}
	return false
}

// pictureName is the file name in a path of either kind of host.
func pictureName(file string) string { return path.Base(strings.ReplaceAll(file, `\`, "/")) }

// pictureCache keeps the thumbnails last read, by path. Only the UI thread touches it.
type pictureCache struct {
	byPath map[string]*ui.Bitmap
	order  []string
}

func (c *pictureCache) add(file string, pic *ui.Bitmap) {
	if c.byPath == nil {
		c.byPath = map[string]*ui.Bitmap{}
	}
	if c.byPath[file] == nil {
		c.order = append(c.order, file)
	}
	c.byPath[file] = pic
	if len(c.order) > keptPictures {
		delete(c.byPath, c.order[0])
		c.order = slices.Delete(c.order, 0, 1)
	}
}

// pictureState is a picture being read: neither field is set until it came.
type pictureState struct {
	pic    *ui.Bitmap
	failed bool
}

// pictureReads bounds the pictures read and decoded at once.
var pictureReads = make(chan struct{}, 3)

func decodePicture(data []byte, side int) (*ui.Bitmap, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > maxPicturePixels/cfg.Height {
		return nil, errors.New("the picture is too large to show")
	}
	return ui.DecodeBitmapScaled(data, side)
}

// loadPicture reads a picture off the UI thread for the element being made, unless held already
// has it; got takes what was read. again reads it once more after a failure.
func (v *view) loadPicture(held *ui.Bitmap, side int, read func() ([]byte, error), got func(*ui.Bitmap)) (state *ui.Signal[pictureState], again func()) {
	state = ui.NewSignal(pictureState{pic: held})
	gone := false
	ui.OnCleanup(func() { gone = true })
	start := func() {
		go func() {
			pictureReads <- struct{}{}
			data, err := read()
			var pic *ui.Bitmap
			if err == nil {
				pic, err = decodePicture(data, side)
			}
			<-pictureReads
			v.c.Post(func() {
				if err == nil && got != nil {
					got(pic)
				}
				if !gone {
					state.Set(pictureState{pic: pic, failed: err != nil})
				}
			})
		}()
	}
	if held == nil {
		start()
	}
	return state, func() {
		state.Set(pictureState{})
		start()
	}
}

// pictureTile is a square button showing a picture cropped to fill it. While the picture is not
// there it keeps its size, so rows do not move as pictures come.
func (v *view) pictureTile(size float32, name string, state *ui.Signal[pictureState], problem string, open, again func()) {
	p := v.p
	label := func() string {
		if state.Get().failed {
			return "Preview unavailable: " + name
		}
		return "View image: " + name
	}
	edge := p.BorderSubtle
	tip := name
	if problem != "" {
		edge, tip = p.DangerBorder, name+": "+problem
	}
	lit := style.BorderColor(p.BorderStrong)
	ui.ButtonBase().Label(label).Tooltip(tip).
		Style(style.Width(size), style.Height(size), style.NoShrink(true), style.Overflow(style.Clip), style.Radius(theme.RadiusMD),
			style.Background(p.ChatCanvas), style.BorderWidth(1), style.BorderColor(edge), style.Align(style.Center), style.Justify(style.Center),
			style.Cursor(style.CursorZoomIn), style.Hover(lit), style.FocusVisible(lit)).
		OnClick(func() {
			if state.Peek().failed {
				again()
				return
			}
			open()
		}).
		Children(func() {
			ui.DynamicOn(state.Get, func(at pictureState) {
				if at.pic != nil {
					pic := ui.Image(at.pic).Fit(ui.Cover)
					pic.Style(style.Width(style.Fill), style.Height(style.Fill))
					if problem != "" {
						pic.Style(style.Opacity(.55))
					}
					return
				}
				ui.Column().Style(style.Width(style.Fill), style.Padding(0, 6), style.Gap(4), style.Align(style.Center)).Children(func() {
					glyph := icons.ChatPicture
					if at.failed {
						glyph = icons.CircleX
					}
					ui.Icon(glyph).Style(style.Width(16), style.Height(16), style.TextColor(p.TextMuted), style.NoShrink(true))
					if at.failed && size >= sentPictureSize {
						ui.Text("Preview unavailable").Style(style.FontSize(theme.FontXS), style.TextColor(p.TextMuted), style.TextAlign(style.Center))
					}
				})
			})
		})
}

// renderSentPicture shows a file a message carries: a thumbnail read from the host, which opens
// the picture, or the file's name for one that is no picture.
func (v *view) renderSentPicture(file string) {
	name := pictureName(file)
	if v.cb.ReadPicture == nil || !isPicture(file) {
		uikit.Tag(name, v.p, uikit.TagProps{Icon: icons.ChatPicture, Outlined: true})
		return
	}
	read := func() ([]byte, error) { return v.cb.ReadPicture(file) }
	kept := &v.s.pictures
	state, again := v.loadPicture(kept.byPath[file], thumbnailSide, read, func(pic *ui.Bitmap) { kept.add(file, pic) })
	v.pictureTile(sentPictureSize, name, state, "", func() { v.showPicture(name, read) }, again)
}

// renderDraftPicture shows a picture the next message carries, with a button that removes it.
// problem is why it could not be sent.
func (v *view) renderDraftPicture(att PendingAttachment, problem string, remove func()) {
	p := v.p
	read := func() ([]byte, error) { return readPending(att) }
	var held *ui.Bitmap
	if att.State != nil {
		held = att.State.thumbnail
	}
	ui.Box().Style(style.Position(style.Relative), style.Width(draftPictureSize), style.Height(draftPictureSize), style.NoShrink(true)).Children(func() {
		state, again := v.loadPicture(held, thumbnailSide, read, func(pic *ui.Bitmap) {
			if att.State != nil {
				att.State.thumbnail = pic
			}
		})
		v.pictureTile(draftPictureSize, att.Name, state, problem, func() { v.showPicture(att.Name, read) }, again)
		lit := style.Of(style.Background(p.FillSecondary), style.TextColor(p.TextPrimary))
		ui.ButtonBase().Label("Remove "+att.Name).
			Style(style.Position(style.Absolute), style.Top(-6), style.Right(-6), style.Width(16), style.Height(16), style.Radius(theme.RadiusPill),
				style.Align(style.Center), style.Justify(style.Center), style.Cursor(style.CursorPointer),
				style.Background(p.BgElevated), style.BorderWidth(1), style.BorderColor(p.BorderStrong), style.TextColor(p.TextMuted), style.Hover(lit), style.FocusVisible(lit)).
			OnClick(remove).
			Children(func() { ui.Icon(icons.Close).Style(style.Width(10), style.Height(10)) })
	})
}

// readPending is the content of a file waiting in the composer.
func readPending(att PendingAttachment) ([]byte, error) {
	if att.Path == "" {
		return att.Data, nil
	}
	f, err := os.Open(att.Path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxPictureBytes+1))
	if err == nil && len(data) > maxPictureBytes {
		err = errors.New("the picture is too large to show")
	}
	return data, err
}

// pictureViewer is the picture a pane shows large, over the window.
type pictureViewer struct {
	open *ui.Signal[bool]
	name string
	read func() ([]byte, error)
}

func (v *view) showPicture(name string, read func() ([]byte, error)) {
	v.viewer.name, v.viewer.read = name, read
	v.viewer.open.Set(true)
}

// renderPictureViewer makes the pane's viewer, shown by showPicture. Esc, its close button and a
// press outside it or on the picture close it.
func (v *view) renderPictureViewer() {
	p := v.p
	v.viewer.open = ui.NewSignal(false)
	ui.DialogBase(v.viewer.open, func(backdrop, panel ui.Element) {
		name, read := v.viewer.name, v.viewer.read
		dismiss := func() { v.viewer.open.Set(false) }
		backdrop.Style(style.Padding(theme.Space6), style.Background(p.BgMask))
		panel.Label("Image: "+name).Style(style.Direction(style.Vertical), style.Width(style.Fill), style.Height(style.Fill), style.Radius(theme.RadiusLG), style.Overflow(style.Clip),
			style.Background(p.BgElevated), style.TextColor(p.TextPrimary), theme.DialogTransition, p.Elevate(theme.ElevationDialog))
		ui.Row().Style(style.Width(style.Fill), style.Padding(10, 12, 10, 16), style.Gap(theme.Space2), style.Align(style.Center), style.NoShrink(true)).Children(func() {
			ui.Text(name).Style(style.Grow(1), style.MinWidth(0), style.FontSize(theme.FontBase), style.FontWeight(style.Weight(theme.WeightMedium)), style.SingleLine(true))
			uikit.ActionIcon(icons.Close, p, uikit.ActionIconProps{BoxSize: 26, GlyphSize: 14, Title: "Close"}).OnClick(dismiss)
		})
		theme.HDivider(p.BorderSubtle)
		state, again := v.loadPicture(nil, viewerSide, read, nil)
		ui.Column().Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(0), style.Padding(theme.Space4), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
			ui.DynamicOn(state.Get, func(at pictureState) {
				switch {
				case at.pic != nil:
					ui.Image(at.pic).Fit(ui.ScaleDown).Label(name).
						Style(style.Width(style.Fill), style.Height(style.Fill), style.Cursor(style.CursorZoomOut)).OnClick(dismiss)
				case at.failed:
					uikit.EmptyState(icons.ChatPicture, "Preview unavailable", name, "Try again", p, again)
				default:
					uikit.Spinner(20, p.TextMuted)
				}
			})
		})
	})
}
