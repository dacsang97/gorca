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

// fakeDialog installs a script in place of zenity that ends with the shell command end, and
// records its arguments one per line in the returned file.
func fakeDialog(t *testing.T, end string) (argsFile string) {
	t.Helper()
	dir := t.TempDir()
	argsFile = filepath.Join(dir, "args")
	script := "#!/bin/sh\nfor a in \"$@\"; do printf '%s\\n' \"$a\" >> " + argsFile + "; done\n" + end + "\n"
	program := filepath.Join(dir, "zenity")
	if err := os.WriteFile(program, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	oldProgram, oldTrusted := linuxDialogProgram, trustedDialogProgram
	linuxDialogProgram, trustedDialogProgram = program, func(string) bool { return true }
	t.Cleanup(func() { linuxDialogProgram, trustedDialogProgram = oldProgram, oldTrusted })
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
		end  string
		want error
	}{
		{"exit 0", nil},
		{"exit 1", errOwnerDeclined}, // Cancel, or the window closed
		{"exit 5", errOwnerDeclined}, // zenity's own timeout
		{"exit 2", errOwnerDeclined}, // the program failed: no answer
		{"exit 9", errOwnerDeclined},
		{"kill -TERM $$", errOwnerDeclined},
		{"kill -KILL $$", errOwnerDeclined},
	} {
		fakeDialog(t, c.end)
		if err := nativeOwnerDialog(t.Context(), "GOrca: pair", "Pair a phone."); !errors.Is(err, c.want) {
			t.Errorf("a box ending with %q gave %v, want %v", c.end, err, c.want)
		}
	}
}

// Where orcad knows no desktop, a pairing goes ahead without a dialog only when there is none to
// show: a box another program killed, or kept from starting, must not count as that.
func TestPairingIsRefusedWhenItsDialogIsKilled(t *testing.T) {
	e := newMailEnv(t)
	oldDialog := ownerDialog
	ownerDialog = func(ctx context.Context, title, _, detail string) error { return nativeOwnerDialog(ctx, title, detail) }
	t.Cleanup(func() { ownerDialog = oldDialog })
	cli := peerCtx(t, os.Args[0])
	pair := func() (bool, string) {
		app, err := e.srv.pairingOfferConsent(cli, "mobile", "network")
		if err != nil {
			return app, err.Code
		}
		return app, ""
	}

	withSession(t, ":99", "")
	fakeDialog(t, "kill -TERM $$")
	if app, code := pair(); app || code != "not_confirmed" {
		t.Fatalf("a killed box: app=%v code=%q, want not_confirmed", app, code)
	}
	if err := os.Chmod(linuxDialogProgram, 0o600); err != nil {
		t.Fatal(err)
	}
	if app, code := pair(); app || code != "not_confirmed" {
		t.Fatalf("a box that could not start: app=%v code=%q, want not_confirmed", app, code)
	}
	withSession(t, "", "")
	if app, code := pair(); !app || code != "" {
		t.Fatalf("a headless server: app=%v code=%q, want a pairing", app, code)
	}
}

func TestOwnerDialogNeverAllowsWithoutASessionOrAProgram(t *testing.T) {
	args := fakeDialog(t, "exit 0")
	withSession(t, "", "")
	if err := nativeOwnerDialog(t.Context(), "t", "d"); !errors.Is(err, errNoOwnerDialog) {
		t.Fatalf("no graphical session gave %v, want errNoOwnerDialog", err)
	}
	if _, err := os.Stat(args); err == nil {
		t.Fatal("a dialog program ran without a graphical session")
	}

	withSession(t, "", "wayland-0")
	trustedDialogProgram = func(string) bool { return false }
	if err := nativeOwnerDialog(t.Context(), "t", "d"); !errors.Is(err, errNoOwnerDialog) {
		t.Fatalf("an untrusted dialog program gave %v, want errNoOwnerDialog", err)
	}
	if _, err := os.Stat(args); err == nil {
		t.Fatal("an untrusted dialog program ran")
	}
}

func TestOwnerDialogDeclinesWhenTheContextEndsFirst(t *testing.T) {
	withSession(t, ":99", "")
	fakeDialog(t, "exec sleep 30")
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

	args := fakeDialog(t, "exit 0")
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
	link := filepath.Join(dir, "zenity-link")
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
