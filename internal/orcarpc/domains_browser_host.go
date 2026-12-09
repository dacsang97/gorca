package orcarpc

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
)

const (
	BrowserScreencastMagicByte   byte = 0x62 // 'b'
	BrowserScreencastVersion     byte = 1
	BrowserScreencastHeaderBytes      = 16
	BrowserScreencastOpcodeFrame byte = 1
	BrowserScreencastFormatJPEG  byte = 1
	BrowserScreencastFormatPNG   byte = 2
)

// BrowserScreencastFrameMeta matches Mobile's `BrowserScreencastFrameMetadata` (`browser-screencast-protocol.ts`).
type BrowserScreencastFrameMeta struct {
	OffsetTop       float64 `json:"offsetTop"`
	PageScaleFactor float64 `json:"pageScaleFactor"`
	DeviceWidth     int     `json:"deviceWidth"`
	DeviceHeight    int     `json:"deviceHeight"`
	ImageWidth      int     `json:"imageWidth"`
	ImageHeight     int     `json:"imageHeight"`
	ScrollOffsetX   float64 `json:"scrollOffsetX"`
	ScrollOffsetY   float64 `json:"scrollOffsetY"`
	Timestamp       float64 `json:"timestamp"`
	ZoomFactor      float64 `json:"zoomFactor,omitempty"`
}

// BrowserScreencastFrame represents one decoded `0x62` binary screencast frame.
type BrowserScreencastFrame struct {
	Seq      uint32
	Format   string // "jpeg" | "png"
	Metadata BrowserScreencastFrameMeta
	Image    []byte
}

func EncodeBrowserScreencastFrame(seq uint32, format string, meta BrowserScreencastFrameMeta, imageBytes []byte) ([]byte, error) {
	var fmtByte byte
	switch format {
	case "jpeg", "jpg", "":
		fmtByte = BrowserScreencastFormatJPEG
	case "png":
		fmtByte = BrowserScreencastFormatPNG
	default:
		return nil, fmt.Errorf("orcarpc: unsupported screencast format %q", format)
	}
	metaRaw, err := json.Marshal(meta)
	if err != nil {
		return nil, err
	}
	out := make([]byte, BrowserScreencastHeaderBytes+len(metaRaw)+len(imageBytes))
	out[0] = BrowserScreencastMagicByte
	out[1] = BrowserScreencastVersion
	out[2] = BrowserScreencastOpcodeFrame
	out[3] = fmtByte
	binary.LittleEndian.PutUint32(out[4:8], seq)
	binary.LittleEndian.PutUint32(out[8:12], uint32(len(metaRaw)))
	binary.LittleEndian.PutUint32(out[12:16], 0)
	copy(out[BrowserScreencastHeaderBytes:], metaRaw)
	copy(out[BrowserScreencastHeaderBytes+len(metaRaw):], imageBytes)
	return out, nil
}

func DecodeBrowserScreencastFrame(raw []byte) (BrowserScreencastFrame, error) {
	if len(raw) < BrowserScreencastHeaderBytes {
		return BrowserScreencastFrame{}, errors.New("orcarpc: screencast frame shorter than 16-byte header")
	}
	if raw[0] != BrowserScreencastMagicByte || raw[1] != BrowserScreencastVersion {
		return BrowserScreencastFrame{}, errors.New("orcarpc: invalid screencast magic/version")
	}
	if raw[2] != BrowserScreencastOpcodeFrame {
		return BrowserScreencastFrame{}, fmt.Errorf("orcarpc: unexpected screencast opcode %d", raw[2])
	}
	var format string
	switch raw[3] {
	case BrowserScreencastFormatJPEG:
		format = "jpeg"
	case BrowserScreencastFormatPNG:
		format = "png"
	default:
		return BrowserScreencastFrame{}, fmt.Errorf("orcarpc: invalid screencast format byte %d", raw[3])
	}
	seq := binary.LittleEndian.Uint32(raw[4:8])
	metaLen := int(binary.LittleEndian.Uint32(raw[8:12]))
	if binary.LittleEndian.Uint32(raw[12:16]) != 0 {
		return BrowserScreencastFrame{}, errors.New("orcarpc: non-zero reserved header field")
	}
	imgStart := BrowserScreencastHeaderBytes + metaLen
	if metaLen < 0 || imgStart > len(raw) {
		return BrowserScreencastFrame{}, errors.New("orcarpc: screencast metadata length exceeds frame")
	}
	var meta BrowserScreencastFrameMeta
	if err := json.Unmarshal(raw[BrowserScreencastHeaderBytes:imgStart], &meta); err != nil {
		return BrowserScreencastFrame{}, err
	}
	imgCopy := make([]byte, len(raw)-imgStart)
	copy(imgCopy, raw[imgStart:])
	return BrowserScreencastFrame{
		Seq:      seq,
		Format:   format,
		Metadata: meta,
		Image:    imgCopy,
	}, nil
}

