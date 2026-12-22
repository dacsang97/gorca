package terminalpane

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/tiff"
)

var attachmentFormats = []transfer.Format{
	transfer.FileList, transfer.URIList, transfer.PNG,
	"image/jpeg", "image/gif", "image/webp", "image/tiff", "image/bmp",
}

// A local pane can read regular dropped paths as-is. A paired pane needs a
// copy on its own host; a macOS screenshot thumbnail needs a durable copy even locally.
type terminalAttachments struct {
	upload func(context.Context, []byte, string) (string, error)
	notify func(string)
}

func (s *PaneSession) pasteClipboardAttachment() bool {
	c := s.context.Load()
	if c == nil {
		return false
	}
	clipboard := c.Clipboard()
	if _, ok := transfer.PreferredFormat(clipboard.Formats(), attachmentFormats...); !ok {
		return false
	}
	return s.attachments.paste(clipboard.Data(attachmentFormats...), false, s.Term.Paste)
}

func (s *PaneSession) dropAttachmentPaths(paths []string) bool {
	if s.mounted.Valid() {
		s.mounted.Focus(ui.FocusOptions{PreventScroll: true})
	}
	if s.Conn != nil {
		s.Conn.noteDesktopActivity()
	}
	s.attachments.pastePaths(paths, s.Term.Paste)
	return true
}

func (a terminalAttachments) paste(d transfer.Data, preferText bool, send func(string)) bool {
	if files, _ := d.Files(); len(files) != 0 {
		a.pastePaths(files, send)
		return true
	}
	if preferText {
		if text, _ := d.Read(transfer.Text); len(text) != 0 {
			return false
		}
	}
	format, ok := d.Preferred(attachmentFormats[2:]...)
	if !ok {
		return false
	}
	go func() {
		data, err := d.Read(format)
		if err == nil && len(data) == 0 {
			err = fmt.Errorf("clipboard image is empty")
		}
		ext := ".png"
		if err == nil {
			switch format {
			case "image/jpeg":
				ext = ".jpg"
			case "image/gif":
				ext = ".gif"
			case "image/webp":
				ext = ".webp"
			case "image/tiff", "image/bmp":
				data, err = clipboardImagePNG(data)
			}
		}
		if err == nil {
			var path string
			path, err = a.stage(data, "clipboard"+ext)
			if err == nil {
				a.sendPaths([]string{path}, send)
			}
		}
		if err != nil {
			a.report("Could not paste image: " + err.Error())
		}
	}()
	return true
}

func (a terminalAttachments) pastePaths(paths []string, send func(string)) {
	if a.upload == nil && !containsScreenshotThumbnail(paths) {
		a.sendPaths(paths, send)
		return
	}
	go func() {
		ready := make([]string, 0, len(paths))
		for _, p := range paths {
			if a.upload == nil && !isScreenshotThumbnail(p) {
				ready = append(ready, p)
				continue
			}
			data, err := readAttachment(p)
			if err == nil {
				var staged string
				staged, err = a.stage(data, filepath.Base(p))
				if err == nil {
					ready = append(ready, staged)
				}
			}
			if err != nil {
				a.report(fmt.Sprintf("Could not attach %q: %v", filepath.Base(p), err))
			}
		}
		a.sendPaths(ready, send)
	}()
}

func containsScreenshotThumbnail(paths []string) bool {
	for _, p := range paths {
		if isScreenshotThumbnail(p) {
			return true
		}
	}
	return false
}

func isScreenshotThumbnail(p string) bool {
	if runtime.GOOS != "darwin" || !filepath.IsAbs(p) {
		return false
	}
	for dir := filepath.Dir(p); dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		if strings.HasPrefix(filepath.Base(dir), "NSIRD_") && filepath.Base(filepath.Dir(dir)) == "TemporaryItems" {
			return true
		}
	}
	return false
}

func readAttachment(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("only regular files can be staged")
	}
	if info.Size() > orcarpc.MaxTerminalAttachmentBytes {
		return nil, fmt.Errorf("attachment exceeds %d MiB", orcarpc.MaxTerminalAttachmentBytes>>20)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, orcarpc.MaxTerminalAttachmentBytes+1))
}

func (a terminalAttachments) stage(data []byte, name string) (string, error) {
	if len(data) > orcarpc.MaxTerminalAttachmentBytes {
		return "", fmt.Errorf("attachment exceeds %d MiB", orcarpc.MaxTerminalAttachmentBytes>>20)
	}
	if a.upload != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		return a.upload(ctx, data, name)
	}
	f, err := os.CreateTemp("", "gorca-attachment-*"+filepath.Ext(name))
	if err != nil {
		return "", err
	}
	_, err = f.Write(data)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

func (a terminalAttachments) sendPaths(paths []string, send func(string)) {
	var out strings.Builder
	for _, p := range paths {
		if p == "" || strings.ContainsFunc(p, unicode.IsControl) {
			a.report("Could not attach a path containing control characters")
			continue
		}
		if strings.ContainsFunc(p, func(r rune) bool {
			return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("/._-:", r))
		}) {
			if isWindowsAttachmentPath(p) || (runtime.GOOS == "windows" && a.upload == nil) {
				p = "'" + strings.ReplaceAll(p, "'", "''") + "'"
			} else {
				p = "'" + strings.ReplaceAll(p, "'", `'\''`) + "'"
			}
		}
		out.WriteString(p)
		out.WriteByte(' ')
	}
	if out.Len() != 0 {
		send(out.String())
	}
}

func isWindowsAttachmentPath(p string) bool {
	if len(p) >= 3 && ((p[0] >= 'A' && p[0] <= 'Z') || (p[0] >= 'a' && p[0] <= 'z')) && p[1] == ':' && (p[2] == '\\' || p[2] == '/') {
		return true
	}
	return strings.HasPrefix(p, `\\`)
}

func (a terminalAttachments) report(message string) {
	if a.notify != nil {
		a.notify(message)
	}
}

func clipboardImagePNG(data []byte) ([]byte, error) {
	r := bytes.NewReader(data)
	cfg, _, err := image.DecodeConfig(r)
	if err != nil {
		return nil, err
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > (32<<20)/cfg.Height {
		return nil, fmt.Errorf("clipboard image is too large to convert")
	}
	r.Reset(data)
	img, _, err := image.Decode(r)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
