package orcarpc

import (
	"bytes"
	"compress/gzip"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"sync"

	"golang.org/x/crypto/hkdf"
	"golang.org/x/crypto/nacl/box"
	"golang.org/x/crypto/nacl/secretbox"
)

const (
	E2EEV2Protocol         = "orca-mobile-e2ee"
	E2EEV2TranscriptDomain = "orca-mobile-e2ee/v2/transcript"
	E2EEV2CipherAES256GCM  = "aes-256-gcm"
	E2EEV2CipherXSalsa20   = "xsalsa20-poly1305"

	e2eeV2SaltLabel = "orca-mobile-e2ee/v2/salt\x00"
	e2eeV2InfoLabel = "orca-mobile-e2ee/v2/session\x00"

	aesGCMIVLength  = 12
	aesGCMTagLength = 16
	secretboxNonce  = 24
	frameVersionV2  = 2
)

var errE2EEHostKeyMismatch = errors.New("remote runtime identity does not match the pinned host key; if the server was reinitialized or replaced, verify its identity and re-pair using a new code from that server")

type E2EEPayloadKind uint8

const (
	PayloadKindText   E2EEPayloadKind = 0
	PayloadKindBinary E2EEPayloadKind = 1
)

type E2EEDirection uint8

const (
	DirMobileToDesktop E2EEDirection = 0
	DirDesktopToMobile E2EEDirection = 1
)

type E2EEV2Context struct {
	Protocol    string `json:"protocol"`
	Initiator   string `json:"initiator"`
	Responder   string `json:"responder"`
	Transport   string `json:"transport"`
	RelayHostID string `json:"relayHostId,omitempty"`
}

type E2EEV2HelloCapabilities struct {
	Framing      []int    `json:"framing"`
	PayloadKinds []string `json:"payloadKinds"`
	Ciphers      []string `json:"ciphers,omitempty"`
}

type E2EEV2Hello struct {
	Type               string                  `json:"type"`
	V                  int                     `json:"v"`
	ClientPublicKeyB64 string                  `json:"clientPublicKeyB64"`
	ClientNonceB64     string                  `json:"clientNonceB64"`
	Capabilities       E2EEV2HelloCapabilities `json:"capabilities"`
	Context            E2EEV2Context           `json:"context"`
}

type E2EEV2Selection struct {
	Framing      int      `json:"framing"`
	PayloadKinds []string `json:"payloadKinds"`
	Cipher       string   `json:"cipher,omitempty"`
}

type E2EEV2Ready struct {
	Type                string          `json:"type"`
	V                   int             `json:"v"`
	DesktopPublicKeyB64 string          `json:"desktopPublicKeyB64"`
	ClientNonceB64      string          `json:"clientNonceB64"`
	DesktopNonceB64     string          `json:"desktopNonceB64"`
	Selection           E2EEV2Selection `json:"selection"`
	Context             E2EEV2Context   `json:"context"`
}

type E2EEV2Auth struct {
	Type               string   `json:"type"`
	V                  int      `json:"v"`
	TranscriptHashB64  string   `json:"transcriptHashB64"`
	DeviceToken        string   `json:"deviceToken"`
	ClientCapabilities []string `json:"clientCapabilities,omitempty"`
}

type E2EEV2KeySchedule struct {
	MobileToDesktopKey [32]byte
	DesktopToMobileKey [32]byte
	SessionID          [32]byte
	TranscriptHash     [32]byte
}

// PairingOffer matches ref/orca PairingOfferSchema (`orca://pair?code=<base64url>`).
type PairingOffer struct {
	V              int    `json:"v"`
	Endpoint       string `json:"endpoint"`
	DeviceToken    string `json:"deviceToken"`
	PublicKeyB64   string `json:"publicKeyB64"`
	PairedDeviceID string `json:"pairedDeviceId,omitempty"`
	Scope          string `json:"scope,omitempty"`
}

