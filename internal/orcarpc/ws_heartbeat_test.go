package orcarpc

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// A peer can still accept and answer RPCs while its pong is outstanding.
func TestWSCallDuringHeartbeat(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	client, ping := newFocusClient(t, ctx)
	select {
	case <-ping:
	case <-ctx.Done():
		t.Fatal("heartbeat did not reach the peer")
	}
	var result struct{ Navigated bool }
	if err := client.Call(ctx, "terminal.focus", nil, &result); err != nil || !result.Navigated {
		t.Fatalf("terminal.focus while awaiting pong: %+v, %v", result, err)
	}
}

func TestWSWriterSkipsCanceledCallBeforeSealing(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	// Hold the write as a busy writer would, then cancel the caller.
	stalled := NewWSClient(WSClientConfig{})
	defer stalled.Close()
	stalled.connected = true
	stalled.writeCh = make(chan wsWriteItem)
	callCtx, stop := context.WithCancel(ctx)
	defer stop()
	done := make(chan error, 1)
	go func() { done <- stalled.Call(callCtx, "session.tabs.close", nil, nil) }()
	var queued wsWriteItem
	select {
	case queued = <-stalled.writeCh:
	case <-ctx.Done():
		t.Fatal("close was not queued")
	}
	stop()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("close returned %v", err)
	}

	client, _ := newFocusClient(t, ctx)
	client.writeCh <- queued
	var result struct{ Navigated bool }
	if err := client.Call(ctx, "terminal.focus", nil, &result); err != nil || !result.Navigated {
		t.Fatalf("focus after canceled close: %+v, %v", result, err)
	}
}

// The peer withholds pong and expects terminal.focus as the first encrypted frame.
func newFocusClient(t *testing.T, ctx context.Context) (*WSClient, <-chan struct{}) {
	t.Helper()
	ping := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		peer, err := websocket.Accept(w, r, &websocket.AcceptOptions{
			OnPingReceived: func(context.Context, []byte) bool {
				ping <- struct{}{}
				return false
			},
		})
		if err != nil {
			t.Error(err)
			return
		}
		defer peer.CloseNow()
		_, data, err := peer.Read(r.Context())
		if err != nil {
			return
		}
		var keys E2EEV2KeySchedule
		raw, err := base64.StdEncoding.DecodeString(string(data))
		if err != nil {
			t.Error(err)
			return
		}
		plain, err := OpenXSalsa20Frame(&keys.MobileToDesktopKey, keys.SessionID[:], DirMobileToDesktop, PayloadKindText, 0, raw)
		var req Request
		if err != nil || json.Unmarshal(plain, &req) != nil || req.Method != "terminal.focus" {
			t.Errorf("first RPC = %s, err = %v", plain, err)
			return
		}
		reply, _ := json.Marshal(Response{ID: req.ID, OK: true, Result: json.RawMessage(`{"navigated":true}`)})
		frame := SealXSalsa20Frame(&keys.DesktopToMobileKey, keys.SessionID[:], DirDesktopToMobile, PayloadKindText, 0, reply)
		if err := peer.Write(r.Context(), websocket.MessageText, []byte(base64.StdEncoding.EncodeToString(frame))); err != nil {
			t.Error(err)
		}
		_, _, _ = peer.Read(r.Context())
	}))
	t.Cleanup(server.Close)
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	client := NewWSClient(WSClientConfig{DisableReconnect: true})
	t.Cleanup(func() { _ = client.Close() })
	session := &ClientE2EEV2Session{ready: true, cipherName: E2EEV2CipherXSalsa20}
	if err := client.startConnection(conn, session, 10*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	return client, ping
}
