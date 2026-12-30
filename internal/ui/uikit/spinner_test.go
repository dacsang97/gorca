package uikit

import (
	"testing"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Even off the pixel grid the moving dots must stay inside the same centered slot.
func TestSpinnerStaysCentered(t *testing.T) {
	SetAnimationsActive(true)
	t.Cleanup(func() { SetAnimationsActive(true) })
	tt := ui.NewTester(func() {
		ui.Column().Style(style.Width(40), style.Height(40), style.Padding(14.5), style.Background(style.RGB(255, 255, 255))).Children(func() {
			Spinner(11, style.RGB(255, 0, 0))
		})
	}, 40, 40)
	tt.Frame()
	for frame := range brailleFrames {
		img := tt.Image()
		ink := false
		for y := range img.Bounds().Dy() {
			for x := range img.Bounds().Dx() {
				if img.RGBAAt(x, y).G >= 247 {
					continue
				}
				ink = true
				if x < 17 || x > 22 || y < 15 || y > 24 {
					t.Fatalf("frame %d: dot outside centered slot at %d,%d", frame, x, y)
				}
			}
		}
		if !ink {
			t.Fatalf("frame %d is blank", frame)
		}
		tt.Advance(brailleStep)
	}
	clean(t, tt)
}
