// Package botbundle is the zip a bot is exported to and imported from: its settings in
// gorca-bot.json, and its soul, memory and skills as the files they are in its home. orcad makes and
// takes in bundles; the desktop app shows what is in one and lets the owner leave parts out. Nothing
// that signs a bot in anywhere belongs in one, and what a zip says is never trusted.
package botbundle

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/botsecret"
)

const (
	Format  = "gorca-bot"
	Version = 1

	ManifestName = "gorca-bot.json"
	AvatarName   = "avatar.png"
	SoulName     = "SOUL.md"
	MemoryName   = "MEMORY.md"

	MaxFileBytes  = 2 << 20
	MaxTotalBytes = 20 << 20
	MaxFiles      = 2000
	// MaxZipBytes is the largest zip taken in: the files, the manifest and what the format adds.
	MaxZipBytes = 24 << 20
	// ChunkBytes is how much of a zip one RPC message carries: base64 of it fits the local
	// transport's 1 MiB frame.
	ChunkBytes = 512 << 10

	maxManifestBytes = 8 << 20
	maxListed        = 200
	// What one bot may have here; more is not something GOrca exported.
	maxTools       = 20
	maxAutomations = 50
)

var (
	ErrNotBundle = errors.New("This file is not a bot exported from GOrca.")
	ErrNewer     = errors.New("Update GOrca to open this exported bot.")
	ErrTooLarge  = errors.New("This bot is too large. Leave out some memory or skills, then try again.")
	ErrUnsafe    = errors.New("This zip holds files outside a bot's folder, so it was not opened.")
)

// Manifest is gorca-bot.json.
type Manifest struct {
	Format      string       `json:"format"`
	Version     int          `json:"version"`
	ExportedAt  string       `json:"exportedAt,omitempty"`
	Bot         Bot          `json:"bot"`
	Tools       []Tool       `json:"tools,omitempty"`
	Automations []Automation `json:"automations,omitempty"`
	// LeftOut is what the bot has that the export does not.
	LeftOut []LeftOut `json:"leftOut,omitempty"`
}

// Bot is a bot's settings. How much it may do without asking is not one of them: whoever imports it
// decides that.
type Bot struct {
	Name          string          `json:"name"`
	Agent         string          `json:"agent"`
	Launch        *Launch         `json:"launch,omitempty"`
	Avatar        string          `json:"avatar,omitempty"`
	AvatarColor   string          `json:"avatarColor,omitempty"`
	AvatarOutfit  string          `json:"avatarOutfit,omitempty"`
	TemplateID    string          `json:"templateId,omitempty"`
	Notifications map[string]bool `json:"notifications,omitempty"`
	// ItemsStale is a number of days or "never".
	ItemsStale any         `json:"itemsStale,omitempty"`
	TidyUp     *TidyUp     `json:"tidyUp,omitempty"`
	LookAround *LookAround `json:"lookAround,omitempty"`
}

type Launch struct {
	Model   string            `json:"model,omitempty"`
	Options map[string]string `json:"options,omitempty"`
}

type TidyUp struct {
	On    bool   `json:"on"`
	Every string `json:"every,omitempty"`
	At    string `json:"at,omitempty"`
}

// LookAround is how the bot looks around once its owner turns that on.
type LookAround struct {
	Every        string `json:"every,omitempty"`
	WeekdaysOnly bool   `json:"weekdaysOnly"`
	Focus        string `json:"focus,omitempty"`
}

// Tool is an MCP server: at a URL, or started by a command. EnvNames are the names of the values a
// command needs, never the values.
type Tool struct {
	Name     string   `json:"name"`
	URL      string   `json:"url,omitempty"`
	Command  []string `json:"command,omitempty"`
	EnvNames []string `json:"envNames,omitempty"`
}

type Automation struct {
	Name                  string `json:"name"`
	Prompt                string `json:"prompt"`
	RRule                 string `json:"rrule"`
	DTStart               int64  `json:"dtstart,omitempty"`
	Timezone              string `json:"timezone,omitempty"`
	RunsIn                string `json:"runsIn,omitempty"`
	ResultsTo             string `json:"resultsTo,omitempty"`
	MissedRunGraceMinutes int    `json:"missedRunGraceMinutes,omitempty"`
	RunTimeoutMinutes     *int   `json:"runTimeoutMinutes,omitempty"`
}

type LeftOut struct {
	What string `json:"what"`
	Why  string `json:"why"`
}

// Bundle is an export: the manifest, and the bot's files by their path in its home.
type Bundle struct {
	Manifest
	Files map[string][]byte
}

// AddLeftOut notes what an export goes without; past maxListed only the count grows.
func (b *Bundle) AddLeftOut(what, why string) {
	if n := len(b.LeftOut); n >= maxListed {
		return
	} else if n == maxListed-1 {
		what, why = "More files", "Too many to list"
	}
	b.LeftOut = append(b.LeftOut, LeftOut{What: clip(what, 300), Why: clip(why, 300)})
}

// Write makes the zip. The same bundle always makes the same bytes.
func Write(b Bundle) ([]byte, error) {
	b.Format, b.Version = Format, Version
	manifest, err := json.MarshalIndent(b.Manifest, "", "  ")
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	z := zip.NewWriter(&out)
	at := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	if t, tErr := time.Parse(time.RFC3339, b.ExportedAt); tErr == nil {
		at = t
	}
	add := func(name string, data []byte) error {
		w, err := z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: at})
		if err == nil {
			_, err = w.Write(data)
		}
		return err
	}
	if err := add(ManifestName, append(manifest, '\n')); err != nil {
		return nil, err
	}
	total := 0
	for _, name := range sortedKeys(b.Files) {
		total += len(b.Files[name])
		if err := add(name, b.Files[name]); err != nil {
			return nil, err
		}
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	if total > MaxTotalBytes || len(b.Files) > MaxFiles || out.Len() > MaxZipBytes {
		return nil, ErrTooLarge
	}
	return out.Bytes(), nil
}

