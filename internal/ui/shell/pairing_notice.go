package shell

import (
	"cmp"
	"context"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/egoist/mygo/ui"
)

// NotifyPairing tells the owner of a device that connected for the first time, or of a pairing
// link a terminal made, until they close it. Any goroutine may call it.
func (a *App) NotifyPairing(n orcarpc.DesktopPairingNotice) {
	title, detail := pairingNoticeText(n)
	// One toast a device: its first connection replaces the notice of its link.
	t := ui.Toast{ID: "desktop-pairing:" + n.DeviceID, Title: title, Description: detail, Timeout: -1}
	if n.Kind == orcarpc.PairingOfferedByCLI && n.Scope == "mobile" {
		t.Action, t.OnAction = "Revoke", func() { go a.revokePairingOffer(t.ID, n.DeviceID) }
	} else {
		t.Action, t.OnAction = "Manage", func() { a.managePairing(n.Scope) }
	}
	a.notify(t)
}

func pairingNoticeText(n orcarpc.DesktopPairingNotice) (title, detail string) {
	mobile := n.Scope == "mobile"
	if n.Kind == orcarpc.PairingOfferedByCLI {
		if mobile {
			return "Mobile pairing link created", "Created from the command line on this computer. Revoke it if you did not run orca pair."
		}
		return "Remote access link created", "Created from the command line on this computer. If you did not run orca pair, choose Manage."
	}
	title = "Remote client paired"
	if mobile {
		title = "Phone connected"
	}
	detail = cmp.Or(strings.TrimSpace(n.DeviceName), "A device")
	switch n.Source {
	case "loopback":
		detail += " connected from this computer. If you did not expect this, choose Manage."
	case "public":
		detail += " connected from an external network. If you did not expect this, choose Manage."
	case "relay":
		detail += " connected via Orca Relay."
	case "tailnet":
		detail += " connected over Tailnet."
	default:
		detail += " connected on your local network."
	}
	return title, detail
}

func (a *App) managePairing(scope string) {
	if scope == "mobile" {
		a.openPairing()
		return
	}
	a.settings.OpenShare()
	a.openSettings()
}

func (a *App) revokePairingOffer(toastID, deviceID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	err := a.withPairingOwner(ctx, func(owner *orcarpc.LocalClient) error {
		return owner.Call(ctx, "pairing.revokeDevice", map[string]string{"deviceId": deviceID}, nil)
	})
	if err != nil {
		a.notify(ui.Toast{ID: toastID, Type: "error", Title: "Could not revoke access", Description: "Open Mobile QR to review connected devices.", Timeout: -1})
		return
	}
	a.notify(ui.Toast{ID: toastID, Type: "success", Title: "Access revoked", Description: "This pairing link can no longer be used."})
}
