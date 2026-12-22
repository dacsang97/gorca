package chatpane

import (
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func idleChat(t *testing.T) *SessionState {
	t.Helper()
	s := newChat(t, snapshot(t, false, nil))
	s.SetOptions(chatOptions())
	s.Rev.Touch()
	return s
}

func TestContextLineShowsWhatTheHostKnows(t *testing.T) {
	all := Context{Machine: "Build box", Folder: "gorca / main", FolderPath: "/code/gorca", Branch: "feat/retry"}
	for _, tc := range []struct {
		name          string
		ctx           Context
		shown, absent []string
	}{
		{"all", all, []string{"Build box", "gorca / main", "feat/retry"}, nil},
		{"no machine", Context{Folder: "notes", FolderPath: "/docs/notes"}, []string{"notes"}, []string{"Build box", "Copy branch name"}},
		{"branch alone", Context{Branch: "main"}, []string{"main"}, []string{"Copy path"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tester := pane(t, idleChat(t), &Callbacks{Palette: theme.Dark, Context: rx.Const(tc.ctx)}, 900, 640)
			tester.Frame()
			tester.Frame()
			for _, want := range tc.shown {
				if _, ok := tester.Find(want); !ok {
					t.Errorf("line lacks %q: %v", want, tester.Texts())
				}
			}
			for _, not := range tc.absent {
				if _, ok := tester.Find(not); ok {
					t.Errorf("line shows %q", not)
				}
			}
		})
	}
}

func TestContextLineWithNothingToSayTakesNoRoom(t *testing.T) {
	height := func(ctx Context) float32 {
		tester := pane(t, idleChat(t), &Callbacks{Palette: theme.Dark, Context: rx.Const(ctx)}, 900, 640)
		tester.Frame()
		tester.Frame()
		send, ok := tester.Find("Send")
		if !ok {
			t.Fatalf("no Send button: %v", tester.Texts())
		}
		return 640 - send.Y
	}
	if with, without := height(Context{Branch: "main"}), height(Context{}); with-without != contextLineHeight+4 {
		t.Fatalf("Send sits %v from the bottom with a line and %v without: the empty line still takes room", with, without)
	}
}

func TestContextLineCopiesTheFolderPathAndTheBranch(t *testing.T) {
	s := idleChat(t)
	cb := &Callbacks{Palette: theme.Dark, Context: rx.Const(Context{Folder: "gorca / main", FolderPath: "/code/gorca", Branch: "feat/retry"})}
	tester := pane(t, s, cb, 900, 640)
	tester.Frame()
	if err := tester.Click("Copy path"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if got := tester.Clipboard(); got != "/code/gorca" {
		t.Fatalf("clipboard = %q, want the folder's path", got)
	}
	if !shows(tester, "Copied") || shows(tester, "Copy path") || !shows(tester, "Copy branch name") {
		t.Fatalf("the copy is not confirmed on the folder alone: %v", tester.Texts())
	}
	tester.Advance(copiedFor + 100*time.Millisecond)
	tester.Frame()
	if shows(tester, "Copied") || !shows(tester, "Copy path") {
		t.Fatalf("the confirmation stays: %v", tester.Texts())
	}
	if err := tester.Click("Copy branch name"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if got := tester.Clipboard(); got != "feat/retry" {
		t.Fatalf("clipboard = %q, want the branch", got)
	}
}

func TestLongContextNeverMovesTheComposer(t *testing.T) {
	long := strings.Repeat("feature/a-very-long-branch-name-", 12)
	for _, width := range []float32{900, 520, 380, 260} {
		layout := func(ctx Context) (field, send ui.Rect) {
			tester := pane(t, idleChat(t), &Callbacks{Palette: theme.Dark, Context: rx.Const(ctx)}, width, 640)
			tester.Frame()
			tester.Frame()
			field, okField := tester.Find("Message")
			send, okSend := tester.Find("Send")
			if !okField || !okSend {
				t.Fatalf("composer incomplete at %v: %v", width, tester.Texts())
			}
			return field, send
		}
		short := Context{Machine: "Mac", Folder: "gorca", FolderPath: "/code/gorca", Branch: "main"}
		wide := Context{Machine: long, Folder: long, FolderPath: "/code/" + long, Branch: long}
		fieldA, sendA := layout(short)
		fieldB, sendB := layout(wide)
		if fieldA != fieldB || sendA != sendB {
			t.Errorf("at %v wide the long names moved the composer: field %+v -> %+v, send %+v -> %+v", width, fieldA, fieldB, sendA, sendB)
		}
		if fieldA.X < 0 || fieldA.X+fieldA.W > width || sendA.X+sendA.W > width {
			t.Errorf("at %v wide the composer leaves the pane: field %+v send %+v", width, fieldA, sendA)
		}
	}
}

func TestNarrowPaneDropsTheMachineThenTheBranch(t *testing.T) {
	ctx := Context{Machine: "Build box", Folder: "gorca", FolderPath: "/code/gorca", Branch: "main"}
	for _, tc := range []struct {
		width           float32
		machine, branch bool
	}{{900, true, true}, {420, false, true}, {300, false, false}} {
		tester := pane(t, idleChat(t), &Callbacks{Palette: theme.Dark, Context: rx.Const(ctx)}, tc.width, 640)
		tester.Frame()
		tester.Frame()
		_, machine := tester.Find("Build box")
		_, branch := tester.Find("Copy branch name")
		if _, folder := tester.Find("Copy path"); !folder || machine != tc.machine || branch != tc.branch {
			t.Errorf("at %v wide: folder=%v machine=%v branch=%v, want machine=%v branch=%v", tc.width, folder, machine, branch, tc.machine, tc.branch)
		}
	}
}
