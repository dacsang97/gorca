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
)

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
