package orcad

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func elfHeader(class, data byte, kind, machine uint16) []byte {
	hdr := make([]byte, 64)
	copy(hdr, "\x7fELF")
	hdr[4], hdr[5] = class, data
	binary.LittleEndian.PutUint16(hdr[16:], kind)
	binary.LittleEndian.PutUint16(hdr[18:], machine)
	return hdr
}

func TestVerifyELFHeader(t *testing.T) {
	const x64, arm = 0x3e, 0xb7
	cases := []struct {
		name    string
		hdr     []byte
		goarch  string
		wantErr bool
	}{
		{"static executable", elfHeader(2, 1, 2, x64), "amd64", false},
		{"position-independent executable", elfHeader(2, 1, 3, x64), "amd64", false},
		{"arm64", elfHeader(2, 1, 2, arm), "arm64", false},
		{"wrong machine", elfHeader(2, 1, 2, arm), "amd64", true},
		{"relocatable object", elfHeader(2, 1, 1, x64), "amd64", true},
		{"core file", elfHeader(2, 1, 4, x64), "amd64", true},
		{"32-bit", elfHeader(1, 1, 2, x64), "amd64", true},
		{"big-endian", elfHeader(2, 2, 2, x64), "amd64", true},
		{"a Mach-O image", append([]byte{0xcf, 0xfa, 0xed, 0xfe}, make([]byte, 60)...), "amd64", true},
		{"a PE image", append([]byte("MZ"), make([]byte, 62)...), "amd64", true},
		{"too short", []byte("\x7fELF\x02\x01"), "amd64", true},
		{"unknown architecture", elfHeader(2, 1, 2, x64), "riscv64", true},
	}
	for _, c := range cases {
		path := filepath.Join(t.TempDir(), "gorcad")
		if err := os.WriteFile(path, c.hdr, 0o755); err != nil {
			t.Fatal(err)
		}
		err := verifyNativeBinaryHeader(path, "linux", c.goarch, true)
		if (err != nil) != c.wantErr {
			t.Errorf("%s: verifyNativeBinaryHeader = %v, want error %v", c.name, err, c.wantErr)
		}
	}
}
