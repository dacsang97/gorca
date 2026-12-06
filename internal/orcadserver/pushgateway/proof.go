package pushgateway

import (
	"bytes"
	"crypto/ecdh"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"

	"golang.org/x/crypto/nacl/secretbox"
	"golang.org/x/crypto/salsa20/salsa"
)

const (
	challengeDomain = "orca-push-host-challenge/v1\x00"
	proofDomain     = "orca-push-host-proof/v1"
	clockSkewMS     = 30_000
	challengeTTLMS  = 10_000
)

type hostChallenge struct {
	ID         string `json:"challengeId"`
	GatewayKey string `json:"gatewayEphemeralPublicKeyB64"`
	Nonce      string `json:"nonceB64"`
	Ciphertext string `json:"ciphertextB64"`
	ExpiresAt  int64  `json:"expiresAt"`
}

func (c *Client) answer(ch hostChallenge, now int64) string {
	if !validID(ch.ID) || ch.ExpiresAt <= 0 || ch.ExpiresAt > maxEpoch || ch.ExpiresAt < now-clockSkewMS || len(ch.Ciphertext) > 8<<10 {
		return ""
	}
	peer := decodeBase64(ch.GatewayKey)
	nonce := decodeBase64(ch.Nonce)
	ciphertext := decodeBase64(ch.Ciphertext)
	if len(peer) != 32 || len(nonce) != 24 || len(ciphertext) < secretbox.Overhead {
		return ""
	}
	public, err := ecdh.X25519().NewPublicKey(peer)
	if err != nil {
		return ""
	}
	shared, err := c.key.ECDH(public)
	if err != nil {
		return ""
	}
	// NaCl box uses HSalsa20 to derive a secretbox key from the X25519 shared secret.
	var key [32]byte
	salsa.HSalsa20(&key, &[16]byte{}, (*[32]byte)(shared), &salsa.Sigma)
	plain, ok := secretbox.Open(nil, ciphertext, (*[24]byte)(nonce), &key)
	if !ok || len(plain) < len(challengeDomain)+4+32 || !bytes.HasPrefix(plain, []byte(challengeDomain)) {
		return ""
	}
	plain = plain[len(challengeDomain):]
	transcript, secret, ok := takeField(plain)
	if !ok || len(secret) != 32 {
		return ""
	}
	fields := parseTranscript(transcript)
	if len(fields) != 10 ||
		!bytes.Equal(fields["protocol"], []byte(proofDomain)) ||
		!bytes.Equal(fields["version"], []byte{1}) ||
		!bytes.Equal(fields["gatewayOrigin"], []byte(c.origin)) ||
		!bytes.Equal(fields["gatewayEphemeralPublicKey"], peer) ||
		!bytes.Equal(fields["challengeNonce"], nonce) ||
		!bytes.Equal(fields["challengeId"], []byte(ch.ID)) ||
		!bytes.Equal(fields["hostFingerprint"], []byte(c.fingerprint)) ||
		!bytes.Equal(fields["hostPublicKey"], c.key.PublicKey().Bytes()) {
		return ""
	}
	issued, expiry := fields["issuedAt"], fields["expiresAt"]
	if len(issued) != 8 || len(expiry) != 8 || binary.BigEndian.Uint64(expiry) != uint64(ch.ExpiresAt) {
		return ""
	}
	issuedAt := binary.BigEndian.Uint64(issued)
	if issuedAt > uint64(ch.ExpiresAt) || issuedAt > uint64(now+clockSkewMS) || uint64(ch.ExpiresAt)-issuedAt > challengeTTLMS {
		return ""
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(proofDomain + "\x00ack\x00"))
	mac.Write(transcript)
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func decodeBase64(value string) []byte {
	decoded, err := base64.StdEncoding.Strict().DecodeString(value)
	if err != nil || base64.StdEncoding.EncodeToString(decoded) != value {
		return nil
	}
	return decoded
}

func takeField(data []byte) (field, rest []byte, ok bool) {
	if len(data) < 4 {
		return nil, nil, false
	}
	n := uint64(binary.BigEndian.Uint32(data))
	data = data[4:]
	if n > uint64(len(data)) {
		return nil, nil, false
	}
	return data[:n], data[n:], true
}

func parseTranscript(data []byte) map[string][]byte {
	fields := make(map[string][]byte, 10)
	for len(data) > 0 {
		name, tail, ok := takeField(data)
		if !ok || len(fields) == 10 {
			return nil
		}
		if _, exists := fields[string(name)]; exists {
			return nil
		}
		value, tail, ok := takeField(tail)
		if !ok {
			return nil
		}
		fields[string(name)] = value
		data = tail
	}
	return fields
}