// Read opens a zip. One that is not a bundle, is too large, or holds a path outside the bot's folder
// or a link is refused whole; a file a bot does not carry, or that looks like it holds a secret, is
// left out and listed. A bundle unzipped and zipped again under one folder still opens.
func Read(data []byte) (Bundle, error) {
	var b Bundle
	if len(data) > MaxZipBytes {
		return b, ErrTooLarge
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return b, ErrNotBundle
	}
	if len(z.File) > 2*MaxFiles {
		return b, ErrTooLarge
	}
	prefix, manifest := findManifest(z.File, ManifestName)
	if manifest == nil {
		return b, ErrNotBundle
	}
	if err := readManifest(manifest, &b.Manifest); err != nil {
		return b, err
	}
	b.Files = map[string][]byte{}
	seen, dirs, total := map[string]bool{}, map[string]bool{}, 0
	for _, f := range z.File {
		if f == manifest || strings.HasPrefix(f.Name, "__MACOSX/") || path.Base(f.Name) == ".DS_Store" {
			continue
		}
		name, inside := strings.CutPrefix(f.Name, prefix)
		folder := strings.HasSuffix(f.Name, "/")
		name = strings.TrimSuffix(name, "/")
		if folder && name == "" {
			continue
		}
		if !inside || !SafePath(name) || !folder && !f.Mode().IsRegular() || folder && f.Mode()&fs.ModeSymlink != 0 {
			return Bundle{}, ErrUnsafe
		}
		if folder {
			continue
		}
		// Two names for one file, or a file where a folder is, land differently on each system.
		key := strings.ToLower(name)
		if seen[key] || dirs[key] {
			return Bundle{}, ErrUnsafe
		}
		seen[key] = true
		for dir := path.Dir(key); dir != "."; dir = path.Dir(dir) {
			if seen[dir] {
				return Bundle{}, ErrUnsafe
			}
			dirs[dir] = true
		}
		if name != AvatarName && !CarriedFile(name) {
			b.AddLeftOut(name, "Not part of a bot")
			continue
		}
		if len(b.Files) >= MaxFiles {
			return Bundle{}, ErrTooLarge
		}
		text, err := readEntry(f, MaxFileBytes)
		if err != nil {
			return Bundle{}, err
		}
		if total += len(text); total > MaxTotalBytes {
			return Bundle{}, ErrTooLarge
		}
		if name != AvatarName {
			if line := botsecret.FindSecret(text); line != 0 {
				b.AddLeftOut(name, SecretWhy(line))
				continue
			}
		}
		b.Files[name] = text
	}
	return b, nil
}

// SecretWhy is why a file with a secret on line is left out.
func SecretWhy(line int) string { return fmt.Sprintf("Secret on line %d", line) }

// findManifest is the file called manifestName at the top of the zip, or in the one folder the zip holds.
func findManifest(files []*zip.File, manifestName string) (prefix string, manifest *zip.File) {
	for _, f := range files {
		if strings.HasPrefix(f.Name, "__MACOSX/") {
			continue
		}
		switch dir, name := path.Split(f.Name); {
		case name != manifestName:
		case dir == "":
			return "", f
		case strings.Count(dir, "/") == 1 && manifest == nil:
			prefix, manifest = dir, f
		}
	}
	return prefix, manifest
}

func readEntry(f *zip.File, max int64) ([]byte, error) {
	r, err := f.Open()
	if err != nil {
		return nil, ErrNotBundle
	}
	defer r.Close()
	// The header's size is the sender's word; what is read is what counts.
	data, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil {
		return nil, ErrNotBundle
	}
	if int64(len(data)) > max {
		return nil, ErrTooLarge
	}
	return data, nil
}

func readManifest(f *zip.File, m *Manifest) error {
	data, err := readEntry(f, maxManifestBytes)
	if err != nil {
		return err
	}
	var head struct {
		Format  string `json:"format"`
		Version int    `json:"version"`
	}
	if json.Unmarshal(data, &head) != nil || head.Format != Format || head.Version < 1 {
		return ErrNotBundle
	}
	if head.Version > Version {
		return ErrNewer
	}
	if json.Unmarshal(data, m) != nil || len(m.Tools) > maxTools || len(m.Automations) > maxAutomations {
		return ErrNotBundle
	}
	m.Bot.Name = strings.TrimSpace(clip(m.Bot.Name, 200))
	if len(m.LeftOut) > maxListed {
		m.LeftOut = m.LeftOut[:maxListed]
	}
	for i, l := range m.LeftOut {
		m.LeftOut[i] = LeftOut{What: clip(l.What, 300), Why: clip(l.Why, 300)}
	}
	return nil
}

func clip(s string, max int) string {
	if r := []rune(s); len(r) > max {
		return string(r[:max-1]) + "…"
	}
	return s
}

func sortedKeys[T any](m map[string]T) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// FileName is what to call the bot's zip: its name with what file systems refuse taken out.
func FileName(bot string) string {
	name := strings.Map(func(r rune) rune {
		if r < ' ' || strings.ContainsRune(`/\:*?"<>|`, r) {
			return '-'
		}
		return r
	}, strings.TrimSpace(bot))
	name = strings.Trim(name, ". ")
	if name == "" {
		name = "bot"
	}
	return name + ".gorca-bot.zip"
}
