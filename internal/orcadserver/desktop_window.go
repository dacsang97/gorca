package orcadserver

import (
	"context"
	"encoding/json"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

// Only the owner socket can attach a desktop to a live event subscription.
// No window state survives disconnection or crosses a paired device boundary.
func (s *runtimeServer) desktopReply(req localrpc.Request) (any, *orcarpc.RPCError) {
	var p struct {
		SubscriptionID, RequestID string
		Focused, Opened           bool
	}
	if json.Unmarshal(req.Params, &p) != nil || p.SubscriptionID == "" {
		return nil, rpcError("invalid_argument", "Missing desktop subscription")
	}
	s.clientEventsMu.Lock()
	defer s.clientEventsMu.Unlock()
	sub := s.clientEvents[p.SubscriptionID]
	if sub == nil {
		return nil, rpcError("not_found", "Desktop disconnected")
	}
	if req.Method == "gorca.window.attach" {
		if sub.windowReplies == nil {
			sub.windowReplies = make(map[string]chan bool)
		}
		for _, notice := range s.pairingNotices {
			select {
			case sub.events <- notice:
			default:
			}
		}
		s.pairingNotices = nil
	} else if response := sub.windowReplies[p.RequestID]; response != nil {
		response <- p.Opened
		delete(sub.windowReplies, p.RequestID)
	} else {
		return nil, rpcError("not_found", "Desktop request expired")
	}
	sub.focused = p.Focused
	return map[string]bool{"ok": true}, nil
}

// pairingNoticesKept is how many pairings wait for a closed desktop: as many as it shows at once.
const pairingNoticesKept = 3

// notifyDesktopPairing tells the desktop on this computer, and no paired client, of a pairing.
// With none attached, the last few wait for it.
func (s *runtimeServer) notifyDesktopPairing(n orcarpc.DesktopPairingNotice) {
	n.Type = orcarpc.DesktopPairingEvent
	event, _ := json.Marshal(n)
	s.clientEventsMu.Lock()
	defer s.clientEventsMu.Unlock()
	sent := false
	for _, sub := range s.clientEvents {
		if sub.windowReplies == nil {
			continue
		}
		select {
		case sub.events <- event:
			sent = true
		default:
		}
	}
	if !sent {
		s.pairingNotices = append(s.pairingNotices, event)
		if extra := len(s.pairingNotices) - pairingNoticesKept; extra > 0 {
			s.pairingNotices = s.pairingNotices[extra:]
		}
	}
}

func (s *runtimeServer) desktopWindow(ctx context.Context, req localrpc.Request) (any, *orcarpc.RPCError) {
	var p struct{ WindowKey, EnvironmentID string }
	if len(req.Params) > 0 && json.Unmarshal(req.Params, &p) != nil {
		return nil, rpcError("invalid_argument", "Invalid window arguments")
	}
	if req.Method == "desktop.openMobilePairing" && p.EnvironmentID != "" {
		return nil, rpcError("unsupported_capability", "Open Mobile QR on the target machine.")
	}
	if req.Method == "window.focus" && p.WindowKey == "" {
		return nil, rpcError("invalid_argument", "Missing window key")
	}
	s.clientEventsMu.Lock()
	var desktop *clientEventSubscriber
	for _, sub := range s.clientEvents {
		if sub.windowReplies != nil {
			desktop = sub
			break
		}
	}
	if req.Method == "window.list" {
		windows := []map[string]any{}
		if desktop != nil {
			windows = append(windows, map[string]any{"windowKey": "main", "title": "GOrca", "kind": "main", "live": true, "focused": desktop.focused})
		}
		s.clientEventsMu.Unlock()
		return map[string]any{"windows": windows}, nil
	}
	result := func(ok bool) any {
		if req.Method == "window.focus" {
			return map[string]bool{"focused": ok}
		}
		return map[string]any{"opened": ok, "host": "local"}
	}
	if desktop == nil || req.Method == "window.focus" && p.WindowKey != "main" {
		s.clientEventsMu.Unlock()
		return result(false), nil
	}
	id, err := orcad.NewUUIDv4()
	if err != nil {
		s.clientEventsMu.Unlock()
		return nil, rpcError("runtime_error", err.Error())
	}
	response := make(chan bool, 1)
	desktop.windowReplies[id] = response
	event, _ := json.Marshal(map[string]string{"type": "gorcaWindowRequest", "requestId": id, "method": req.Method})
	select {
	case desktop.events <- event:
	default:
		delete(desktop.windowReplies, id)
		s.clientEventsMu.Unlock()
		return nil, rpcError("runtime_error", "Desktop event queue is full")
	}
	s.clientEventsMu.Unlock()
	defer func() { s.clientEventsMu.Lock(); delete(desktop.windowReplies, id); s.clientEventsMu.Unlock() }()
	select {
	case ok := <-response:
		return result(ok), nil
	case <-ctx.Done():
		return nil, rpcError("runtime_error", ctx.Err().Error())
	case <-time.After(4 * time.Second):
		return nil, rpcError("runtime_timeout", "Desktop did not answer")
	}
}
