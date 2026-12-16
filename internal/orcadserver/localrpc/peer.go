package localrpc

import (
	"context"
	"net"
	"os"

	"github.com/dacsang97/gorca/internal/orcad"
)

// Peer is the program on the other end of a local connection, as the kernel told it at accept.
type Peer struct {
	Path string
	File os.FileInfo
}

type peerKey struct{}

// peerOfConn reads the peer once; a connection whose peer can't be read has none.
var peerOfConn = func(conn net.Conn) *Peer {
	path, info, err := orcad.LocalPeerExecutable(conn)
	if err != nil {
		return nil
	}
	return &Peer{Path: path, File: info}
}

func withPeer(ctx context.Context, p *Peer) context.Context {
	return context.WithValue(ctx, peerKey{}, p)
}

// PeerOf is the program on the other end of the local connection a request came on, if known.
func PeerOf(ctx context.Context) *Peer {
	p, _ := ctx.Value(peerKey{}).(*Peer)
	return p
}

// WithPeerForTest marks ctx as coming from p, as an accepted connection would.
func WithPeerForTest(ctx context.Context, p *Peer) context.Context { return withPeer(ctx, p) }
