package bots

import (
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestSidebarPinOrder(t *testing.T) {
	var saved []SidebarLayout
	s, tt, _ := layoutSidebar(t, &saved)
	menu := func(name, action string) {
		t.Helper()
		if err := tt.RightClick(name); err != nil {
			t.Fatal(err, tt.Texts())
		}
		tt.Frame()
		if err := tt.ChooseMenuItem(action); err != nil {
			t.Fatal(err, tt.Menu())
		}
		settle(tt)
	}
	menu("Gamma", "Pin bot")
	menu("Beta", "Pin bot")
	if got := ids(s.sidebarEntries(Callbacks{}, false)); !slices.Equal(got, []string{"c", "b", "a"}) {
		t.Fatal(got)
	}
	menu("Beta", "Move up")
	layout := saved[len(saved)-1]
	menu("Beta", "Unpin bot")
	if got := saved[len(saved)-1].Pins; !slices.Equal(got, []string{"c"}) {
		t.Fatal(got)
	}
	restored := NewState()
	restored.ApplySidebarLayout(ParseSidebarLayout(layout))
	restored.SetBots([]Bot{{ID: "a", Name: "Alpha"}, {ID: "b", Name: "Beta"}, {ID: "c", Name: "Gamma"}, {ID: "d", Name: "Delta"}, {ID: "e", Name: "Echo"}, {ID: "f", Name: "Foxtrot"}})
	restored.Details["d"] = &Detail{Chats: []Chat{{Status: "running"}}}
	restored.Details["e"] = &Detail{Chats: []Chat{{Unseen: true}}}
	restored.Details["f"] = &Detail{Items: []Item{{Status: "needs_you"}}}
	for _, folded := range []bool{false, true} {
		restored.Folded = folded
		if got := ids(restored.sidebarEntries(Callbacks{}, false)); !slices.Equal(got, []string{"f", "b", "c", "e", "d", "a"}) {
			t.Fatal(folded, got)
		}
	}
}

func TestSidebarHoverNeedsYou(t *testing.T) {
	for _, mode := range []string{"row", "face", "item", "chat", "items-only", "worker", "availability"} {
		t.Run(mode, func(t *testing.T) {
			s := NewState()
			s.SetBots([]Bot{{ID: "a", Name: "Atlas", Avatar: "mascot:E1"}, {ID: "b", Name: "Scout", Avatar: "mascot:A1"}})
			s.Details["b"] = &Detail{Chats: []Chat{{ID: "chat", Title: "Release checklist", NeedsReply: true, Ask: ChatAsk{Text: "Ship today?"}}}, Items: []Item{{Number: 1, Title: "Review notes", Status: "needs_you"}, {Number: 2, Title: "Background work", Status: "working"}}}
			if mode == "items-only" {
				s.Details["b"].Chats = nil
				s.Details["b"].Items[1].Status = "needs_you"
			}
			s.Folded = mode == "face"
			s.Collapsed = map[string]bool{"a": true, "b": true}
			s.Panel.own(choose(s.Folded, "b", "a"))
			s.Panel.Hidden, s.Panel.tab, s.Panel.itemSearch = true, panelChats, "old search"
			s.Panel.folded = map[string]bool{"Needs you": true}
			active := false
			cb := Callbacks{Palette: theme.Dark, OnSelect: func(id string) { s.SelectedID = id }, OnOpen: func() { active = true }}
			hostState := ui.NewSignal("")
			if mode == "availability" {
				b := s.byID("b")
				b.MachineID, b.MachineName = "remote", "Studio"
				cb.HostUnavailable = func(machine string) string {
					if machine == "remote" {
						return hostState.Get()
					}
					return ""
				}
			}
			tt := ui.NewTester(func() {
				v := newView(s, cb)
				ui.Row().Style(fill, style.Height(style.Fill), style.Background(theme.Dark.BgPanel)).Children(func() {
					ui.Column().Style(style.Width(278), style.Height(style.Fill), style.Background(theme.Dark.BgSidebar)).Children(func() { RenderSidebar(s, cb, v.read(func() bool { return active })) })
					ui.Column().Style(grow, style.Height(style.Fill)).Children(func() {
						ui.Show(v.read(func() bool { return active && !s.Panel.Hidden }), func() { v.aboutID(s.SelectedID).rightPanel() })
					})
				})
			}, 640, 360)
			settle(tt)
			if err := tt.Hover(choose(s.Folded, "Scout · Needs you", "Scout")); err != nil {
				t.Fatal(err, tt.Texts())
			}
			settle(tt)
			if active || !tt.HasText("2 things need you") || !tt.HasText(choose(mode == "items-only", "Idle", "Working")) || !tt.HasText("Scout") {
				t.Fatal(tt.Texts())
			}
			if mode == "availability" {
				for _, state := range []string{"Connecting", "Offline", "Paused", "Working"} {
					s.byID("b").Paused = state == "Paused"
					hostState.Set(choose(state == "Offline" || state == "Connecting", state, ""))
					s.Rev.Touch()
					settle(tt)
					_, review := tt.Find("Review")
					_, home := tt.Find("Open Scout’s Home")
					if !home || !tt.HasText(state) || review != (state == "Working") {
						t.Fatalf("state %s, home=%v review=%v: %v", state, home, review, tt.Texts())
					}
				}
				hostState.Set("Offline")
				settle(tt)
				clicker(t, tt)("Open Scout’s Home")
				if !active || !tt.Focused("Bot Home items") || !s.Collapsed["b"] {
					t.Fatal(tt.Texts())
				}
				checkReactive(t, tt)
				return
			}
			if mode == "worker" {
				d := s.Details["b"]
				d.Tools = []Tool{{Name: "Payments", SignIn: true}, {Name: "Deploy", Pending: true}, {Name: "Already signed in", SignIn: true, SignedIn: true}}
				d.Work = []Work{{DispatchID: "job", SessionID: "worker", Title: "Check invoice", WorkerStatus: "needs-you"}, {DispatchID: "dup", SessionID: "chat", Title: "Duplicate", WorkerStatus: "blocked"}}
				s.Rev.Touch()
				settle(tt)
				if !tt.HasText("5 things need you") || !tt.HasText("Check invoice") || !tt.HasText("Needs you to sign in") || tt.HasText("Duplicate") || tt.HasText("+1 more ask") {
					t.Fatal(tt.Texts())
				}
				d.Tools = append(d.Tools, Tool{Name: "Deploy 2", Pending: true})
				s.Rev.Touch()
				settle(tt)
				if !tt.HasText("+2 more asks") || !tt.HasText("6 things need you") {
					t.Fatal(tt.Texts())
				}
				clicker(t, tt)("Review")
				if !tt.Focused("Bot Home items") || !tt.HasText("Check invoice") {
					t.Fatal("review failed to focus worker inbox", tt.Texts())
				}
				clicker(t, tt)("Check invoice")
				if s.ChatID != "worker" || !s.Collapsed["b"] {
					t.Fatal("wrong chat or changed fold state", s.ChatID)
				}
				checkReactive(t, tt)
				return
			}
			if mode == "items-only" {
				if dir := os.Getenv("GORCA_RENDER_SNAPSHOT_DIR"); dir != "" {
					f, err := os.Create(filepath.Join(dir, "hover-two-items.png"))
					if err != nil {
						t.Fatal(err)
					}
					defer f.Close()
					if err := png.Encode(f, tt.Image()); err != nil {
						t.Fatal(err)
					}
				}
				clicker(t, tt)("2 items it flagged for you")
				clicker(t, tt)("#2 Background work")
				if s.SelectedID != "b" || s.Panel.item != 2 || !s.Collapsed["b"] {
					t.Fatal(tt.Texts())
				}
				checkReactive(t, tt)
				return
			}
			if mode == "item" || mode == "chat" {
				clicker(t, tt)("1 item it flagged for you")
				s.Details["b"].Items[0].Title = "Updated notes"
				s.Rev.Touch()
				settle(tt)
				if !tt.HasText("#1 Updated notes") || !tt.HasText("Waiting for your answer") || tt.HasText("Background work") {
					t.Fatal(tt.Texts())
				}
				if mode == "item" {
					clicker(t, tt)("#1 Updated notes")
					if s.Panel.item != 1 || s.Panel.Hidden {
						t.Fatal(tt.Texts())
					}
				} else {
					clicker(t, tt)("Release checklist")
					if s.ChatID != "chat" {
						t.Fatal(tt.Texts())
					}
				}
				if !active || s.SelectedID != "b" || !s.Collapsed["b"] {
					t.Fatal(tt.Texts())
				}
				checkReactive(t, tt)
				return
			}
			if err := tt.Hover("Review"); err != nil {
				t.Fatal(err, tt.Texts())
			}
			settle(tt)
			if dir := os.Getenv("GORCA_RENDER_SNAPSHOT_DIR"); dir != "" {
				f, err := os.Create(filepath.Join(dir, "bot-hover-"+mode+".png"))
				if err != nil {
					t.Fatal(err)
				}
				defer f.Close()
				if err := png.Encode(f, tt.Image()); err != nil {
					t.Fatal(err)
				}
			}
			clicker(t, tt)("Review")
			if s.SelectedID != "b" || s.Folded != (mode == "face") || !s.Collapsed["b"] || !s.Collapsed["a"] || !tt.HasText("Ship today?") || tt.HasText("2 things need you") || s.Panel.needsOnly || s.Panel.Hidden || s.Panel.folded["Needs you"] {
				t.Fatal(tt.Texts())
			}
			checkReactive(t, tt)
		})
	}
}
