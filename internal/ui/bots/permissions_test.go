package bots

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func choiceIDs(cs []PermissionChoice) []string {
	out := make([]string, len(cs))
	for i, c := range cs {
		out[i] = c.ID
		if c.Retired {
			out[i] += "*"
		}
	}
	return out
}

func TestPermissionChoicesFollowTheAgent(t *testing.T) {
	for _, tc := range []struct {
		agent, current string
		want           []string
	}{
		{"omp", "default", []string{"default", "full-access"}},
		{"omp", "acceptEdits", []string{"acceptEdits*", "default", "full-access"}},
		{"codex", "plan", []string{"plan*", "default", "full-access"}},
		{"claude", "", []string{"default", "acceptEdits", "plan", "full-access"}},
	} {
		if got := choiceIDs(PermissionChoices(tc.agent, tc.current)); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s/%s: %v, want %v", tc.agent, tc.current, got, tc.want)
		}
	}
	if PermissionName("default") != "Ask for approval" || PermissionName(FullAccess) != "Full access" {
		t.Fatal("names")
	}
}

// The composer's control is a glyph whose name says the mode; its menu offers the agent's modes, and
// a change not yet saved shows apart from the mode in force.
func TestPermissionPickerInTheComposer(t *testing.T) {
	s := NewState()
	b := Bot{ID: "a", Name: "Scout", Agent: "omp", PermissionMode: "default"}
	var picked string
	tt := ui.NewTester(func() {
		RenderPermissionPicker(s, b, rx.Const(true), nil, theme.Light, func(m string) { picked = m })
	}, 480, 420)
	tt.Frame()
	if err := tt.Click("Permissions for Scout: Ask for approval"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	settle(tt)
	// One line per mode: the description waits for a hover.
	if !tt.HasText("Full access") || tt.HasText("Accept edits") || tt.HasText("Oh My Pi asks before each tool call, including reads and file edits.") {
		t.Fatal(tt.Texts())
	}
	if err := tt.Click("Full access"); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if picked != FullAccess {
		t.Fatalf("picked %q", picked)
	}
	s.PermPending = map[string]string{b.ID: FullAccess}
	s.Rev.Touch()
	tt.Frame()
	if _, ok := tt.Find("Permissions for Scout: Ask for approval (changing to Full access)"); !ok {
		t.Fatal("no waiting state", tt.Texts())
	}
	checkReactive(t, tt)
}

// While the running turn is not in the bot's mode, the control says when the new one applies: after
// a raise and after a lowering, until the turn takes it or ends. A turn that took it says nothing.
func TestPermissionPickerSaysWhenTheNewModeApplies(t *testing.T) {
	s := NewState()
	s.SetBots([]Bot{{ID: "a", Name: "Scout", Agent: "omp", PermissionMode: "default"}})
	running := ui.NewSignal("")
	tt := ui.NewTester(func() {
		RenderPermissionPicker(s, s.Bots[0], rx.Const(true), running.Get, theme.Light, func(string) {})
	}, 480, 120)
	set := func(mode, turn string) {
		s.Bots[0].PermissionMode = mode
		s.Rev.Touch()
		running.Set(turn)
		tt.Frame()
	}
	const (
		raised  = "Permissions for Scout: Full access applies to your next message; currently using Ask for approval"
		lowered = "Permissions for Scout: Ask for approval applies to your next message; currently using Full access"
	)
	for _, tc := range []struct{ agent, mode, turn, notice, label string }{
		{"omp", "default", "", "", "Permissions for Scout: Ask for approval"},
		{"omp", FullAccess, "default", "Full access applies to your next message", raised},
		{"omp", FullAccess, FullAccess, "", "Permissions for Scout: Full access"},
		{"omp", "default", FullAccess, "Ask for approval applies to your next message", lowered},
		{"omp", "default", "default", "", "Permissions for Scout: Ask for approval"},
		{"codex", FullAccess, "default", "Full access applies to your next message", raised + ". Codex can't change permissions while a turn runs"},
		{"codex", FullAccess, "", "", "Permissions for Scout: Full access"},
	} {
		s.Bots[0].Agent = tc.agent
		set(tc.mode, tc.turn)
		if _, ok := tt.Find(tc.label); !ok {
			t.Fatalf("%+v: no control %q", tc, tt.Texts())
		}
		shown := slices.DeleteFunc(tt.Texts(), func(text string) bool {
			return !strings.HasSuffix(text, " applies to your next message")
		})
		if got := strings.Join(shown, "|"); got != tc.notice {
			t.Fatalf("%+v: notice %q", tc, got)
		}
	}
	checkReactive(t, tt)
}
