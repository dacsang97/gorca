package orcadserver

import (
	"encoding/binary"
	"io"
	"os"
	"unicode/utf16"
)

// fileEncoding is the encoding of a workspace text file as far as the server
// recognizes it. UTF-16 is only recognized when a BOM is present.
type fileEncoding uint8

const (
	fileEncodingUTF8 fileEncoding = iota
	fileEncodingUTF16LE
	fileEncodingUTF16BE
)

func (e fileEncoding) wireName() string {
	switch e {
	case fileEncodingUTF16LE:
		return "utf-16le"
	case fileEncodingUTF16BE:
		return "utf-16be"
	default:
		return ""
	}
}

// detectUTF16BOM reports the UTF-16 encoding signaled by a BOM at the start of
// raw. UTF-32 BOMs are excluded so those files keep falling back to binary
// detection.
func detectUTF16BOM(raw []byte) (fileEncoding, bool) {
	if len(raw) >= 4 {
		if (raw[0] == 0xFF && raw[1] == 0xFE && raw[2] == 0x00 && raw[3] == 0x00) ||
			(raw[0] == 0x00 && raw[1] == 0x00 && raw[2] == 0xFE && raw[3] == 0xFF) {
			return fileEncodingUTF8, false
		}
	}
	if len(raw) >= 2 {
		switch {
		case raw[0] == 0xFF && raw[1] == 0xFE:
			return fileEncodingUTF16LE, true
		case raw[0] == 0xFE && raw[1] == 0xFF:
			return fileEncodingUTF16BE, true
		}
	}
	return fileEncodingUTF8, false
}

func utf16UnitAt(data []byte, i int, enc fileEncoding) uint16 {
	if enc == fileEncodingUTF16LE {
		return binary.LittleEndian.Uint16(data[i*2:])
	}
	return binary.BigEndian.Uint16(data[i*2:])
}

func isUTF16HighSurrogate(u uint16) bool { return u >= 0xD800 && u <= 0xDBFF }
func isUTF16LowSurrogate(u uint16) bool  { return u >= 0xDC00 && u <= 0xDFFF }

// decodeUTF16Text decodes raw code units (BOM already stripped). It reports
// ok=false for an odd byte count or any unpaired surrogate so malformed files
// are never silently rewritten with replacement characters.
func decodeUTF16Text(data []byte, enc fileEncoding) (string, bool) {
	if len(data)%2 != 0 {
		return "", false
	}
	units := make([]uint16, len(data)/2)
	for i := range units {
		units[i] = utf16UnitAt(data, i, enc)
	}
	for i := 0; i < len(units); i++ {
		u := units[i]
		switch {
		case isUTF16HighSurrogate(u):
			if i+1 >= len(units) || !isUTF16LowSurrogate(units[i+1]) {
				return "", false
			}
			i++
		case isUTF16LowSurrogate(u):
			return "", false
		}
	}
	return string(utf16.Decode(units)), true
}

// encodeUTF16 returns text encoded in enc with a leading BOM.
func encodeUTF16(text string, enc fileEncoding) []byte {
	units := utf16.Encode([]rune(text))
	out := make([]byte, 2+len(units)*2)
	if enc == fileEncodingUTF16LE {
		out[0], out[1] = 0xFF, 0xFE
		for i, u := range units {
			binary.LittleEndian.PutUint16(out[2+i*2:], u)
		}
	} else {
		out[0], out[1] = 0xFE, 0xFF
		for i, u := range units {
			binary.BigEndian.PutUint16(out[2+i*2:], u)
		}
	}
	return out
}

// existingFileUTF16Encoding reports whether rel exists with a UTF-16 BOM so a
// write can preserve the encoding even when the client sends plain text.
func existingFileUTF16Encoding(root *os.Root, nativeRel string) (fileEncoding, bool) {
	f, err := root.Open(nativeRel)
	if err != nil {
		return fileEncodingUTF8, false
	}
	defer f.Close()
	var head [4]byte
	n, _ := io.ReadFull(f, head[:])
	return detectUTF16BOM(head[:n])
}
