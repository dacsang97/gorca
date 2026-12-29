package bots

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/botbundle"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func namedBundle(name string) botbundle.Bundle {
	return botbundle.Bundle{Manifest: botbundle.Manifest{Bot: botbundle.Bot{Name: name, Agent: "claude"}}, Files: map[string][]byte{"SOUL.md": []byte("I am " + name)}}
}

func openedBundle(t *testing.T, name string) *OpenBundle {
	t.Helper()
	zip, err := botbundle.Write(namedBundle(name))
	if err != nil {
		t.Fatal(err)
	}
	b, err := ReadBundle(zip)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// batchTester shows the sidebar with a batch's dialog, and a bot's own over it.
func batchTester(t *testing.T, s *State, cb Callbacks) (*ui.Tester, func(string)) {
	t.Helper()
	cb.Palette = theme.Dark
	tt := ui.NewTester(func() {
		RenderSidebar(s, cb, rx.Const(false))
		RenderBatch(s, cb)
		RenderBundle(s, cb)
	}, 900, 800)
	t.Cleanup(func() { checkReactive(t, tt) })
	settle(tt)
	return tt, clicker(t, tt)
}

func TestExportBotsOfAFolder(t *testing.T) {
	s := folderState()
	var saved *BatchDraft
	gather := func(d *BatchDraft) {
		if !d.StartGathering() {
			return
		}
		for e := d.NextToGather(); e != nil; e = d.NextToGather() {
			if e.Draft.Bot.ID == "c" {
				e.Gathered(nil, "Couldn't reach Mac mini")
				continue
			}
			e.Gathered(openedBundle(t, e.Draft.Bot.Name), "")
		}
	}
	tt, click := batchTester(t, s, Callbacks{LocalActions: LocalActions{OnBatchGather: gather, OnBatchSave: func(d *BatchDraft) { saved = d }}})
	if err := tt.RightClick("Work"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	tt.Frame()
	if err := tt.ChooseMenuItem("Export bots…"); err != nil {
		t.Fatal(err, tt.Menu())
	}
	settle(tt)
	if !tt.HasText("1 of 3") || !tt.HasText("Export 1…") || !tt.HasText("1 file") {
		t.Fatal(tt.Texts())
	}
	click("All bots")
	if !tt.HasText("3 of 3") || !tt.HasText("Export 2…") || !tt.HasText("Couldn't reach Mac mini") {
		t.Fatalf("one failed: %v", tt.Texts())
	}

	// What is left out in a bot's own dialog stays out, and the list is still there after it.
	click("Review Beta")
	if !tt.HasText("I am Beta") {
		t.Fatal(tt.Texts())
	}
	click("Done")
	if s.Bundle != nil || s.Batch == nil {
		t.Fatal("closing a bot's dialog closed the list")
	}
	click("Export 2…")
	if saved == nil {
		t.Fatal("not saved")
	}
	chosen, folders := saved.Chosen()
	if len(chosen) != 2 || len(folders) != 1 || folders[0].Name != "Work" || chosen[folders[0].Bots[0]].Bot.Name != "Beta" {
		t.Fatalf("%d bots, folders %+v", len(chosen), folders)
	}
	click("Cancel")
	if s.Batch != nil {
		t.Fatal("the dialog stayed")
	}
}

func importFiles(t *testing.T) (paths []string, read func(string) ([]byte, error)) {
	t.Helper()
	batch, err := botbundle.WriteBatch([]botbundle.Bundle{namedBundle("One"), namedBundle("Two")},
		[]botbundle.BatchFolder{{Name: "work", Bots: []int{0}}, {Name: "Home", Icon: "house", Bots: []int{1}}}, time.Unix(1e9, 0))
	if err != nil {
		t.Fatal(err)
	}
	single, err := botbundle.Write(namedBundle("Three"))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{"/x/all.zip": batch, "/x/three.zip": single, "/x/bad.zip": []byte("no")}
	return []string{"/x/all.zip", "/x/three.zip", "/x/bad.zip"}, func(p string) ([]byte, error) {
		if files[p] == nil {
			return nil, errors.New("gone")
		}
		return files[p], nil
	}
}

func TestImportBotsOneByOneAndTryAgain(t *testing.T) {
	s := folderState()
	s.Batch = ReadImport(importFiles(t))
	s.Batch.To("", "This computer")
	begun := 0
	cb := Callbacks{LocalActions: LocalActions{OnBatchImport: func(*BatchDraft) { begun++ }}}
	tt, click := batchTester(t, s, cb)
	d := s.Batch
	if !tt.HasText("3 of 4") || !tt.HasText("bad.zip") || !tt.HasText(botbundle.ErrNotBundle.Error()) || !tt.HasText("Restore folders") {
		t.Fatal(tt.Texts())
	}
	click("Create 3 bots")
	if begun != 1 || !tt.HasText("Creating… 3 left") {
		t.Fatalf("begun %d: %v", begun, tt.Texts())
	}
	one := d.NextToCreate()
	s.Created(d, one, "n1", []string{"Its picture could not be read."}, cb)
	two := d.NextToCreate()
	two.NotCreated("The disk is full")
	d.NextToCreate()
	s.Rev.Touch()
	settle(tt)
	click("Close")
	if s.Batch != d {
		t.Fatal("closed while bots are being made")
	}
	click("Stop")
	if !tt.HasText("Stopping after this bot…") {
		t.Fatal(tt.Texts())
	}
	s.Created(d, d.entries[2], "n3", nil, cb)
	if d.NextToCreate() != nil || d.Working {
		t.Fatal("it did not end")
	}
	s.Rev.Touch()
	settle(tt)
	for _, want := range []string{"Its picture could not be read.", "The disk is full", "Try 1 bot again"} {
		if !tt.HasText(want) {
			t.Errorf("no %q in %v", want, tt.Texts())
		}
	}
	// The folder here with that name takes the bot; the other came with it.
	if s.folderOf("n1") != "f" || len(s.folders) != 1 || s.folderOf("n3") != "" {
		t.Fatalf("%+v", s.folders)
	}
	click("Try 1 bot again")
	s.Created(d, d.NextToCreate(), "n2", nil, cb)
	d.NextToCreate()
	s.Rev.Touch()
	settle(tt)
	if len(s.folders) != 2 || s.folders[1].Name != "Home" || s.folders[1].Icon != "house" || !slices.Equal(s.folders[1].Keys, []string{"n2"}) {
		t.Fatalf("%+v", s.folders)
	}
	click("Done")
	if s.Batch != nil || begun != 2 {
		t.Fatal("the dialog stayed")
	}
}

func TestStoppedImportKeepsTheRestTicked(t *testing.T) {
	paths, read := importFiles(t)
	d := ReadImport(paths, read)
	d.begin()
	d.NextToCreate().NotCreated("no")
	d.stopping = true
	if d.NextToCreate() != nil || d.Working || len(d.chosen()) != 3 {
		t.Fatalf("%d left, working %v", len(d.chosen()), d.Working)
	}
}

func TestOneFileKeepsItsOwnDialog(t *testing.T) {
	paths, read := importFiles(t)
	d := ReadImport(paths[1:2], read)
	d.To("m", "Mac mini")
	if one, problem := d.Only(); one == nil || problem != "" || one.batch || one.Where != "Mac mini" || one.FileName != "three.zip" {
		t.Fatalf("%+v %q", one, problem)
	}
	if one, problem := ReadImport(paths[2:], read).Only(); one != nil || problem != botbundle.ErrNotBundle.Error() {
		t.Fatalf("%+v %q", one, problem)
	}
	if one, problem := ReadImport(paths[:1], read).Only(); one != nil || problem != "" {
		t.Fatal("two bots taken for one")
	}
}

func TestSearchingALongExport(t *testing.T) {
	s := NewState()
	var list []Bot
	for i := range 12 {
		list = append(list, Bot{ID: fmt.Sprint("b", i), Name: fmt.Sprintf("Bot %02d", i), Agent: "claude"})
	}
	s.SetBots(list)
	s.Batch = s.newExportBatch(nil)
	tt, click := batchTester(t, s, Callbacks{LocalActions: LocalActions{OnBatchGather: func(*BatchDraft) {}}})
	search := func(text string) {
		t.Helper()
		if err := tt.Focus("Search bots to export"); err != nil {
			t.Fatal(err)
		}
		tt.Type(text)
		settle(tt)
	}
	search("bot 0")
	click("All matches")
	if n := s.Batch.count(func(e *BatchEntry) bool { return e.on }); n != 10 {
		t.Fatalf("%d ticked", n)
	}
	search("zz")
	if !tt.HasText("No bots match your search") || strings.Contains(strings.Join(tt.Texts(), "\n"), "Export 1") {
		t.Fatal(tt.Texts())
	}
}
