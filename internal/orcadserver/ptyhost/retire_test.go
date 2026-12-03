package ptyhost

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"testing"
)

func TestRetireIdleOnlyTrustsPairedExpectedOwnerAndAcknowledgement(t *testing.T) {
	for _, tc := range []struct {
		name, nonce, reply                 string
		wantRequest, wantRetiring, wantErr bool
	}{
		{"idle", "expected", `{"ok":true,"payload":{"retiring":true}}`, true, true, false},
		{"busy", "expected", `{"ok":true,"payload":{"retiring":false}}`, true, false, false},
		{"replacement", "different", "", false, false, true},
		{"lost acknowledgement", "expected", "", true, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			control, server := net.Pipe()
			stream, streamPeer := net.Pipe()
			defer server.Close()
			defer stream.Close()
			defer streamPeer.Close()
			client := &Client{
				control:  control,
				stream:   stream,
				reader:   bufio.NewScanner(control),
				identity: Identity{PID: 42, StartedAtMS: 10, LaunchNonce: tc.nonce},
			}
			done := make(chan string, 1)
			go func() {
				defer server.Close()
				d := json.NewDecoder(server)
				var request map[string]any
				err := d.Decode(&request)
				if !tc.wantRequest {
					if err == io.EOF {
						done <- ""
						return
					}
					done <- "sent retirement request to replacement daemon"
					return
				}
				if err != nil || request["type"] != "shutdownIfIdle" {
					done <- "expected atomic shutdownIfIdle request"
					return
				}
				if tc.reply != "" {
					var response map[string]any
					if err := json.Unmarshal([]byte(tc.reply), &response); err != nil {
						done <- err.Error()
						return
					}
					response["id"] = request["id"]
					if err := json.NewEncoder(server).Encode(response); err != nil {
						done <- err.Error()
						return
					}
				}
				done <- ""
			}()
			got, err := RetireIdle(context.Background(), client, Identity{PID: 42, StartedAtMS: 10, LaunchNonce: "expected"})
			_ = control.Close()
			if problem := <-done; problem != "" {
				t.Fatal(problem)
			}
			if got != tc.wantRetiring || (err != nil) != tc.wantErr {
				t.Fatalf("RetireIdle = %t, %v; want retirement=%t, error=%t", got, err, tc.wantRetiring, tc.wantErr)
			}
		})
	}
}

func TestRetireIdleRequiresPairedClient(t *testing.T) {
	control, peer := net.Pipe()
	defer control.Close()
	defer peer.Close()
	client := &Client{control: control, identity: Identity{PID: 42, StartedAtMS: 10, LaunchNonce: "expected"}}
	if retired, err := RetireIdle(context.Background(), client, client.identity); retired || err == nil {
		t.Fatalf("RetireIdle without stream = %t, %v; want false, error", retired, err)
	}
}
