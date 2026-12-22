package chatpane

import (
	"fmt"
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/rx"
	"github.com/dacsang97/gorca/internal/ui/theme"
)

// Choosing 25 files keeps the first 20 in order and says 5 were left out; a chat that can no
// longer take files keeps its draft as it was.
func TestAttachPickedKeepsTwentyInOrder(t *testing.T) {
	s := idleChat(t)
	tester := pane(t, s, &Callbacks{Palette: theme.Dark, OnPickFiles: func(string) {}}, 900, 640)
	tester.Frame()
	files := make([]PendingAttachment, 25)
	for i := range files {
		files[i] = PendingAttachment{Name: fmt.Sprintf("f%02d.txt", i), Path: fmt.Sprintf("/tmp/f%02d.txt", i)}
	}
	s.AttachPicked(files)
	if len(s.attachments) != attachmentLimit {
		t.Fatalf("%d chips, want %d", len(s.attachments), attachmentLimit)
	}
	for i, a := range s.attachments {
		if a.Name != fmt.Sprintf("f%02d.txt", i) || !a.Picked || a.State == nil {
			t.Fatalf("chip %d: %+v", i, a)
		}
	}
	if !strings.Contains(s.f.notice, "5 files were not attached") {
		t.Fatalf("notice: %q", s.f.notice)
	}
	s.removeAttachment(0)
	s.f.takesFiles = false
	s.AttachPicked([]PendingAttachment{{Name: "late.txt", Path: "/tmp/late.txt"}})
	if len(s.attachments) != attachmentLimit-1 {
		t.Fatal("a file picked for a chat that cannot take files was attached")
	}
}

// The round button is a circle of Orca's size in every state and width, on the bar's middle line.
func TestPrimaryButtonIsACircle(t *testing.T) {
	for _, width := range []float32{900, 340} {
		s := idleChat(t)
		tester := pane(t, s, &Callbacks{Palette: theme.Light, BotName: rx.Const("Ana"), OnPickFiles: func(string) {}}, width, 640)
		for _, draft := range []string{"", "one\ntwo\nthree"} {
			s.composer.Set(draft)
			tester.Frame()
			tester.Frame()
			send, ok := tester.Find("Send")
			attach, _ := tester.Find("Attach file")
			if !ok || send.W != primarySize || send.H != primarySize || send.Y+send.H/2 != attach.Y+attach.H/2 {
				t.Errorf("width %v draft %q: Send %+v, Attach %+v", width, draft, send, attach)
			}
		}
	}
}

// The bar has Attach file at its start for a chat that asks for it, and a chip says why its file
// could not go.
func TestAttachButtonAndFailedChip(t *testing.T) {
	s := idleChat(t)
	picked := ""
	tester := pane(t, s, &Callbacks{Palette: theme.Light, BotName: rx.Const("Ana"), OnPickFiles: func(id string) { picked = id }}, 900, 640)
	tester.Frame()
	tester.Frame()
	attach, ok := tester.Find("Attach file")
	if !ok {
		t.Fatalf("no Attach file: %v", tester.Texts())
	}
	send, _ := tester.Find("Send")
	if attach.X >= send.X {
		t.Fatalf("Attach file at %v is not before Send at %v", attach.X, send.X)
	}
	if err := tester.Click("Attach file"); err != nil {
		t.Fatal(err)
	}
	if picked != "sess-1" {
		t.Fatalf("picker opened for %q", picked)
	}
	s.attach(PendingAttachment{Name: "big.bin", Path: "/tmp/big.bin"})
	s.attachments[0].State.SetError("larger than 50 MB")
	s.Rev.Touch()
	tester.Frame()
	if !tester.HasText("big.bin: larger than 50 MB") {
		t.Fatalf("chip: %v", tester.Texts())
	}
	// A plain chat (no picker wired) has no Attach file.
	plain := pane(t, idleChat(t), &Callbacks{Palette: theme.Light}, 900, 640)
	plain.Frame()
	if _, ok := plain.Find("Attach file"); ok {
		t.Fatal("a plain chat shows Attach file")
	}
}

// The ring shows a valid reading beside Send with its numbers in the tooltip, and hides
// without one.
func TestContextRingShowsTheReading(t *testing.T) {
	s := idleChat(t)
	tester := pane(t, s, &Callbacks{Palette: theme.Dark}, 900, 640)
	tester.Frame()
	if _, ok := tester.Find("Context: "); ok {
		t.Fatal("a ring without a reading")
	}
	s.mu.Lock()
	s.journal.ContextUsage = &orcarpc.ChatContextUsage{UsedTokens: 20518, WindowTokens: 500000, Epoch: testEpoch, Sequence: 1}
	s.journal.Version++
	s.mu.Unlock()
	s.Rev.Touch()
	tester.Frame()
	tester.Frame()
	want := "Context: 20.5k of 500k tokens (4%)"
	ring, ok := tester.Find(want)
	if !ok {
		t.Fatalf("no ring %q: %v", want, tester.Texts())
	}
	send, _ := tester.Find("Send")
	if ring.X >= send.X {
		t.Fatal("the ring is not before Send")
	}
	for tokens, text := range map[int64]string{0: "0", 999: "999", 18_600: "18.6k", 981_400: "981.4k", 999_960: "1M", 1_000_000: "1M"} {
		if got := formatContextTokens(tokens); got != text {
			t.Errorf("formatContextTokens(%d) = %q, want %q", tokens, got, text)
		}
	}
}

// A bot chat's caption is its machine then its folder, on one line that a narrow pane keeps.
func TestBotContextLineIsOneLineOfMachineAndFolder(t *testing.T) {
	tester := pane(t, idleChat(t), &Callbacks{Palette: theme.Dark, BotName: rx.Const("Ana"), Context: rx.Const(Context{Machine: "Ana's Mac", Folder: "Ana home", FolderPath: "/bots/ana"})}, 360, 640)
	tester.Frame()
	tester.Frame()
	machine, ok1 := tester.Find("Ana's Mac")
	folder, ok2 := tester.Find("Ana home")
	if !ok1 || !ok2 {
		t.Fatalf("caption: %v", tester.Texts())
	}
	if folder.X <= machine.X || folder.Y >= machine.Y+machine.H {
		t.Fatalf("folder at %v is not beside the machine at %v", folder, machine)
	}
}
