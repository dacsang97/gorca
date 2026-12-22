package browserpane

import (
	"testing"

	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

type fakePage struct {
	live     Live
	commands []Command
	answers  []PromptAnswer
	keys     []string
}

func (f *fakePage) callbacks() Callbacks {
	return Callbacks{
		Palette:       theme.Colors,
		RenderWebView: func(string, func() string) bool { return true },
		Live:          func(string) (Live, bool) { return f.live, true },
		OnCommand: func(key string, cmd Command) {
			f.keys = append(f.keys, key)
			f.commands = append(f.commands, cmd)
		},
		OnAnswer: func(_ string, a PromptAnswer) { f.answers = append(f.answers, a) },
	}
}

func (f *fakePage) last(t *testing.T, want CommandKind) Command {
	t.Helper()
	if len(f.commands) == 0 || f.commands[len(f.commands)-1].Kind != want {
		t.Fatalf("commands = %+v, want last %d", f.commands, want)
	}
	return f.commands[len(f.commands)-1]
}

func TestBrowserControlsFollowThePage(t *testing.T) {
	st := NewFromTab(splittree.Tab{ID: "tab", ActivePageID: "page-1", URL: "https://example.com", BrowserPages: []splittree.BrowserPage{{ID: "page-1", URL: "https://example.com"}}})
	f := &fakePage{live: Live{URL: "https://example.com", CanGoBack: true, Loading: true}}
	tt := ui.NewTester(func() { Render(st, f.callbacks()) }, 900, 500)
	defer func() { clean(t, tt) }()

	if err := tt.Click("Stop"); err != nil {
		t.Fatalf("a loading page has no Stop: %v (%v)", err, tt.Texts())
	}
	f.last(t, CmdStop)
	if f.keys[0] != "page-1" {
		t.Fatalf("command went to %q, want the page's own WebView", f.keys[0])
	}
	if err := tt.Click("Back"); err != nil {
		t.Fatal(err)
	}
	f.last(t, CmdBack)
	n := len(f.commands)
	_ = tt.Click("Forward") // disabled: the page has no forward history
	if len(f.commands) != n {
		t.Fatalf("a disabled Forward acted: %+v", f.commands)
	}

	f.live = Live{URL: "https://example.com", LoadError: &LoadFailure{Description: "The server refused the connection or is not running."}}
	st.Rev.Touch()
	tt.Frame()
	if !tt.HasText("This page couldn't load") || !tt.HasText("The server refused the connection or is not running.") {
		t.Fatalf("load failure not shown: %v", tt.Texts())
	}
	if err := tt.Click("Retry"); err != nil {
		t.Fatal(err)
	}
	f.last(t, CmdReload)

	f.live = Live{URL: "https://example.com", Zoom: 1.25}
	st.Rev.Touch()
	tt.Frame()
	if err := tt.Click("125%"); err != nil {
		t.Fatalf("zoom is not shown: %v", tt.Texts())
	}
	f.last(t, CmdZoomReset)
}

func TestBrowserShortcutsFindAndFocus(t *testing.T) {
	st := NewFromTab(splittree.Tab{ID: "tab", URL: "https://example.com"})
	f := &fakePage{live: Live{URL: "https://example.com", Find: FindResult{Matches: 3, Active: 1}}}
	tt := ui.NewTester(func() { Render(st, f.callbacks()) }, 900, 500)
	defer func() { clean(t, tt) }()
	if err := tt.Click("Go"); err != nil { // focus inside the pane
		t.Fatal(err)
	}
	tt.Key(ui.Cmd, ui.KeyF)
	st.Rev.Touch()
	tt.Frame()
	if !tt.HasText("Find in page") {
		t.Fatalf("Cmd+F did not open the find bar: %v", tt.Texts())
	}
	st.findQuery.Set("needle")
	st.Rev.Touch()
	tt.Frame()
	if !tt.HasText("1 of 3") {
		t.Fatalf("find result not shown: %v", tt.Texts())
	}
	if err := tt.Click("Next Match"); err != nil {
		t.Fatal(err)
	}
	if cmd := f.last(t, CmdFind); cmd.Text != "needle" || !cmd.Next || cmd.Backward {
		t.Fatalf("next match = %+v", cmd)
	}
	if err := tt.Click("Previous Match"); err != nil {
		t.Fatal(err)
	}
	if cmd := f.last(t, CmdFind); !cmd.Backward {
		t.Fatalf("previous match = %+v", cmd)
	}
	if err := tt.Click("Close Find"); err != nil {
		t.Fatal(err)
	}
	if k := f.commands[len(f.commands)-2].Kind; k != CmdStopFind {
		t.Fatalf("closing find did not clear its highlights: %+v", f.commands)
	}
	f.last(t, CmdFocusPage)
	st.Rev.Touch()
	tt.Frame()
	if tt.HasText("1 of 3") {
		t.Fatal("find bar stayed open")
	}
	if err := tt.Click("Go"); err != nil { // the find field took the focus with it
		t.Fatal(err)
	}
	tt.Key(ui.Cmd, ui.KeyEqual)
	f.last(t, CmdZoomIn)
	tt.Key(ui.Cmd, ui.KeyR)
	f.last(t, CmdReload)
}

func TestBrowserPromptsAnswerTheirPage(t *testing.T) {
	st := NewFromTab(splittree.Tab{ID: "tab", URL: "https://meet.example"})
	f := &fakePage{live: Live{URL: "https://meet.example", Prompt: &Prompt{ID: 7, Kind: PromptPermission, Origin: "https://meet.example", Permissions: []string{"camera", "microphone"}}}}
	tt := ui.NewTester(func() { Render(st, f.callbacks()) }, 900, 500)
	defer func() { clean(t, tt) }()
	if !tt.HasText("meet.example wants to use your camera and use your microphone") {
		t.Fatalf("permission prompt: %v", tt.Texts())
	}
	if err := tt.Click("Block"); err != nil {
		t.Fatal(err)
	}
	if len(f.answers) != 1 || f.answers[0].ID != 7 || f.answers[0].Allow {
		t.Fatalf("answers = %+v", f.answers)
	}

	f.live.Prompt = &Prompt{ID: 8, Kind: PromptAuth, Host: "router.lan", Realm: "admin"}
	st.Rev.Touch()
	tt.Frame()
	st.authUser.Set("root")
	st.authPass.Set("hunter2")
	st.Rev.Touch()
	tt.Frame()
	if err := tt.Click("Sign In"); err != nil {
		t.Fatalf("auth prompt: %v (%v)", err, tt.Texts())
	}
	if a := f.answers[1]; a.ID != 8 || !a.Allow || a.Username != "root" || a.Password != "hunter2" {
		t.Fatalf("sign in answer = %+v", a)
	}
	if st.authPass.Peek() != "" {
		t.Fatal("the password stayed in the pane after signing in")
	}

	f.live.Prompt = nil
	f.live.Downloads = []Download{{ID: 1, Name: "report.pdf", Received: 512, Total: 1024}, {ID: 2, Name: "done.zip", Received: 2048, Done: true}}
	st.Rev.Touch()
	tt.Frame()
	if !tt.HasText("50% · 512 B of 1.0 KB") || !tt.HasText("Saved · 2.0 KB") {
		t.Fatalf("downloads: %v", tt.Texts())
	}
	if err := tt.Click("Cancel Download"); err != nil {
		t.Fatal(err)
	}
	if cmd := f.last(t, CmdCancelDownload); cmd.Download != 1 {
		t.Fatalf("cancel = %+v", cmd)
	}
	if err := tt.Click("Show in Folder"); err != nil {
		t.Fatal(err)
	}
	if cmd := f.last(t, CmdShowDownload); cmd.Download != 2 {
		t.Fatalf("show = %+v", cmd)
	}
}

func TestFollowLiveKeepsWhatTheUserTypes(t *testing.T) {
	st := NewFromTab(splittree.Tab{ID: "tab", ActivePageID: "p1", URL: "http://localhost:3000", BrowserPages: []splittree.BrowserPage{{ID: "p1", URL: "http://localhost:3000"}}})
	if u, ti := st.FollowLive("http://localhost:3000", ""); u || ti {
		t.Fatal("the page arriving where asked is no change")
	}
	if u, _ := st.FollowLive("http://localhost:3000/login", "Sign in"); !u || st.CurrentURL != "http://localhost:3000/login" || st.AddressInput != st.CurrentURL || st.Pages[0].URL != st.CurrentURL || st.Pages[0].Title != "Sign in" {
		t.Fatalf("redirect not followed: %+v", st)
	}
	st.AddressInput = "github.com/dacs"
	st.FollowLive("http://localhost:3000/home", "")
	if st.AddressInput != "github.com/dacs" || st.CurrentURL != "http://localhost:3000/home" {
		t.Fatalf("following the page overwrote typing: %q / %q", st.AddressInput, st.CurrentURL)
	}
	// The page still on the old URL while a typed one loads is not followed back.
	st.Navigate("https://example.com")
	if u, _ := st.FollowLive("http://localhost:3000/home", ""); u || st.CurrentURL != "https://example.com" {
		t.Fatalf("pane pulled back to the old page: %q", st.CurrentURL)
	}
}

func TestPagesOpenAfterActiveAndCloseToNeighbour(t *testing.T) {
	st := NewFromTab(splittree.Tab{ID: "tab", ActivePageID: "a", URL: "https://a.test", BrowserPages: []splittree.BrowserPage{{ID: "a", URL: "https://a.test"}, {ID: "c", URL: "https://c.test"}}})
	st.AddPage(splittree.BrowserPage{ID: "b", URL: "https://b.test"})
	if ids := pageIDs(st); ids != "a,b,c" || st.ActivePageID != "b" || st.CurrentURL != "https://b.test" || st.PageKey() != "b" {
		t.Fatalf("pages %s active %s url %s", ids, st.ActivePageID, st.CurrentURL)
	}
	next, ok := st.RemovePage("b")
	if !ok || next.ID != "c" || st.ActivePageID != "c" || pageIDs(st) != "a,c" {
		t.Fatalf("closing the active page went to %+v (%s)", next, pageIDs(st))
	}
	if next, ok := st.RemovePage("a"); !ok || next.ID != "c" || st.ActivePageID != "c" {
		t.Fatalf("closing another page moved off the active one: %+v", next)
	}
	if _, ok := st.RemovePage("c"); ok {
		t.Fatal("closed a tab's last page")
	}

	bare := NewFromTab(splittree.Tab{ID: "bare", URL: "https://x.test"})
	bare.AddPage(splittree.BrowserPage{ID: "new", URL: "https://y.test"})
	if pageIDs(bare) != ",new" || bare.Pages[0].URL != "https://x.test" {
		t.Fatalf("a tab without pages lost the page it showed: %+v", bare.Pages)
	}
	if PageKey(bare.StateKey, "") != "bare" {
		t.Fatal("the tab's own page changed WebView")
	}
}

func pageIDs(st *State) string {
	s := ""
	for i, p := range st.Pages {
		if i > 0 {
			s += ","
		}
		s += p.ID
	}
	return s
}

func TestNextZoomSteps(t *testing.T) {
	for _, tc := range []struct {
		cur  float64
		out  bool
		want float64
	}{{1, false, 1.1}, {1, true, 0.9}, {1.05, false, 1.1}, {1.05, true, 1}, {5, false, 5}, {0.25, true, 0.25}} {
		if got := NextZoom(tc.cur, tc.out); got != tc.want {
			t.Errorf("NextZoom(%v, %v) = %v, want %v", tc.cur, tc.out, got, tc.want)
		}
	}
}
