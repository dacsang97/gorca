package shell

import (
	"bytes"
	"context"
	"log"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/ui/settings"
)

func TestCopyRemoteLinkConfirmsSuccessInlineOnly(t *testing.T) {
	const fixtureLink = "https://example.invalid/access"
	app := &App{settings: settings.NewState()}
	app.CreateRemoteLink = func(context.Context, string, string, bool) (string, error) {
		return fixtureLink, nil
	}
	var copied string
	app.CopyText = func(value string) { copied = value }
	posted := make(chan func(), 1)
	app.PostUI = func(fn func()) { posted <- fn }

	app.copyRemoteServerLink("", "lan", false)
	select {
	case fn := <-posted:
		fn()
	case <-time.After(time.Second):
		t.Fatal("copy did not report its result")
	}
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
