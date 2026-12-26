package orcadserver

import (
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestBotToolsFrontKeepsItsAddressAcrossRestarts(t *testing.T) {
	root := t.TempDir()
	start := func() (*runtimeServer, *botToolsState) {
		s := &runtimeServer{root: root}
		return s, s.botToolsState()
	}
	s1, first := start()
	front, err := first.ensureFront(s1)
	if err != nil {
		t.Fatal(err)
	}
	key := first.keyFor("bot", "tool")
	gone := first.keyFor("deleted", "tool")
	first.cancelFlows("deleted", "")
	first.close()
	if fi, err := os.Stat(filepath.Join(root, botToolFrontFile)); err != nil || (runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600) {
		t.Fatalf("the keys are not private: %v %v", fi, err)
	}

	s2, second := start()
	s2.restoreBotToolsFront()
	if second.front != front || second.keyFor("bot", "tool") != key {
		t.Fatalf("the front moved from %s to %s, or its key changed", front, second.front)
	}
	if _, ok := second.keys[gone]; ok {
		t.Fatal("a deleted bot's key came back")
	}
	second.close()

	// Someone else has the port now, and may have been sent the keys.
	var taken net.Listener
	waitFor(t, "the closed front to let go of its port", func() bool {
		taken, err = net.Listen("tcp", strings.TrimPrefix(front, "http://"))
		return err == nil
	})
	defer taken.Close()
	s3, third := start()
	s3.restoreBotToolsFront()
	defer third.close()
	if third.front == "" || third.front == front || third.keyFor("bot", "tool") == key {
		t.Fatalf("a front that lost its port kept its keys: %s", third.front)
	}
}

func TestBotToolsFrontRefusesCallsDuringAnUpdate(t *testing.T) {
	s := &runtimeServer{root: t.TempDir()}
	st := s.botToolsState()
	front, err := st.ensureFront(s)
	if err != nil {
		t.Fatal(err)
	}
	defer st.close()
	key := st.keyFor("bot", "tool")
	release, waitingFor := st.holdForUpdate()
	if waitingFor != "" {
		t.Fatal(waitingFor)
	}
	resp, err := http.Post(front+"/mcp/"+key, "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable || resp.Header.Get("Retry-After") == "" {
		t.Fatalf("a call during the update got %d", resp.StatusCode)
	}
	release(false)
	if !st.beginCall() {
		t.Fatal("calls stayed refused after the update was not acknowledged")
	}
}
