package bots

import (
	"cmp"
	"errors"
	"path/filepath"
	"slices"
	"strings"

	"github.com/dacsang97/gorca/internal/botbundle"
)

// BatchDraft is the dialog that exports several bots to one file, or makes several from files.
type BatchDraft struct {
	Import  bool
	Where   string // the computer an import makes the bots on
	Machine string // that computer's id
	Working bool   // the file is being saved, or bots are being made
	Problem string

	entries   []*BatchEntry
	restore   bool // an import puts bots in the folders they were in
	gathering bool // something is gathering the ticked bots' files
	stopping  bool // the bots not started yet are not made
	search    string
}

type batchState int

const (
	batchIdle batchState = iota // an export's bot whose files are not here yet
	batchGathering
	batchReady
	batchFailed
	batchWaiting
	batchCreating
	batchCreated
)

// BatchEntry is one bot of a batch. Its Draft is what the bot's own dialog shows and leaves out.
type BatchEntry struct {
	Draft   *BundleDraft
	on      bool
	state   batchState
	problem string
	notes   []string
	folder  botbundle.BatchFolder // its name, icon and color; no name for none
}

func (e *BatchEntry) fail(problem string) { e.state, e.problem = batchFailed, problem }

// exportable are the bots that have files to export.
func (s *State) exportable() []Bot {
	return slices.DeleteFunc(slices.Clone(s.Bots), func(b Bot) bool { return !b.foldable() })
}

// exportableIn are the ids of a folder's bots that have files to export.
func (s *State) exportableIn(folder string) []string {
	var ids []string
	for _, b := range s.exportable() {
		if s.folderOf(b.ID) == folder {
			ids = append(ids, b.ID)
		}
	}
	return ids
}

// newExportBatch lists every bot that can be exported, those of ids ticked and first.
func (s *State) newExportBatch(ids []string) *BatchDraft {
	d := &BatchDraft{}
	for _, b := range s.exportable() {
		e := &BatchEntry{Draft: &BundleDraft{Bot: b, batch: true}, on: slices.Contains(ids, b.ID)}
		if f := s.folder(s.folderOf(b.ID)); f != nil {
			e.folder = botbundle.BatchFolder{Name: f.Name, Icon: f.Icon, Color: f.Color}
		}
		d.entries = append(d.entries, e)
	}
	slices.SortStableFunc(d.entries, func(a, b *BatchEntry) int { return cmp.Compare(choose(a.on, 0, 1), choose(b.on, 0, 1)) })
	return d
}

// ReadImport opens exported bots: files of one bot, of several, or both. A bot that can't be opened
// is listed with the reason. It takes a while, so it does not belong in a view.
func ReadImport(paths []string, read func(path string) ([]byte, error)) *BatchDraft {
	d := &BatchDraft{Import: true, restore: true}
	size := 0
	add := func(name string, zip []byte, err error) *BatchEntry {
		e := &BatchEntry{Draft: &BundleDraft{Bot: Bot{Name: name}, Import: true, FileName: name, batch: true}}
		d.entries = append(d.entries, e)
		if err == nil && len(d.entries) > botbundle.MaxBatchBots {
			err = botbundle.ErrBatchTooLarge
		}
		var open *OpenBundle
		if err == nil {
			open, err = ReadBundle(zip)
		}
		if err == nil {
			held := 0
			for _, file := range open.Files {
				held += len(file)
			}
			if size+held > botbundle.MaxBatchBytes {
				err = botbundle.ErrBatchTooLarge
			} else {
				size += held
			}
		}
		if err != nil {
			e.fail(err.Error())
			return e
		}
		e.Draft.open, e.state, e.on = open, batchReady, true
		return e
	}
	for _, from := range paths {
		name := filepath.Base(from)
		data, err := read(from)
		if err != nil {
			add(name, nil, err)
			continue
		}
		many, folders, err := botbundle.ReadBatch(data)
		if err != nil {
			if errors.Is(err, botbundle.ErrNotBundle) { // one bot's file, or none: opening it tells
				err = nil
			}
			add(name, data, err)
			continue
		}
		first := len(d.entries)
		for _, b := range many {
			add(b.FileName, b.Zip, nil)
		}
		for _, f := range folders {
			for _, i := range f.Bots {
				d.entries[first+i].folder = botbundle.BatchFolder{Name: f.Name, Icon: f.Icon, Color: f.Color}
			}
		}
	}
	return d
}

// Only is the one bot of a batch that has no other, for its own dialog, or why it can't be opened.
func (d *BatchDraft) Only() (one *BundleDraft, problem string) {
	if len(d.entries) != 1 {
		return nil, ""
	}
	e := d.entries[0]
	if e.Draft.open == nil {
		return nil, e.problem
	}
	e.Draft.batch, e.Draft.Where, e.Draft.Machine = false, d.Where, d.Machine
	return e.Draft, ""
}

// To names the computer the bots are made on.
func (d *BatchDraft) To(machineID, name string) {
	d.Machine, d.Where = machineID, name
	for _, e := range d.entries {
		e.Draft.Machine, e.Draft.Where = machineID, name
	}
}

// StartGathering reports whether the caller is to gather the ticked bots; false when that goes on
// already.
func (d *BatchDraft) StartGathering() bool {
	if d.gathering {
		return false
	}
	d.gathering = true
	return true
}