// BrowserHostPageState describes one live embedded browser page managed by `cmd/gorca`.
type BrowserHostPageState struct {
	PageID         string  `json:"pageId"`
	WorkspaceID    string  `json:"workspaceId,omitempty"`
	WorktreeID     string  `json:"worktreeId,omitempty"`
	TabID          string  `json:"tabId,omitempty"`
	URL            string  `json:"url"`
	Title          string  `json:"title,omitempty"`
	Loading        bool    `json:"loading"`
	CanGoBack      bool    `json:"canGoBack"`
	CanGoForward   bool    `json:"canGoForward"`
	ViewportWidth  int     `json:"viewportWidth,omitempty"`
	ViewportHeight int     `json:"viewportHeight,omitempty"`
	ZoomFactor     float64 `json:"zoomFactor,omitempty"`
}

// BrowserHostCommand is dispatched over `localrpc` from `orcad` to the attached `cmd/gorca` browser host.
type BrowserHostCommand struct {
	CommandID          string   `json:"commandId"`
	Kind               string   `json:"kind"` // ensurePage | closePage | setCapture | goto | back | forward | reload | stop | mouseClick | mouseMove | mouseDown | mouseUp | mouseWheel | keyboardInsertText | keypress | viewport
	PageID             string   `json:"pageId"`
	WorkspaceID        string   `json:"workspaceId,omitempty"`
	WorktreeID         string   `json:"worktreeId,omitempty"`
	TabID              string   `json:"tabId,omitempty"`
	URL                string   `json:"url,omitempty"`
	IgnoreCache        bool     `json:"ignoreCache,omitempty"`
	CaptureActive      bool     `json:"captureActive,omitempty"`
	Format             string   `json:"format,omitempty"`
	Quality            int      `json:"quality,omitempty"`
	MaxWidth           int      `json:"maxWidth,omitempty"`
	MaxHeight          int      `json:"maxHeight,omitempty"`
	ViewportWidth      int      `json:"viewportWidth,omitempty"`
	ViewportHeight     int      `json:"viewportHeight,omitempty"`
	DeviceScaleFactor  float64  `json:"deviceScaleFactor,omitempty"`
	MinFrameIntervalMS int      `json:"minFrameIntervalMs,omitempty"`
	X                  float64  `json:"x,omitempty"`
	Y                  float64  `json:"y,omitempty"`
	DeltaX             float64  `json:"deltaX,omitempty"`
	DeltaY             float64  `json:"deltaY,omitempty"`
	Radius             float64  `json:"radius,omitempty"`
	Button             string   `json:"button,omitempty"`
	Text               string   `json:"text,omitempty"`
	Key                string   `json:"key,omitempty"`
	Modifiers          []string `json:"modifiers,omitempty"`
}

type BrowserHostCommandReply struct {
	HostSessionID string                `json:"hostSessionId"`
	CommandID     string                `json:"commandId"`
	OK            bool                  `json:"ok"`
	ErrorCode     string                `json:"errorCode,omitempty"`
	ErrorMessage  string                `json:"errorMessage,omitempty"`
	Page          *BrowserHostPageState `json:"page,omitempty"`
	Positioned    bool                  `json:"positioned,omitempty"`
}

type BrowserHostFramePush struct {
	HostSessionID string                     `json:"hostSessionId"`
	PageID        string                     `json:"pageId"`
	Format        string                     `json:"format"`
	Metadata      BrowserScreencastFrameMeta `json:"metadata"`
	ImageBase64   string                     `json:"imageBase64"`
	Page          *BrowserHostPageState      `json:"page,omitempty"`
}
