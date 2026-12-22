package shell

import (
	"net/url"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcacloud"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/state"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/zalando/go-keyring"
)

func TestCloudProfileBrowserAndCancel(t *testing.T) {
	keyring.MockInit()
	t.Cleanup(keyring.MockRestore)
	app := NewApp(state.NewStore(nil), nil, "")
	app.CloudRoot = t.TempDir()
	app.client = &orcarpc.Client{Local: &orcarpc.LocalClient{}}
	app.Migration.ActiveProfileID = "alpha"
	defer app.resetCloudProfile()
	posts := make(chan func(), 8)
	app.PostUI = func(f func()) { posts <- f }
	var link string
	app.OpenCloudURL = func(u string) error { link = u; return nil }
	tt := newAppTester(app, func() {
		app.followThemeMode()
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() { app.renderCloudAccount() })
	}, 280, 400)
	next := func() {
		t.Helper()
		select {
		case f := <-posts:
			f()
			tt.Frame()
		case <-time.After(4 * time.Second):
			t.Fatal("missing UI completion", tt.Texts())
		}
	}
	tt.Frame()
	next()
	if err := tt.Click("Sign in to Orca Cloud"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	next()
	u, err := url.Parse(link)
	if err != nil || u.Scheme != "https" || u.Host != "login.onorca.dev" || u.Path != "/v1/desktop/auth/authorize" || u.Query().Get("local_profile_id") != "alpha" {
		t.Fatal("unexpected login destination")
	}
	if err := tt.Click("Cancel"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	next()
	if !tt.HasText("Sign in to Orca Cloud") {
		t.Fatal(tt.Texts())
	}
	app.Migration.ActiveProfileID = "beta"
	tt.changed()
	next()
	if app.cloud.id != "beta" || app.cloud.account.Email != "" {
		t.Fatal("profile state leaked")
	}
	app.activeMachineID = "remote"
	tt.changed()
	if tt.HasText("Sign in to Orca Cloud") {
		t.Fatal("local sign-in offered for remote host")
	}
}

func TestCloudWebhookControls(t *testing.T) {
	app := NewApp(state.NewStore(nil), nil, "")
	d := &cloudProfile{actions: make(chan orcacloud.HookAction, 1)}
	app.cloud = d
	tt := newAppTester(app, func() {
		app.followThemeMode()
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() { app.renderCloudWebhook("hook") })
	}, 250, 460)
	tt.Frame()
	if tt.HasText("Enable Orca Cloud") {
		t.Fatal("signed-out hook was actionable")
	}
	d.account.Email = "owner@example.com"
	tt.changed()
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err, tt.Texts())
		}
		tt.Frame()
	}
	expect := func(action string) {
		t.Helper()
		select {
		case got := <-d.actions:
			if got.Action != action || got.LocalID != "hook" {
				t.Fatal(got)
			}
		default:
			t.Fatal("missing action", action)
		}
		d.busy = false
		tt.changed()
	}
	click("Enable Orca Cloud")
	expect("enable")
	d.hooks.Hooks = map[string]orcacloud.Hook{"hook": {State: "live", URL: "https://hooks.example.com/hooks/test"}}
	var copied string
	app.CopyText = func(s string) { copied = s }
	tt.changed()
	click("Copy URL")
	if copied != d.hooks.Hooks["hook"].URL {
		t.Fatal("wrong URL")
	}
	click("Copy key…")
	click("Cancel")
	if len(d.actions) != 0 {
		t.Fatal("revealed without confirmation")
	}
	click("Copy key…")
	click("Copy secret key")
	expect("copy")
	click("Disable Cloud…")
	click("Delete Cloud URL")
	expect("remove")
}
