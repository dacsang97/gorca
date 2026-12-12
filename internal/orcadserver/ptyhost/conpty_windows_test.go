//go:build windows

package ptyhost

import (
	"bytes"
	"testing"
)

func TestStartupDA1FilterAnswersOnceAndStripsQuery(t *testing.T) {
	var f startupDA1Filter

	// Split across chunks: ESC + [c
	out1, reply1 := f.filter([]byte("pre\x1b"))
	if string(out1) != "pre" || len(reply1) != 0 {
		t.Fatalf("chunk 1: out=%q reply=%q", out1, reply1)
	}
	out2, reply2 := f.filter([]byte("[cpost"))
	if string(out2) != "post" || !bytes.Equal(reply2, startupDA1Reply) {
		t.Fatalf("chunk 2: out=%q reply=%q", out2, reply2)
	}

	// Subsequent DA1 query must pass through untouched for downstream viewers.
	out3, reply3 := f.filter([]byte("child\x1b[cafter"))
	if string(out3) != "child\x1b[cafter" || len(reply3) != 0 {
		t.Fatalf("chunk 3: out=%q reply=%q", out3, reply3)
	}
}

func TestStartupDA1FilterHandlesZeroParamQuery(t *testing.T) {
	var f startupDA1Filter
	out, reply := f.filter([]byte("\x1b[1t\x1b[0c\x1b[?1004h"))
	if string(out) != "\x1b[1t\x1b[?1004h" || !bytes.Equal(reply, startupDA1Reply) {
		t.Fatalf("out=%q reply=%q", out, reply)
	}
}