// DecodePairingOffer extracts and parses a PairingOffer from `orca://pair?code=...`.
func DecodePairingOffer(pairingURL string) (*PairingOffer, error) {
	u, err := url.Parse(strings.TrimSpace(pairingURL))
	if err != nil {
		return nil, fmt.Errorf("e2ee: invalid pairing url: %w", err)
	}
	if u.Scheme != "orca" || u.Host != "pair" {
		return nil, errors.New("e2ee: pairing url must start with orca://pair")
	}
	code := u.Query().Get("code")
	if code == "" {
		code = strings.TrimPrefix(u.Fragment, "#")
	}
	if code == "" {
		return nil, errors.New("e2ee: pairing url missing code parameter")
	}
	raw, err := base64.RawURLEncoding.DecodeString(code)
	if err != nil {
		raw, err = base64.URLEncoding.DecodeString(code)
		if err != nil {
			return nil, fmt.Errorf("e2ee: decode pairing code: %w", err)
		}
	}
	var offer PairingOffer
	if err := json.Unmarshal(raw, &offer); err != nil {
		return nil, fmt.Errorf("e2ee: parse pairing offer json: %w", err)
	}
	if offer.DeviceToken == "" || offer.PublicKeyB64 == "" {
		return nil, errors.New("e2ee: pairing offer missing deviceToken or publicKeyB64")
	}
	return &offer, nil
}

// ClientE2EEV2Session manages one E2EE v2 (aes-256-gcm or xsalsa20-poly1305) WebSocket connection.
// All SealText/SealBinary calls MUST execute on a single dedicated writer goroutine;
// all OpenText/OpenBinary calls MUST execute on a single dedicated reader goroutine.
type ClientE2EEV2Session struct {
	clientPub   [32]byte
	clientPriv  [32]byte
	clientNonce [32]byte
	hello       E2EEV2Hello

	schedule        E2EEV2KeySchedule
	cipherName      string
	outboundAEAD    cipher.AEAD
	inboundAEAD     cipher.AEAD
	outboundCounter uint64
	inboundCounter  uint64
	ready           bool
}

func NewClientE2EEV2Session(transport, relayHostID string) (*ClientE2EEV2Session, E2EEV2Hello, error) {
	return newClientE2EEV2Session(transport, relayHostID, true)
}

// NewLegacyClientE2EEV2Session creates an E2EE v2 hello without `capabilities.ciphers`
// for compatibility with older Orca Desktop runtimes prior to AES-256-GCM negotiation.
func NewLegacyClientE2EEV2Session(transport, relayHostID string) (*ClientE2EEV2Session, E2EEV2Hello, error) {
	return newClientE2EEV2Session(transport, relayHostID, false)
}

func newClientE2EEV2Session(transport, relayHostID string, offerAESGCM bool) (*ClientE2EEV2Session, E2EEV2Hello, error) {
	pub, priv, err := box.GenerateKey(rand.Reader)
	if err != nil {
		return nil, E2EEV2Hello{}, fmt.Errorf("e2ee: generate x25519 keypair: %w", err)
	}
	var nonce [32]byte
	if _, err := io.ReadFull(rand.Reader, nonce[:]); err != nil {
		return nil, E2EEV2Hello{}, fmt.Errorf("e2ee: generate client nonce: %w", err)
	}
	return newClientE2EEV2SessionWithKeys(*pub, *priv, nonce, transport, relayHostID, offerAESGCM)
}

func NewClientE2EEV2SessionWithKeys(
	clientPub, clientPriv, clientNonce [32]byte,
	transport, relayHostID string,
) (*ClientE2EEV2Session, E2EEV2Hello, error) {
	return newClientE2EEV2SessionWithKeys(clientPub, clientPriv, clientNonce, transport, relayHostID, true)
}

func newClientE2EEV2SessionWithKeys(
	clientPub, clientPriv, clientNonce [32]byte,
	transport, relayHostID string,
	offerAESGCM bool,
) (*ClientE2EEV2Session, E2EEV2Hello, error) {
	if transport == "" {
		transport = "direct"
	}
	ctx := E2EEV2Context{
		Protocol:  E2EEV2Protocol,
		Initiator: "mobile",
		Responder: "desktop",
		Transport: transport,
	}
	if transport == "relay" {
		ctx.RelayHostID = relayHostID
	}
	caps := E2EEV2HelloCapabilities{
		Framing:      []int{2},
		PayloadKinds: []string{"text", "binary"},
	}
	if offerAESGCM {
		caps.Ciphers = []string{E2EEV2CipherAES256GCM}
	}
	hello := E2EEV2Hello{
		Type:               "e2ee_hello",
		V:                  2,
		ClientPublicKeyB64: base64.StdEncoding.EncodeToString(clientPub[:]),
		ClientNonceB64:     base64.StdEncoding.EncodeToString(clientNonce[:]),
		Capabilities:       caps,
		Context:            ctx,
	}
	return &ClientE2EEV2Session{
		clientPub:   clientPub,
		clientPriv:  clientPriv,
		clientNonce: clientNonce,
		hello:       hello,
	}, hello, nil
}

