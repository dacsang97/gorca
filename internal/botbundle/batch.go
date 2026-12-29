package botbundle

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"
	"time"
)

// Several bots go together as one zip of their own zips, each of which also opens alone, and
// gorca-bots.json, which lists them and the folders they were in.
const (
	BatchFormat       = "gorca-bots"
	BatchManifestName = "gorca-bots.json"

	MaxBatchBots = 100
	// MaxBatchBytes is the most a batch holds, as a zip and unpacked.
	MaxBatchBytes = 200 << 20
)

var ErrBatchTooLarge = errors.New("These bots are too large to go together. Take fewer at a time.")

// BatchFolder is a sidebar folder; Bots are the places of its bots in the batch.
type BatchFolder struct {
	Name  string `json:"name"`
	Icon  string `json:"icon,omitempty"`
	Color string `json:"color,omitempty"`
	Bots  []int  `json:"bots"`
}

type batchManifest struct {
	Format     string        `json:"format"`
	Version    int           `json:"version"`
	ExportedAt string        `json:"exportedAt,omitempty"`
	Bots       []string      `json:"bots"` // their zips' names
	Folders    []BatchFolder `json:"folders,omitempty"`
}

// BatchBot is one bot's zip, not opened yet.
type BatchBot struct {
	FileName string
	Zip      []byte
}

// WriteBatch makes the zip of several bots.
func WriteBatch(bots []Bundle, folders []BatchFolder, at time.Time) ([]byte, error) {
	if len(bots) > MaxBatchBots {
		return nil, ErrBatchTooLarge
	}
	m := batchManifest{Format: BatchFormat, Version: Version, ExportedAt: at.UTC().Format(time.RFC3339), Folders: folders}
	zips, taken, total := make([][]byte, len(bots)), map[string]bool{}, 0
	for i, b := range bots {
		data, err := Write(b)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", b.Bot.Name, err)
		}
		for _, file := range b.Files {
			total += len(file)
		}
		if total > MaxBatchBytes {
			return nil, ErrBatchTooLarge
		}
		name := FileName(b.Bot.Name)
		for n := 2; taken[strings.ToLower(name)]; n++ {
			name = FileName(fmt.Sprintf("%s %d", b.Bot.Name, n))
		}
		taken[strings.ToLower(name)] = true
		zips[i], m.Bots = data, append(m.Bots, name)
	}
	manifest, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	z := zip.NewWriter(&out)
	add := func(name string, method uint16, data []byte) error {
		w, err := z.CreateHeader(&zip.FileHeader{Name: name, Method: method, Modified: at.UTC()})
		if err == nil {
			_, err = w.Write(data)
		}
		return err
	}
	if err := add(BatchManifestName, zip.Deflate, append(manifest, '\n')); err != nil {
		return nil, err
	}
	for i, data := range zips {
		if err := add(m.Bots[i], zip.Store, data); err != nil { // packed already
			return nil, err
		}
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	if out.Len() > MaxBatchBytes {
		return nil, ErrBatchTooLarge
	}
	return out.Bytes(), nil
}

// ReadBatch takes a batch apart; ErrNotBundle for a zip that is not one, such as a single bot's.
// Only the zips it lists are read, and each is still to be opened with Read.
func ReadBatch(data []byte) ([]BatchBot, []BatchFolder, error) {
	if len(data) > MaxBatchBytes {
		return nil, nil, ErrBatchTooLarge
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, nil, ErrNotBundle
	}
	prefix, file := findManifest(z.File, BatchManifestName)
	if file == nil {
		return nil, nil, ErrNotBundle
	}
	raw, err := readEntry(file, maxManifestBytes)
	if err != nil {
		return nil, nil, err
	}
	var head struct {
		Format  string `json:"format"`
		Version int    `json:"version"`
	}
	if json.Unmarshal(raw, &head) != nil || head.Format != BatchFormat || head.Version < 1 {
		return nil, nil, ErrNotBundle
	}
	if head.Version > Version {
		return nil, nil, ErrNewer
	}
	var m batchManifest
	if json.Unmarshal(raw, &m) != nil || len(m.Bots) == 0 {
		return nil, nil, ErrNotBundle
	}
	if len(m.Bots) > MaxBatchBots {
		return nil, nil, ErrBatchTooLarge
	}
	entries := map[string]*zip.File{}
	for _, f := range z.File {
		entries[f.Name] = f
	}
	var bots []BatchBot
	total := 0
	for _, name := range m.Bots {
		f := entries[prefix+name]
		if f == nil || !SafePath(name) || path.Base(name) != name || !f.Mode().IsRegular() {
			return nil, nil, ErrNotBundle
		}
		delete(entries, prefix+name) // one listed twice is not something GOrca exported
		text, err := readEntry(f, MaxZipBytes)
		if err != nil {
			return nil, nil, err
		}
		if total += len(text); total > MaxBatchBytes {
			return nil, nil, ErrBatchTooLarge
		}
		bots = append(bots, BatchBot{FileName: name, Zip: text})
	}
	var folders []BatchFolder
	for _, f := range m.Folders[:min(len(m.Folders), MaxBatchBots)] {
		f.Name = strings.TrimSpace(clip(strings.TrimSpace(f.Name), 55))
		f.Bots = slices.DeleteFunc(f.Bots, func(i int) bool { return i < 0 || i >= len(bots) })
		if f.Name != "" && len(f.Bots) > 0 {
			folders = append(folders, f)
		}
	}
	return bots, folders, nil
}

// ReadAll reads what a file holds, up to the most a batch may.
func ReadAll(r io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, MaxBatchBytes+1))
	if err == nil && len(data) > MaxBatchBytes {
		err = ErrBatchTooLarge
	}
	return data, err
}
