package icons

import "github.com/egoist/mygo/ui"

const (
	lucideOpen  = `<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round">`
	lucideClose = `</svg>`
)

func lucideSVG(shapes string) *ui.SVG {
	return ui.MustParseSVG([]byte(lucideOpen + shapes + lucideClose))
}