// NextToGather is a ticked bot whose files are not here yet; nil ends the gathering.
func (d *BatchDraft) NextToGather() *BatchEntry {
	for _, e := range d.entries {
		if e.on && e.state == batchIdle {
			e.state = batchGathering
			return e
		}
	}
	d.gathering = false
	return nil
}

// Wanted tells whether a bot being gathered is still ticked.
func (e *BatchEntry) Wanted() bool { return e.on }

// Gathered gives a bot its files, or tells why there are none; no reason is for one not wanted any more.
func (e *BatchEntry) Gathered(b *OpenBundle, problem string) {
	switch {
	case b != nil:
		e.Draft.open, e.state, e.problem = b, batchReady, ""
	case !e.on || problem == "":
		e.state = batchIdle
	default:
		e.fail(problem)
	}
}

// pickable tells whether a bot can be ticked now.
func (d *BatchDraft) pickable(e *BatchEntry) bool {
	return !d.Working && e.state != batchCreated && (!d.Import || e.Draft.open != nil)
}

// tick picks bots or leaves them out. Picking one that failed tries it again.
func (d *BatchDraft) tick(on bool, entries ...*BatchEntry) {
	for _, e := range entries {
		if !d.pickable(e) {
			continue
		}
		e.on = on
		if on && e.state == batchFailed && e.Draft.open == nil {
			e.state, e.problem = batchIdle, ""
		}
	}
}

// chosen are the ticked bots that can go.
func (d *BatchDraft) chosen() []*BatchEntry {
	var out []*BatchEntry
	for _, e := range d.entries {
		if e.on && e.Draft.open != nil && e.state != batchCreated {
			out = append(out, e)
		}
	}
	return out
}

// pending tells whether a ticked bot is still being gathered.
func (d *BatchDraft) pending() bool {
	return slices.ContainsFunc(d.entries, func(e *BatchEntry) bool { return e.on && e.Draft.open == nil && e.state != batchFailed })
}

func (d *BatchDraft) count(is func(*BatchEntry) bool) int {
	n := 0
	for _, e := range d.entries {
		if is(e) {
			n++
		}
	}
	return n
}

func (d *BatchDraft) created() int {
	return d.count(func(e *BatchEntry) bool { return e.state == batchCreated })
}

// Chosen is what the export saves: the ticked bots without what was left out of each, and the
// folders they are in.
func (d *BatchDraft) Chosen() (bots []botbundle.Bundle, folders []botbundle.BatchFolder) {
	for i, e := range d.chosen() {
		bots = append(bots, e.Draft.Chosen())
		if e.folder.Name == "" {
			continue
		}
		at := slices.IndexFunc(folders, func(f botbundle.BatchFolder) bool { return f.Name == e.folder.Name })
		if at < 0 {
			at, folders = len(folders), append(folders, e.folder)
		}
		folders[at].Bots = append(folders[at].Bots, i)
	}
	return bots, folders
}

// begin queues the ticked bots to be made.
func (d *BatchDraft) begin() {
	for _, e := range d.chosen() {
		e.state, e.problem = batchWaiting, ""
	}
	d.Working, d.stopping, d.Problem = true, false, ""
}

// NextToCreate is the next bot to make; nil once all are made or the owner stopped.
func (d *BatchDraft) NextToCreate() *BatchEntry {
	for _, e := range d.entries {
		if e.state != batchWaiting {
			continue
		}
		if !d.stopping {
			e.state = batchCreating
			return e
		}
		e.state = batchReady
	}
	d.Working = false
	return nil
}

// NotCreated tells why a bot was not made.
func (e *BatchEntry) NotCreated(problem string) { e.fail(problem) }

// Created notes that a bot was made, and files it in the folder it was in.
func (s *State) Created(d *BatchDraft, e *BatchEntry, id string, notes []string, cb Callbacks) {
	e.state, e.on, e.notes = batchCreated, false, notes
	if name := folderNameKey(e.folder.Name); !d.restore || name == "" || name == folderNameKey(noFolder) {
		return
	}
	at := slices.IndexFunc(s.folders, func(f BotFolder) bool { return folderNameKey(f.Name) == folderNameKey(e.folder.Name) })
	folder := ""
	if at >= 0 {
		folder = s.folders[at].ID
	} else {
		// After the folders here, in the order they come.
		folder = s.addFolder(e.folder.Name, e.folder.Icon, e.folder.Color)
		s.folders = append(slices.Clone(s.folders[1:]), s.folders[0])
	}
	if s.file([]string{id}, folder) {
		s.saveLayout(cb)
	}
}

// status is the line under a bot's name.
func (d *BatchDraft) status(e *BatchEntry) (text string, tone batchTone) {
	switch e.state {
	case batchIdle:
		return choose(e.on, "Waiting", ""), toneQuiet
	case batchGathering:
		return "Gathering its files…", toneQuiet
	case batchFailed:
		return e.problem, toneBad
	case batchWaiting:
		return "Waiting", toneQuiet
	case batchCreating:
		return "Creating…", toneQuiet
	case batchCreated:
		return strings.Join(append([]string{"Created"}, e.notes...), "\n"), toneQuiet
	}
	if text, secret := e.Draft.safety(); text != nothingFound {
		return text, choose(secret, toneBad, toneWarn)
	}
	return plural(len(e.Draft.Chosen().Files), "file"), toneQuiet
}

type batchTone int

const (
	toneQuiet batchTone = iota
	toneWarn
	toneBad
)
