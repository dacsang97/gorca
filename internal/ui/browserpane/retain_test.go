package browserpane

import (
	"slices"
	"testing"

	"github.com/dacsang97/gorca/internal/ui/splittree"
	"github.com/dacsang97/gorca/internal/ui/theme"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func twoPages() *State {
	return NewFromTab(splittree.Tab{ID: "tab", ActivePageID: "a", URL: "https://a.test", BrowserPages: []splittree.BrowserPage{
		{ID: "a", URL: "https://a.test", Title: "Page A"}, {ID: "b", URL: "https://b.test", Title: "Page B"},
	}})
}

// hosts renders st with a box for each page's WebView, recording the mounts
// and the URLs each was asked for.
func hosts(f *fakePage, st *State) (tt *ui.Tester, mounts *[]string, asked map[string][]string) {
	mounts, asked = &[]string{}, map[string][]string{}
	tt = ui.NewTester(func() {
		cb := f.callbacks()
		cb.RenderWebView = func(key string, url func() string) bool {
			*mounts = append(*mounts, key)
			ui.Watch(url, func(u, _ string) { asked[key] = append(asked[key], u) })
			ui.Box().Label("web "+key).Style(s.Grow(1), s.Width(s.Fill))
			return true
		}
		Render(st, cb)
	}, 900, 500)
	return tt, mounts, asked
}

func TestTheWebViewHostStaysMounted(t *testing.T) {
	st := twoPages()
	f := &fakePage{live: Live{URL: "https://a.test", Loading: true}}
	tt, mounts, asked := hosts(f, st)
	defer func() { clean(t, tt) }()
	step := func(change func()) {
		change()
		st.Rev.Touch()
		tt.Frame()
	}
	step(func() { f.live.Loading = false })
	step(func() { f.live.Zoom = 1.5 })
	step(func() { f.live.Prompt = &Prompt{ID: 1, Kind: PromptPermission, Permissions: []string{"camera"}} })
	step(func() { f.live.Prompt, f.live.Downloads = nil, []Download{{ID: 1, Name: "x"}} })
	step(func() { f.live.LoadError = &LoadFailure{Description: "Refused"} })
	if !tt.HasText("Refused") {
		t.Fatalf("failure not shown: %q", tt.Texts())
	}
	if _, shown := tt.Find("web a"); shown {
		t.Fatal("the page shows under its failure")
	}
	step(func() { f.live.LoadError = nil })
	step(func() { st.FollowLive("https://a.test/next", "Next") })
	if err := tt.Focus("Browser address"); err != nil {
		t.Fatal(err)
	}
	tt.Key(ui.Cmd, ui.KeyF)
	tt.Type("needle")
	if !tt.Focused("Find in page") || f.last(t, CmdFind).Text != "needle" {
		t.Fatalf("typing in the find bar: %+v", f.commands)
	}
	if box, ok := tt.Find("web a"); !ok || box.H < 200 {
		t.Fatalf("the page is at %v", box)
	}
	if !slices.Equal(*mounts, []string{"a"}) || !slices.Equal(asked["a"], []string{"https://a.test", "https://a.test/next"}) {
		t.Fatalf("mounted %v, asked for %v", *mounts, asked)
	}

	// Another page has its own WebView, and its URL goes to no other.
	if err := tt.Click("Page B"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(*mounts, []string{"a", "b"}) || len(asked["a"]) != 2 || !slices.Equal(asked["b"], []string{"https://b.test"}) {
		t.Fatalf("mounted %v, asked for %v", *mounts, asked)
	}
	if tt.HasExactText("Close Find") || st.findOpen.Peek() {
		t.Fatal("the find bar stayed open on another page")
	}
}

func TestAnUnrelatedTouchMakesNothing(t *testing.T) {
	st := twoPages()
	f := &fakePage{live: Live{URL: "https://a.test", Zoom: 1.5, Downloads: []Download{{ID: 1, Name: "one", Total: 10}, {ID: 2, Name: "two", Total: 10}}}}
	tt, _, _ := hosts(f, st)
	defer func() { clean(t, tt) }()
	tt.Frame()
	before := tt.Stats()
	st.WorktreeID = "elsewhere"
	st.Rev.Touch()
	tt.Frame()
	if after := tt.Stats(); after.Made != before.Made || after.Arranged != before.Arranged || after.Painted != before.Painted {
		t.Fatalf("an unrelated touch did work: %+v, then %+v", before, after)
	}

	// Rows and texts that change keep their elements.
	f.live.Downloads = []Download{{ID: 1, Name: "one", Received: 5, Total: 10}, {ID: 2, Name: "two", Total: 10}}
	f.live.Zoom = 1.25
	st.Pages[1].Title = "Renamed"
	st.Rev.Touch()
	tt.Frame()
	if made := tt.Stats().Made - before.Made; made != 0 {
		t.Errorf("progress, zoom and a title made %d nodes", made)
	}
	if !tt.HasText("50% · 5 B of 10 B") || !tt.HasText("125%") || !tt.HasText("Renamed") {
		t.Errorf("not followed: %q", tt.Texts())
	}
}

func TestTheAddressIsEditedAndSubmitted(t *testing.T) {
	st := twoPages()
	f := &fakePage{live: Live{URL: "https://a.test"}}
	var went []string
	tt := ui.NewTester(func() {
		cb := f.callbacks()
		cb.OnNavigate = func(u string) { went = append(went, u) }
		Render(st, cb)
	}, 900, 500)
	defer func() { clean(t, tt) }()
	if err := tt.Focus("Browser address"); err != nil {
		t.Fatal(err)
	}
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("localhost:3000")
	if st.AddressInput != "localhost:3000" {
		t.Fatalf("typed %q", st.AddressInput)
	}
	// The page moving does not take what is typed.
	st.FollowLive("https://a.test/other", "")
	st.Rev.Touch()
	tt.Frame()
	if field, _ := tt.AccessByRole(ui.RoleTextField, "Browser address"); field.Value != "localhost:3000" {
		t.Fatalf("the field shows %q", field.Value)
	}
	tt.Key(0, ui.KeyEnter)
	if !slices.Equal(went, []string{"http://localhost:3000"}) || st.CurrentURL != "http://localhost:3000" {
		t.Fatalf("went to %v, at %q", went, st.CurrentURL)
	}
	if err := tt.Focus("Reload"); err != nil {
		t.Fatal(err)
	}
	tt.Key(ui.Cmd, ui.KeyL)
	if !tt.Focused("Browser address") {
		t.Fatal("Cmd+L did not go to the address")
	}
}

func TestAPageThatCannotShowIsTriedAgainAtTheNextURL(t *testing.T) {
	st := NewFromTab(splittree.Tab{ID: "tab", URL: "https://a.test", Title: "Restored"})
	tries, works := 0, false
	tt := ui.NewTester(func() {
		Render(st, Callbacks{Palette: theme.Colors, RenderWebView: func(string, func() string) bool {
			tries++
			if works {
				ui.Text("the page")
			}
			return works
		}})
	}, 900, 500)
	defer func() { clean(t, tt) }()
	if tries != 1 || !tt.HasText("Restored") || !tt.HasText("https://a.test") {
		t.Fatalf("tries %d, %q", tries, tt.Texts())
	}
	if err := tt.Click("Reload"); err != nil || tries != 2 {
		t.Fatalf("reload: %v, tries %d", err, tries)
	}
	works = true
	st.Navigate("https://b.test")
	st.Rev.Touch()
	tt.Frame()
	st.Navigate("https://c.test")
	st.Rev.Touch()
	tt.Frame()
	if tries != 3 || !tt.HasText("the page") {
		t.Fatalf("tries %d, %q", tries, tt.Texts())
	}
}
