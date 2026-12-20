package icons

import "github.com/egoist/mygo/ui"

func lucideSVG(shapes string) *ui.SVG {
	return lucideStroke(shapes, "2")
}

// AppRailButton uses 1.75 strokes at 15px, lighter than regular controls.
func railSVG(shapes string) *ui.SVG {
	return lucideStroke(shapes, "1.75")
}

func lucideStroke(shapes, width string) *ui.SVG {
	return ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="` + width + `" stroke-linecap="round" stroke-linejoin="round">` + shapes + `</svg>`))
}
