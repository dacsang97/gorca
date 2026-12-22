package shell

import (
	"testing"

	"github.com/dacsang97/gorca/internal/ui/settings"
)

func TestCurrentHelpersDoNotOfferTerminalHostRestart(t *testing.T) {
	var ran []string
	a := &App{settings: settings.NewState()}
	a.settings.CanRestartHelpers = true
	a.settings.RunHelperAction = func(action string) { ran = append(ran, action) }
	st := settings.HelperStatus{Managed: true, Installed: "1.0.0", Available: "1.0.0"}
	if n, ok := a.helperUpdateNotice(st); ok {
		t.Fatalf("current helpers showed a notice: %+v", n)
	}
	if len(ran) != 0 {
		t.Fatalf("building the notice ran helper actions %v", ran)
	}
}
