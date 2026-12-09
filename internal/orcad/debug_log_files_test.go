package orcad

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRotatingLogRollsOverAtLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.log")
	l, err := OpenRotatingLog(path, 10)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	for _, line := range []string{"aaaa\n", "bbbb\n", "cccc\n"} {
		if _, err := l.Write([]byte(line)); err != nil {
			t.Fatal(err)
		}
	}
	cur, _ := os.ReadFile(path)
	prev, _ := os.ReadFile(path + ".1")
	if string(cur) != "cccc\n" || string(prev) != "aaaa\nbbbb\n" {
		t.Fatalf("current %q previous %q", cur, prev)
	}
}

func TestProfileLogWaitsForOrcadProfile(t *testing.T) {
	profile := filepath.Join(t.TempDir(), "orcad-profile")
	l := NewProfileLog(profile, DesktopLogFile)
	defer l.Close()
	if _, err := l.Write([]byte("early\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(profile); !os.IsNotExist(err) {
		t.Fatalf("the desktop log must not create the Orcad profile: %v", err)
	}
	if err := EnsurePrivateDir(profile); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(profile, ".gorca-go-orcad"), []byte("gorca-go-orcad\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	l.lastProbe = l.lastProbe.AddDate(0, 0, -1)
	if _, err := l.Write([]byte("late\n")); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(profile, DesktopLogFile))
	if err != nil || !strings.Contains(string(got), "early\nlate\n") {
		t.Fatalf("desktop log = %q (%v)", got, err)
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, os.ErrClosed }

func TestTeeKeepsWritingWhenOneDestinationFails(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.log")
	l, err := OpenRotatingLog(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	tee := teeIgnoringErrors{failingWriter{}, l}
	for i := 0; i < 3; i++ {
		if n, err := tee.Write([]byte("line\n")); n != 5 || err != nil {
			t.Fatalf("tee write = %d, %v", n, err)
		}
	}
	if got, _ := os.ReadFile(path); string(got) != "line\nline\nline\n" {
		t.Fatalf("log = %q", got)
	}
}
