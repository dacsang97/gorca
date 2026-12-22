package pairing

import (
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

// newTester shows view in GOrca's dark theme. The test fails at its end if
// the view read what it does not follow, or misused signals.
func newTester(t *testing.T, view func(), width, height float32) *ui.Tester {
	t.Helper()
	tt := ui.NewTester(func() {
		ui.Current().SetThemes(theme.Light.UITheme(), theme.Dark.UITheme())
		view()
	}, width, height)
	tt.SetDark(true)
	tt.Advance(time.Second) // the colors move to the dark theme's
	t.Cleanup(func() {
		if got := tt.Untracked(); len(got) != 0 {
			t.Errorf("untracked reads: %v", got)
		}
		if got := tt.OwnedWrites(); len(got) != 0 {
			t.Errorf("writes in the view: %v", got)
		}
		if got := tt.StaticEffects(); len(got) != 0 {
			t.Errorf("effects that follow nothing: %v", got)
		}
		if got := tt.DisposedMemos(); len(got) != 0 {
			t.Errorf("memos used after their view went: %v", got)
		}
	})
	return tt
}

// refresh tells the views the State changed, as the app does, and draws.
func refresh(s *State, tt *ui.Tester) {
	s.Rev.Touch()
	tt.Frame()
}

func testOffer() *orcarpc.CreatePairingOfferResult {
	endpoint := "ws://100.64.0.1:8444"
	return &orcarpc.CreatePairingOfferResult{Available: true, PairingURL: "orca://pair?code=example", Endpoint: &endpoint}
}

func TestClosingScrubsHoweverItCloses(t *testing.T) {
	for name, closeModal := range map[string]func(*State, *ui.Tester) error{
		"close button": func(_ *State, tt *ui.Tester) error { return tt.Click("Close") },
		"escape":       func(_ *State, tt *ui.Tester) error { tt.Key(0, ui.KeyEscape); return nil },
		"app":          func(s *State, _ *ui.Tester) error { s.Close(); return nil },
		"field":        func(s *State, _ *ui.Tester) error { s.Open = false; s.Rev.Touch(); return nil },
	} {
		t.Run(name, func(t *testing.T) {
			st, closed := NewState(), 0
			tt := newTester(t, func() { RenderModal(st, Callbacks{Palette: theme.Colors, OnClose: func() { closed++ }}) }, 720, 640)
			for range 2 {
				st.Open = true
				if err := st.SetOffer(testOffer()); err != nil {
					t.Fatal(err)
				}
				refresh(st, tt)
				tt.Advance(time.Second)
				if !tt.HasText("Scan with Orca Mobile") {
					t.Fatal("the modal did not open")
				}
				if err := closeModal(st, tt); err != nil {
					t.Fatal(err)
				}
				tt.Frame()
				if st.Open || st.PairingURL != "" || st.QRBitmap != nil {
					t.Fatal("closing left the pairing code in memory")
				}
				tt.Advance(time.Second)
				if tt.HasText("Pair Orca Mobile App") {
					t.Fatal("the modal stayed open")
				}
			}
			if closed != 2 {
				t.Fatalf("OnClose ran %d times for 2 closings", closed)
			}
			// An answer that comes after closing leaves nothing behind.
			if err := st.SetOffer(testOffer()); err != nil {
				t.Fatal(err)
			}
			refresh(st, tt)
			if st.PairingURL != "" || st.QRBitmap != nil {
				t.Fatal("a late offer stayed in memory")
			}
		})
	}
}

func TestPollsMakeNothingAndRowsStay(t *testing.T) {
	seen := int64(1733560000000)
	devices := func(name string) []orcarpc.SanitizedPairedDevice {
		return []orcarpc.SanitizedPairedDevice{
			{DeviceID: "one", Name: "First phone", Scope: "mobile", LastSeenAt: &seen},
			{DeviceID: "two", Name: name, Scope: "mobile", LastSeenAt: &seen},
		}
	}
	st := NewState()
	st.Open, st.Devices = true, devices("Second phone")
	if err := st.SetOffer(testOffer()); err != nil {
		t.Fatal(err)
	}
	tt := newTester(t, func() {
		RenderModal(st, Callbacks{Palette: theme.Colors, OnRemoveDevice: func(string) {}, OnRequestOffer: func(bool, bool) {}})
	}, 760, 760)
	refresh(st, tt)
	tt.Advance(time.Second)
	made := tt.Stats().Made
	st.Devices, st.HostLANIP = devices("Second phone"), "192.168.1.9"
	refresh(st, tt)
	if got := tt.Stats().Made - made; got != 0 {
		t.Errorf("a poll that changed nothing shown made %d nodes", got)
	}
	st.Devices = devices("Renamed phone")
	refresh(st, tt)
	if got := tt.Stats().Made - made; got != 0 || !tt.HasText("Renamed phone") {
		t.Errorf("a renamed phone made %d nodes: %v", got, tt.Texts())
	}
}

func TestRouteStaysWhileAnOfferLoads(t *testing.T) {
	st := NewState()
	st.Open, st.Loading, st.Reach = true, true, "tailnet"
	asked := 0
	tt := newTester(t, func() {
		RenderModal(st, Callbacks{Palette: theme.Colors, OnChangeReach: func(string) { asked++ }})
	}, 760, 760)
	tt.Frame()
	if err := tt.Click("LAN"); err != nil {
		t.Fatal(err)
	}
	if asked != 0 || st.Reach != "tailnet" {
		t.Fatalf("changed to %q while loading, asked %d times", st.Reach, asked)
	}
	st.Loading = false
	refresh(st, tt)
	if err := tt.Click("LAN"); err != nil || asked != 1 || st.Reach != "lan" {
		t.Fatalf("the refused route was left chosen: reach %q, asked %d times: %v", st.Reach, asked, err)
	}
}

func TestLANRestartAndAccountFollowTheApp(t *testing.T) {
	st := NewState()
	st.Open, st.Reach = true, "relay"
	st.ErrorMsg = "loopback_only"
	can, email := false, ""
	tt := newTester(t, func() {
		RenderModal(st, Callbacks{
			Palette: theme.Colors, OnEnableLAN: func() {}, CanEnableLAN: func() bool { return can },
			OnCloudSettings: func() {}, CloudEmail: func() string { return email },
		})
	}, 760, 760)
	tt.Frame()
	if tt.HasText("Listen on network…") || !tt.HasText("Sign in to Orca Cloud") {
		t.Fatalf("before: %v", tt.Texts())
	}
	can, email = true, "owner@example.com"
	refresh(st, tt)
	if !tt.HasText("Listen on network…") || !tt.HasText("Account · owner@example.com") {
		t.Fatalf("after: %v", tt.Texts())
	}
}
