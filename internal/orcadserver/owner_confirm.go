package orcadserver

// Four actions run or expose something no agent should reach (setting a precheck, approving a
// command tool, seeing or setting a webhook's key, binding the webhook listener off loopback).
// From a paired phone, the phone is the owner's confirmation. From the GOrca desktop, orcad asks
// the owner itself, in a dialog it shows (never one the client draws), naming what the request
// will do; only macOS has that dialog, so elsewhere such an action is done on a paired phone.

import (
	"context"
	"errors"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/paired"
)

const ownerConfirmTimeout = 2 * time.Minute

// confirmWithOwner shows orcad's own confirmation and says whether the owner allowed it. Tests
// replace it.
var confirmWithOwner = func(ctx context.Context, title, detail string) (bool, error) {
	if runtime.GOOS != "darwin" {
		return false, errors.New("no confirmation dialog on this system")
	}
	ctx, cancel := context.WithTimeout(ctx, ownerConfirmTimeout+10*time.Second)
	defer cancel()
	script := `display dialog "` + appleScriptText(detail) + `" with title "` + appleScriptText(title) +
		`" buttons {"Cancel", "Allow"} default button "Cancel" cancel button "Cancel" with icon caution giving up after ` +
		"120"
	out, err := exec.CommandContext(ctx, "/usr/bin/osascript", "-e", script).Output()
	if err != nil {
		return false, nil // Cancel (or closed): not allowed
	}
	s := string(out)
	return strings.Contains(s, "button returned:Allow") && !strings.Contains(s, "gave up:true"), nil
}

// appleScriptText quotes text for an AppleScript string, one line per line, bounded.
func appleScriptText(v string) string {
	if r := []rune(v); len(r) > 1200 {
		v = string(r[:1200]) + "…"
	}
	v = strings.Map(func(r rune) rune {
		if r < 0x20 && r != '\n' {
			return ' '
		}
		return r
	}, v)
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(v)
}

// confirmOwnerAction: the owner confirms an action from where they asked. p is the caller's app
// principal (a paired device, or the desktop).
func (s *runtimeServer) confirmOwnerAction(ctx context.Context, p *paired.Principal, title, detail string) error {
	if p == nil {
		return botErr("forbidden", "Only the owner does this, in Orca's app")
	}
	if p.Scope != desktopPrincipal.Scope {
		return nil // a paired phone: the owner is there
	}
	if runtime.GOOS != "darwin" {
		return botErr("confirm_on_phone", "On this computer Orca can't ask you to confirm this; do it in Orca on your paired phone")
	}
	ok, err := confirmWithOwner(ctx, title, "Orca asks you to confirm:\n\n"+detail)
	if err != nil {
		return botErr("confirm_unavailable", "Orca could not ask you to confirm this: "+err.Error())
	}
	if !ok {
		return botErr("not_confirmed", "You did not confirm this")
	}
	return nil
}

// appPrincipal is the caller's app principal: a paired device's, or the desktop's.
func appPrincipal(ctx context.Context, given *paired.Principal) *paired.Principal {
	if appGrade(given) {
		return given
	}
	return rpcPrincipalOf(ctx)
}
