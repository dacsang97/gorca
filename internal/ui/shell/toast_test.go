package shell

import (
	"bytes"
	"context"
	"log"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/settings"
)

func TestCreateThenCopyRemoteLinkConfirmsInlineOnly(t *testing.T) {
	const fixtureLink = "https://example.invalid/access"
	app := &App{settings: settings.NewState()}
	app.CreateRemoteLink = func(context.Context, string, string) (*orcarpc.CreatePairingOfferResult, error) {
		return &orcarpc.CreatePairingOfferResult{Available: true, PairingURL: fixtureLink, DeviceID: "link"}, nil
	}
	var copied string
	app.CopyText = func(value string) { copied = value }
	posted := make(chan func(), 1)
	app.PostUI = func(fn func()) { posted <- fn }

	app.createRemoteServerLink("", "lan")
	select {
	case fn := <-posted:
		fn()
	case <-time.After(time.Second):
		t.Fatal("creating the link did not report its result")
	}
	if copied != "" || app.settings.RemoteLink != fixtureLink {
		t.Fatal("the new link is not shown, or was copied unasked")
	}
	app.copyRemoteServerLink()
	if copied != fixtureLink || !app.settings.RemoteLinkCopied || app.settings.RemoteBusy {
		t.Fatal("the link was not copied and confirmed inline")
	}
	if len(app.pendingToasts) != 0 {
		t.Fatal("inline success was repeated as a desktop toast")
	}
}

func TestDeadlineToastLogsSourceWithoutUserContent(t *testing.T) {
	var buf bytes.Buffer
	defer log.SetOutput(log.Writer())
	log.SetOutput(&buf)
	app := &App{}
	msg := "Could not open machine: private-host: " + context.DeadlineExceeded.Error()
	app.PostToast(msg)
	if len(app.pendingToasts) != 1 || app.pendingToasts[0] != msg {
		t.Fatalf("unexpected desktop notification: %q", app.pendingToasts)
	}
	if got := buf.String(); !strings.Contains(got, "toast_test.go:") || strings.Contains(got, "private-host") {
		t.Fatalf("expected only the timeout and its call site, got %q", got)
	}
}

func TestPairingNoticesOfferTheRightAction(t *testing.T) {
	app := &App{}
	app.NotifyPairing(orcarpc.DesktopPairingNotice{Kind: orcarpc.PairingOfferedByCLI, DeviceID: "a", Scope: "mobile"})
	app.NotifyPairing(orcarpc.DesktopPairingNotice{Kind: orcarpc.PairingDevicePaired, DeviceID: "a", DeviceName: "Mai's laptop", Scope: "runtime", Source: "tailnet"})
	got := app.pendingNotices
	if len(got) != 2 || got[0].ID != got[1].ID || got[0].Action != "Revoke" || got[1].Action != "Manage" ||
		got[1].Title != "Remote client paired" || got[1].Description != "Mai's laptop connected over Tailnet." {
		t.Fatalf("notices: %+v", got)
	}
}
