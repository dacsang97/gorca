package ptyhost

import (
	"bufio"
	"fmt"
	"net"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func newGhosttyTestTerm(t *testing.T, cols, rows int) *terminal.Terminal {
	t.Helper()
	if testing.Short() && os.Getenv("MYGO_GHOSTTY_VT") == "" {
		t.Skip("requires libghostty-vt")
	}
	conn, peer := net.Pipe()
	t.Cleanup(func() { _ = peer.Close() })
	term, err := terminal.New(terminal.Options{Conn: conn})
	if err != nil {
		t.Fatalf("terminal.New: %v", err)
	}
	t.Cleanup(func() { _ = term.Close() })
	term.Resize(cols, rows)
	return term
}

func TestVTSnapshotPreservesBracketedPaste(t *testing.T) {
	if testing.Short() && os.Getenv("MYGO_GHOSTTY_VT") == "" {
		t.Skip("requires libghostty-vt")
	}
	const text = "first line\nsecond line\n"
	const wrapped = "\x1b[200~" + text + "\x1b[201~"
	const unwrapped = "first line\rsecond line\r"
	for _, tc := range []struct {
		name, output, want string
		resize             bool
	}{
		{name: "raw replay", output: "\x1b[?2004h", want: wrapped},
		{name: "after alternate screen exit", output: "\x1b[?1049h\x1b[?2004h\x1b[?1049l", want: wrapped},
		{name: "after resize", output: "\x1b[?2004h", want: wrapped, resize: true},
		{name: "after mode disabled", output: "\x1b[?2004h\x1b[?2004l", want: unwrapped, resize: true},
		{name: "after full reset", output: "\x1b[?2004h\x1bc", want: unwrapped, resize: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := newVTState(80, 24, "")
			v.Feed([]byte(tc.output))
			if tc.resize {
				v.Resize(82, 24)
			}
			snap := v.snapshot(0, false)

			conn, peer := net.Pipe()
			defer peer.Close()
			term, err := terminal.New(terminal.Options{Conn: conn})
			if err != nil {
				t.Fatal(err)
			}
			defer term.Close()
			term.Resize(snap.Cols, snap.Rows)
			term.Feed([]byte(snap.ScrollbackANSI + snap.SnapshotANSI + snap.RehydrateSequences + snap.FrameRestoreANSI + snap.PendingEscapeTailANSI))
			tt := ui.NewTester(func() { terminal.View(term).Style(style.Width(style.Fill), style.Height(style.Fill)).AutoFocus() }, 400, 200)
			tt.SetClipboard(text)
			tt.Frame()

			expectInput := func(want string) {
				t.Helper()
				if err := peer.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
					t.Fatal(err)
				}
				var buf [128]byte
				n, err := peer.Read(buf[:])
				if err != nil {
					t.Fatal(err)
				}
				if got := string(buf[:n]); got != want {
					t.Fatalf("PTY input = %q, want %q", got, want)
				}
			}
			mods := ui.Ctrl | ui.Shift
			if runtime.GOOS == "darwin" {
				mods = ui.Cmd
			}
			tt.Key(mods, ui.KeyV)
			expectInput(tc.want)
			tt.Key(0, ui.KeyEnter)
			expectInput("\r")
		})
	}
}

