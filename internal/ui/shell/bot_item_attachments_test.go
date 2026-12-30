package shell

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"github.com/dacsang97/gorca/internal/ui/bots"
)

func TestRemotePartialDecisionReply(t *testing.T) {
	app := sampleBotsApp(t)
	remote := newTestLocalClient(t, func(_ context.Context, r localrpc.Request) (any, *orcarpc.RPCError) {
		var p struct {
			QuestionEvent int
			Answers       []bots.ItemAnswer
			Text          string
		}
		if r.Method != "bots.items.owner.comment" || json.Unmarshal(r.Params, &p) != nil || p.QuestionEvent != 82 || len(p.Answers) != 2 || p.Answers[0].Ask != 0 || !p.Answers[1].Skipped || p.Answers[1].Ask != 2 || p.Text != "Ship? → Go" {
			t.Errorf("unexpected batch: %s %s", r.Method, r.Params)
		}
		return map[string]any{"item": map[string]any{"status": "needs_you"}}, nil
	})
	app.botClients = map[string]*orcarpc.Client{"remote": remote}
	out, err := app.postItemReply(bots.Bot{ID: "research", MachineID: "remote"}, bots.Item{Number: 239, QuestionEvent: 82}, bots.ItemReply{Text: "Ship? → Go", Answers: []bots.ItemAnswer{{Ask: 0, Option: "Go"}, {Ask: 2, Skipped: true}}})
	if err != nil || out["item"] == nil {
		t.Fatalf("partial reply: %v %v", out, err)
	}
}

func TestRemoteItemReplyAttachments(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprintf("second upload fails=%t", fail), func(t *testing.T) {
			app := sampleBotsApp(t)
			app.client = newTestLocalClient(t, func(_ context.Context, r localrpc.Request) (any, *orcarpc.RPCError) {
				if strings.HasPrefix(r.Method, "agentSessionAttachment.") || strings.HasPrefix(r.Method, "bots.items.") {
					t.Errorf("private item sent to active machine: %s", r.Method)
				}
				return nil, nil
			})
			var uploads, comments atomic.Int32
			remote := newTestLocalClient(t, func(_ context.Context, r localrpc.Request) (any, *orcarpc.RPCError) {
				switch r.Method {
				case "agentSessionAttachment.uploadStart":
					if !strings.Contains(string(r.Params), `"sess_remote"`) {
						t.Errorf("wrong bot: %s", r.Params)
					}
					n := uploads.Add(1)
					if fail && n == 2 {
						return nil, &orcarpc.RPCError{Code: "runtime_error", Message: "quota exceeded"}
					}
					return map[string]any{"uploadId": fmt.Sprint(n)}, nil
				case "agentSessionAttachment.uploadCommit":
					return map[string]any{"path": fmt.Sprintf("/remote/%d.png", uploads.Load())}, nil
				case "bots.items.owner.commentWithAttachments":
					comments.Add(1)
					var p struct {
						Item            int
						BotID, Text     string
						Images          []string
						ExpectedVersion int
					}
					if err := json.Unmarshal(r.Params, &p); err != nil || p.Item != 239 || p.BotID != "research" || p.Text != "" || p.ExpectedVersion != 4 || strings.Join(p.Images, ",") != "/remote/1.png,/remote/2.png" {
						t.Errorf("attachment-only reply: %s", r.Params)
					}
					return map[string]any{"acceptedImages": 2}, nil
				}
				return nil, nil
			})
			app.botClients = map[string]*orcarpc.Client{"remote": remote}
			_, err := app.postItemReply(bots.Bot{ID: "research", MachineID: "remote", ChatSessionID: "sess_remote"}, bots.Item{Number: 239, Version: 4}, bots.ItemReply{Files: []bots.ItemAttachment{{Name: "one.png", Data: []byte("one")}, {Name: "two.png", Data: []byte("two")}}})
			if fail {
				if err == nil || !strings.Contains(err.Error(), "quota exceeded") || comments.Load() != 0 {
					t.Fatalf("partial reply: %v, comments=%d", err, comments.Load())
				}
			} else if err != nil || comments.Load() != 1 {
				t.Fatalf("reply: %v, comments=%d", err, comments.Load())
			}
		})
	}
}
