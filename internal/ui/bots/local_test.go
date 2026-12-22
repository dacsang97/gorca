package bots

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func roomTester(t *testing.T, messages string) *ui.Tester {
	t.Helper()
	s := NewState()
	s.GroupID = "g"
	s.Room.Group = Group{ID: "g", Name: "Eco"}
	if err := json.Unmarshal([]byte(messages), &s.Room.Messages); err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(func(c *ui.Context) {
		c.SetTheme(theme.Dark.UITheme())
		ui.Column(c).Fill().Children(func() { renderRoom(c, s, theme.Dark, Callbacks{}) })
	}, 700, 900)
	tt.Frame()
	tt.Frame()
	return tt
}

func TestRoomSaysHowATurnWithoutAReplyEnded(t *testing.T) {
	tt := roomTester(t, `[{"id":"m1","author":{"kind":"owner"},"text":"status?","serveState":"done","turns":[
		{"botName":"A","outcome":"success","state":"done","reply":null},
		{"botName":"B","outcome":"superseded","state":"done"},
		{"botName":"C","outcome":"cancelled","state":"stopped"},
		{"botName":"D","error":"D is paused.","state":"failed"},
		{"botName":"E","state":"done","reply":"**shipped** it"}]}]`)
	for _, want := range []string{"Ended without a reply", "Stopped before replying", "Failed: D is paused.", "shipped it"} {
		if !tt.HasText(want) {
			t.Errorf("%q missing: %q", want, tt.Texts())
		}
	}
	for _, raw := range []string{"success", "superseded", "cancelled", "**shipped** it", "Stop"} {
		for _, got := range tt.Texts() {
			if got == raw {
				t.Errorf("%q shown", raw)
			}
		}
	}
}

func TestRoomOffersStopOnlyWhileATurnIsInFlight(t *testing.T) {
	for name, messages := range map[string]string{
		"post waiting to be served": `[{"id":"m1","text":"go","serveState":"pending","turns":[]}]`,
		"turn running":              `[{"id":"m1","text":"go","serveState":"done","turns":[{"botName":"A","state":"running"}]}]`,
	} {
		if tt := roomTester(t, messages); !tt.HasText("Stop") {
			t.Errorf("%s: no Stop: %q", name, tt.Texts())
		}
	}
}

func roomMessages(from, to int) []Message {
	var out []Message
	for i := from; i <= to; i++ {
		m := Message{ID: fmt.Sprint("m", i), Text: fmt.Sprint("post ", i), Sequence: i}
		out = append(out, m)
	}
	return out
}

func TestRoomFollowsTheNewestMessageWithoutYankingAReader(t *testing.T) {
	s := NewState()
	s.EnterRoom("g", "")
	s.Room = Room{Group: Group{ID: "g"}, Messages: roomMessages(31, 90), HasOlder: true}
	tt := ui.NewTester(func(c *ui.Context) {
		c.SetTheme(theme.Dark.UITheme())
		ui.Column(c).Fill().Children(func() { renderRoom(c, s, theme.Dark, Callbacks{}) })
	}, 700, 600)
	frames := func() { tt.Frame(); tt.Frame(); tt.Frame() }
	frames()
	if !tt.HasText("post 90") || tt.HasText("post 31") {
		t.Fatalf("did not open at the newest message: %q", tt.Texts())
	}
	s.Room.Messages = append(s.Room.Messages, roomMessages(91, 92)...)
	frames()
	if !tt.HasText("post 92") {
		t.Fatalf("did not follow a new message: %q", tt.Texts())
	}
	tt.Scroll(350, 300, 0, -100000)
	frames()
	before, ok := tt.Find("post 31")
	if !ok || !tt.HasText("Load older messages") {
		t.Fatalf("scrolling up did not reach the first message: %q", tt.Texts())
	}
	s.Room.Messages = append(s.Room.Messages, roomMessages(93, 93)...)
	frames()
	if at, ok := tt.Find("post 31"); !ok || at != before {
		t.Fatalf("a new message moved the reader from %v to %v", before, at)
	}
	s.Room.Messages = append(roomMessages(1, 30), s.Room.Messages...)
	frames()
	if at, ok := tt.Find("post 31"); !ok || at.Y != before.Y {
		t.Fatalf("older messages moved the reading position from %v to %v: %q", before, at, tt.Texts())
	}
	s.EnterRoom("g", "other")
	s.Room = Room{Group: Group{ID: "g"}, Messages: roomMessages(1, 60)}
	frames()
	if !tt.HasText("post 60") || tt.HasText("post 1") {
		t.Fatalf("another thread did not open at its newest message: %q", tt.Texts())
	}
}

func TestRoomShowsATurnsReplyAndItsAnswerOnce(t *testing.T) {
	tt := roomTester(t, `[{"id":"m1","text":"go","turns":[
		{"botName":"A","reply":"Sent it.","answer":"The build is green.","state":"done"},
		{"botName":"B","reply":"All good: 7 files.","answer":"All good: 7 files.","state":"done"}]}]`)
	seen := map[string]int{}
	for _, text := range tt.Texts() {
		seen[text]++
	}
	for _, want := range []string{"Sent it.", "The build is green.", "All good: 7 files."} {
		if seen[want] != 1 {
			t.Errorf("%q shown %d times: %q", want, seen[want], tt.Texts())
		}
	}
}
