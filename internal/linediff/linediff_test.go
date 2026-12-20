package linediff

import (
	"strings"
	"testing"
)

func TestUnifiedShowsChangeWithContext(t *testing.T) {
	old := "one\ntwo\nthree\nfour\nfive\nsix\nseven\neight\nnine\nten\n"
	changed := strings.Replace(old, "five\n", "FIVE\nfive and a half\n", 1)
	got := Unified("notes.txt", old, changed)
	want := "--- a/notes.txt\n+++ b/notes.txt\n@@ -2,7 +2,8 @@\n two\n three\n four\n-five\n+FIVE\n+five and a half\n six\n seven\n eight\n"
	if got != want {
		t.Fatalf("patch:\n%s\nwant:\n%s", got, want)
	}
	hunks := Parse(got)
	if len(hunks) != 1 || hunks[0].OldStart != 2 || hunks[0].OldLines != 7 || hunks[0].NewLines != 8 {
		t.Fatalf("parsed hunks: %+v", hunks)
	}
	if added, removed := Stat(hunks); added != 2 || removed != 1 {
		t.Fatalf("stat +%d -%d", added, removed)
	}
	if Unified("notes.txt", old, old) != "" {
		t.Fatal("equal texts produced a patch")
	}
}

func TestUnifiedSeparatesDistantChanges(t *testing.T) {
	var lines []string
	for i := range 30 {
		lines = append(lines, "line "+string(rune('a'+i%26))+strings.Repeat("x", i/26))
	}
	old := strings.Join(lines, "\n") + "\n"
	lines[1], lines[25] = "first change", "second change"
	hunks := Hunks(old, strings.Join(lines, "\n")+"\n")
	if len(hunks) != 2 || hunks[0].OldStart != 1 || hunks[1].OldStart != 23 {
		t.Fatalf("hunks: %+v", hunks)
	}
}

// A change of only the final line break is a change: the patch says which
// side lacks it, and reading the patch back keeps that.
func TestUnifiedKeepsFinalLineBreak(t *testing.T) {
	got := Unified("a.txt", "keep\nlast", "keep\nlast\n")
	want := "--- a/a.txt\n+++ b/a.txt\n@@ -1,2 +1,2 @@\n keep\n-last\n\\ No newline at end of file\n+last\n"
	if got != want {
		t.Fatalf("patch:\n%q\nwant:\n%q", got, want)
	}
	hunks := Parse(got)
	if len(hunks) != 1 || len(hunks[0].Lines) != 3 {
		t.Fatalf("parsed: %+v", hunks)
	}
	if del, add := hunks[0].Lines[1], hunks[0].Lines[2]; !del.NoNewline || del.Text != "last" || add.NoNewline {
		t.Fatalf("marker landed on the wrong line: %+v", hunks[0].Lines)
	}
	// A new file and an emptied one.
	if got := Unified("n.txt", "", "a\nb\n"); got != "--- a/n.txt\n+++ b/n.txt\n@@ -0,0 +1,2 @@\n+a\n+b\n" {
		t.Fatalf("new file patch: %q", got)
	}
	if got := Unified("n.txt", "a\n", ""); got != "--- a/n.txt\n+++ b/n.txt\n@@ -1,1 +0,0 @@\n-a\n" {
		t.Fatalf("emptied file patch: %q", got)
	}
}
