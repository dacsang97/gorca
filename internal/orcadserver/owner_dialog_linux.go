//go:build linux

package orcadserver

import (
	"context"
	"errors"
	"html"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// linuxDialogPrograms are the programs orcad shows its confirmation with, in order of preference.
// They are looked up at these absolute paths only (never through $PATH), and only when root owns
// them: a program an unprivileged user could have put there must not decide a confirmation.
// Tests replace both.
var (
	linuxDialogPrograms  = []string{"/usr/bin/zenity", "/usr/bin/kdialog"}
	trustedDialogProgram = rootsDialogProgram
)

// rootsDialogProgram: the program is in a folder only root can change, and is itself (once any
// link to it, as /etc/alternatives makes, is followed) a file only root can change.
func rootsDialogProgram(program string) bool {
	real, err := filepath.EvalSymlinks(program)
	return err == nil && ownedByRoot(filepath.Dir(program)) && ownedByRoot(real)
}

// ownerDialogTimeoutSeconds is how long the box waits for an answer. orcad's own ctx ends the box too.
const ownerDialogTimeoutSeconds = "120"

// nativeOwnerDialog shows the confirmation in a zenity or kdialog box with Allow and Cancel (the
// default). It fails closed: only a box the owner answered Allow gives nil. With no graphical
// session, no trusted program to draw the box, or a box that could not be shown, the answer is
// no (errNoOwnerDialog or errOwnerDeclined) and the action is done on a paired phone instead.
//
// Nothing checks who pressed Allow: X11 lets any program of the same user send input to any
// window, so a program running as the user could press it; a Wayland compositor does not. The
// same holds on Windows (no Windows Hello), and macOS adds a Touch ID or password check.
func nativeOwnerDialog(ctx context.Context, title, detail string) error {
	if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		return errNoOwnerDialog
	}
	for _, program := range linuxDialogPrograms {
		if !trustedDialogProgram(program) {
			continue
		}
		args, ok := ownerDialogArgs(filepath.Base(program), title, detail)
		if !ok {
			continue
		}
		return runOwnerDialog(ctx, program, args)
	}
	log.Printf("orcad: owner confirmation could not be shown: no trusted zenity or kdialog is installed")
	return errNoOwnerDialog
}

// ownerDialogArgs is the command line asking the question with the named program, which has
// Allow and Cancel buttons, Cancel being the default. The detail is shown as plain text.
func ownerDialogArgs(program, title, detail string) ([]string, bool) {
	switch program {
	case "zenity":
		return []string{
			"--question", "--no-markup", "--default-cancel", "--width=480", "--timeout=" + ownerDialogTimeoutSeconds,
			"--ok-label=Allow", "--cancel-label=Cancel",
			"--title=" + title, "--text=" + detail,
		}, true
	case "kdialog":
		// kdialog reads its text as rich text: escape it, and keep its line breaks.
		text := `<p style="white-space: pre-wrap">` + html.EscapeString(detail) + `</p>`
		return []string{
			"--title", title, "--yes-label", "Allow", "--no-label", "Cancel", "--defaultno", "--yesno", text,
		}, true
	}
	return nil, false
}

func runOwnerDialog(ctx context.Context, program string, args []string) error {
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Env = ownerDialogEnv()
	err := cmd.Run()
	switch {
	case err == nil:
		return nil
	case ctx.Err() != nil:
		return errOwnerDeclined
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		// Both programs answer no with status 1 (and zenity a timeout with 5). A program that
		// cannot open the display fails with a status of its own: that is no answer, and no.
		if code := exit.ExitCode(); code == 1 || code == 5 {
			return errOwnerDeclined
		}
	}
	log.Printf("orcad: owner confirmation could not be shown: %v", err)
	return errNoOwnerDialog
}

// ownerDialogEnv is what the box needs to reach the session, and nothing else orcad was given
// (no LD_PRELOAD, GTK_MODULES or the like).
func ownerDialogEnv() []string {
	env := []string{"PATH=/usr/bin:/bin"}
	for _, key := range []string{
		"DISPLAY", "WAYLAND_DISPLAY", "XAUTHORITY", "XDG_RUNTIME_DIR", "DBUS_SESSION_BUS_ADDRESS",
		"XDG_SESSION_TYPE", "XDG_CURRENT_DESKTOP", "HOME", "LANG", "LANGUAGE", "LC_ALL", "LC_MESSAGES",
	} {
		if v, ok := os.LookupEnv(key); ok && !strings.ContainsRune(v, 0) {
			env = append(env, key+"="+v)
		}
	}
	return env
}
