package orcadserver

import (
	"testing"

	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

func TestTerminalOutputPauseOnlyReplaysMissedOutput(t *testing.T) {
	for _, tc := range []struct {
		name   string
		missed bool
	}{
		{"idle tab", false},
		{"output missed while hidden", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			connection := new(paired.Connection)
			stream := &terminalStream{id: 1, resyncWake: make(chan struct{}, 1), creditWake: make(chan struct{}, 1)}
			mux := multiplex{streams: map[*paired.Connection]map[uint32]*terminalStream{
				connection: {stream.id: stream},
			}}
			pause := func(payload string) {
				t.Helper()
				frame := orcarpc.EncodeTerminalStreamFrame(orcarpc.TerminalStreamFrame{
					Opcode: orcarpc.OpSetOutputPaused, StreamID: stream.id, Payload: []byte(payload),
				})
				if err := mux.dispatch(t.Context(), connection, paired.Message{Kind: paired.MessageBinary, Payload: frame}); err != nil {
					t.Fatal(err)
				}
			}
			pause(`{"paused":true}`)
			if tc.missed {
				// The publisher sets this when it discards bytes from a hidden stream.
				stream.resync.Store(true)
			}
			pause(`{"paused":false}`)
			select {
			case <-stream.resyncWake:
				if !tc.missed {
					t.Fatal("switching to an idle tab requested another snapshot")
				}
			default:
				if tc.missed {
					t.Fatal("the resumed stream will not recover missed output")
				}
			}
		})
	}
}