func (s *ClientE2EEV2Session) CompleteHandshake(ready E2EEV2Ready, expectedDesktopPub []byte) error {
	if ready.Type != "e2ee_ready" || ready.V != 2 {
		return errors.New("e2ee: unexpected ready type or version")
	}
	if ready.ClientNonceB64 != s.hello.ClientNonceB64 {
		return errors.New("e2ee: client nonce mismatch")
	}
	if ready.Selection.Framing != 2 {
		return fmt.Errorf("e2ee: unsupported selection framing=%d", ready.Selection.Framing)
	}
	selectedCipher := ready.Selection.Cipher
	if selectedCipher == "" {
		selectedCipher = E2EEV2CipherXSalsa20
	}
	if selectedCipher != E2EEV2CipherAES256GCM && selectedCipher != E2EEV2CipherXSalsa20 {
		return fmt.Errorf("e2ee: unsupported selection cipher=%q", ready.Selection.Cipher)
	}
	if len(ready.Selection.PayloadKinds) != 2 || ready.Selection.PayloadKinds[0] != "text" || ready.Selection.PayloadKinds[1] != "binary" {
		return errors.New("e2ee: invalid selection payloadKinds")
	}
	if ready.Context != s.hello.Context {
		return errors.New("e2ee: context mismatch")
	}
	desktopPubBytes, err := decodeExactBase64(ready.DesktopPublicKeyB64, 32)
	if err != nil {
		return fmt.Errorf("e2ee: invalid desktopPublicKeyB64: %w", err)
	}
	if len(expectedDesktopPub) == 32 && subtle.ConstantTimeCompare(desktopPubBytes, expectedDesktopPub) != 1 {
		return errE2EEHostKeyMismatch
	}
	desktopNonceBytes, err := decodeExactBase64(ready.DesktopNonceB64, 32)
	if err != nil {
		return fmt.Errorf("e2ee: invalid desktopNonceB64: %w", err)
	}

	peerPub, err := ecdh.X25519().NewPublicKey(desktopPubBytes)
	if err != nil {
		return fmt.Errorf("e2ee: invalid desktop X25519 public key: %w", err)
	}
	selfPriv, err := ecdh.X25519().NewPrivateKey(s.clientPriv[:])
	if err != nil {
		return fmt.Errorf("e2ee: invalid client X25519 private key: %w", err)
	}
	if _, err := selfPriv.ECDH(peerPub); err != nil {
		return fmt.Errorf("e2ee: rejected low-order desktop public key: %w", err)
	}

	var desktopPub, desktopNonce [32]byte
	copy(desktopPub[:], desktopPubBytes)
	copy(desktopNonce[:], desktopNonceBytes)

	var sharedSecret [32]byte
	box.Precompute(&sharedSecret, &desktopPub, &s.clientPriv)

	transcript := EncodeE2EEV2Transcript(s.hello, ready, s.clientPub[:], desktopPub[:], s.clientNonce[:], desktopNonce[:])
	schedule, err := DeriveE2EEV2KeySchedule(sharedSecret[:], transcript, s.clientNonce[:], desktopNonce[:])
	if err != nil {
		return err
	}

	if selectedCipher == E2EEV2CipherAES256GCM {
		outBlock, err := aes.NewCipher(schedule.MobileToDesktopKey[:])
		if err != nil {
			return err
		}
		outAEAD, err := cipher.NewGCM(outBlock)
		if err != nil {
			return err
		}
		inBlock, err := aes.NewCipher(schedule.DesktopToMobileKey[:])
		if err != nil {
			return err
		}
		inAEAD, err := cipher.NewGCM(inBlock)
		if err != nil {
			return err
		}
		s.outboundAEAD = outAEAD
		s.inboundAEAD = inAEAD
	}

	s.schedule = schedule
	s.cipherName = selectedCipher
	s.outboundCounter = 0
	s.inboundCounter = 0
	s.ready = true
	return nil
}

