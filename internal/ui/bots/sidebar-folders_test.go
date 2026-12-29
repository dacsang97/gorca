package bots

import (
	"slices"
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

// folderState has bots a, b and c, a group g, and a folder f with b in it.
func folderState() *State {
	s := NewState()
	s.SetBots([]Bot{{ID: "a", Name: "Alpha", Agent: "claude"}, {ID: "b", Name: "Beta", Agent: "claude"}, {ID: "c", Name: "Gamma", Agent: "claude"}})
	s.Groups = []Group{{ID: "g", Name: "Room", Members: []GroupMember{{BotID: "a"}, {BotID: "b"}}}}
	s.folders = []BotFolder{{ID: "f", Name: "Work", Keys: []string{"b", "offline"}}}
	return s
}

func (s *State) placed() arrangement {
	return s.arrange(s.sidebarEntries(Callbacks{}, false), s.Groups)
}

func (a arrangement) String() string {
	out := strings.Join(a.root, " ")
	for _, key := range a.root {
		if id, ok := strings.CutPrefix(key, folderKeyPrefix); ok {
			out += " | " + id + ": " + strings.Join(a.members[id], " ")
		}
	}
	return out
}

func wantRows(t *testing.T, s *State, want string) {
	t.Helper()
	if got := s.placed().String(); got != want {
		t.Fatalf("rows are %q, want %q", got, want)
	}
}

func TestFoldersStandAboveSortedRowsAndKeepUnlistedBots(t *testing.T) {
	s := folderState()
	wantRows(t, s, "folder:f a c group:g | f: b")
	if !s.file([]string{"c", "group:g"}, "f") {
		t.Fatal("nothing was filed")
	}
	wantRows(t, s, "folder:f a | f: b c group:g")
	if s.view.order != "" {
		t.Fatalf("filing changed the sort to %q", s.view.order)
	}
	if s.file([]string{"c"}, "f") || s.file([]string{"c"}, "gone") {
		t.Fatal("filing where it is, or nowhere, counted as a move")
	}
	s.file([]string{"c"}, "")
	if got := s.folders[0].Keys; !slices.Equal(got, []string{"b", "offline", "group:g"}) {
		t.Fatalf("members: %v", got)
	}
	s.deleteFolder("f")
	wantRows(t, s, "a b c group:g")
}

func TestFolderMovesFollowTheSort(t *testing.T) {
	s := folderState()
	s.addFolder("Home", "", "")
	home := folderKey(s.folders[0].ID)
	// Folders change places in any sort.
	if !s.moveRowBy(home, s.placed(), 1) || s.view.order != "" || s.folders[0].ID != "f" {
		t.Fatalf("folders %+v, sort %q", s.folders, s.view.order)
	}
	// Among the other rows, only the owner's own order can hold it.
	if !s.moveRowBy(home, s.placed(), 1) || s.view.order != sortCustom {
		t.Fatalf("sort %q", s.view.order)
	}
	if got := s.placed().root; !slices.Equal(got, []string{"folder:f", "a", home, "c", "group:g"}) {
		t.Fatal(got)
	}
	// Dropped on a row of a folder, a folder lands before that folder.
	if !s.dropRow(home, "b", s.placed()) || s.placed().root[0] != home {
		t.Fatal(s.placed())
	}
}

func TestDroppingARowFilesItWhereItLands(t *testing.T) {
	s := folderState()
	if !s.dropRow("a", "folder:f", s.placed()) {
		t.Fatal("not filed on the folder")
	}
	wantRows(t, s, "folder:f c group:g | f: a b")
	if !s.dropRow("b", "c", s.placed()) || s.view.order != "" {
		t.Fatal("not taken out by a loose row")
	}
	wantRows(t, s, "folder:f b c group:g | f: a")
	if !s.dropRow("c", "b", s.placed()) || s.view.order != sortCustom {
		t.Fatal("not reordered among its siblings")
	}
	wantRows(t, s, "folder:f c b group:g | f: a")
	if !s.dropRow("group:g", "a", s.placed()) {
		t.Fatal("not filed beside a member")
	}
	wantRows(t, s, "folder:f c b | f: group:g a")
	if !s.dropRow("a", "b", s.placed()) {
		t.Fatal("not taken out before a loose row")
	}
	wantRows(t, s, "folder:f c a b | f: group:g")
	if s.dropRow("a", "a", s.placed()) {
		t.Fatal("a row dropped on itself moved")
	}
	// In the owner's own order, filing by menu goes last.
	s.file([]string{"c"}, "f")
	wantRows(t, s, "folder:f a b | f: group:g c")
}

func TestSavedFoldersAreReadSoundly(t *testing.T) {
	l := ParseSidebarLayout(map[string]any{"folders": []any{
		map[string]any{"id": "x", "name": " One ", "keys": []any{"a", "a", "folder:y", ""}, "folded": true, "color": "#679EEB"},
		map[string]any{"id": "x", "name": "Twice"},
		map[string]any{"id": "y", "name": "Two", "keys": []any{"a", "b"}},
		map[string]any{"id": "z", "name": "  "},
	}})
	if l == nil || len(l.Folders) != 2 || l.Folders[0].Name != "One" || !l.Folders[0].Folded ||
		!slices.Equal(l.Folders[0].Keys, []string{"a"}) || !slices.Equal(l.Folders[1].Keys, []string{"b"}) {
		t.Fatalf("%+v", l)
	}
	s := NewState()
	s.ApplySidebarLayout(l)
	saved := s.CurrentSidebarLayout()
	s.file([]string{"b"}, "x")
	if len(saved.Folders) != 2 || len(saved.Folders[0].Keys) != 1 {
		t.Fatalf("a later move changed what was saved: %+v", saved.Folders)
	}
}

func folderSidebar(t *testing.T, s *State, saved *[]SidebarLayout) (*ui.Tester, func(string)) {
	t.Helper()
	cb := Callbacks{Palette: theme.Dark, OnSidebarLayout: func(l SidebarLayout) { *saved = append(*saved, l) }}
	tt := ui.NewTester(func() {
		RenderSidebar(s, cb, rx.Const(false))
		RenderFolderDialog(s, cb)
	}, 520, 700)
	t.Cleanup(func() { checkReactive(t, tt) })
	settle(tt)
	return tt, clicker(t, tt)
}

func TestNewFolderFromTheMenuThenAddRenameAndDelete(t *testing.T) {
	var saved []SidebarLayout
	s := folderState()
	tt, click := folderSidebar(t, s, &saved)
	click("New bot, group or folder")
	click("New folder")
	if err := tt.Focus("Folder name"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	tt.Type("work")
	settle(tt)
	if !tt.HasText("This name is already in use.") {
		t.Fatalf("a taken name: %v", tt.Texts())
	}
	tt.Type(" two")
	settle(tt)
	click("Globe")
	click("Create folder")
	if len(s.folders) != 2 || s.folders[0].Name != "work two" || s.folders[0].Icon != "globe" || s.FolderEdit != nil {
		t.Fatalf("%+v %+v", s.folders, s.FolderEdit)
	}
	if last := saved[len(saved)-1]; len(last.Folders) != 2 {
		t.Fatalf("not saved: %+v", last)
	}

	click("Add bots or group chats")
	click("Beta") // in Work now
	click("Room")
	click("Move (2)")
	if got := s.folders[0].Keys; !slices.Equal(got, []string{"b", "group:g"}) || !slices.Equal(s.folders[1].Keys, []string{"offline"}) {
		t.Fatalf("%+v", s.folders)
	}
	if !tt.HasText("2 items") {
		t.Fatal(tt.Texts())
	}

	menu := func(row string, path ...string) {
		t.Helper()
		if err := tt.RightClick(row); err != nil {
			t.Fatal(err, tt.Texts())
		}
		tt.Frame()
		if err := tt.ChooseMenuItem(path...); err != nil {
			t.Fatal(err, tt.Menu())
		}
		settle(tt)
	}
	menu("Alpha", "Move to folder", "work two")
	if s.folderOf("a") != s.folders[0].ID {
		t.Fatal("the menu did not file Alpha")
	}
	menu("Alpha", "Move to folder", "No folder")
	if s.folderOf("a") != "" {
		t.Fatal("the menu did not take Alpha out")
	}
	menu("work two", "Delete folder…")
	click("Delete folder")
	if len(s.folders) != 1 || s.folderOf("b") != "" || !tt.HasText("Beta") {
		t.Fatalf("%+v %v", s.folders, tt.Texts())
	}
}

func TestAFoldedFolderSaysWhoWaitsAndASearchLooksInside(t *testing.T) {
	var saved []SidebarLayout
	s := folderState()
	s.Details["b"] = &Detail{Chats: []Chat{{ID: "ask", Title: "Deploy", NeedsReply: true, Status: "idle"}}}
	opened := ""
	cb := Callbacks{Palette: theme.Dark, OnSidebarLayout: func(l SidebarLayout) { saved = append(saved, l) }, OnSelect: func(id string) { opened = id; s.SelectedID = id }}
	tt := ui.NewTester(func() { RenderSidebar(s, cb, rx.Const(false)) }, 320, 700)
	t.Cleanup(func() { checkReactive(t, tt) })
	settle(tt)
	click := clicker(t, tt)
	if !tt.HasExactText("Beta") || !tt.HasText("1 bot") {
		t.Fatal(tt.Texts())
	}
	click("Work")
	if tt.HasExactText("Beta") || !tt.HasText("1 needs you") || !saved[len(saved)-1].Folders[0].Folded {
		t.Fatalf("folded: %v", tt.Texts())
	}
	click("1 needs you")
	if opened != "b" || s.ChatID != "ask" || !s.folders[0].Folded {
		t.Fatalf("opened %q chat %q", opened, s.ChatID)
	}
	s.SearchOpen, s.Search = true, "bet"
	s.Rev.Touch()
	settle(tt)
	if !tt.HasExactText("Beta") || !tt.HasExactText("Work") || tt.HasExactText("Alpha") {
		t.Fatalf("searching: %v", tt.Texts())
	}
}

func TestDraggingABotOntoAFolderFilesIt(t *testing.T) {
	var saved []SidebarLayout
	s := folderState()
	tt, _ := folderSidebar(t, s, &saved)
	middle := func(label string) ui.Point {
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("no %q in %v", label, tt.Texts())
		}
		return ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2}
	}
	tt.Drag(middle("Alpha"), middle("Work"))
	settle(tt)
	if s.folderOf("a") != "f" || len(saved) != 1 {
		t.Fatalf("%+v, saved %d times", s.folders, len(saved))
	}
}
