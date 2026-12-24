//go:build linux

package orcadserver

import (
	"context"
	"errors"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// linuxDialogProgram is the program orcad shows its confirmation with. It is looked up at this
// absolute path only (never through $PATH), and only when root owns it: a program an unprivileged
// user could have put there must not decide a confirmation. kdialog is not used: it cannot make
// Cancel the default, and it rewrites backslashes in the text it shows. Tests replace both.
var (
	linuxDialogProgram   = "/usr/bin/zenity"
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

// nativeOwnerDialog shows the confirmation in a zenity box with Allow and Cancel (the default).
// Only a box the owner answered Allow gives nil. errNoOwnerDialog means there is no graphical
// session or no trusted zenity, which a headless server's pairing takes as consent
// (pairingOfferConsent). Everything else, a box that failed, crashed or was killed included, is
// errOwnerDeclined: any program of the same user can make the box fail.
//
// Nothing checks who pressed Allow: X11 lets any program of the same user send input to any
// window, so a program running as the user could press it; a Wayland compositor does not. The
// same holds on Windows (no Windows Hello), and macOS adds a Touch ID or password check.
func nativeOwnerDialog(ctx context.Context, title, detail string) error {
	if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		return errNoOwnerDialog
	}
	if !trustedDialogProgram(linuxDialogProgram) {
		log.Printf("orcad: owner confirmation could not be shown: no trusted zenity is installed")
		return errNoOwnerDialog
	}
	cmd := exec.CommandContext(ctx, linuxDialogProgram,
		"--question", "--no-markup", "--default-cancel", "--width=480", "--timeout="+ownerDialogTimeoutSeconds,
		"--ok-label=Allow", "--cancel-label=Cancel",
		"--title="+title, "--text="+detail)
	cmd.Env = ownerDialogEnv()
	err := cmd.Run()
	if err == nil {
		return nil
	}
	// zenity exits 1 for Cancel or a closed box, and 5 for its timeout.
	var exit *exec.ExitError
	if ctx.Err() == nil && (!errors.As(err, &exit) || exit.ExitCode() != 1 && exit.ExitCode() != 5) {
		log.Printf("orcad: owner confirmation ended without an answer: %v", err)
	}
	return errOwnerDeclined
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