func (s *ClientE2EEV2Session) TranscriptHashB64() string {
	return base64.StdEncoding.EncodeToString(s.schedule.TranscriptHash[:])
}

func (s *ClientE2EEV2Session) SealText(plaintext string) (string, error) {
	frame, err := s.seal([]byte(plaintext), PayloadKindText)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(frame), nil
}

func (s *ClientE2EEV2Session) SealBinary(plaintext []byte) ([]byte, error) {
	return s.seal(plaintext, PayloadKindBinary)
}

func (s *ClientE2EEV2Session) SealBinaryInto(dst, scratch, plaintext []byte) ([]byte, []byte, error) {
	if !s.ready {
		return dst, scratch, errors.New("e2ee: session not ready")
	}
	if s.cipherName == E2EEV2CipherXSalsa20 {
		frame := SealXSalsa20Frame(&s.schedule.MobileToDesktopKey, s.schedule.SessionID[:], DirMobileToDesktop, PayloadKindBinary, s.outboundCounter, plaintext)
		s.outboundCounter++
		return frame, scratch, nil
	}
	frame, nextScratch := SealAES256GCMFrameInto(dst, scratch, s.outboundAEAD, s.schedule.SessionID[:], DirMobileToDesktop, PayloadKindBinary, s.outboundCounter, plaintext)
	s.outboundCounter++
	return frame, nextScratch, nil
}

func (s *ClientE2EEV2Session) OpenText(frameB64 string) (string, error) {
	frame, err := base64.StdEncoding.DecodeString(frameB64)
	if err != nil {
		return "", fmt.Errorf("e2ee: base64 decode text frame: %w", err)
	}
	pt, err := s.open(frame, PayloadKindText)
	if err != nil {
		return "", err
	}
	return string(pt), nil
}

func (s *ClientE2EEV2Session) OpenBinary(frame []byte) ([]byte, error) {
	return s.open(frame, PayloadKindBinary)
}

func (s *ClientE2EEV2Session) OpenBinaryWithScratch(scratch, frame []byte) ([]byte, []byte, error) {
	if !s.ready {
		return nil, scratch, errors.New("e2ee: session not ready")
	}
	if s.cipherName == E2EEV2CipherXSalsa20 {
		pt, err := OpenXSalsa20Frame(&s.schedule.DesktopToMobileKey, s.schedule.SessionID[:], DirDesktopToMobile, PayloadKindBinary, s.inboundCounter, frame)
		if err != nil {
			return nil, scratch, err
		}
		s.inboundCounter++
		return pt, scratch, nil
	}
	pt, nextScratch, err := OpenAES256GCMFrameWithScratch(scratch, s.inboundAEAD, s.schedule.SessionID[:], DirDesktopToMobile, PayloadKindBinary, s.inboundCounter, frame)
	if err != nil {
		return nil, nextScratch, err
	}
	s.inboundCounter++
	return pt, nextScratch, nil
}

func (s *ClientE2EEV2Session) seal(plaintext []byte, kind E2EEPayloadKind) ([]byte, error) {
	if !s.ready {
		return nil, errors.New("e2ee: session not ready")
	}
	var frame []byte
	if s.cipherName == E2EEV2CipherXSalsa20 {
		frame = SealXSalsa20Frame(&s.schedule.MobileToDesktopKey, s.schedule.SessionID[:], DirMobileToDesktop, kind, s.outboundCounter, plaintext)
	} else {
		frame = SealAES256GCMFrame(s.outboundAEAD, s.schedule.SessionID[:], DirMobileToDesktop, kind, s.outboundCounter, plaintext)
	}
	s.outboundCounter++
	return frame, nil
}

func (s *ClientE2EEV2Session) open(frame []byte, kind E2EEPayloadKind) ([]byte, error) {
	if !s.ready {
		return nil, errors.New("e2ee: session not ready")
	}
	var (
		pt  []byte
		err error
	)
	if s.cipherName == E2EEV2CipherXSalsa20 {
		pt, err = OpenXSalsa20Frame(&s.schedule.DesktopToMobileKey, s.schedule.SessionID[:], DirDesktopToMobile, kind, s.inboundCounter, frame)
	} else {
		pt, err = OpenAES256GCMFrame(s.inboundAEAD, s.schedule.SessionID[:], DirDesktopToMobile, kind, s.inboundCounter, frame)
	}
	if err != nil {
		return nil, err
	}
	s.inboundCounter++
	return pt, nil
}

