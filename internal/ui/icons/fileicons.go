package icons

import (
	"embed"
	"path/filepath"
	"strings"
	"sync"

	"github.com/egoist/mygo/ui"
)

//go:embed files/*.svg
var fileIconFiles embed.FS

type fileIconPair struct {
	dark  *ui.SVG
	light *ui.SVG
}

var (
	fileIconMu    sync.RWMutex
	fileIconCache = make(map[string]fileIconPair)
)

type iconTheme struct {
	file, folder, folderOpen, symlink string
	names, extensions, folders        map[string]string
}

func loadFileIconPair(name string) (fileIconPair, bool) {
	var pair fileIconPair
	found := false
	if data, err := fileIconFiles.ReadFile("files/" + name + ".svg"); err == nil {
		pair.dark = ui.MustParseSVG(data)
		found = true
	}
	if data, err := fileIconFiles.ReadFile("files/" + name + "_light.svg"); err == nil {
		pair.light = ui.MustParseSVG(data)
		found = true
	}
	return pair, found
}

func fileIconSVG(name string, dark bool) *ui.SVG {
	fileIconMu.RLock()
	pair, ok := fileIconCache[name]
	fileIconMu.RUnlock()
	if !ok {
		loaded, found := loadFileIconPair(name)
		if !found && name != fileIconTheme.file {
			return fileIconSVG(fileIconTheme.file, dark)
		}
		fileIconMu.Lock()
		if existing, exists := fileIconCache[name]; exists {
			pair = existing
		} else {
			fileIconCache[name] = loaded
			pair = loaded
		}
		fileIconMu.Unlock()
	}
	if !dark && pair.light != nil {
		return pair.light
	}
	return pair.dark
}

func (t *iconTheme) fileIconOf(name string) string {
	base := strings.ToLower(filepath.Base(name))
	if icon, ok := t.names[base]; ok {
		return icon
	}
	for dot := strings.IndexByte(base, '.'); dot >= 0; {
		if icon, ok := t.extensions[base[dot+1:]]; ok {
			return icon
		}
		next := strings.IndexByte(base[dot+1:], '.')
		if next < 0 {
			break
		}
		dot += next + 1
	}
	return t.file
}

func (t *iconTheme) folderIconOf(name string, open bool) string {
	base := strings.ToLower(filepath.Base(name))
	if icon, ok := t.folders[base]; ok {
		return icon
	}
	if open {
		return t.folderOpen
	}
	return t.folder
}

// FileSVG returns the Pierre multi-color file SVG for name in dark or light mode.
func FileSVG(name string, dark bool) *ui.SVG {
	return fileIconSVG(fileIconTheme.fileIconOf(name), dark)
}

// FolderSVG returns the Pierre multi-color folder SVG for name in dark or light mode.
func FolderSVG(name string, open, dark bool) *ui.SVG {
	return fileIconSVG(fileIconTheme.folderIconOf(name, open), dark)
}
