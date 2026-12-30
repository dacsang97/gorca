package bots

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/dacsang97/gorca/internal/ui/icons"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/dacsang97/gorca/internal/ui/uikit"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

const maxItemFiles = 10

type ItemAttachment struct {
	Name, Path, MimeType string
	Data                 []byte
	Size                 int64
	ModTime              time.Time
	Info                 os.FileInfo
	// Picks of the same file are distinct, including a re-pick during upload.
	pick *itemFileScope
}

type (
	itemFileScope struct{ machine, key string }
	itemFileDraft struct{ files []ItemAttachment }
)

func (d *itemFileDraft) full() bool { return d != nil && len(d.files) >= maxItemFiles }

func (s *State) addItemFiles(scope itemFileScope, picked []ItemAttachment) {
	var current []ItemAttachment
	if d := s.itemFiles[scope]; d != nil {
		current = d.files
	}
	n := min(maxItemFiles-len(current), len(picked))
	if n == 0 {
		return
	}
	if s.itemFiles == nil {
		s.itemFiles = make(map[itemFileScope]*itemFileDraft)
	}
	files := slices.Concat(current, picked[:n])
	for i := len(current); i < len(files); i++ {
		f := &files[i]
		f.pick = &itemFileScope{scope.machine, scope.key}
		if f.Name == "" {
			f.Name = filepath.Base(f.Path)
		}
	}
	s.itemFiles[scope] = &itemFileDraft{files}
	s.Rev.Touch()
}

// ClearItemFiles removes only the picks in the submitted snapshot. The host can
// still be reading that snapshot when the owner edits the next comment.
func (s *State) ClearItemFiles(key string, sent []ItemAttachment) {
	if len(sent) == 0 || sent[0].pick == nil || sent[0].pick.key != key {
		return
	}
	scope := *sent[0].pick
	d := s.itemFiles[scope]
	if d == nil {
		return
	}
	var kept []ItemAttachment
	for _, f := range d.files {
		if !slices.ContainsFunc(sent, func(x ItemAttachment) bool { return x.pick == f.pick }) {
			kept = append(kept, f)
		}
	}
	if len(kept) == 0 {
		delete(s.itemFiles, scope)
	} else {
		s.itemFiles[scope] = &itemFileDraft{kept}
	}
	s.Rev.Touch()
}

func (v *view) itemFileTransfers(dock ui.Element, field *ui.TextAreaElement, scope func() itemFileScope) {
	c := ui.Current()
	paths := func(paths []string) {
		files := make([]ItemAttachment, min(len(paths), maxItemFiles))
		for i := range files {
			files[i].Path = paths[i]
		}
		v.s.addItemFiles(scope(), files)
	}
	dock.OnFileDrop(paths)
	field.OnPaste(func(text string) bool {
		if text != "" || v.s.itemFiles[scope()].full() {
			return false
		}
		data := c.Clipboard().Data(transfer.FileList, transfer.PNG)
		if list, _ := data.Files(); len(list) > 0 {
			paths(list)
			return true
		}
		png, err := data.Read(transfer.PNG)
		if err != nil || len(png) == 0 {
			return false
		}
		v.s.addItemFiles(scope(), []ItemAttachment{{Name: fmt.Sprintf("pasted-%d.png", time.Now().UnixMilli()), MimeType: "image/png", Data: png, Size: int64(len(png))}})
		return true
	})
}

func (v *view) itemFileChips(key string, files []ItemAttachment, focusEditor func()) {
	p := v.p
	ui.Row().Style(fill, style.Wrap(true), style.Gap(5)).Children(func() {
		for i, f := range files {
			ui.Row().Style(style.MaxWidth(style.Percent(100)), style.Align(style.Center), style.Gap(4), style.PaddingLeft(6), style.Radius(theme.RadiusSM), style.Background(p.FillTertiary)).Children(func() {
				ui.Icon(icons.File).Style(square(12), style.NoShrink(true), style.TextColor(p.TextSecondary))
				ui.Text(f.Name).Style(oneLine, style.MinWidth(0), style.Shrink(1), style.MaxWidth(140), style.FontSize(theme.FontXS), style.TextColor(p.TextPrimary))
				uikit.ActionIcon(icons.Close, p, uikit.ActionIconProps{Title: "Remove " + f.Name, Tooltip: "Remove " + f.Name, BoxSize: 22, GlyphSize: 11}).Key(fmt.Sprintf("%s-remove-%d", key, i)).OnClick(func() {
					v.s.ClearItemFiles(key, files[i:i+1])
					focusEditor()
				})
			})
		}
	})
}
