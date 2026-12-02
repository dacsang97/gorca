package icons

import (
	"embed"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"
)

//go:embed files/*.svg
var fileIconFiles embed.FS

type fileIconPair struct {
	dark  *ui.SVG
	light *ui.SVG
}

var fileIcons = loadFileIcons()

type iconTheme struct {
	file, folder, folderOpen, symlink string
	names, extensions, folders        map[string]string
}

func loadFileIcons() map[string]fileIconPair {
	entries, err := fileIconFiles.ReadDir("files")
	if err != nil {
		panic("gorca/icons: read embedded file icons: " + err.Error())
	}
	out := make(map[string]fileIconPair, len(entries)/2)
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".svg" {
			continue
		}
		name := strings.TrimSuffix(entry.Name(), ".svg")
		light := strings.HasSuffix(name, "_light")
		if light {
			name = strings.TrimSuffix(name, "_light")
		}
		data, err := fileIconFiles.ReadFile("files/" + entry.Name())
		if err != nil {
			panic("gorca/icons: read embedded file icon " + name + ": " + err.Error())
		}
		pair := out[name]
		if light {
			pair.light = ui.MustParseSVG(data)
		} else {
			pair.dark = ui.MustParseSVG(data)
		}
		out[name] = pair
	}
	return out
}

func fileIconSVG(name string, dark bool) *ui.SVG {
	pair, ok := fileIcons[name]
	if !ok {
		pair = fileIcons[fileIconTheme.file]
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
