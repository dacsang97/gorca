package orcadserver

import (
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

// A desktop viewing a paired server opens the server's localhost links: the
// client forwards a server port it never saved, on demand, without taking
// the same port number here.
func TestLoopbackForwardsReachServerLocalhostOnDemand(t *testing.T) {
	echoLn, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echoLn.Close()
	targetPort := echoLn.Addr().(*net.TCPAddr).Port
	go func() {
		for {
			c, err := echoLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}(c)
		}
	}()

	base := t.TempDir()
	srcSeed := filepath.Join(base, "src")
	_ = os.MkdirAll(srcSeed, 0o700)
	_ = os.WriteFile(filepath.Join(srcSeed, "orca-data.json"), []byte(`{"schemaVersion":1,"repos":[]}`), 0o600)
	t.Setenv("ORCA_USER_DATA", srcSeed)
	t.Setenv("ORCA_USER_DATA_PATH", srcSeed)
	candRoot := filepath.Join(base, "cand")
	if _, err := candidateRoot(candRoot, srcSeed); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	readyCh := make(chan orcad.Readiness, 1)
	doneCh := make(chan error, 1)
	srvCtx, srvCancel := context.WithCancel(ctx)
	defer func() {
		srvCancel()
		<-doneCh
	}()
	go func() {
		doneCh <- RunWithOptions(srvCtx, candRoot, srcSeed, "", "", readyWriter(readyCh), RunOptions{PinnedBind: "127.0.0.1"})
	}()
	ready := <-readyCh
	meta, err := orcad.ReadRuntimeMetadata(candRoot)
	if err != nil {
		t.Fatal(err)
	}
	owner, err := orcarpc.NewLocalClientFromMetadata(meta)
	if err != nil {
		t.Fatal(err)
	}
	offerRes, err := owner.CreatePairingOffer(ctx, orcarpc.CreatePairingOfferParams{Scope: "runtime", Reach: "this-computer", Address: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	offer, err := orcarpc.DecodePairingOffer(offerRes.PairingURL)
	if err != nil {
		t.Fatal(err)
	}
	pub, _ := orcarpc.DecodeBase64Key32(offer.PublicKeyB64)
	cl, err := orcarpc.SavedRemoteCatalog{}.ConnectResolved(ctx, orcarpc.ResolvedRemoteEnvironment{
		ID: "env-1", URL: ready.Endpoint, DeviceToken: offer.DeviceToken, PinnedDesktopPub: pub,
		PublicKeyB64: offer.PublicKeyB64, PairedDeviceID: offer.PairedDeviceID,
	}, orcarpc.ConnectOptions{DisableReconnect: true})
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()
	if cl.Loopback == nil {
		t.Fatal("a paired server's client has no loopback forwards")
	}

	fw := cl.Loopback.Ensure("localhost", targetPort, nil)
	localPort, err := fw.Wait(ctx)
	if err != nil {
		t.Fatalf("forward server port %d: %v", targetPort, err)
	}
	if localPort == targetPort {
		t.Fatalf("forward took this computer's port %d instead of an ephemeral one", targetPort)
	}
	if again := cl.Loopback.Ensure("localhost", targetPort, nil); again != fw {
		t.Fatal("a second link to the same server port opened another forward")
	}
	conn, err := net.DialTimeout("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(localPort)), 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := conn.Write([]byte("hello server")); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len("hello server"))
	if _, err := io.ReadFull(conn, got); err != nil || string(got) != "hello server" {
		t.Fatalf("echo through forward = %q, %v", got, err)
	}

	// The server dials only its own loopback.
	if _, err := cl.Loopback.Ensure("example.com", 80, nil).Wait(ctx); err == nil {
		t.Fatal("forwarded a non-loopback host")
	}
	_ = cl.Close()
	if _, err := net.DialTimeout("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(localPort)), time.Second); err == nil {
		t.Fatal("forward kept listening after its connection closed")
	}
}
