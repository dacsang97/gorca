//go:build darwin || linux

package localrpc

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

// The server records who connected, from the kernel, at accept: here, this test program.
func TestServerKnowsTheConnectingProgram(t *testing.T) {
	dir, err := os.MkdirTemp("", "lrpc")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	ln, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	seen := make(chan *Peer, 1)
	go func() {
		_ = ServeWithTailnet(ctx, ln, "rt", "tok", func(ctx context.Context, _ Request) (any, *orcarpc.RPCError) {
			seen <- PeerOf(ctx)
			return map[string]any{}, nil
		}, nil)
	}()
	conn, err := net.Dial("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = json.NewEncoder(conn).Encode(map[string]any{"id": "1", "method": "x", "authToken": "tok"})
	_, _ = bufio.NewReader(conn).ReadString('\n')
	p := <-seen
	self, _ := os.Executable()
	selfID, _ := orcad.FileIDOf(self)
	if p == nil || p.ID != selfID {
		t.Fatalf("peer: %+v", p)
	}
}
