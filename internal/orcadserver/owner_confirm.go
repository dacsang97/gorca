package orcadserver

// Four actions run or expose something no agent should reach (setting a precheck, approving a
// command tool, seeing or setting a webhook's key, binding the webhook listener off loopback), and
// pairing a device makes a new owner's app. From a paired phone, the phone is the owner's
// confirmation. From the GOrca desktop, orcad asks the owner itself, in a dialog it shows (never
// one the client draws) naming exactly what the request will do. macOS then has them prove it is
// them (Touch ID or their password); Windows takes the dialog's answer alone, and so does Linux
// (a zenity or kdialog box, owner_dialog_linux.go). Where Linux has no graphical session or no
// trusted dialog program, the answer is no: these are then done on a paired phone.

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode"

	"github.com/dacsang97/gorca/internal/orcadserver/paired"
)

const (
	ownerConfirmTimeout = 2 * time.Minute
	ownerDetailMax      = 1500 // runes; longer is refused, never cut
)

var (
	errNoOwnerDialog  = errors.New("GOrca could not show its confirmation on this computer (no screen session); do this on your paired phone")
	errNoOwnerCheck   = errors.New("this Mac can't check it is you (Touch ID or a login password): set a login password, or do this on your paired phone")
	errOwnerDeclined  = errors.New("you did not confirm this")
	errDetailTooLarge = errors.New("this is too long to confirm here; do it on your paired phone, or make it shorter")
)

// ownerDialog shows orcad's own confirmation (detail in full), then on macOS checks it is the
// owner (summary as the reason it gives); nil when the owner allowed it, errOwnerDeclined when they
// did not, errNoOwnerDialog or errNoOwnerCheck when it could not ask. Tests replace it.
var ownerDialog = func(ctx context.Context, title, summary, detail string) error {
	if runtime.GOOS != "darwin" {
		ctx, cancel := context.WithTimeout(ctx, ownerConfirmTimeout)
		defer cancel()
		return nativeOwnerDialog(ctx, title, detail)
	}
	ctx, cancel := context.WithTimeout(ctx, ownerConfirmTimeout+15*time.Second)
	defer cancel()
	script := `display dialog "` + appleScriptString(detail) + `" with title "` + appleScriptString(title) +
		`" buttons {"Cancel", "Allow"} default button "Cancel" cancel button "Cancel" with icon ` + ownerDialogIcon() + ` giving up after 120`
	out, err := exec.CommandContext(ctx, "/usr/bin/osascript", "-e", script).CombinedOutput()
	if err != nil {
		if strings.Contains(string(out), "-128") || strings.Contains(string(out), "User canceled") {
			return errOwnerDeclined
		}
		log.Printf("orcad: owner confirmation could not be shown: %v: %s", err, strings.TrimSpace(string(out)))
		return errNoOwnerDialog
	}
	if !strings.Contains(string(out), "button returned:Allow") || strings.Contains(string(out), "gave up:true") {
		return errOwnerDeclined
	}
	return ownerPresence(ctx, summary)
}

// ownerDialogIcon is the icon clause of the confirmation: GOrca's own app icon when orcad runs
// from the packaged app bundle (Contents/Resources/AppIcon.icns above its gorcad folder), the caution icon
// everywhere else (a development build, a loose binary, a missing file). The path is derived from
// orcad's own location, never from a client, and is quoted as an AppleScript string.
func ownerDialogIcon() string {
	self, err := os.Executable()
	if err != nil || devBuild {
		return "caution"
	}
	return ownerIconClause(self)
}

func ownerIconClause(orcadPath string) string {
	if real, err := filepath.EvalSymlinks(orcadPath); err == nil {
		orcadPath = real
	}
	// The packaged app keeps orcad in a folder of Resources (Contents/Resources/gorcad/gorcad,
	// see scripts/stage-native-orcad.go), beside the AppIcon.icns MyGo writes there.
	res := filepath.Dir(filepath.Dir(orcadPath))
	contents := filepath.Dir(res)
	if filepath.Base(res) != "Resources" || filepath.Base(contents) != "Contents" || !strings.HasSuffix(filepath.Dir(contents), ".app") {
		return "caution"
	}
	icon := filepath.Join(res, "AppIcon.icns")
	if fi, err := os.Stat(icon); err != nil || !fi.Mode().IsRegular() {
		return "caution"
	}
	return `(POSIX file "` + appleScriptString(icon) + `" as alias)`
}

