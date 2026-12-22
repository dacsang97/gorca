package uikit

import (
	"image"
	"math"
	"testing"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// A spinner box laid out off the pixel grid must turn around its own center:
// the arc's fitted circle center stays at the box center as the arc turns.
func TestSpinnerTurnsAroundItsCenter(t *testing.T) {
	SetAnimationsActive(true)
	t.Cleanup(func() { SetAnimationsActive(true) })
	const (
		pad  = 14.5
		size = 11
	)
	wantX, wantY := float64(pad)+float64(size)/2, float64(pad)+float64(size)/2
	tt := ui.NewTester(func() {
		ui.Current().SetTheme(ui.LightTheme())
		ui.Column().Style(style.Width(40), style.Height(40), style.Padding(pad), style.Background(style.RGB(255, 255, 255))).Children(func() {
			Spinner(size, style.RGB(255, 0, 0))
		})
	}, 40, 40)
	tt.Frame()
	for range 12 {
		cx, cy := spinnerCircleCenter(t, tt.Image())
		if math.Hypot(cx-wantX, cy-wantY) > 0.2 {
			t.Fatalf("spinner center = (%.3f, %.3f), want (%.3f, %.3f)", cx, cy, wantX, wantY)
		}
		tt.Advance(spinTurn / 12)
	}
}

// spinnerCircleCenter fits the circle through the spinner's ink, in pixels.
func spinnerCircleCenter(t *testing.T, img *image.RGBA) (float64, float64) {
	t.Helper()
	type point struct{ x, y, w float64 }
	var pts []point
	b := img.Bounds()
	for y := range b.Dy() {
		for x := range b.Dx() {
			w := 255 - float64(img.RGBAAt(x, y).G)
			if w > 8 {
				pts = append(pts, point{float64(x) + 0.5, float64(y) + 0.5, w})
			}
		}
	}
	if len(pts) < 8 {
		t.Fatalf("spinner painted %d ink pixels, want an arc", len(pts))
	}
	// Algebraic least-squares circle fit: x² + y² + A·x + B·y + C = 0.
	var m [3][3]float64
	var rhs [3]float64
	for _, p := range pts {
		z := p.x*p.x + p.y*p.y
		row := [3]float64{p.x, p.y, 1}
		for i := range 3 {
			rhs[i] -= p.w * row[i] * z
			for j := range 3 {
				m[i][j] += p.w * row[i] * row[j]
			}
		}
	}
	det := func(a [3][3]float64) float64 {
		return a[0][0]*(a[1][1]*a[2][2]-a[1][2]*a[2][1]) -
			a[0][1]*(a[1][0]*a[2][2]-a[1][2]*a[2][0]) +
			a[0][2]*(a[1][0]*a[2][1]-a[1][1]*a[2][0])
	}
	d := det(m)
	solve := func(col int) float64 {
		c := m
		for i := range 3 {
			c[i][col] = rhs[i]
		}
		return det(c) / d
	}
	return -solve(0) / 2, -solve(1) / 2
}
