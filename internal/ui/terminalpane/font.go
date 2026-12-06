package terminalpane

import (
	_ "embed"
	"log"
	"runtime"
	"sync"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

const terminalSymbolsFamily = "GOrca Terminal Symbols"

//go:embed SymbolsNerdFontMono-Regular.ttf
var terminalSymbols []byte

var registerTerminalSymbols = sync.OnceFunc(func() {
	if err := ui.RegisterFont(terminalSymbols, terminalSymbolsFamily); err != nil {
		log.Printf("gorca/term: register Nerd Font symbols: %v", err)
	}
})

func terminalFont(size int) terminal.Font {
	registerTerminalSymbols()
	f := terminal.Font{Family: "monospace, " + terminalSymbolsFamily, Size: float32(size)}
	if runtime.GOOS == "darwin" {
		// On macOS Orca resolves its fallback to Menlo. Naming the face
		// also prevents Core Text's generic monospace fallback from taking
		// private-use characters before the bundled Nerd glyphs.
		f.Family = "Menlo, " + terminalSymbolsFamily
		// Orca's WebGL grid at 14 px is 8×16 DIPs. MyGo otherwise rounds
		// Menlo's 8.43×16.30 metrics up; trim the grid, not the glyphs.
		f.CellWidth = 0.95
		f.LineHeight = 0.98
	}
	return f
}
