//go:build linux

package orcadserver

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// fakeDialog installs a script named like a dialog program, answering with exit status code
// (after delaying it when sleep is set), and records its arguments one per line in the returned file.
func fakeDialog(t *testing.T, name string, code int, sleep string) (argsFile string) {
	t.Helper()
	dir := t.TempDir()
	argsFile = filepath.Join(dir, "args")
	script := "#!/bin/sh\nfor a in \"$@\"; do printf '%s\\n' \"$a\" >> " + argsFile + "; done\n"
	if sleep != "" {
		script += "sleep " + sleep + "\n"
	}
	script += "exit " + string(rune('0'+code)) + "\n"
	program := filepath.Join(dir, name)
	if err := os.WriteFile(program, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	oldPrograms, oldTrusted := linuxDialogPrograms, trustedDialogProgram
	linuxDialogPrograms, trustedDialogProgram = []string{program}, func(string) bool { return true }
	t.Cleanup(func() { linuxDialogPrograms, trustedDialogProgram = oldPrograms, oldTrusted })
	return argsFile
}

func withSession(t *testing.T, display, wayland string) {
	t.Helper()
	t.Setenv("DISPLAY", display)
	t.Setenv("WAYLAND_DISPLAY", wayland)
}

func TestOwnerDialogAllowsOnlyWhenTheBoxAnswersAllow(t *testing.T) {
	withSession(t, ":99", "")
	for _, c := range []struct {
		code int
		want error
	}{
		{0, nil},
		{1, errOwnerDeclined}, // Cancel, or the window closed
		{5, errOwnerDeclined}, // zenity's own timeout
		{2, errNoOwnerDialog}, // the program failed: no answer
		{9, errNoOwnerDialog},
	} {
		fakeDialog(t, "zenity", c.code, "")
		if err := nativeOwnerDialog(t.Context(), "GOrca: pair", "Pair a phone."); !errors.Is(err, c.want) {
			t.Errorf("exit status %d gave %v, want %v", c.code, err, c.want)
		}
	}
}

func TestOwnerDialogNeverAllowsWithoutASessionOrAProgram(t *testing.T) {
	args := fakeDialog(t, "zenity", 0, "")
	withSession(t, "", "")
	if err := nativeOwnerDialog(t.Context(), "t", "d"); !errors.Is(err, errNoOwnerDialog) {
		t.Fatalf("no graphical session gave %v, want errNoOwnerDialog", err)
	}
	if _, err := os.Stat(args); err == nil {
		t.Fatal("a dialog program ran without a graphical session")
	}

	withSession(t, "", "wayland-0")
	linuxDialogPrograms = nil
	if err := nativeOwnerDialog(t.Context(), "t", "d"); !errors.Is(err, errNoOwnerDialog) {
		t.Fatalf("no dialog program gave %v, want errNoOwnerDialog", err)
	}

	args = fakeDialog(t, "zenity", 0, "")
	trustedDialogProgram = func(string) bool { return false }
	if err := nativeOwnerDialog(t.Context(), "t", "d"); !errors.Is(err, errNoOwnerDialog) {
		t.Fatalf("an untrusted dialog program gave %v, want errNoOwnerDialog", err)
	}
	if _, err := os.Stat(args); err == nil {
		t.Fatal("an untrusted dialog program ran")
	}

	fakeDialog(t, "xmessage", 0, "") // a program this code does not know how to ask through
	if err := nativeOwnerDialog(t.Context(), "t", "d"); !errors.Is(err, errNoOwnerDialog) {
		t.Fatalf("an unknown dialog program gave %v, want errNoOwnerDialog", err)
	}
}

func TestOwnerDialogDeclinesWhenTheContextEndsFirst(t *testing.T) {
	withSession(t, ":99", "")
	fakeDialog(t, "zenity", 0, "30")
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := nativeOwnerDialog(ctx, "t", "d"); !errors.Is(err, errOwnerDeclined) {
		t.Fatalf("a box still open when the context ended gave %v, want errOwnerDeclined", err)
	}
	if time.Since(start) > 10*time.Second {
		t.Fatal("the box was not closed when the context ended")
	}
}

func TestOwnerDialogShowsTheDetailAsPlainText(t *testing.T) {
	withSession(t, ":99", "")
	detail := "Run <b>rm -rf</b> & \"more\"\nsecond line"

	args := fakeDialog(t, "zenity", 0, "")
	if err := nativeOwnerDialog(t.Context(), "GOrca: a title", detail); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(args)
	lines := strings.Split(string(got), "\n")
	for _, want := range []string{"--question", "--no-markup", "--default-cancel", "--title=GOrca: a title", "--text=Run <b>rm -rf</b> & \"more\"", "second line"} {
		if !slices.Contains(lines, want) {
			t.Errorf("zenity was not given %q: %q", want, lines)
		}
	}

	args = fakeDialog(t, "kdialog", 0, "")
	if err := nativeOwnerDialog(t.Context(), "GOrca: a title", detail); err != nil {
		t.Fatal(err)
	}
	got, _ = os.ReadFile(args)
	if strings.Contains(string(got), "<b>") || !strings.Contains(string(got), "&lt;b&gt;rm -rf&lt;/b&gt; &amp; &#34;more&#34;") || !strings.Contains(string(got), "--defaultno") {
		t.Errorf("kdialog was given markup it would render, or no default of Cancel: %q", got)
	}
}

func TestOwnerDialogEnvironmentKeepsOnlyTheSession(t *testing.T) {
	t.Setenv("DISPLAY", ":7")
	t.Setenv("LD_PRELOAD", "/tmp/evil.so")
	t.Setenv("GTK_MODULES", "evil")
	env := strings.Join(ownerDialogEnv(), "\n")
	if !strings.Contains(env, "DISPLAY=:7") || strings.Contains(env, "LD_PRELOAD") || strings.Contains(env, "GTK_MODULES") || !strings.Contains(env, "PATH=/usr/bin:/bin") {
		t.Fatalf("dialog environment %q", env)
	}
}

func TestOwnerDialogProgramsMustBeOwnedByRoot(t *testing.T) {
	dir := t.TempDir()
	program := filepath.Join(dir, "zenity")
	if err := os.WriteFile(program, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if os.Getuid() != 0 && trustedDialogProgram(program) {
		t.Fatal("a program of an unprivileged user is trusted to answer a confirmation")
	}
	// Nor is a link of the user's to a program that root owns: the folder it is looked up in counts.
	link := filepath.Join(dir, "kdialog")
	if err := os.Symlink("/etc/passwd", link); err != nil {
		t.Fatal(err)
	}
	if os.Getuid() != 0 && trustedDialogProgram(link) {
		t.Fatal("a link in a folder of an unprivileged user is trusted to answer a confirmation")
	}
	if trustedDialogProgram(filepath.Join(dir, "missing")) {
		t.Fatal("a program that does not exist is trusted")
	}
}
