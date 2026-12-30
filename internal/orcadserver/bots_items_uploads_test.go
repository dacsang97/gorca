package orcadserver

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"testing"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
)

const attachmentComment = "bots.items.owner.commentWithAttachments"

func TestOwnerItemAttachmentsPersistAndWake(t *testing.T) {
	for _, busy := range []bool{false, true} {
		name := "attachment only"
		if busy {
			name = "queued with text"
		}
		t.Run(name, func(t *testing.T) {
			e := newMailEnv(t)
			t.Cleanup(func() { e.settle() })
			paths := e.recordPaths()
			e.mustCall(t, "bots.items.add", map[string]any{"title": "Review", "callerToolToken": "tt_alpha"})
			text := ""
			if busy {
				e.send(t, t.Context(), e.alphaHome, "busy")
				text = "Review these"
			}
			want := []string{e.uploadForSession(t, e.alphaHome, "shot.png", "png"), e.uploadForSession(t, e.alphaHome, "notes.md", "notes")}
			p := map[string]any{"botId": e.alpha, "item": 1, "text": text, "requireImages": true, "images": want}
			out := e.mustCall(t, attachmentComment, p)
			if out["acceptedImages"] != float64(2) {
				t.Fatalf("reply: %v", out)
			}
			events := e.itemEvents(t, "1")
			last := events[len(events)-1]
			var body struct {
				Text   string
				Images []string
			}
			if last.Kind != "commented" || json.Unmarshal(last.Body, &body) != nil || body.Text != text || !slices.Equal(body.Images, want) {
				t.Fatalf("saved comment: %s", last.Body)
			}
			if busy {
				waitFor(t, "queued mail", func() bool { return len(e.session(e.alphaHome).QueuedMessages) == 1 })
				e.claude(e.alphaHome, claudeInit, claudeResult("done", "busy-1"))
			}
			waitFor(t, "item mail", func() bool { return e.mailTurnsAbout(e.alphaHome, 1) == 1 })
			got := paths(e.alphaHome)
			if !slices.Equal(got[len(got)-1], want) {
				t.Fatalf("wake files %v, want %v", got, want)
			}
			e.wantErr(t, attachmentComment, p, "invalid_argument")
		})
	}
}

func TestOwnerItemAttachmentsRejectAndRollback(t *testing.T) {
	e := newMailEnv(t)
	t.Cleanup(func() { e.settle() })
	e.mustCall(t, "bots.items.add", map[string]any{"title": "Review", "callerToolToken": "tt_alpha"})
	before := len(e.itemEvents(t, "1"))
	good := e.uploadForSession(t, e.alphaHome, "doc.pdf", "pdf")
	other := e.uploadForSession(t, e.betaHome, "other.txt", "txt")
	missing := e.uploadForSession(t, e.alphaHome, "missing.txt", "gone")
	if err := os.Remove(missing); err != nil {
		t.Fatal(err)
	}
	p := map[string]any{"item": 1, "botId": e.alpha, "text": "do not silently drop files", "requireImages": true}
	for _, bad := range []any{nil, "wrong type", []string{good, other}, []string{good, good}, []string{good, missing}, []string{e.uploadImage(t, "unscoped.png", "x")}, []string{"/etc/passwd"}, slices.Repeat([]string{good}, 21)} {
		p["images"] = bad
		e.wantErr(t, attachmentComment, p, "invalid_argument")
	}
	p["images"] = []string{other}
	p["botId"] = e.beta
	e.wantErr(t, attachmentComment, p, "forbidden")
	p["images"] = []string{good}
	p["botId"] = e.alpha
	p["callerToolToken"] = "tt_alpha"
	e.wantErr(t, attachmentComment, p, "forbidden")
	delete(p, "callerToolToken")
	raw, _ := json.Marshal(p)
	ctx := withRPCPrincipal(context.Background(), &paired.Principal{Scope: "mobile", DeviceID: "other"})
	if _, err, _ := e.srv.dispatchBotsDomain(ctx, localrpc.Request{Method: attachmentComment, Params: raw}); err == nil || err.Code != "invalid_argument" {
		t.Fatalf("other device: %v", err)
	}
	p["expectedVersion"] = 99999
	e.wantErr(t, attachmentComment, p, "item_version_changed")
	if len(e.itemEvents(t, "1")) != before || e.mailTurnsAbout(e.alphaHome, 1) != 0 {
		t.Fatal("invalid reply posted or woke bot")
	}
	delete(p, "expectedVersion")
	e.mustCall(t, attachmentComment, p)
}
