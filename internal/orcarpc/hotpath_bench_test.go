package orcarpc

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"slices"
	"testing"
)

func TestLoopbackCapabilitiesOmitCompression(t *testing.T) {
	if !slices.Contains(WebRuntimeClientCapabilities, "transport.compressed-frames.v1") {
		t.Fatal("WebRuntimeClientCapabilities must retain transport.compressed-frames.v1")
	}
	if slices.Contains(LoopbackRuntimeClientCapabilities, "transport.compressed-frames.v1") {
		t.Fatal("LoopbackRuntimeClientCapabilities must omit transport.compressed-frames.v1")
	}
	if len(LoopbackRuntimeClientCapabilities) != len(WebRuntimeClientCapabilities)-1 {
		t.Fatalf("unexpected loopback capability count: got %d want %d", len(LoopbackRuntimeClientCapabilities), len(WebRuntimeClientCapabilities)-1)
	}
}

func TestIsLoopbackEndpoint(t *testing.T) {
	cases := []struct {
		raw  string
		want bool
	}{
		{"ws://127.0.0.1:49152/ws", true},
		{"ws://localhost:49152/ws", true},
		{"ws://[::1]:49152/ws", true},
		{"wss://100.64.0.1:49152/ws", false},
		{"wss://remote.example.com/ws", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := isLoopbackEndpoint(tc.raw); got != tc.want {
			t.Errorf("isLoopbackEndpoint(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}
}

func BenchmarkLoopbackSealOpen(b *testing.B) {
	var key, sessionID [32]byte
	for i := range key {
		key[i] = byte(i + 1)
		sessionID[i] = byte(32 - i)
	}
	block, err := aes.NewCipher(key[:])
	if err != nil {
		b.Fatal(err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		b.Fatal(err)
	}
	payload := bytes.Repeat([]byte("\x1b[32magent output line 0123456789\x1b[0m\r\n"), 200) // ~8 KiB

	var (
		sealDst     []byte
		sealScratch []byte
		openScratch []byte
	)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for j := 0; j < 100; j++ {
			ctr := uint64(i*100 + j)
			sealDst, sealScratch = SealAES256GCMFrameInto(sealDst, sealScratch, aead, sessionID[:], DirDesktopToMobile, PayloadKindBinary, ctr, payload)
			pt, nextScratch, err := OpenAES256GCMFrameWithScratch(openScratch, aead, sessionID[:], DirDesktopToMobile, PayloadKindBinary, ctr, sealDst)
			if err != nil {
				b.Fatal(err)
			}
			openScratch = nextScratch
			if len(pt) != len(payload) {
				b.Fatalf("len(pt) = %d, want %d", len(pt), len(payload))
			}
		}
	}
}

func BenchmarkCompressedFramePool(b *testing.B) {
	payload := bytes.Repeat([]byte("\x1b[32magent output line 0123456789\x1b[0m\r\n"), 200) // ~8 KiB
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		deflated, ok := MaybeDeflateCompressedFrame(CompressedKindBinary, payload)
		if !ok {
			b.Fatal("expected payload to compress")
		}
		kind, inflated, isComp, err := InflateCompressedFrame(deflated)
		if err != nil || !isComp || kind != CompressedKindBinary || len(inflated) != len(payload) {
			b.Fatalf("inflate mismatch: kind=%d isComp=%v len=%d err=%v", kind, isComp, len(inflated), err)
		}
	}
}