func TestVTSnapshotPreservesTUITabMouseInput(t *testing.T) {
	if testing.Short() && os.Getenv("MYGO_GHOSTTY_VT") == "" {
		t.Skip("requires libghostty-vt")
	}
	const header = " All  │  api  │  build "
	// Naspeed/crossterm enables both tracking and encoding modes in this order.
	const naspeed = "\x1b[?1049h\x1b[?1000h\x1b[?1002h\x1b[?1003h\x1b[?1015h\x1b[?1006h"
	for _, tc := range []struct {
		name, output string
		mouse        bool
	}{
		{"Naspeed alternate screen", naspeed, true},
		{"disabled tracking", naspeed + "\x1b[?1000l", false},
		{"full reset", naspeed + "\x1bc\x1b[?1049h", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := newVTState(80, 24, "")
			v.Feed([]byte(tc.output + header))
			snap := v.snapshot(0, false)

			conn, peer := net.Pipe()
			defer peer.Close()
			term, err := terminal.New(terminal.Options{Conn: conn, Padding: terminal.Padding{X: -1, Y: -1}})
			if err != nil {
				t.Fatal(err)
			}
			defer term.Close()
			term.Resize(snap.Cols, snap.Rows)
			term.Feed([]byte(snap.ScrollbackANSI + snap.SnapshotANSI + snap.RehydrateSequences))
			const width, height = 640, 240
			tt := ui.NewTester(func() { terminal.View(term).Style(style.Width(style.Fill), style.Height(style.Fill)).AutoFocus() }, width, height)
			tt.Frame()
			cols, rows := term.Size()
			input := bufio.NewReader(peer)

			// Click the center of each label on the first row. Enter fences
			// the input queue even when a click performs local selection only.
			for _, col := range []int{3, 11, 19} {
				tt.ClickAt(ui.Point{X: (float32(col) - 0.5) * width / float32(cols), Y: 0.5 * height / float32(rows)})
				tt.Key(0, ui.KeyEnter)
				if err := peer.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
					t.Fatal(err)
				}
				got, err := input.ReadString('\r')
				if err != nil {
					t.Fatalf("read input after clicking column %d: %v", col, err)
				}
				if !tc.mouse {
					if got != "\r" {
						t.Fatalf("click should stay local, PTY received %q", got)
					}
					continue
				}
				for _, action := range []byte{'M', 'm'} {
					want := fmt.Sprintf("\x1b[<0;%d;1%c", col, action)
					if !strings.Contains(got, want) {
						t.Fatalf("PTY input = %q, missing %q", got, want)
					}
				}
			}
		})
	}
}

// replayGhosttySnapshot feeds a host snapshot to a fresh desktop terminal, as
// a reattaching pane does, and returns a focused view of it and its PTY input.
func replayGhosttySnapshot(t *testing.T, output string) (*ui.Tester, *bufio.Reader) {
	t.Helper()
	if testing.Short() && os.Getenv("MYGO_GHOSTTY_VT") == "" {
		t.Skip("requires libghostty-vt")
	}
	v := newVTState(80, 24, "")
	v.Feed([]byte(output))
	snap := v.snapshot(0, false)

	conn, peer := net.Pipe()
	t.Cleanup(func() { _ = peer.Close() })
	term, err := terminal.New(terminal.Options{Conn: conn, Padding: terminal.Padding{X: -1, Y: -1}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = term.Close() })
	term.Resize(snap.Cols, snap.Rows)
	term.Feed([]byte(snap.ScrollbackANSI + snap.SnapshotANSI + snap.RehydrateSequences))
	tt := ui.NewTester(func() { terminal.View(term).Style(style.Width(style.Fill), style.Height(style.Fill)).AutoFocus() }, 640, 240)
	tt.Frame()
	return tt, bufio.NewReader(peer)
}

// readPTYInput returns what the view sent to the PTY up to the Enter that
// fences the input queue.
func readPTYInput(t *testing.T, tt *ui.Tester, input *bufio.Reader) string {
	t.Helper()
	tt.Key(0, ui.KeyEnter)
	got, err := readWithDeadline(input)
	if err != nil {
		t.Fatalf("read PTY input: %v", err)
	}
	return got
}

func readWithDeadline(input *bufio.Reader) (string, error) {
	type result struct {
		s   string
		err error
	}
	ch := make(chan result, 1)
	go func() {
		s, err := input.ReadString('\r')
		ch <- result{s, err}
	}()
	select {
	case r := <-ch:
		return r.s, r.err
	case <-time.After(time.Second):
		return "", fmt.Errorf("timed out")
	}
}

// Codex (crossterm) enters the alternate screen, takes the mouse, turns
// alternate scroll off and asks for focus reports.
const codexStartup = "\x1b[?1049h\x1b[?1000h\x1b[?1002h\x1b[?1003h\x1b[?1006h\x1b[?1007l\x1b[?1004h\x1b[?2004h"

func TestVTSnapshotPreservesAlternateScrollReset(t *testing.T) {
	// Codex lets go of the mouse (as its static pager does) but keeps
	// alternate scroll off: the wheel must not turn into arrow keys, which
	// Codex reads as prompt history.
	tt, input := replayGhosttySnapshot(t, codexStartup+"\x1b[?1006l\x1b[?1003l\x1b[?1002l\x1b[?1000l")
	tt.Wheel(ui.Point{X: 320, Y: 120}, 0, -120, false, 0)
	// Focus reports are Codex's own; only the wheel must send nothing.
	got := readPTYInput(t, tt, input)
	if rest := strings.NewReplacer("\x1b[I", "", "\x1b[O", "").Replace(got); rest != "\r" {
		t.Fatalf("wheel after reattach sent %q to the PTY, want nothing", got)
	}
}

