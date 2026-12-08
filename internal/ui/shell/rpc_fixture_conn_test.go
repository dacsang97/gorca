package shell

import (
	"encoding/json"
	"net"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

// serveFixtureConn answers every request on conn until the client hangs up, as orcad does.
// A fixture that closes after one reply races the client's connection pool: the next call can
// reuse the socket, write its request and then read EOF, so it fails without reaching the fixture.
func serveFixtureConn(conn net.Conn, answer func(orcarpc.Request) (orcarpc.Response, bool)) {
	defer conn.Close()
	dec, enc := json.NewDecoder(conn), json.NewEncoder(conn)
	for {
		var req orcarpc.Request
		if dec.Decode(&req) != nil {
			return
		}
		res, ok := answer(req)
		if !ok || enc.Encode(res) != nil {
			return
		}
	}
}

// fixtureCall is one request a fixture hands to its test, which replies through reply.
type fixtureCall struct {
	req   orcarpc.Request
	reply chan json.RawMessage
}

// serveFixtureCalls accepts connections on listener and forwards each request to calls,
// answering with whatever the test sends back. It stops when done closes.
func serveFixtureCalls(listener net.Listener, calls chan<- fixtureCall, done <-chan struct{}) {
	for {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		go serveFixtureConn(conn, func(req orcarpc.Request) (orcarpc.Response, bool) {
			reply := make(chan json.RawMessage, 1)
			select {
			case calls <- fixtureCall{req, reply}:
			case <-done:
				return orcarpc.Response{}, false
			}
			select {
			case result := <-reply:
				return orcarpc.Response{ID: req.ID, OK: true, Result: result}, true
			case <-done:
				return orcarpc.Response{}, false
			}
		})
	}
}
