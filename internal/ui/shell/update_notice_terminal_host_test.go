package shell

import (
	"testing"

	"github.com/dacsang97/gorca/internal/ui/settings"
)

func TestStaleTerminalHostNoticeNeverRestartsByItself(t *testing.T) {
	var ran []string
	a := &App{settings: &settings.State{
		CanRestartHelpers: true,
		RunHelperAction:   func(action string) { ran = append(ran, action) },
	}}
	st := settings.HelperStatus{Managed: true, Installed: "1.0.0", Available: "1.0.0", TerminalHostStale: true}

	n, ok := a.helperUpdateNotice(st)
	if !ok || n.Action != "Details" || n.run == nil {
		t.Fatalf("stale terminal host notice = %+v, %v; want a Details notice", n, ok)
	}
	if len(ran) != 0 {
		t.Fatalf("building the notice ran helper actions %v", ran)
	}

	a.settings.CanRestartHelpers = false
	if n, ok := a.helperUpdateNotice(st); ok && n.ID == "terminal-host-stale:" {
		t.Fatalf("notice offered a restart this runtime cannot perform: %+v", n)
	}
}