func TestVTSnapshotKeepsAlternateScrollDefault(t *testing.T) {
	// A full-screen program that never touched mode 1007 keeps the
	// terminal's default, which scrolls it with the arrows.
	tt, input := replayGhosttySnapshot(t, "\x1b[?1049h")
	tt.Wheel(ui.Point{X: 320, Y: 120}, 0, -120, false, 0)
	if got := readPTYInput(t, tt, input); !strings.HasPrefix(got, "\x1b[A") {
		t.Fatalf("wheel after reattach sent %q, want arrow keys", got)
	}
}

func TestVTSnapshotPreservesFocusReporting(t *testing.T) {
	for _, tc := range []struct {
		name, output string
		focus        bool
	}{
		{"Codex", codexStartup, true},
		{"disabled", codexStartup + "\x1b[?1004l", false},
		{"full reset", codexStartup + "\x1bc", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tt, input := replayGhosttySnapshot(t, tc.output)
			tt.SetFocused(false)
			tt.Frame()
			tt.SetFocused(true)
			tt.Frame()
			got := readPTYInput(t, tt, input)
			if has := strings.Contains(got, "\x1b[O") && strings.Contains(got, "\x1b[I"); has != tc.focus {
				t.Fatalf("focus reports after reattach = %q, want reports: %v", got, tc.focus)
			}
		})
	}
}

