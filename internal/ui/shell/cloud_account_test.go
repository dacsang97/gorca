package shell

import (
	"context"
	"errors"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcacloud"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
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
	keyring.MockInit()
	t.Cleanup(keyring.MockRestore)
	app := NewApp(state.NewStore(nil), nil, "")
	app.CloudRoot = t.TempDir()
	app.OpenCloudURL = func(string) error { return nil }
	app.Migration.ActiveProfileID = "alpha"
	var rpcMu sync.Mutex
	var rpcCalls []string
	var openedURL string
	app.OpenCloudURL = func(u string) error { openedURL = u; return nil }
	app.client = newTestLocalClient(t, func(_ context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
		rpcMu.Lock()
		rpcCalls = append(rpcCalls, req.Method)
		rpcMu.Unlock()
		return map[string]any{}, nil
	})
	posts := make(chan func(), 8)
	app.PostUI = func(fn func()) { posts <- fn }
	d := &cloudProfile{id: "alpha", checked: true, client: orcacloud.New(app.CloudRoot, "alpha"), actions: make(chan orcacloud.HookAction, 2)}
	d.stop = func() {}
	app.cloud = d
	tt := newAppTester(app, func() {
		app.followThemeMode()
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			app.renderCloudWebhooksNotice()
			app.renderCloudWebhook("hook")
		})
	}, 280, 460)
	tt.Frame()
	if !tt.HasText("Sign in to Orca Cloud") {
		t.Fatal("signed-out webhook did not offer inline sign-in:", tt.Texts())
	}
	if err := tt.Click("Sign in to Orca Cloud"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	tt.Frame()
	if !tt.HasText("Continue in your browser to sign in to Orca Cloud.") {
		t.Fatal("inline sign-in did not show waiting state:", tt.Texts())
	}
	select {
	case f := <-posts:
		f()
		tt.Frame()
	case <-time.After(4 * time.Second):
		t.Fatal("missing browser open callback")
	}
	if openedURL == "" {
		t.Fatal("inline sign-in did not open browser URL")
	}
	if err := tt.Click("Cancel"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	select {
	case f := <-posts:
		f()
		tt.Frame()
	case <-time.After(4 * time.Second):
		t.Fatal("missing cancel completion")
	}
	d.account.Email = "owner@example.com"
	d.account.ExpiresAt = time.Now().Add(time.Hour)
	tt.changed()
	if !tt.HasText("Setting up Orca Cloud URL…") {
		t.Fatal("missing setting-up indicator:", tt.Texts())
	}
	// Errors must surface inline with Retry rather than failing silently.
	d.hooks.Err = errors.New("Webhooks are unavailable on this Orca Cloud account.")
	tt.changed()
	if !tt.HasText("Webhooks are unavailable on this Orca Cloud account.") || !tt.HasText("Retry") {
		t.Fatal("cloud error was hidden:", tt.Texts())
	}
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
			if got.Action != action {
				t.Fatal(got)
			}
		default:
			t.Fatal("missing action", action)
		}
		d.busy = false
		d.busyAction = ""
		tt.changed()
	}
	click("Retry")
	expect("sync")
	d.hooks = orcacloud.HookStatus{Hooks: map[string]orcacloud.Hook{"hook": {State: "live", URL: "https://hooks.example.com/hooks/test"}}}
	tt.changed()
	if !tt.HasText("https://hooks.example.com/hooks/test/••••••••") {
		t.Fatal("missing masked URL:", tt.Texts())
	}
	click("Copy URL")
	expect("copy-url")
	click("Copy key")
	expect("copy")
	click("Send sample")
	expect("sample")
	click("Pause")
	click("Delete…")
	click("Cancel")
	click("Delete…")
	click("Delete webhook")
	hasRPC := func(want string) bool {
		rpcMu.Lock()
		defer rpcMu.Unlock()
		for _, got := range rpcCalls {
			if got == want {
				return true
			}
		}
		return false
	}
	for _, want := range []string{"webhooks.pause", "webhooks.delete"} {
		deadline := time.Now().Add(4 * time.Second)
		for time.Now().Before(deadline) && !hasRPC(want) {
			select {
			case f := <-posts:
				f()
			default:
			}
			time.Sleep(10 * time.Millisecond)
		}
		if !hasRPC(want) {
			rpcMu.Lock()
			t.Fatalf("missing RPC %s in %v", want, rpcCalls)
			rpcMu.Unlock()
		}
	}
}
