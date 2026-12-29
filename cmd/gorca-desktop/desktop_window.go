package main

import (
	"context"
	"encoding/json"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/egoist/mygo"
)

// The local CLI and app share the owner socket. Paired hosts cannot ask
// this desktop to focus a window or open a pairing sheet.
func desktopEvent(ctx context.Context, client *orcarpc.Client, raw json.RawMessage, subscription *string, window func() *mygo.Window, openMobile func(), onPairing func(orcarpc.DesktopPairingNotice), active func() bool) {
	if client.Local == nil {
		return
	}
	var event struct{ Type, SubscriptionID, RequestID, Method string }
	if json.Unmarshal(raw, &event) != nil {
		return
	}
	if event.Type == "ready" && event.SubscriptionID != "" {
		*subscription = event.SubscriptionID
		callCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		w := window()
		_ = client.Local.Call(callCtx, "gorca.window.attach", map[string]any{"subscriptionId": event.SubscriptionID, "focused": w != nil && w.IsFocused()}, nil)
		return
	}
	if event.Type == orcarpc.DesktopPairingEvent {
		var notice orcarpc.DesktopPairingNotice
		if json.Unmarshal(raw, &notice) == nil {
			onPairing(notice)
		}
		return
	}
	if event.Type != "gorcaWindowRequest" || *subscription == "" || event.RequestID == "" {
		return
	}
	subID := *subscription
	reply := func(opened, focused bool) {
		callCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		_ = client.Local.Call(callCtx, "gorca.window.reply", map[string]any{"subscriptionId": subID, "requestId": event.RequestID, "opened": opened, "focused": focused}, nil)
	}
	w := window()
	if w == nil {
		reply(false, false)
		return
	}
	w.Update(func() {
		if ctx.Err() != nil {
			return
		}
		mobile := event.Method == "desktop.openMobilePairing"
		if mobile && !active() {
			go reply(false, w.IsFocused())
			return
		}
		w.Show()
		w.Focus()
		if mobile {
			openMobile()
		}
		go reply(true, w.IsFocused())
	})
}