// TestVTUltravioletDifferentialRedrawParityWithGhostty reproduces the exact
// differential primary-screen rendering sequence emitted by agy
// (charmbracelet/ultraviolet + charmbracelet/x/ansi) while a background tab is
// paused (> 32 KiB so rawReplayLost == true) and proves character-for-character
// parity between vtState.snapshot replay and a live libghostty-vt terminal.
func TestVTUltravioletDifferentialRedrawParityWithGhostty(t *testing.T) {
	const cols, rows = 96, 20
	v := newVTState(cols, rows, "/Users/evan1/Documents/Code/nakube")
	live := newGhosttyTestTerm(t, cols, rows)

	feedBoth := func(s string) {
		b := []byte(s)
		v.Feed(b)
		live.Feed(b)
	}

	// 1. Push > 32 KiB of scrollback history so fastRawReplayCap is exceeded
	// and snapshot() must reconstruct scrollback + screen from vtState.
	for i := 0; i < 420; i++ {
		feedBoth(fmt.Sprintf("history-%03d: %s\r\n", i, strings.Repeat("x", 80)))
	}
	if !v.rawReplayLost {
		t.Fatal("precondition failed: expected rawReplayLost == true after > 32 KiB output")
	}

	// 2. Frame 1: agy draws OSC 8 file links, spinner status, and wide BMP emoji rows.
	feedBoth("\x1b[?2026h\x1b[2 q")
	feedBoth("\x1b[10;1H  \x1b]8;;file:///workspace/gorca/internal/ui/automations/editor_modal.go\x1b\\gorca/internal/ui/automations/editor_modal.go\x1b]8;;\x1b\\")
	feedBoth("\x1b[11;1H  \x1b]8;;file:///workspace/gorca/internal/ui/automations/state.go\x1b\\gorca/internal/ui/automations/state.go\x1b]8;;\x1b\\")
	feedBoth("\x1b[12;1H  \x1b]8;;file:///workspace/gorca/internal/ui/automations/view.go\x1b\\gorca/internal/ui/automations/view.go\x1b]8;;\x1b\\")
	feedBoth("\x1b[14;1H✨ 4/5 steps · Loading...")
	feedBoth("\x1b[16;1H✅ Old status row with wide BMP icons ❌⚡⭐")
	feedBoth("\x1b[?2026l")

	// 3. Intermediate CSI probes/cursor-style/shift sequences that must NOT misfire
	// as CUU ('A'), ICH ('@'), or DECSET.
	feedBoth("\x1b[2 A\x1b[2 @\x1b[?2026$p")

	// 4. Frame 2: ultraviolet differential update erases stale links & spinner using
	// REP (` \x1b[<n>b`), jumps across 8-col tab stops with CHT (`\x1b[<n>I`) and
	// CBT (`\x1b[<n>Z`), draws borders with `─\x1b[<n>b`, overwrites BMP wide emoji
	// cells cleanly, and scrolls inside a DECSTBM region with IL/DL.
	feedBoth("\x1b[?2026h")
	feedBoth("\x1b[10;1H \x1b[65b\x1b[10;1H│ Schedule & Execution\x1b[3I│ Ready")
	feedBoth("\x1b[11;1H \x1b[65b\x1b[11;1H│ Responsiveness\x1b[4I│ 24/24\x1b[2Z(100%)")
	feedBoth("\x1b[12;1H \x1b[65b\x1b[12;1H│ Tổng cộng\x1b[5I│ PASS")
	feedBoth("\x1b[13;1H├\x1b[0m─\x1b[54b┤")
	feedBoth("\x1b[14;1H \x1b[40b\x1b[14;1H✨ Completed all 5/5 verification checks")
	// Overwrite right half (col 1) of wide emoji ✅ at row 16 col 0..1 with narrow ASCII.
	feedBoth("\x1b[16;2HClean narrow overwrite\x1b[K")
	// Exercise DECSTBM + IL + DL + post-snapshot live continuation.
	feedBoth("\x1b[10;18r\x1b[15;6H\x1b[LInserted summary row\x1b[17;4H\x1b[M")
	feedBoth("\x1b[18;1H\x1b]8;;https://github.com/dacsang97/gorca/pull/86\x1b\\PR #86\x1b]8;;\x1b\\")
	feedBoth("\x1b[?2026l")

	snap := v.snapshot(30, true)
	for _, stale := range []string{
		"editor_modal.go",
		"state.go",
		"view.go",
		"4/5 steps · Loading...",
		"Old status row",
	} {
		if strings.Contains(snap.SnapshotANSI, stale) {
			t.Fatalf("stale TUI frame text %q leaked into SnapshotANSI:\n%q", stale, snap.SnapshotANSI)
		}
	}
	if !strings.Contains(snap.SnapshotANSI, "\x1b]8;;https://github.com/dacsang97/gorca/pull/86\x1b\\PR #86\x1b]8;;\x1b\\") {
		t.Fatalf("expected OSC 8 hyperlink preserved in SnapshotANSI, got:\n%q", snap.SnapshotANSI)
	}

	// Replay snapshot into a fresh Ghostty terminal (with limited 30-row scrollback on both
	// or comparing the last 30 scrollback + 20 screen lines) and then feed one more differential
	// update to verify cursor + DECSTBM scroll-region state also match after resume.
	resumed := newGhosttyTestTerm(t, cols, rows)
	resumed.Feed([]byte("\x18\x1b\\\x1b[?2026l\x1bc\x1b[3J"))
	resumed.Feed([]byte(snap.ScrollbackANSI + snap.SnapshotANSI + snap.RehydrateSequences + snap.FrameRestoreANSI + snap.PendingEscapeTailANSI))

	// Feed post-resume live output that relies on the active DECSTBM region (10..18) and cursor state.
	postResume := "\r\nPost-resume differential line inside scroll region"
	feedBoth(postResume)
	resumed.Feed([]byte(postResume))

	liveLines := strings.Split(live.Text(), "\n")
	resumedLines := strings.Split(resumed.Text(), "\n")
	// Compare the tail (30 scrollback lines + active screen lines).
	if len(resumedLines) < 40 || len(liveLines) < len(resumedLines) {
		t.Fatalf("unexpected line counts: live=%d resumed=%d\nresumed:\n%s", len(liveLines), len(resumedLines), resumed.Text())
	}
	liveTail := liveLines[len(liveLines)-len(resumedLines):]
	for i := range resumedLines {
		if resumedLines[i] != liveTail[i] {
			t.Fatalf("line %d mismatch against libghostty-vt:\n got: %q\nwant: %q\nfull resumed:\n%s\nfull live tail:\n%s",
				i, resumedLines[i], liveTail[i], strings.Join(resumedLines, "\n"), strings.Join(liveTail, "\n"))
		}
	}
}

