package paired

import (
	"bytes"
	"crypto/ecdh"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
	"golang.org/x/crypto/nacl/box"
)

type relayChallenge struct {
	Type, ChallengeID, RelayEphemeralPublicKeyB64, NonceB64, CiphertextB64 string
	ExpiresAt                                                              int64
}

func relayUint(v int64) []byte { return binary.BigEndian.AppendUint64(nil, uint64(v)) }

func readRelayField(data *[]byte) ([]byte, bool) {
	if len(*data) < 4 {
		return nil, false
	}
	size := binary.BigEndian.Uint32(*data)
	*data = (*data)[4:]
	if uint64(size) > uint64(len(*data)) {
		return nil, false
	}
	value := (*data)[:size]
	*data = (*data)[size:]
	return value, true
}

// Validate the sealed challenge against the actual control origin, assignment,
// account and desktop key before acknowledging possession of that key.
func relayProof(ch relayChallenge, g orcarpc.RelaySession, origin string, epoch int64, key *ecdh.PrivateKey) (string, error) {
	const prefix = "orca-relay-host-challenge/v1\x00"
	const domain = "orca-relay-host-proof/v1"
	bad := errors.New("invalid Orca Relay host challenge")
	peer, err := decodeCanonicalBase64(ch.RelayEphemeralPublicKeyB64, 32)
	if err != nil || ch.Type != "host-challenge" || ch.ChallengeID == "" || len(ch.CiphertextB64) > 16384 {
		return "", bad
	}
	pub, err := ecdh.X25519().NewPublicKey(peer)
	if err != nil {
		return "", bad
	}
	if _, err = key.ECDH(pub); err != nil {
		return "", bad
	}
	nonce, err := decodeCanonicalBase64(ch.NonceB64, 24)
	if err != nil {
		return "", bad
	}
	ciphertext, err := base64.StdEncoding.Strict().DecodeString(ch.CiphertextB64)
	if err != nil {
		return "", bad
	}
	plain, ok := box.Open(nil, ciphertext, (*[24]byte)(nonce), (*[32]byte)(peer), (*[32]byte)(key.Bytes()))
	if !ok || !bytes.HasPrefix(plain, []byte(prefix)) {
		return "", bad
	}
	rest := plain[len(prefix):]
	transcript, ok := readRelayField(&rest)
	if !ok || len(rest) != 32 {
		return "", bad
	}
	expected := map[string][]byte{
		"protocol": []byte(domain), "version": {1}, "relayOrigin": []byte(origin), "relayEphemeralPublicKey": peer, "challengeNonce": nonce, "challengeId": []byte(ch.ChallengeID),
		"userId": []byte(g.UserID), "profileId": []byte(g.CloudProfileID), "organizationId": []byte(g.OrganizationID), "relayHostId": []byte(g.HostID), "hostPublicKey": key.PublicKey().Bytes(),
		"assignmentEpoch": relayUint(epoch), "previousGeneration": {}, "resumeRequested": {0}, "expiresAt": relayUint(ch.ExpiresAt), "issuedAt": nil,
	}
	now := time.Now().UnixMilli()
	fields := transcript
	for len(fields) > 0 {
		name, ok := readRelayField(&fields)
		if !ok {
			return "", bad
		}
		value, ok := readRelayField(&fields)
		want, known := expected[string(name)]
		if !ok || !known {
			return "", bad
		}
		if string(name) == "issuedAt" {
			if len(value) != 8 {
				return "", bad
			}
			issued := int64(binary.BigEndian.Uint64(value))
			if issued <= 0 || issued > now+30000 || ch.ExpiresAt < now-30000 || issued > ch.ExpiresAt || ch.ExpiresAt-issued > 10000 {
				return "", bad
			}
		} else if !bytes.Equal(value, want) {
			return "", bad
		}
		delete(expected, string(name))
	}
	if len(expected) != 0 {
		return "", bad
	}
	mac := hmac.New(sha256.New, rest)
	mac.Write([]byte(domain + "\x00ack\x00"))
	mac.Write(transcript)
	return base64.StdEncoding.EncodeToString(mac.Sum(nil)), nil
}
