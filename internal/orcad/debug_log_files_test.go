package orcad

import (
	"os"
	"os/exec"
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

// A crash ends the process, so each case crashes a copy of the test binary.
func TestProfileLogCapturesCrashes(t *testing.T) {
	const caseEnv, profileEnv = "GORCA_TEST_CRASH_CASE", "GORCA_TEST_CRASH_PROFILE"
	mark := func(profile string) {
		if err := EnsurePrivateDir(profile); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(profile, ".gorca-go-orcad"), []byte("gorca-go-orcad\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if name := os.Getenv(caseEnv); name != "" {
		profile := os.Getenv(profileEnv)
		l := NewProfileLog(profile, DesktopLogFile)
		if name != "new profile" {
			mark(profile)
		}
		l.CaptureCrashes()
		switch name {
		case "new profile":
			mark(profile)
			_, _ = l.Write([]byte("line\n"))
		case "after rollovers":
			l.file.max = 1
			for range 3 {
				_, _ = l.Write([]byte("line\n"))
			}
		}
		done := make(chan struct{})
		go func() { panic("boom in " + name) }()
		<-done
	}
	for _, name := range []string{"nothing logged", "new profile", "after rollovers"} {
		t.Run(name, func(t *testing.T) {
			profile := filepath.Join(t.TempDir(), "orcad-profile")
			cmd := exec.Command(os.Args[0], "-test.run=^TestProfileLogCapturesCrashes$")
			cmd.Env = append(os.Environ(), caseEnv+"="+name, profileEnv+"="+profile)
			if out, err := cmd.CombinedOutput(); err == nil {
				t.Fatalf("the process did not crash: %s", out)
			}
			got, err := os.ReadFile(filepath.Join(profile, DesktopLogFile))
			if err != nil || !strings.Contains(string(got), "panic: boom in "+name) || !strings.Contains(string(got), "goroutine ") {
				t.Fatalf("desktop log = %q (%v)", got, err)
			}
		})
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