func encodeXSalsa20Nonce(sessionID []byte, dir E2EEDirection, kind E2EEPayloadKind, counter uint64) [secretboxNonce]byte {
	var nonce [secretboxNonce]byte
	copy(nonce[0:12], sessionID[0:12])
	nonce[12] = frameVersionV2
	nonce[13] = byte(dir)
	nonce[14] = byte(kind)
	nonce[15] = 0
	binary.BigEndian.PutUint64(nonce[16:24], counter)
	return nonce
}

func SealXSalsa20Frame(
	key *[32]byte,
	sessionID []byte,
	dir E2EEDirection,
	kind E2EEPayloadKind,
	counter uint64,
	plaintext []byte,
) []byte {
	nonce := encodeXSalsa20Nonce(sessionID, dir, kind, counter)
	hdr := encodeE2EEHeader(sessionID, dir, kind, counter)
	buf := make([]byte, len(hdr)+len(plaintext))
	copy(buf[:len(hdr)], hdr[:])
	copy(buf[len(hdr):], plaintext)
	out := make([]byte, secretboxNonce, secretboxNonce+secretbox.Overhead+len(buf))
	copy(out[:secretboxNonce], nonce[:])
	return secretbox.Seal(out, buf, &nonce, key)
}

func OpenXSalsa20Frame(
	key *[32]byte,
	sessionID []byte,
	dir E2EEDirection,
	kind E2EEPayloadKind,
	expectedCounter uint64,
	frame []byte,
) ([]byte, error) {
	if len(frame) < secretboxNonce+secretbox.Overhead+42 {
		return nil, errors.New("e2ee: xsalsa20 frame too short")
	}
	nonce := encodeXSalsa20Nonce(sessionID, dir, kind, expectedCounter)
	if subtle.ConstantTimeCompare(frame[:secretboxNonce], nonce[:]) != 1 {
		return nil, errors.New("e2ee: xsalsa20 nonce mismatch")
	}
	pt, ok := secretbox.Open(nil, frame[secretboxNonce:], &nonce, key)
	if !ok {
		return nil, errors.New("e2ee: xsalsa20 open failed")
	}
	hdr := encodeE2EEHeader(sessionID, dir, kind, expectedCounter)
	if len(pt) < len(hdr) || subtle.ConstantTimeCompare(pt[:len(hdr)], hdr[:]) != 1 {
		return nil, errors.New("e2ee: xsalsa20 header mismatch")
	}
	return pt[len(hdr):], nil
}

func SealAES256GCMFrame(
	aead cipher.AEAD,
	sessionID []byte,
	dir E2EEDirection,
	kind E2EEPayloadKind,
	counter uint64,
	plaintext []byte,
) []byte {
	out, _ := SealAES256GCMFrameInto(nil, nil, aead, sessionID, dir, kind, counter, plaintext)
	return out
}

// SealAES256GCMFrameInto seals an AES-256-GCM frame reusing caller-owned dst and scratch buffers.
// The caller must finish transmitting out before reusing dst on the next iteration.
func SealAES256GCMFrameInto(
	dst []byte,
	scratch []byte,
	aead cipher.AEAD,
	sessionID []byte,
	dir E2EEDirection,
	kind E2EEPayloadKind,
	counter uint64,
	plaintext []byte,
) ([]byte, []byte) {
	iv := encodeAESGCMIV(sessionID, dir, kind, counter)
	aad := encodeE2EEHeader(sessionID, dir, kind, counter)
	ctAndTag := aead.Seal(scratch[:0], iv[:], plaintext, aad[:])
	ctLen := len(ctAndTag) - aesGCMTagLength
	needed := aesGCMIVLength + aesGCMTagLength + ctLen
	if cap(dst) < needed {
		dst = make([]byte, needed)
	} else {
		dst = dst[:needed]
	}
	copy(dst[0:aesGCMIVLength], iv[:])
	copy(dst[aesGCMIVLength:aesGCMIVLength+aesGCMTagLength], ctAndTag[ctLen:])
	copy(dst[aesGCMIVLength+aesGCMTagLength:], ctAndTag[:ctLen])
	return dst, ctAndTag
}