// ownerPresence asks macOS to check it is the owner (Touch ID or their login password,
// LAPolicyDeviceOwnerAuthentication) through LocalAuthentication, from a JavaScript-for-Automation
// script (no helper to build), giving reason as the one line macOS shows. A Mac where that policy
// can't be evaluated refuses: the dialog alone is not enough.
var ownerPresence = func(ctx context.Context, reason string) error {
	script := `ObjC.import('LocalAuthentication'); ObjC.import('Foundation');
var c = $.LAContext.alloc.init; var e = Ref();
if (!c.canEvaluatePolicyError(2, e)) { 'unavailable' } else {
  var done = false, ok = false;
  c.evaluatePolicyLocalizedReasonReply(2, ` + jsString(reason) + `, function (r, err) { ok = r; done = true; });
  var until = $.NSDate.dateWithTimeIntervalSinceNow(120);
  while (!done && $.NSDate.date.compare(until) < 0) { $.NSRunLoop.currentRunLoop.runUntilDate($.NSDate.dateWithTimeIntervalSinceNow(0.1)); }
  ok ? 'ok' : 'no' }`
	out, err := exec.CommandContext(ctx, "/usr/bin/osascript", "-l", "JavaScript", "-e", script).CombinedOutput()
	switch strings.TrimSpace(string(out)) {
	case "ok":
		return nil
	case "unavailable":
		log.Printf("orcad: owner confirmation refused: LocalAuthentication can't check the owner on this Mac")
		return errNoOwnerCheck
	case "no":
		return errOwnerDeclined
	}
	if err != nil {
		log.Printf("orcad: owner check could not run: %v: %s", err, strings.TrimSpace(string(out)))
		return errNoOwnerDialog
	}
	log.Printf("orcad: owner check gave no answer: %s", strings.TrimSpace(string(out)))
	return errOwnerDeclined
}

var ownerAskSlot = make(chan struct{}, 1)

// askOwner shows a checked detail in orcad's own confirmation; summary is one short line of it
// (what, and its name: a tool and its program, a hook id, an address, "pair a phone").
func askOwner(ctx context.Context, title, summary, detail string) error {
	if len([]rune(detail)) > ownerDetailMax {
		return errDetailTooLarge
	}
	// One confirmation at a time: concurrent requests wait their turn rather than stack dialogs.
	select {
	case ownerAskSlot <- struct{}{}:
		defer func() { <-ownerAskSlot }()
	case <-ctx.Done():
		return fmt.Errorf("waiting to ask you: %w", ctx.Err())
	}
	summary = visibleText(strings.ReplaceAll(summary, "\n", " "))
	if r := []rune(summary); len(r) > 120 {
		summary = string(r[:120]) + "…"
	}
	return ownerDialog(ctx, title, "GOrca: "+summary, "GOrca asks you to confirm:\n\n"+visibleText(detail))
}

// visibleText shows what could hide in text: direction overrides, zero-width and other invisible
// or control characters are written as \uXXXX.
func visibleText(v string) string {
	var b strings.Builder
	for _, r := range v {
		switch {
		case r == '\n' || r == '\t':
			b.WriteRune(r)
		case r < 0x20 || r == 0x7f, unicode.Is(unicode.Bidi_Control, r), unicode.Is(unicode.Cf, r), unicode.Is(unicode.Co, r),
			r >= 0x200b && r <= 0x200f, r >= 0x2028 && r <= 0x202e, r >= 0x2060 && r <= 0x206f, r == 0xfeff:
			fmt.Fprintf(&b, `\u%04X`, r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// shellJoin writes argv as a shell would need it typed, so where one word ends is plain.
func shellJoin(argv []string) string {
	out := make([]string, len(argv))
	for i, w := range argv {
		if w != "" && !strings.ContainsAny(w, " \t\n'\"\\$`!*?[]{}()<>|&;#~") {
			out[i] = w
			continue
		}
		out[i] = "'" + strings.ReplaceAll(w, "'", `'\''`) + "'"
	}
	return strings.Join(out, " ")
}

func appleScriptString(v string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(v)
}

func jsString(v string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`, "\n", `\n`, "\r", "").Replace(v) + "'"
}

// confirmOwnerAction: the owner confirms an action from where they asked. p is the caller's app
// principal (a paired device, or the desktop).
func (s *runtimeServer) confirmOwnerAction(ctx context.Context, p *paired.Principal, title, summary, detail string) error {
	if p == nil {
		if !s.hasDesktop() {
			return botErr("forbidden", appOnlyNoDesktop)
		}
		return botErr("forbidden", appOnlyGuidance)
	}
	if p.Scope != desktopPrincipal.Scope {
		return nil // a paired phone, or a device the owner confirmed: the owner is there
	}
	return ownerAskError(askOwner(ctx, title, summary, detail))
}

// ownerAskError is what the caller is told of orcad's confirmation.
func ownerAskError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, errOwnerDeclined):
		return botErr("not_confirmed", "You did not confirm this")
	case errors.Is(err, errDetailTooLarge):
		return botErr("confirm_too_long", err.Error())
	default:
		return botErr("confirm_unavailable", err.Error())
	}
}

// appOnlyGuidance: what a caller that is not the owner's app is told.
const appOnlyGuidance = "Only the owner does this: in the GOrca app installed on this computer, or on a paired phone. A connection paired before GOrca checked this is not enough: pair again from the GOrca app (it asks you to confirm)."

// appOnlyNoDesktop: the same, where orcad knows no GOrca desktop here (an app run from a disk
// image or another folder, or Linux): only a paired phone does it.
const appOnlyNoDesktop = "Only the owner does this, and this computer's GOrca app is not one GOrca recognises (install it in Applications from the release), so do it on your paired phone."

// appPrincipal is the caller's app principal: a paired device's, or the desktop's.
func appPrincipal(ctx context.Context, given *paired.Principal) *paired.Principal {
	if appGrade(given) {
		return given
	}
	return rpcPrincipalOf(ctx)
}
