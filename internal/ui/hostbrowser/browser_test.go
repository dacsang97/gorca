package hostbrowser

import (
	"errors"
	"slices"
	"testing"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestPaths(t *testing.T) {
	for _, tt := range []struct{ in, clean, parent string }{
		{"/", "/", "/"},
		{"/root//work/../src/", "/root/src", "/root"},
		{`c:\Users\me\`, `C:\Users\me`, `C:\Users`},
		{`C:\`, `C:\`, "/"},
	} {
		if got := clean(tt.in); got != tt.clean {
			t.Errorf("clean(%q) = %q, want %q", tt.in, got, tt.clean)
		}
		if got := parent(tt.in); got != tt.parent {
			t.Errorf("parent(%q) = %q, want %q", tt.in, got, tt.parent)
		}
	}
	for _, tt := range []struct{ typed, want string }{
		{"~", "/root"}, {"~/a/", "/root/a"}, {"~a", "/srv/~a"}, {"/etc/", "/etc"}, {"../x", "/x"}, {"sub/", "/srv/sub"}, {`D:\x`, `D:\x`},
	} {
		if got := resolve(tt.typed, "/srv", "/root"); got != tt.want {
			t.Errorf("resolve(%q) = %q, want %q", tt.typed, got, tt.want)
		}
	}
	if got := crumbs("/root/src"); !slices.Equal(got, []crumb{{"/", "/"}, {"root", "/root"}, {"src", "/root/src"}}) {
		t.Errorf("crumbs = %v", got)
	}
	if got := crumbs(`C:\Users`); !slices.Equal(got, []crumb{{`C:\`, `C:\`}, {"Users", `C:\Users`}}) {
		t.Errorf("windows crumbs = %v", got)
	}
}

// host answers with the folders of a small tree whose home is /root.
type host struct {
	asked []string
	hold  bool
	held  []func()
}

func (h *host) list(path string, done func(Listing, error)) {
	h.asked = append(h.asked, path)
	tree := map[string]Listing{
		"":              {Path: "/root", Folders: []Folder{{"docs", "/root/docs", false}, {"my-app", "/root/my-app", false}, {"app", "/root/app", true}}},
		"/":             {Path: "/", Folders: []Folder{{"root", "/root", false}, {"srv", "/srv", false}}},
		"/root/app":     {Path: "/root/app", Folders: []Folder{{"src", "/root/app/src", false}}},
		"/root/app/src": {Path: "/root/app/src"},
		"/srv":          {Path: "/srv", Folders: []Folder{{"www", "/srv/www", false}}},
	}
	tree["/root"] = tree[""]
	answer := func() {
		if l, ok := tree[path]; ok {
			done(l, nil)
		} else {
			done(Listing{}, errors.New("file_not_found"))
		}
	}
	if h.hold {
		h.held = append(h.held, answer)
	} else {
		answer()
	}
}

func openBrowser(t *testing.T, h *host) (*Browser, *ui.Tester, *string) {
	t.Helper()
	b, picked := New(), new(string)
	tester := ui.NewTester(func() { b.Render(theme.Dark) }, 640, 620)
	t.Cleanup(func() {
		if at := append(tester.Untracked(), tester.OwnedWrites()...); len(at) > 0 {
			t.Errorf("signals misused: %v", at)
		}
	})
	b.Open(Request{Host: "n8n", List: h.list, OnSelect: func(path string) { *picked = path }})
	tester.Frame()
	tester.Frame()
	return b, tester, picked
}

func TestBrowserOpensFoldersAndSelects(t *testing.T) {
	_, tester, picked := openBrowser(t, &host{})
	for _, want := range []string{"docs", "app", "Git", "Opens as a project on this host · /root"} {
		if !tester.HasText(want) {
			t.Fatalf("missing %q: %v", want, tester.Texts())
		}
	}
	if err := tester.Click("Open folder app"); err != nil {
		t.Fatal(err)
	}
	tester.Frame()
	if !tester.HasText("src") || tester.HasText("docs") {
		t.Fatalf("did not open the folder: %v", tester.Texts())
	}
	if err := tester.Click("Select folder"); err != nil {
		t.Fatal(err)
	}
	if *picked != "/root/app" {
		t.Fatalf("picked %q", *picked)
	}
}

func TestBrowserKeys(t *testing.T) {
	b, tester, _ := openBrowser(t, &host{})
	at := func() string { return ui.Untrack(b.shown).Path }
	tester.Type("app")
	tester.Frame()
	if rows := ui.Untrack(b.rows); len(rows) != 2 || rows[0].Name != "app" {
		t.Fatalf("names that start with the text come first: %v", rows)
	}
	tester.Key(0, ui.KeyEnter)
	if at() != "/root/app" || b.query.Peek() != "" {
		t.Fatalf("Enter opened %q, field %q", at(), b.query.Peek())
	}
	tester.Key(0, ui.KeyBackspace)
	if at() != "/root" {
		t.Fatalf("Backspace in an empty field went to %q", at())
	}
	tester.Key(0, ui.KeyDown)
	tester.Key(0, ui.KeyDown)
	tester.Key(0, ui.KeyEnter)
	if at() != "/root/app" {
		t.Fatalf("the arrows chose %q", at())
	}
	tester.Type("x")
	tester.Key(0, ui.KeyEscape)
	if b.query.Peek() != "" || !b.open.Peek() {
		t.Fatal("Escape first clears the field")
	}
}

func TestBrowserTypedPath(t *testing.T) {
	b, tester, picked := openBrowser(t, &host{})
	tester.Type("/srv/w")
	tester.Frame()
	if rows := ui.Untrack(b.rows); len(rows) != 1 || rows[0].Path != "/srv/www" || ui.Untrack(b.chosen) != "" {
		t.Fatalf("a path being typed showed %v and offers %q", rows, ui.Untrack(b.chosen))
	}
	b.query.Set("/nowhere")
	b.edited()
	tester.Key(0, ui.KeyEnter)
	tester.Frame()
	if !tester.HasText("This folder does not exist.") || b.query.Peek() != "/nowhere" {
		t.Fatalf("a wrong path is told and kept: %v", tester.Texts())
	}
	b.query.Set("/srv")
	b.edited()
	tester.Key(0, ui.KeyEnter)
	b.pick()
	if *picked != "/srv" {
		t.Fatalf("picked %q", *picked)
	}
}

func TestBrowserDropsLateAnswers(t *testing.T) {
	h := &host{}
	b, _, _ := openBrowser(t, h)
	h.hold = true
	b.navigate("/root/app")
	b.navigate("/srv")
	if ui.Untrack(b.chosen) != "" {
		t.Fatal("a folder still loading can be selected")
	}
	h.held[1]()
	h.held[0]()
	if got := ui.Untrack(b.chosen); got != "/srv" {
		t.Fatalf("a late answer took over: %q", got)
	}
	asked := len(h.asked)
	b.navigate("/srv")
	if len(h.asked) != asked {
		t.Fatal("a folder already read was read again")
	}
}

func typed(b *Browser, text string) {
	b.query.Set(text)
	b.edited()
}

func TestBrowserCorrectsAWrongPath(t *testing.T) {
	h := &host{}
	b, tester, _ := openBrowser(t, h)
	typed(b, "/srv/nope")
	tester.Key(0, ui.KeyEnter)
	if b.problem == "" {
		t.Fatal("the wrong path opened")
	}
	typed(b, "/srv/w")
	if rows := ui.Untrack(b.rows); b.problem != "" || len(rows) != 1 || rows[0].Name != "www" {
		t.Fatalf("the error stayed: %q, %v", b.problem, rows)
	}
	typed(b, "/root/app")
	h.hold = true
	b.entering, b.known = false, map[string]Listing{}
	b.cursor.Set(-1)
	b.enter()
	typed(b, "/root/ap")
	h.held[0]()
	if b.query.Peek() != "/root/ap" {
		t.Fatal("a folder that opened late took the text being typed")
	}
}

func TestBrowserTypedBeforeTheFirstFolder(t *testing.T) {
	h := &host{hold: true}
	b, _, _ := openBrowser(t, h)
	typed(b, "/srv/")
	typed(b, "")
	h.hold = false
	for _, answer := range h.held {
		answer()
	}
	if got := ui.Untrack(b.shown).Path; got != "/root" {
		t.Fatalf("the first folder was lost, shows %q", got)
	}
	if dir, _, isPath := splitTyped(`C:\work\`, false); !isPath || dir != `C:\work\` {
		t.Fatal("a Windows path was taken for a filter")
	}
}

func TestBrowserStartsInAFolderOfHome(t *testing.T) {
	h := &host{}
	b := New()
	b.Open(Request{Start: "~/app", List: h.list})
	if got := ui.Untrack(b.shown).Path; got != "/root/app" || slices.Contains(h.asked, "~/app") {
		t.Fatalf("started in %q, asked %v", got, h.asked)
	}
	b.base = Listing{Path: "/data", Truncated: true, Folders: []Folder{{"my-srv", "/my-srv", false}}}
	b.known["/"] = Listing{Path: "/", Truncated: true, Folders: b.base.Folders}
	typed(b, "/srv")
	b.enter()
	if got := ui.Untrack(b.shown).Path; got != "/srv" {
		t.Fatalf("a folder the host left out opened as %q", got)
	}
}
