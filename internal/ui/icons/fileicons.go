package icons

import (
	"strings"

	"github.com/egoist/mygo/ui"
)

// FileSVG follows Orca's exact-name, special prefix, then extension precedence.
// Lucide uses currentColor, so the caller supplies the theme ink via ui.Icon.
func FileSVG(path string, _ bool) *ui.SVG {
	name := strings.ToLower(path[strings.LastIndexAny(path, "/\\")+1:])
	if icon := fileByName[name]; icon != nil {
		return icon
	}
	switch {
	case name == ".env" || strings.HasPrefix(name, ".env."):
		return fileLock
	case name == "dockerfile" || strings.HasPrefix(name, "dockerfile."):
		return fileCog
	case name == "makefile" || strings.HasPrefix(name, "makefile."):
		return fileTerminal
	}
	for _, ext := range []string{"tar.bz2", "tar.gz", "tar.xz"} {
		if strings.HasSuffix(name, "."+ext) {
			return fileByExtension[ext]
		}
	}
	if dot := strings.LastIndexByte(name, '.'); dot > 0 {
		if icon := fileByExtension[name[dot+1:]]; icon != nil {
			return icon
		}
	}
	return File
}

func FolderSVG(_ string, open, _ bool) *ui.SVG {
	if open {
		return folderOpen
	}
	return Folder
}