func TestVTScrollbackNotErasedBySnapshotClearScreen(t *testing.T) {
	for _, tc := range []struct {
		name       string
		totalLines int
		rows       int
	}{
		{"FewerScrollbackLinesThanScreenHeight", 9, 6}, // 4 scrollback lines (< rows-1 = 5)
		{"ExactScreenfulOfScrollback", 11, 6},          // 5 scrollback lines (== rows-1)
		{"MultiScreenScrollback", 25, 6},               // 20 scrollback lines (> rows)
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := newVTState(40, tc.rows, "")
			live := newGhosttyTestTerm(t, 40, tc.rows)
			v.invalidateRawReplay()

			for i := 0; i < tc.totalLines; i++ {
				var line string
				if i < tc.totalLines-1 {
					line = fmt.Sprintf("line-%02d\r\n", i)
				} else {
					line = fmt.Sprintf("line-%02d", i)
				}
				v.Feed([]byte(line))
				live.Feed([]byte(line))
			}

			snap := v.snapshot(2000, true)
			replayed := replayVTSnapshot(snap)
			if replayed.scrollback.Len() != v.scrollback.Len() {
				t.Fatalf("vtState scrollback count after replay = %d, want %d", replayed.scrollback.Len(), v.scrollback.Len())
			}
			if got, want := renderAllPlain(replayed), renderAllPlain(v); got != want {
				t.Fatalf("vtState replay lost lines:\ngot:\n%s\nwant:\n%s", got, want)
			}

			resumed := newGhosttyTestTerm(t, 40, tc.rows)
			resumed.Feed([]byte(snap.ScrollbackANSI + snap.SnapshotANSI))
			if got, want := resumed.Text(), live.Text(); got != want {
				t.Fatalf("libghostty-vt replay mismatch:\ngot:\n%s\nwant:\n%s", got, want)
			}
		})
	}
}

func TestVTWideEmojiOverlapAndEscapeRecovery(t *testing.T) {
	const cols, rows = 32, 6
	v := newVTState(cols, rows, "")
	live := newGhosttyTestTerm(t, cols, rows)
	v.invalidateRawReplay()

	seq := strings.Join([]string{
		// Row 1: overwrite left half of ✨ and right half of ✅, then DCH/ICH across ⚡.
		"\x1b[1;1H✨AB✅CD⚡EF",
		"\x1b[1;1HX", // overwrites left half of ✨ -> "X AB..."
		"\x1b[1;6HY", // overwrites right half of ✅ -> "X AB YCD..."
		"\x1b[1;9H\x1b[P",
		// Row 2: C0 carriage return inside CSI + CAN aborting broken CSI.
		"\x1b[2;5HHELLO\x1b[\r2C!",
		"\x1b[99;99\x18OK",
		// Row 3: Unterminated OSC aborted by ESC [ CUP.
		"\x1b]0;broken-title\x1b[3;1HRECOVERED",
		// Row 4: Soft-wrapped line into wide rune at col cols-1, plus pendingWrap at end.
		"\x1b[4;1H" + strings.Repeat("a", cols-1) + "你好" + strings.Repeat("z", cols-4),
	}, "")

	v.Feed([]byte(seq))
	live.Feed([]byte(seq))

	// Feed one more character to verify pendingWrap parity at the right margin.
	v.Feed([]byte("W"))
	live.Feed([]byte("W"))

	snap := v.snapshot(100, true)
	resumed := newGhosttyTestTerm(t, cols, rows)
	resumed.Feed([]byte(snap.ScrollbackANSI + snap.SnapshotANSI))

	if got, want := resumed.Text(), live.Text(); got != want {
		t.Fatalf("wide-overlap/escape parity mismatch with libghostty-vt:\ngot:\n%q\nwant:\n%q", got, want)
	}
}

func TestVTDECAWMAutoWrapAndSaveRestore(t *testing.T) {
	const cols, rows = 20, 6
	v := newVTState(cols, rows, "")
	live := newGhosttyTestTerm(t, cols, rows)
	v.invalidateRawReplay()

	// Oh My Pi (`omp`) wraps every render in `\x1b[?7l ... \x1b[?7h` and writes full-width
	// lines + `\x1b[B\r`, and uses `\x1b7\x1b[?7l ... \x1b8` during startup probes.
	seq := strings.Join([]string{
		"\x1b[1;1H\x1b7\x1b[?7l",
		strings.Repeat("A", cols) + "XYZ", // clamps last char to Z at col 20 without wrapping onto row 2!
		"\x1b[B\rROW2-NO-WRAP-" + strings.Repeat("B", cols),
		"\x1b8", // DECRC restores col 1, row 1 while DECAWM remains off until ?7h!
		"\x1b[3;1H" + strings.Repeat("C", cols) + "CLAMPED",
		"\x1b[?7h\x1b[4;1H" + strings.Repeat("D", cols) + "WRAPPED",
	}, "")

	v.Feed([]byte(seq))
	live.Feed([]byte(seq))

	snap := v.snapshot(50, true)
	resumed := newGhosttyTestTerm(t, cols, rows)
	resumed.Feed([]byte(snap.ScrollbackANSI + snap.SnapshotANSI + snap.RehydrateSequences))

	if got, want := resumed.Text(), live.Text(); got != want {
		t.Fatalf("DECAWM (?7l/?7h) parity mismatch with libghostty-vt:\ngot:\n%q\nwant:\n%q", got, want)
	}
}