func OpenAES256GCMFrame(
	aead cipher.AEAD,
	sessionID []byte,
	dir E2EEDirection,
	kind E2EEPayloadKind,
	expectedCounter uint64,
	frame []byte,
) ([]byte, error) {
	pt, _, err := OpenAES256GCMFrameWithScratch(nil, aead, sessionID, dir, kind, expectedCounter, frame)
	return pt, err
}

// OpenAES256GCMFrameWithScratch opens an AES-256-GCM frame reusing scratch only for the
// temporary [ct][tag] permutation buffer. The returned plaintext is always an independent slice.
func OpenAES256GCMFrameWithScratch(
	scratch []byte,
	aead cipher.AEAD,
	sessionID []byte,
	dir E2EEDirection,
	kind E2EEPayloadKind,
	expectedCounter uint64,
	frame []byte,
) ([]byte, []byte, error) {
	if len(frame) < aesGCMIVLength+aesGCMTagLength {
		return nil, scratch, errors.New("e2ee: frame too short")
	}
	iv := encodeAESGCMIV(sessionID, dir, kind, expectedCounter)
	if subtle.ConstantTimeCompare(frame[:aesGCMIVLength], iv[:]) != 1 {
		return nil, scratch, errors.New("e2ee: iv mismatch")
	}
	aad := encodeE2EEHeader(sessionID, dir, kind, expectedCounter)
	tag := frame[aesGCMIVLength : aesGCMIVLength+aesGCMTagLength]
	ct := frame[aesGCMIVLength+aesGCMTagLength:]
	needed := len(ct) + aesGCMTagLength
	if cap(scratch) < needed {
		scratch = make([]byte, needed)
	} else {
		scratch = scratch[:needed]
	}
	copy(scratch, ct)
	copy(scratch[len(ct):], tag)
	pt, err := aead.Open(nil, iv[:], scratch, aad[:])
	if err != nil {
		return nil, scratch, fmt.Errorf("e2ee: aes-gcm open failed: %w", err)
	}
	return pt, scratch, nil
}

func encodeAESGCMIV(sessionID []byte, dir E2EEDirection, kind E2EEPayloadKind, counter uint64) [aesGCMIVLength]byte {
	var iv [aesGCMIVLength]byte
	iv[0] = sessionID[0]
	iv[1] = sessionID[1]
	iv[2] = frameVersionV2
	iv[3] = (byte(dir) << 1) | byte(kind)
	binary.BigEndian.PutUint64(iv[4:12], counter)
	return iv
}

func encodeE2EEHeader(sessionID []byte, dir E2EEDirection, kind E2EEPayloadKind, counter uint64) [42]byte {
	var hdr [42]byte
	copy(hdr[0:32], sessionID)
	hdr[32] = byte(dir)
	hdr[33] = byte(kind)
	binary.BigEndian.PutUint64(hdr[34:42], counter)
	return hdr
}

func DeriveE2EEV2KeySchedule(sharedSecret, transcript, clientNonce, desktopNonce []byte) (E2EEV2KeySchedule, error) {
	if len(sharedSecret) != 32 || len(clientNonce) != 32 || len(desktopNonce) != 32 {
		return E2EEV2KeySchedule{}, errors.New("e2ee: invalid key schedule input length")
	}
	transcriptHash := sha256.Sum256(transcript)

	saltInput := make([]byte, 0, len(e2eeV2SaltLabel)+64)
	saltInput = append(saltInput, e2eeV2SaltLabel...)
	saltInput = append(saltInput, clientNonce...)
	saltInput = append(saltInput, desktopNonce...)
	salt := sha256.Sum256(saltInput)

	info := make([]byte, 0, len(e2eeV2InfoLabel)+32)
	info = append(info, e2eeV2InfoLabel...)
	info = append(info, transcriptHash[:]...)

	r := hkdf.New(sha256.New, sharedSecret, salt[:], info)
	var expanded [96]byte
	if _, err := io.ReadFull(r, expanded[:]); err != nil {
		return E2EEV2KeySchedule{}, fmt.Errorf("e2ee: hkdf expand: %w", err)
	}
	var sched E2EEV2KeySchedule
	copy(sched.MobileToDesktopKey[:], expanded[0:32])
	copy(sched.DesktopToMobileKey[:], expanded[32:64])
	copy(sched.SessionID[:], expanded[64:96])
	sched.TranscriptHash = transcriptHash
	return sched, nil
}

