package uikit

import (
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func TestMachineRenameCommit(t *testing.T) {
	cases := []struct {
		original, custom, draft, want string
		ok                            bool
	}{
		{"Studio", "", "  Build   box ", "Build box", true},
		{"Studio", "", "Studio", "", false},         // unchanged
		{"Studio", "Build box", "Studio", "", true}, // the saved name clears the label
		{"Studio", "Build box", "   ", "", true},    // blank clears it too
		{"Studio", "Build box", "Build box", "Build box", false},
		{"Studio", "", strings.Repeat("x", MachineNameMaxLen+1), "", false},
	}
	for _, tc := range cases {
		got, ok := MachineRenameCommit(tc.original, tc.custom, tc.draft)
		if got != tc.want || ok != tc.ok {
			t.Errorf("MachineRenameCommit(%q, %q, %q) = %q, %v; want %q, %v", tc.original, tc.custom, tc.draft, got, ok, tc.want, tc.ok)
		}
	}
}

func TestMachineRenameDialogSavesAndResets(t *testing.T) {
	r := NewMachineRename()
	var saved [][2]string
	tester := ui.NewTester(func() {
		MachineRenameDialog(r, theme.Colors, func(id, label string) { saved = append(saved, [2]string{id, label}) })
	}, 640, 480)

	r.Begin("studio", "Studio", "studio.ts.net:6768 · Orca link", "")
	tester.Advance(time.Second)
	if !tester.HasText("Rename machine") || !tester.HasText("studio.ts.net:6768 · Orca link") {
		t.Fatalf("dialog does not identify the machine: %v", tester.Texts())
	}
	if tester.HasText("Esc") {
		t.Fatal("dialog header must not repeat the Esc key next to its close button")
	}
	if tester.HasText("Use saved name") {
		t.Fatal("a machine without a custom name has nothing to reset")
	}
	r.Draft.Set("Build box")
	tester.Advance(time.Second)
	if err := tester.Click("Save"); err != nil {
		t.Fatal(err)
	}
	tester.Advance(time.Second)
	if r.Open.Peek() || len(saved) != 1 || saved[0] != [2]string{"studio", "Build box"} {
		t.Fatalf("save: open %v, saved %v", r.Open.Peek(), saved)
	}

	r.Begin("studio", "Studio", "", "Build box")
	tester.Advance(time.Second)
	if !tester.HasText("Shown as Build box") {
		t.Fatalf("dialog must show the current custom name: %v", tester.Texts())
	}
	if err := tester.Click("Use saved name"); err != nil {
		t.Fatal(err)
	}
	tester.Advance(time.Second)
	if r.Open.Peek() || len(saved) != 2 || saved[1] != [2]string{"studio", ""} {
		t.Fatalf("reset: open %v, saved %v", r.Open.Peek(), saved)
	}

	r.Begin("studio", "Studio", "", "")
	r.Draft.Set("Discarded")
	tester.Advance(time.Second)
	if err := tester.Click("Cancel"); err != nil {
		t.Fatal(err)
	}
	tester.Advance(time.Second)
	if r.Open.Peek() || len(saved) != 2 {
		t.Fatalf("cancel saved %v", saved)
	}
}
