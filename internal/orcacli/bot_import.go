package orcacli

// `orca bot import read`: what a bot bringing a bot over from another app (OpenClaw, Hermes,
// OpenBot, an export) reads of the old app's files. It refuses key, login and chat-history files
// (also where a link leads), and leaves out each line that looks like it holds a secret. It reads
// on this computer only; nothing is written. `bot import plan|done` read their --file here.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/dacsang97/gorca/internal/botsecret"
)

const botImportReadMax = 512 << 10

func importReadRefusal(path string) string {
	if r := botsecret.ImportReadRefusal(path); r != "" {
		return r
	}
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return botsecret.ImportReadRefusal(real)
	}
	return ""
}

// runBotImportRead prints a file (secret lines left out), a folder's listing, or stdin's text.
func runBotImportRead(path, cwd string, stdin io.Reader, stdout io.Writer) *CLIError {
	var data []byte
	if path == "-" {
		b, err := io.ReadAll(io.LimitReader(stdin, botImportReadMax+1))
		if err != nil {
			return newCLIError("invalid_argument", "Could not read what was piped in", nil)
		}
		data = b
	} else {
		if !filepath.IsAbs(path) {
			path = filepath.Join(effectiveCWD(cwd), path)
		}
		path = filepath.Clean(path)
		if r := importReadRefusal(path); r != "" {
			return newCLIError("invalid_argument", "Not read: "+r+".", nil)
		}
		info, err := os.Stat(path)
		if err != nil {
			return newCLIError("invalid_argument", path+" does not exist.", nil)
		}
		if info.IsDir() {
			fmt.Fprintln(stdout, listForImport(path))
			return nil
		}
		if !info.Mode().IsRegular() {
			return newCLIError("invalid_argument", path+" is not a file.", nil)
		}
		if info.Size() > botImportReadMax {
			return newCLIError("invalid_argument", path+" is too large to read.", nil)
		}
		f, err := os.Open(path)
		if err != nil {
			return newCLIError("invalid_argument", "Can't read "+path+".", nil)
		}
		data, err = io.ReadAll(io.LimitReader(f, botImportReadMax+1))
		f.Close()
		if err != nil {
			return newCLIError("invalid_argument", "Can't read "+path+".", nil)
		}
	}
	if len(data) > botImportReadMax {
		return newCLIError("invalid_argument", "That is too large to read.", nil)
	}
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		return newCLIError("invalid_argument", "That is not text.", nil)
	}
	safe, left := botsecret.Redact(string(data))
	if left > 0 {
		plural := "s"
		if left == 1 {
			plural = ""
		}
		safe += fmt.Sprintf("\n(%d line%s left out; each is marked %s)", left, plural, botsecret.LeftOut)
	}
	fmt.Fprintln(stdout, safe)
	return nil
}

// listForImport: a folder's names, each marked when it may not be read. Names only, so nothing to
// leave out.
func listForImport(dir string) string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "(can't list " + dir + ")"
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	lines := make([]string, 0, len(entries))
	for _, e := range entries {
		shown := e.Name()
		if e.IsDir() {
			shown += "/"
		}
		if r := importReadRefusal(filepath.Join(dir, e.Name())); r != "" {
			shown += "  (never read: " + r + ")"
		}
		lines = append(lines, shown)
	}
	return strings.Join(lines, "\n")
}

// readImportCardFile reads `bot import plan|done --file`: JSON, at most 64KB.
func readImportCardFile(path, cwd string) (any, *CLIError) {
	if strings.TrimSpace(path) == "" {
		return nil, newCLIError("invalid_argument", "Missing required --file", nil)
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(effectiveCWD(cwd), path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, newCLIError("invalid_argument", "Can't read "+path+".", nil)
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 64<<10+1))
	if err != nil || len(b) > 64<<10 {
		return nil, newCLIError("invalid_argument", path+" is too large.", nil)
	}
	var v any
	if json.Unmarshal(b, &v) != nil {
		return nil, newCLIError("invalid_argument", path+" is not valid JSON.", nil)
	}
	return v, nil
}
