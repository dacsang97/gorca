package orcadserver

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func TestSSHHostsAreSavedOnceAndWithoutTheirState(t *testing.T) {
	s, _ := newTestParityServer(t)
	call := func(p *paired.Principal, method, params string) (orcarpc.SSHTarget, *orcarpc.RPCError) {
		t.Helper()
		out, rpcErr, handled := s.dispatchSSHDomain(t.Context(), p, localrpc.Request{Method: method, Params: json.RawMessage(params)})
		if !handled {
			t.Fatalf("%s is not served", method)
		}
		if rpcErr != nil {
			return orcarpc.SSHTarget{}, rpcErr
		}
		target, _ := out.(map[string]any)["target"].(orcarpc.SSHTarget)
		return target, nil
	}
	first, rpcErr := call(nil, "ssh.addTarget", `{"target":{"host":"dev@box:2222","connected":true,"connectionStatus":"connected","machineId":"stolen"}}`)
	if rpcErr != nil || first.Address() != "dev@box:2222" || first.Label != "dev@box:2222" || first.Connected || first.ConnectionStatus != orcarpc.SSHDisconnected || first.MachineID != "" {
		t.Fatalf("added %+v, %v", first, rpcErr)
	}
	if _, rpcErr := call(nil, "ssh.addTarget", `{"target":{"host":"box","port":2222,"username":"dev"}}`); rpcErr == nil || rpcErr.Message != "That SSH host is already in GOrca." {
		t.Fatalf("the same host again: %v", rpcErr)
	}
	if _, rpcErr := call(nil, "ssh.addTarget", `{"target":{"host":" "}}`); rpcErr == nil || rpcErr.Message != "Host or SSH config alias is required." {
		t.Fatalf("no host: %v", rpcErr)
	}
	changed, rpcErr := call(nil, "ssh.updateTarget", `{"targetId":"`+first.ID+`","target":{"label":"Build box"}}`)
	if rpcErr != nil || changed.Label != "Build box" || changed.Address() != first.Address() {
		t.Fatalf("a new label gave %+v, %v", changed, rpcErr)
	}

	// A proxy command runs here, so another device cannot bring one, but may leave the user's.
	phone := &paired.Principal{Scope: "runtime"}
	if _, rpcErr := call(phone, "ssh.addTarget", `{"target":{"host":"other","proxyCommand":"evil"}}`); rpcErr == nil || rpcErr.Code != "forbidden" {
		t.Fatalf("a paired device set a proxy command: %v", rpcErr)
	}
	if _, rpcErr := call(phone, "ssh.updateTarget", `{"targetId":"`+first.ID+`","target":{"proxyCommand":"evil"}}`); rpcErr == nil || rpcErr.Code != "forbidden" {
		t.Fatalf("a paired device changed a proxy command: %v", rpcErr)
	}
	if _, rpcErr := call(nil, "ssh.updateTarget", `{"targetId":"`+first.ID+`","target":{"proxyCommand":"nc %h %p"}}`); rpcErr != nil {
		t.Fatal(rpcErr)
	}
	if _, rpcErr := call(phone, "ssh.updateTarget", `{"targetId":"`+first.ID+`","target":{"label":"Box"}}`); rpcErr != nil {
		t.Fatal(rpcErr)
	}
}

func TestSSHPromptGoesToTheUserAndBack(t *testing.T) {
	s, _ := newTestParityServer(t)
	ask := s.ssh.asker("host", true)
	type reply struct {
		text string
		ok   bool
	}
	question := func(text string) (orcarpc.SSHPrompt, chan reply) {
		t.Helper()
		got := make(chan reply, 1)
		go func() {
			answer, ok := ask(t.Context(), "password", text)
			got <- reply{answer, ok}
		}()
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
			if now := s.ssh.describe(orcarpc.SSHTarget{ID: "host"}); now.Prompt != nil && now.Prompt.Text == text {
				return *now.Prompt, got
			}
		}
		t.Fatal("the question is not shown")
		return orcarpc.SSHPrompt{}, nil
	}
	first, got := question("one")
	if err := s.ssh.answerPrompt("host", "another", "x", true); err == nil {
		t.Fatal("an answer to another question was taken")
	}
	if err := s.ssh.answerPrompt("host", first.ID, "secret", true); err != nil {
		t.Fatal(err)
	}
	if r := <-got; r != (reply{"secret", true}) {
		t.Fatalf("ssh got %+v", r)
	}
	if err := s.ssh.answerPrompt("host", first.ID, "again", true); err == nil {
		t.Fatal("a question was answered twice")
	}
	second, got := question("two")
	if err := s.ssh.answerPrompt("host", second.ID, "", false); err != nil {
		t.Fatal(err)
	}
	if r := <-got; r.ok {
		t.Fatal("giving up answered")
	}
}

func TestSSHPasswordIsNotLogged(t *testing.T) {
	s, _ := newTestParityServer(t)
	_, rpcErr := s.dispatchLocal(context.Background(), localrpc.Request{
		Method: "gorca.ssh.answerPrompt", Params: json.RawMessage(`{"targetId":"gone","promptId":"p","answer":"hunter2-secret"}`),
	})
	if rpcErr == nil || strings.Contains(rpcErr.Message, "hunter2") {
		t.Fatalf("answering for an unknown host: %v", rpcErr)
	}
	if snippet := loggedRPCParams("gorca.ssh.answerPrompt", json.RawMessage(`{"answer":"hunter2-secret"}`)); snippet != "" {
		t.Fatalf("the log gets %q", snippet)
	}
}
