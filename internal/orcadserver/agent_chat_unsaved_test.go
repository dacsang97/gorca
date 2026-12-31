package orcadserver

import (
	"encoding/json"
	"io/fs"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/agentwire"
)

// fillDisk makes saving a chat fail as on a full disk until the returned flag is cleared.
func fillDisk(t *testing.T, m *agentSessionManager, endTurn time.Duration) *atomic.Bool {
	t.Helper()
	full := aFullDiskError(t)
	var on atomic.Bool
	on.Store(true)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.unsavedPaceForTest = &unsavedPace{retry: 5 * time.Millisecond, endTurn: endTurn}
	m.writeSessionForTest = func(path string, data []byte) error {
		if on.Load() {
			return &fs.PathError{Op: "open", Path: path, Err: full}
		}
		return orcad.WritePrivateFileAtomic(path, data)
	}
	return &on
}

func waitChat(t *testing.T, m *agentSessionManager, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		m.mu.Lock()
		done := ok()
		m.mu.Unlock()
		if done {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("never happened: " + what)
		}
	}
}

func notices(rec *persistedAgentSession, text string) (n int) {
	for _, it := range rec.Items {
		if it.Kind == rowNotice && strings.Contains(it.Text, text) {
			n++
		}
	}
	return n
}

// A chat the disk has no room for says so at once and goes on; it is saved when there is room.
func TestUnsavedChatSaysSoAndIsSavedLater(t *testing.T) {
	c := newScriptedChat(t)
	full := fillDisk(t, c.m, time.Hour)
	c.feed("text", agentwire.Event{Kind: agentwire.SessionBound, ProviderSessionID: "provider-1"})
	c.m.mu.Lock()
	_ = c.m.saveSessionLocked(c.rec)
	why := c.m.updateWouldLoseLocked("chat", c.rec)
	c.m.mu.Unlock()
	if why == "" {
		t.Fatal("an update would lose the unsaved chat")
	}
	waitChat(t, c.m, "a notice", func() bool { return notices(c.rec, unsavedChatNotice) == 1 })
	full.Store(false)
	waitChat(t, c.m, "a save", func() bool { return c.m.unsaved["chat"] == nil })
	raw, err := os.ReadFile(c.m.dir + "/chat.json")
	if err != nil || !strings.Contains(string(raw), "provider-1") {
		t.Fatalf("the saved chat lacks what was unsaved: %v", err)
	}
	c.m.mu.Lock()
	defer c.m.mu.Unlock()
	if !c.rec.AwaitingTurnEnd || notices(c.rec, unsavedChatNotice) != 1 {
		t.Fatalf("working=%v notices=%d", c.rec.AwaitingTurnEnd, notices(c.rec, unsavedChatNotice))
	}
}

// A disk that stays full ends the turn with the reason, refuses new messages, and keeps the ones
// already waiting until the chat can be saved.
func TestUnsavedChatEndsItsTurnAndKeepsItsQueue(t *testing.T) {
	e := newMailEnv(t)
	send := func(text, id string) string {
		t.Helper()
		body, _ := json.Marshal(text)
		if _, rpcErr := e.m.submitTurn(t.Context(), e.alphaHome, body, id); rpcErr != nil {
			return rpcErr.Message
		}
		return ""
	}
	if why := send("first", "msg-1"); why != "" {
		t.Fatal(why)
	}
	e.m.mu.Lock()
	rec := e.m.sessions[e.alphaHome]
	rec.QueuedMessages = append(rec.QueuedMessages, queuedUserMessage{MessageID: "msg-2", Text: "waits its turn", State: "waiting", Owner: true})
	e.m.mu.Unlock()
	full := fillDisk(t, e.m, 30*time.Millisecond)
	e.m.mu.Lock()
	_ = e.m.saveSessionLocked(rec)
	e.m.mu.Unlock()
	waitChat(t, e.m, "the turn's end", func() bool { return !rec.AwaitingTurnEnd })
	e.m.mu.Lock()
	why, waiting := rec.LastTurnError, len(rec.QueuedMessages)
	e.m.mu.Unlock()
	if why != unsavedTurnReason || waiting != 1 {
		t.Fatalf("error %q, %d waiting", why, waiting)
	}
	if got := send("refused", "msg-3"); got != diskFullReason {
		t.Fatalf("a message with no room for it: %q", got)
	}
	full.Store(false)
	e.waitTurnIn(t, e.alphaHome, "waits its turn")
	waitChat(t, e.m, "an empty queue", func() bool { return len(rec.QueuedMessages) == 0 && len(e.m.unsaved) == 0 })
}

// A waiting message whose turn meets a full disk goes back to the head of the queue.
func TestFullDiskPutsAWaitingMessageBack(t *testing.T) {
	e := newMailEnv(t)
	full := fillDisk(t, e.m, time.Hour)
	e.m.mu.Lock()
	rec := e.m.sessions[e.alphaHome]
	rec.QueuedMessages = []queuedUserMessage{{MessageID: "msg-1", Text: "one", State: "waiting", Owner: true}, {MessageID: "msg-2", Text: "two", State: "waiting", Owner: true}}
	q := takeQueuedTurnLocked(rec)
	e.m.mu.Unlock()
	e.m.dispatchNextQueuedTurnAsync(e.alphaHome, q)
	waitChat(t, e.m, "the message back in the queue", func() bool {
		return rec.queuedDispatches == 0 && len(rec.QueuedMessages) == 2 && rec.QueuedMessages[0].MessageID == "msg-1"
	})
	full.Store(false)
	e.waitTurnIn(t, e.alphaHome, "one")
}
