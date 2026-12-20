package orcadserver

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/ptyhost"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func TestWorkspaceSleepWakeNative(t *testing.T) {
	bridge, daemon := os.Getenv("GORCA_TEST_RUST_PTY_BIN"), os.Getenv("GORCA_TEST_GO_ORCAD_BIN")
	if bridge == "" || daemon == "" || runtime.GOOS == "windows" {
		t.Skip("set native bridge and Go daemon fixture binaries; test uses a POSIX shell")
	}
	root, folder := filepath.Join(t.TempDir(), "candidate"), t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	var client *orcarpc.LocalClient
	var stop func()
	boot := func() {
		t.Helper()
		runCtx, cancelRun := context.WithCancel(ctx)
		done := make(chan error, 1)
		ready := make(chan orcad.Readiness, 1)
		go func() {
			done <- RunWithOptions(runCtx, root, "", bridge, "", readyWriter(ready), RunOptions{InitEmptyDevProfile: true, OrcadBinary: daemon})
		}()
		stop = func() {
			if client != nil {
				_ = client.Close()
				client = nil
			}
			cancelRun()
			select {
			case err := <-done:
				if err != nil {
					t.Errorf("runtime shutdown: %v", err)
				}
			case <-time.After(3 * time.Second):
				t.Error("runtime did not stop")
			}
		}
		select {
		case <-ready:
		case err := <-done:
			cancelRun()
			stop = nil
			t.Fatalf("runtime startup: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		var err error
		client, err = orcarpc.ConnectLocal(ctx, root)
		if err != nil {
			t.Fatal(err)
		}
	}
	defer func() {
		if stop != nil {
			stop()
		}
		clean, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		if host, err := ptyhost.StartWithWorkerExec(clean, daemon, bridge, filepath.Join(root, "native-pty")); err == nil {
			defer host.Close()
			if sessions, err := host.ListSessions(clean); err == nil {
				for _, sess := range sessions.Sessions {
					_ = host.Kill(clean, sess.SessionID)
				}
			}
			if _, err := ptyhost.RetireIdle(clean, host, host.Identity()); err != nil {
				t.Errorf("retire test terminal host: %v", err)
			}
		}
	}()
	boot()
	call := func(method string, params any, out any) {
		t.Helper()
		if err := client.Call(ctx, method, params, out); err != nil {
			t.Fatalf("%s: %v", method, err)
		}
	}
	call("repo.add", map[string]string{"path": folder, "kind": "folder"}, nil)
	var worktrees worktreeList
	call("worktree.list", nil, &worktrees)
	if len(worktrees.Worktrees) != 1 {
		t.Fatalf("expected only the test workspace: %+v", worktrees)
	}
	wt := worktrees.Worktrees[0].ID
	params := map[string]string{"worktree": "id:" + wt}
	listTabs := func() orcarpc.SessionTabsSnapshot {
		var out orcarpc.SessionTabsSnapshot
		call("session.tabs.list", params, &out)
		return out
	}
	for i := range 4 {
		create := map[string]string{"worktree": params["worktree"], "shell": "/bin/sh"}
		if i != 0 {
			create["afterTabId"] = listTabs().ActiveTabID
			create["splitDirection"] = "horizontal"
			if i%2 == 0 {
				create["splitDirection"] = "vertical"
			}
		}
		call("session.tabs.createTerminal", create, nil)
	}
	const paneCount = 5
	outer := listTabs()
	source := outer.Tabs[0]
	call("session.tabs.createTerminal", map[string]string{
		"worktree": params["worktree"], "shell": "/bin/sh", "afterTabId": source.ParentTabID,
		"afterLeafId": source.LeafID, "splitDirection": "horizontal",
	}, nil)
	before := listTabs()
	if len(before.Tabs) != paneCount || before.TabGroupLayout == nil || len(before.TabGroups) != len(outer.TabGroups) {
		t.Fatalf("inner split changed the outer layout: %+v", before)
	}
	// The RPC names the pane arrangement; the saved tree names its divider.
	layout := before.Tabs[0].ParentLayout
	if layout == nil || layout.Root == nil || layout.Root.Type != "split" || layout.Root.Direction != "vertical" {
		t.Fatalf("horizontal split must have a vertical divider: %+v", layout)
	}
	listTerms := func(selector string) []orcarpc.TerminalInfo {
		var out struct{ Terminals []orcarpc.TerminalInfo }
		call("terminal.list", map[string]string{"worktree": selector}, &out)
		return out.Terminals
	}
	awaitText := func(handle string) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for {
			var out struct{ Terminal struct{ Tail []string } }
			call("terminal.read", map[string]string{"terminal": handle}, &out)
			if strings.Contains(strings.Join(out.Terminal.Tail, "\n"), "gorca-sleep-history") {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("terminal %s did not retain the output marker: %q", handle, out.Terminal.Tail)
			}
			time.Sleep(25 * time.Millisecond)
		}
	}
	for _, tab := range before.Tabs {
		call("terminal.send", map[string]any{"terminal": tab.PtyID, "text": "printf 'gorca-%s-history\\n' sleep", "enter": true}, nil)
		awaitText(tab.PtyID)
	}
	var unrelated struct{ Terminal orcarpc.TerminalInfo }
	call("terminal.create", map[string]string{"cwd": t.TempDir(), "shell": "/bin/sh"}, &unrelated)
	var custom struct{ Terminal orcarpc.TerminalInfo }
	call("terminal.create", map[string]any{"worktree": params["worktree"], "shell": "/bin/sh", "env": map[string]string{"GORCA_TEST_LAUNCH": "fixture"}}, &custom)
	call("terminal.rename", map[string]string{"terminal": custom.Terminal.Handle, "title": "custom fixture"}, nil)
	var rpcErr *orcarpc.RPCError
	if err := client.Call(ctx, "terminal.sleep", params, nil); !errors.As(err, &rpcErr) || rpcErr.Code != "terminal_sleep_not_restorable" {
		t.Fatalf("unrestorable terminal did not block Sleep: %v", err)
	}
	if n := len(listTerms(params["worktree"])); n != paneCount+1 {
		t.Fatalf("refused Sleep stopped terminals: %d of %d remain", n, paneCount+1)
	}
	call("terminal.close", map[string]string{"terminal": custom.Terminal.Handle}, nil)
	grant := true
	offerRes, err := client.CreatePairingOffer(ctx, orcarpc.CreatePairingOfferParams{
		Scope: "runtime", Reach: "this-computer", Address: "127.0.0.1", GrantDesktopControl: &grant,
	})
	if err != nil {
		t.Fatal(err)
	}
	offer, err := orcarpc.DecodePairingOffer(offerRes.PairingURL)
	if err != nil {
		t.Fatal(err)
	}
	pub, err := orcarpc.DecodeBase64Key32(offer.PublicKeyB64)
	if err != nil {
		t.Fatal(err)
	}
	desktop := orcarpc.NewWSClient(orcarpc.WSClientConfig{Endpoint: offer.Endpoint, DeviceToken: offer.DeviceToken, PinnedDesktopPub: pub})
	defer desktop.Close()
	if err := desktop.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	var slept terminalSleepResult
	if err := desktop.Call(ctx, "terminal.sleep", params, &slept); err != nil {
		t.Fatalf("paired desktop Sleep: %v", err)
	}
	if !slept.PostStopVerified || slept.Stopped != paneCount || len(slept.StoppedPtyIDs) != paneCount {
		t.Fatalf("Sleep not verified: %+v", slept)
	}
	if tabs := listTabs(); !tabs.TerminalsSleeping || len(tabs.Tabs) != paneCount || tabs.Tabs[0].PtyID != "" ||
		tabs.Tabs[0].ParentLayout == nil || len(tabs.Tabs[0].ParentLayout.PtyIDsByLeafID) != 0 {
		t.Fatalf("sleeping workspace inventory incorrect: %+v", tabs)
	}
	if all := listTerms(""); len(all) != 1 || all[0].Handle != unrelated.Terminal.Handle {
		t.Fatalf("Sleep did not isolate the selected workspace: %+v", all)
	}
	call("terminal.sleep", params, &slept)
	if !slept.PostStopVerified || slept.Stopped != 0 {
		t.Fatalf("repeated Sleep was not idempotent: %+v", slept)
	}
	_ = desktop.Close()
	stop()
	stop = nil
	boot()
	if got := listTerms(params["worktree"]); len(got) != 0 {
		t.Fatalf("daemon startup woke the workspace: %+v", got)
	}
	if !listTabs().TerminalsSleeping {
		t.Fatal("daemon restart lost the sleeping state")
	}
	call("worktree.activate", params, nil)
	call("worktree.activate", params, nil)
	after := listTabs()
	if after.TerminalsSleeping || len(after.Tabs) != paneCount || string(mustJSON(before.TabGroupLayout)) != string(mustJSON(after.TabGroupLayout)) {
		t.Fatalf("split layout not restored: %+v", after)
	}
	for i, tab := range after.Tabs {
		if tab.ID != before.Tabs[i].ID || tab.ParentTabID != before.Tabs[i].ParentTabID || tab.LeafID != before.Tabs[i].LeafID ||
			tab.PtyID == "" || tab.PtyID == before.Tabs[i].PtyID {
			t.Fatalf("incorrect restored pane: before=%+v after=%+v", before.Tabs[i], tab)
		}
		if previous := before.Tabs[i].ParentLayout; previous != nil {
			layout := tab.ParentLayout
			if layout == nil || string(mustJSON(layout.Root)) != string(mustJSON(previous.Root)) ||
				layout.PtyIDsByLeafID[tab.LeafID] != tab.PtyID || layout.ActiveLeafID != previous.ActiveLeafID {
				t.Fatalf("Wake lost the pane tree or kept a stale PTY binding: before=%+v after=%+v", previous, layout)
			}
		}
		awaitText(tab.PtyID)
	}
	if got := listTerms(params["worktree"]); len(got) != paneCount {
		t.Fatalf("Wake duplicated or omitted PTYs: %+v", got)
	}
	var outcome struct {
		Failure    string
		ChatFailed bool
	}
	call("worktree.sleep", params, &outcome)
	if outcome.Failure != "" || outcome.ChatFailed || len(listTerms(params["worktree"])) != 0 {
		t.Fatalf("whole workspace did not sleep: %+v", outcome)
	}
}
