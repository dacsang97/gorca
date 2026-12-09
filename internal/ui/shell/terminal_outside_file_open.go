package shell

import (
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
)

// viewOnlyExtensions are file types the OS opens in a viewer (Preview, a text
// viewer, the browser for SVG). Anything else — .command, .app, .pkg, scripts —
// could run code when opened, so a terminal link to it only reveals the file.
var viewOnlyExtensions = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true,
	".bmp": true, ".tif": true, ".tiff": true, ".heic": true, ".svg": true,
	".pdf": true, ".txt": true, ".log": true, ".md": true, ".json": true, ".csv": true,
}

func isViewOnlyFile(absPath string) bool {
	return viewOnlyExtensions[strings.ToLower(filepath.Ext(absPath))]
}

// openLocalFileOutsideWorkspace handles a terminal file link whose target lives
// on this machine but outside every registered workspace (e.g. a screenshot an
// agent saved under $TMPDIR). The editor reads only workspace files, so the
// file is handed to the OS: opened when it is view-only, revealed otherwise.
func openLocalFileOutsideWorkspace(absPath string, openPath func(string) error, reveal func(string)) error {
	if isViewOnlyFile(absPath) {
		return openPath(absPath)
	}
	reveal(absPath)
	return nil
}

func (a *App) openTerminalFileOutsideWorkspace(wtID, absPath string) {
	cl := a.Client()
	local := cl != nil && cl.Local != nil && a.Store.Snapshot().WorktreeByID[wtID].HostKind == "local"
	if !local {
		a.PostToast("Cannot open " + filepath.Base(absPath) + ": it is outside the workspace on a remote host")
		return
	}
	if err := openLocalFileOutsideWorkspace(absPath, mygo.Shell.OpenPath, mygo.Shell.ShowItemInFolder); err != nil {
		a.PostToast("Open failed: " + err.Error())
	}
}
