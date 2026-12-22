package browserhost

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/orcarpc"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestBackgroundWebViewDoesNotCoverDesktopProjectSwitcher(t *testing.T) {
	// Tester models the native hit region without opening a native window.
	wv := &ui.TestWebView{}
	pages := ui.NewSignalFunc([]backgroundPage{{id: "mobile-page", view: wv, width: 390, height: 680}}, nil)
	renderPage := func() { renderBackgroundPages(pages.Get) }
	// Without a foreground hit covering the corner (e.g. during a window
	// transition), the capture-only page must still stay out of the project area.
	bare := ui.NewTester(renderPage, 800, 720)
	if bare.WebViewAt(ui.Point{X: 120, Y: 100}) != nil {
		t.Error("background WebView takes native clicks in the project sidebar area")
	}

	changedProject := ui.NewSignal(false)
	tt := ui.NewTester(func() {
		renderPage()
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(s.RGB(15, 23, 42))).Children(func() {
			ui.Column().Style(s.Width(250)).Children(func() {
				ui.Button("Project B").OnClick(func() {
					changedProject.Set(true)
				})
			})
			ui.Show(changedProject, func() { ui.Text("Project B workspace") })
		})
	}, 800, 720)
	project, ok := tt.Find("Project B")
	if !ok {
		t.Fatal("desktop project button is missing")
	}
	x, y := project.X+project.W/2, project.Y+project.H/2
	if _, _, _, a := tt.Image().At(int(x), int(y)).RGBA(); a != 0xffff {
		t.Error("background WebView punched a visible hole over the desktop project button")
	}
	if tt.WebViewAt(ui.Point{X: x, Y: y}) != nil {
		t.Error("background WebView takes native clicks over the desktop project button")
	}
	if err := tt.Click("Project B"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("Project B workspace") {
		t.Fatal("clicking the project button did not switch the workspace")
	}
	made := tt.Stats().Made
	pages.Set([]backgroundPage{{id: "mobile-page", view: wv, width: 800, height: 600}})
	tt.Frame()
	if n := tt.Stats().Made; n != made {
		t.Errorf("a new capture size remade the page's view: %d elements", n-made)
	}
	if u, o, st := tt.Untracked(), tt.OwnedWrites(), tt.StaticEffects(); len(u)+len(o)+len(st) > 0 {
		t.Errorf("untracked=%v owned=%v static=%v", u, o, st)
	}
}

func TestDOMScriptBuildersAndViewportParser(t *testing.T) {
	m := parseDOMViewportMetrics(`{"scrollX":12,"scrollY":340,"innerWidth":640,"innerHeight":480,"dpr":2,"title":"Demo","href":"http://127.0.0.1:3000"}`)
	if m.InnerWidth != 640 || m.InnerHeight != 480 || m.ScrollY != 340 || m.DPR != 2 || m.Title != "Demo" {
		t.Fatalf("unexpected parsed viewport metrics: %+v", m)
	}
	for name, js := range map[string]string{
		"metrics": buildViewportMetricsJS(),
		"click":   buildClickJS(100, 120, 14, "left"),
		"pointer": buildPointerEventJS("move", 50, 60, "left"),
		"wheel":   buildWheelJS(80, 90, 0, 240),
		"insert":  buildInsertTextJS("hello \"quote\""),
		"key":     buildKeypressJS("Enter", []string{"meta"}),
	} {
		if !strings.Contains(js, "=>") {
			t.Fatalf("builder %s returned unexpected script: %s", name, js)
		}
	}
}

func TestTranscodeCapturedPNGAndScreencastWireFrame(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 1600, 1000))
	for y := 0; y < 1000; y++ {
		for x := 0; x < 1600; x++ {
			src.SetNRGBA(x, y, color.NRGBA{R: 225, G: 29, B: 72, A: 255})
		}
	}
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, src); err != nil {
		t.Fatal(err)
	}

	jpgBytes, outW, outH, err := TranscodeCapturedPNG(pngBuf.Bytes(), "jpeg", 72, 800, 600)
	if err != nil {
		t.Fatalf("TranscodeCapturedPNG: %v", err)
	}
	if outW != 800 || outH != 500 {
		t.Fatalf("downscaled size = %dx%d, want 800x500", outW, outH)
	}
	decodedImg, err := jpeg.Decode(bytes.NewReader(jpgBytes))
	if err != nil {
		t.Fatalf("jpeg.Decode: %v", err)
	}
	if decodedImg.Bounds().Dx() != 800 || decodedImg.Bounds().Dy() != 500 {
		t.Fatalf("decoded JPEG bounds = %v, want 800x500", decodedImg.Bounds())
	}

	meta := orcarpc.BrowserScreencastFrameMeta{
		OffsetTop:       0,
		PageScaleFactor: 1,
		DeviceWidth:     1280,
		DeviceHeight:    800,
		ImageWidth:      outW,
		ImageHeight:     outH,
		ScrollOffsetX:   0,
		ScrollOffsetY:   240,
		Timestamp:       1733712000.125,
		ZoomFactor:      1,
	}
	wire, err := orcarpc.EncodeBrowserScreencastFrame(7, "jpeg", meta, jpgBytes)
	if err != nil {
		t.Fatalf("EncodeBrowserScreencastFrame: %v", err)
	}
	if wire[0] != 0x62 || wire[1] != 1 || wire[2] != 1 || wire[3] != 1 {
		t.Fatalf("unexpected 0x62 header bytes: %v", wire[:16])
	}
	parsed, err := orcarpc.DecodeBrowserScreencastFrame(wire)
	if err != nil {
		t.Fatalf("DecodeBrowserScreencastFrame: %v", err)
	}
	if parsed.Seq != 7 || parsed.Format != "jpeg" || parsed.Metadata.ImageWidth != 800 || parsed.Metadata.ScrollOffsetY != 240 || !bytes.Equal(parsed.Image, jpgBytes) {
		t.Fatalf("round-trip screencast frame mismatch: seq=%d fmt=%s meta=%+v", parsed.Seq, parsed.Format, parsed.Metadata)
	}
}
