package paired

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

func newTestCredential(t *testing.T) string {
	t.Helper()
	credential := make([]byte, 32)
	if _, err := rand.Read(credential); err != nil {
		t.Fatal(err)
	}
	return base64.RawURLEncoding.EncodeToString(credential)
}

func newTestKey(t *testing.T) *ecdh.PrivateKey {
	t.Helper()
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func testEndpoint(server *httptest.Server) string {
	return "ws" + strings.TrimPrefix(server.URL, "http")
}

func TestNewInteroperatesWithWSClient(t *testing.T) {
	key := newTestKey(t)
	credential := newTestCredential(t)
	handler := New(key, func(candidate string) bool {
		return candidate == credential
	}, func(ctx context.Context, payload []byte) ([]byte, error) {
		if got, ok := DeviceTokenFromContext(ctx); !ok || got != credential {
			t.Errorf("authenticated credential = %q, %v", got, ok)
		}
		var request orcarpc.Request
		if err := json.Unmarshal(payload, &request); err != nil {
			return nil, err
		}
		return json.Marshal(orcarpc.Response{
			ID: request.ID, OK: true, Result: json.RawMessage(`{"source":"paired"}`),
		})
	})
	server := httptest.NewServer(handler)
	defer server.Close()

	client := orcarpc.NewWSClient(orcarpc.WSClientConfig{
		Endpoint: testEndpoint(server), DeviceToken: credential,
		PinnedDesktopPub: key.PublicKey().Bytes(),
	})
	if err := client.Connect(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	var response struct {
		Source string `json:"source"`
	}
	if err := client.Call(t.Context(), "status", nil, &response); err != nil {
		t.Fatal(err)
	}
	if response.Source != "paired" {
		t.Fatalf("source = %q", response.Source)
	}
}

func TestNewStreamingSendsAsyncTextAndBinary(t *testing.T) {
	key := newTestKey(t)
	credential := newTestCredential(t)
	connectionClosed := make(chan struct{})
	handler := NewStreaming(key, func(candidate string) bool {
		return candidate == credential
	}, func(_ context.Context, conn *Connection, message Message) error {
		if message.Kind == MessageBinary {
			return conn.SendBinary(conn.Context(), append([]byte("echo:"), message.Payload...))
		}
		if message.Kind != MessageText {
			t.Errorf("request kind = %v", message.Kind)
		}
		var request orcarpc.Request
		if err := json.Unmarshal(message.Payload, &request); err != nil {
			return err
		}
		go func() {
			defer close(connectionClosed)
			response, _ := json.Marshal(orcarpc.Response{
				ID: request.ID, OK: true, Streaming: true,
				Result: json.RawMessage(`{"event":"ready"}`),
			})
			if err := conn.SendText(conn.Context(), response); err != nil {
				return
			}
			if err := conn.SendBinary(conn.Context(), []byte{0, 1, 2, 255}); err != nil {
				return
			}
			terminal, _ := json.Marshal(orcarpc.Response{ID: request.ID, OK: true})
			if err := conn.SendText(conn.Context(), terminal); err != nil {
				return
			}
			<-conn.Context().Done()
		}()
		return nil
	})
	server := httptest.NewServer(handler)
	defer server.Close()

	binary := make(chan []byte, 1)
	client := orcarpc.NewWSClient(orcarpc.WSClientConfig{
		Endpoint: testEndpoint(server), DeviceToken: credential,
		PinnedDesktopPub: key.PublicKey().Bytes(),
	})
	client.SetBinaryHandler(func(payload []byte) {
		binary <- append([]byte(nil), payload...)
	})
	if err := client.Connect(t.Context()); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	events, err := client.Subscribe(ctx, "terminal.multiplex", nil)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case event, ok := <-events:
		if !ok || string(event) != `{"event":"ready"}` {
			t.Fatalf("event = %s, open = %v", event, ok)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case payload := <-binary:
		if string(payload) != string([]byte{0, 1, 2, 255}) {
			t.Fatalf("binary = %v", payload)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := client.SendBinary([]byte("input")); err != nil {
		t.Fatal(err)
	}
	select {
	case payload := <-binary:
		if string(payload) != "echo:input" {
			t.Fatalf("binary echo = %q", payload)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-connectionClosed:
	case <-ctx.Done():
		t.Fatal("connection context was not canceled")
	}
}

func TestNewRejectsDifferentCredential(t *testing.T) {
	key := newTestKey(t)
	credential := newTestCredential(t)
	server := httptest.NewServer(New(key, func(candidate string) bool {
		return candidate == credential
	}, func(context.Context, []byte) ([]byte, error) {
		t.Fatal("dispatch called for rejected credential")
		return nil, nil
	}))
	defer server.Close()

	client := orcarpc.NewWSClient(orcarpc.WSClientConfig{
		Endpoint: testEndpoint(server), DeviceToken: newTestCredential(t),
		PinnedDesktopPub: key.PublicKey().Bytes(),
	})
	if err := client.Connect(t.Context()); err == nil {
		client.Close()
		t.Fatal("Connect accepted a different credential")
	}
}