func EncodeE2EEV2Transcript(
	hello E2EEV2Hello,
	ready E2EEV2Ready,
	clientPub, desktopPub, clientNonce, desktopNonce []byte,
) []byte {
	var out []byte
	appendField := func(name string, val []byte) {
		out = binary.BigEndian.AppendUint32(out, uint32(len(name)))
		out = append(out, name...)
		out = binary.BigEndian.AppendUint32(out, uint32(len(val)))
		out = append(out, val...)
	}
	appendContext := func(prefix string, ctx E2EEV2Context) {
		appendField(prefix+".context.protocol", []byte(ctx.Protocol))
		appendField(prefix+".context.initiator", []byte(ctx.Initiator))
		appendField(prefix+".context.responder", []byte(ctx.Responder))
		appendField(prefix+".context.transport", []byte(ctx.Transport))
		appendField(prefix+".context.relay-host-id", []byte(ctx.RelayHostID))
	}

	appendField("domain", []byte(E2EEV2TranscriptDomain))
	appendField("mobile-to-desktop.type", []byte(hello.Type))
	appendField("mobile-to-desktop.version", uint32BE(uint32(hello.V)))
	appendField("mobile-to-desktop.client-public-key", clientPub)
	appendField("mobile-to-desktop.client-nonce", clientNonce)
	appendField("mobile-to-desktop.capabilities.framing", encodeUint32List(hello.Capabilities.Framing))
	appendField("mobile-to-desktop.capabilities.payload-kinds", encodeStringList(hello.Capabilities.PayloadKinds))
	if len(hello.Capabilities.Ciphers) > 0 {
		appendField("mobile-to-desktop.capabilities.ciphers", encodeStringList(hello.Capabilities.Ciphers))
	}
	appendContext("mobile-to-desktop", hello.Context)

	appendField("desktop-to-mobile.type", []byte(ready.Type))
	appendField("desktop-to-mobile.version", uint32BE(uint32(ready.V)))
	appendField("desktop-to-mobile.desktop-public-key", desktopPub)
	appendField("desktop-to-mobile.client-nonce-echo", clientNonce)
	appendField("desktop-to-mobile.desktop-nonce", desktopNonce)
	appendField("desktop-to-mobile.selection.framing", uint32BE(uint32(ready.Selection.Framing)))
	appendField("desktop-to-mobile.selection.payload-kinds", encodeStringList(ready.Selection.PayloadKinds))
	if ready.Selection.Cipher != "" {
		appendField("desktop-to-mobile.selection.cipher", []byte(ready.Selection.Cipher))
	}
	appendContext("desktop-to-mobile", ready.Context)

	return out
}

func uint32BE(v uint32) []byte {
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], v)
	return b[:]
}

func encodeUint32List(vals []int) []byte {
	out := make([]byte, 0, 4+4*len(vals))
	out = binary.BigEndian.AppendUint32(out, uint32(len(vals)))
	for _, v := range vals {
		out = binary.BigEndian.AppendUint32(out, uint32(v))
	}
	return out
}

func encodeStringList(vals []string) []byte {
	var out []byte
	out = binary.BigEndian.AppendUint32(out, uint32(len(vals)))
	for _, s := range vals {
		out = binary.BigEndian.AppendUint32(out, uint32(len(s)))
		out = append(out, s...)
	}
	return out
}

func decodeExactBase64(b64 string, wantLen int) ([]byte, error) {
	b, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return nil, err
	}
	if len(b) != wantLen {
		return nil, fmt.Errorf("expected %d bytes, got %d", wantLen, len(b))
	}
	if base64.StdEncoding.EncodeToString(b) != b64 {
		return nil, errors.New("non-canonical base64")
	}
	return b, nil
}

