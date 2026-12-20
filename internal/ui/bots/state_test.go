package bots

import (
	"testing"
	"time"
)

func TestKeysLeaveTheScreen(t *testing.T) {
	s := NewState()
	now := time.Now()
	s.ShowKey("wh1", "k-revealed", false, now)
	s.ShowKey("wh2", "k-new", true, now.Add(10*time.Second))
	if s.Revealed["wh1"] == "" || s.NewKeys["wh2"] == "" {
		t.Fatal("keys not shown")
	}
	// Each key goes at its own time: the newer one does not hold the older.
	if s.ExpireKeys(now.Add(KeyShownFor - time.Second)) {
		t.Fatal("expired early")
	}
	if !s.ExpireKeys(now.Add(KeyShownFor)) || s.Revealed["wh1"] != "" || s.NewKeys["wh2"] == "" {
		t.Fatalf("the older key: %v %v", s.Revealed, s.NewKeys)
	}
	if !s.ExpireKeys(now.Add(10*time.Second+KeyShownFor)) || len(s.Revealed)+len(s.NewKeys)+len(s.KeysShownAt) != 0 {
		t.Fatalf("the newer key: %v %v", s.Revealed, s.NewKeys)
	}
	s.ShowKey("wh1", "k", false, now)
	s.ClearKeys()
	if len(s.Revealed) != 0 {
		t.Fatal("ClearKeys left a key")
	}
	// A new key replaces the one shown for the same hook.
	s.ShowKey("wh1", "old", false, now)
	s.ShowKey("wh1", "new", true, now)
	if s.Revealed["wh1"] != "" || s.NewKeys["wh1"] != "new" {
		t.Fatalf("%v %v", s.Revealed, s.NewKeys)
	}
}

func TestAnOlderReloadNeverOverwritesANewerOne(t *testing.T) {
	s := NewState()
	b1, b2 := Bot{ID: "b1", Name: "Alpha"}, Bot{ID: "b2", Name: "Beta"}
	newer := Refresh{Seq: 2, IsDesktop: true, Bots: []Bot{b1, b2}, Details: map[string]*Detail{"b1": {Items: []Item{{Number: 7}}}}}
	if !s.Apply(newer) {
		t.Fatal("newer not taken")
	}
	older := Refresh{Seq: 1, IsDesktop: false, Bots: []Bot{b1}, Details: map[string]*Detail{"b1": {Items: nil}}}
	if s.Apply(older) {
		t.Fatal("an older reload was taken")
	}
	if len(s.Bots) != 2 || len(s.Details["b1"].Items) != 1 || !s.IsDesktop {
		t.Fatalf("overwritten: %+v %v", s.Bots, s.IsDesktop)
	}
	// Reloading one bot's page leaves the others' alone and refreshes what all bots share.
	s.Details["b2"].Items = []Item{{Number: 9}}
	l := Listener{Bind: "127.0.0.1:1"}
	part := Refresh{
		Seq: 3, IsDesktop: true, Bots: []Bot{b1, b2}, Details: map[string]*Detail{"b1": {Items: []Item{{Number: 8}}}},
		Automations: map[string][]Automation{"b2": {{ID: "a"}}}, Listener: &l,
	}
	if !s.Apply(part) {
		t.Fatal("partial not taken")
	}
	if s.Details["b1"].Items[0].Number != 8 || s.Details["b2"].Items[0].Number != 9 {
		t.Fatalf("items: %+v %+v", s.Details["b1"].Items, s.Details["b2"].Items)
	}
	if len(s.Details["b2"].Automations) != 1 || len(s.Details["b1"].Automations) != 0 || s.Details["b1"].Listener.Bind != "127.0.0.1:1" {
		t.Fatalf("shared: %+v", s.Details)
	}
	// A list-only reload (nothing for the pages) keeps every page.
	if !s.Apply(Refresh{Seq: 4, IsDesktop: true, Bots: []Bot{b1}}) || len(s.Details) != 1 || s.Details["b1"].Items[0].Number != 8 {
		t.Fatalf("list only: %+v", s.Details)
	}
}

func TestLocalScheduleRules(t *testing.T) {
	for _, tt := range []struct {
		at     string
		repeat int
		want   string
	}{
		{"09:00", 1, "FREQ=WEEKLY;BYDAY=MO,TU,WE,TH,FR;BYHOUR=9;BYMINUTE=0"},
		{"17:35", 0, "FREQ=DAILY;BYHOUR=17;BYMINUTE=35"},
		{"24:05", 0, ""},
		{"10:60", 1, ""},
	} {
		if got := (Schedule{At: tt.at, Repeat: tt.repeat}).rule(); got != tt.want {
			t.Errorf("%s: %s", tt.at, got)
		}
	}
}

func TestBotPicturesAndImportCompatibility(t *testing.T) {
	for _, id := range append(mascots[:len(mascots):len(mascots)], "S2") {
		if Picture("mascot:"+id) == nil {
			t.Errorf("missing mascot %s", id)
		}
	}
	if Picture("file:logo") != nil || Picture("mascot:..") != nil {
		t.Fatal("non-mascot image loaded")
	}
}
