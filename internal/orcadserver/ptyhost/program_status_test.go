package ptyhost

import (
	"encoding/json"
	"testing"
)

func TestProgramStatusAGY(t *testing.T) {
	v := newVTState(80, 24, "")
	_, _, _, _, _, query := v.feedWithMeta([]byte("\x1b]75"))
	if query {
		t.Fatal("incomplete probe requested a reply")
	}
	_, _, changed, _, _, query := v.feedWithMeta([]byte("01;?\x1b\\"))
	if !query || changed {
		t.Fatal("probe must request one reply without changing status")
	}
	for _, tc := range []struct{ report, want string }{
		{"state=idle:app=antigravity", `{"state":"idle"}`},
		{"state=working:app=antigravity", `{"state":"working"}`},
		{"state=done:id=helper", `{"state":"working"}`},
		{"state=blocked:kind=question:app=antigravity", `{"state":"waiting"}`},
		{"state=clear", ""},
	} {
		_, _, _, _, got, query := v.feedWithMeta([]byte("\x1b]7501;" + tc.report + "\x07"))
		if query || got != tc.want {
			t.Errorf("%s: status=%q probe=%t, want %q and no probe", tc.report, got, query, tc.want)
		}
	}
	_, _, changed, _, done, _ := v.feedWithMeta([]byte("\x1b]7501;state=done:app=antigravity\x07"))
	var report struct {
		State string `json:"state"`
		At    int64  `json:"programStateAt"`
	}
	if !changed || json.Unmarshal([]byte(done), &report) != nil || report.State != "done" || report.At <= 0 {
		t.Fatalf("missing timestamped root Done: %q", done)
	}
	if _, _, changed, _, renewed, _ := v.feedWithMeta([]byte("\x1b]7501;state=done:app=antigravity\x07")); changed || renewed != done {
		t.Fatal("renewal changed the original Done observation")
	}
}
