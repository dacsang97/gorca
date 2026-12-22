package bots

import (
	"encoding/json"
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
