package shell

import (
	"bytes"
	"context"
	"log"
	"strings"
	"testing"
)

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