const (
	CompressedFrameMagic      byte = 0x7a // 'z'
	CompressedKindText        byte = 1
	CompressedKindBinary      byte = 2
	maxInflatedPayloadBytes        = 32 * 1024 * 1024
	minCompressThresholdBytes      = 1024
)

var (
	gzipBestSpeedWriterPool = sync.Pool{
		New: func() any {
			gw, err := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
			if err != nil {
				return nil
			}
			return gw
		},
	}
	gzipReaderPool sync.Pool
)

// InflateCompressedFrame decodes an Orca `0x7a` (`transport.compressed-frames.v1`) binary payload.
// Returns (kind=1 text | 2 binary, inflatedBytes, true, nil) when data starts with `0x7a`,
// or (0, nil, false, nil) when data is an ordinary uncompressed binary payload.
func InflateCompressedFrame(data []byte) (byte, []byte, bool, error) {
	if len(data) == 0 || data[0] != CompressedFrameMagic {
		return 0, nil, false, nil
	}
	if len(data) < 6 {
		return 0, nil, true, errors.New("e2ee: truncated 0x7a compressed frame")
	}
	kind := data[1]
	if kind != CompressedKindText && kind != CompressedKindBinary {
		return 0, nil, true, fmt.Errorf("e2ee: invalid 0x7a compressed frame kind=%d", kind)
	}
	inflatedLen := binary.LittleEndian.Uint32(data[2:6])
	if inflatedLen > maxInflatedPayloadBytes {
		return 0, nil, true, fmt.Errorf("e2ee: compressed frame exceeds limit (%d bytes)", inflatedLen)
	}
	br := bytes.NewReader(data[6:])
	var gr *gzip.Reader
	var err error
	if pooled := gzipReaderPool.Get(); pooled != nil {
		gr = pooled.(*gzip.Reader)
		err = gr.Reset(br)
	} else {
		gr, err = gzip.NewReader(br)
	}
	if err != nil {
		if gr != nil {
			gzipReaderPool.Put(gr)
		}
		return 0, nil, true, fmt.Errorf("e2ee: open gzip frame: %w", err)
	}
	defer func() {
		_ = gr.Close()
		gzipReaderPool.Put(gr)
	}()
	out := make([]byte, 0, inflatedLen)
	buf := bytes.NewBuffer(out)
	if _, err := io.Copy(buf, io.LimitReader(gr, int64(inflatedLen)+1)); err != nil {
		return 0, nil, true, fmt.Errorf("e2ee: inflate gzip frame: %w", err)
	}
	res := buf.Bytes()
	if uint32(len(res)) != inflatedLen {
		return 0, nil, true, fmt.Errorf("e2ee: inflated length mismatch: got %d, want %d", len(res), inflatedLen)
	}
	return kind, res, true, nil
}

// MaybeDeflateCompressedFrame compresses payload into a `0x7a` binary frame when `len(payload) >= 1024`
// and gzipping shrinks the wire size. `kind` must be CompressedKindText (1) or CompressedKindBinary (2).
func MaybeDeflateCompressedFrame(kind byte, payload []byte) ([]byte, bool) {
	if len(payload) < minCompressThresholdBytes || len(payload) > maxInflatedPayloadBytes {
		return nil, false
	}
	var buf bytes.Buffer
	buf.Grow(6 + len(payload)/2)
	buf.WriteByte(CompressedFrameMagic)
	buf.WriteByte(kind)
	var lenBuf [4]byte
	binary.LittleEndian.PutUint32(lenBuf[:], uint32(len(payload)))
	buf.Write(lenBuf[:])
	gw, _ := gzipBestSpeedWriterPool.Get().(*gzip.Writer)
	if gw == nil {
		var err error
		gw, err = gzip.NewWriterLevel(&buf, gzip.BestSpeed)
		if err != nil {
			return nil, false
		}
	} else {
		gw.Reset(&buf)
	}
	writeErr := error(nil)
	if _, err := gw.Write(payload); err != nil {
		writeErr = err
	}
	closeErr := gw.Close()
	gw.Reset(io.Discard)
	gzipBestSpeedWriterPool.Put(gw)
	if writeErr != nil || closeErr != nil {
		return nil, false
	}
	if buf.Len() >= len(payload) {
		return nil, false
	}
	return buf.Bytes(), true
}
