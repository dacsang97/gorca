package paired

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDeviceRegistryTokenHashStrippingImportAndSanitizedSummary(t *testing.T) {
	dir := t.TempDir()
	ident, err := LoadOrCreateHostIdentity(dir)
	if err != nil {
		t.Fatal(err)
	}
	reg, err := LoadDeviceRegistry(dir)
	if err != nil {
		t.Fatal(err)
	}

	// 1. CreateOffer keeps unscanned token in memory for QR reuse, but writes ONLY tokenHash to disk!
	offer1, err := reg.CreateOffer(CreateOfferRequest{Scope: "mobile", Reach: "network"}, "ws://127.0.0.1:6768", ident.PublicKeyB64, nil)
	if err != nil || !offer1.Available {
		t.Fatalf("CreateOffer: %v", err)
	}
	offer2, err := reg.CreateOffer(CreateOfferRequest{Scope: "mobile", Reach: "network"}, "ws://127.0.0.1:6768", ident.PublicKeyB64, nil)
	if err != nil || offer2.DeviceID != offer1.DeviceID || offer2.PairingURL != offer1.PairingURL {
		t.Fatalf("expected unscanned offer reuse within session, got %+v vs %+v", offer1, offer2)
	}

	rawCode := strings.TrimPrefix(offer1.PairingURL, "orca://pair?code=")
	offerJSON, err := base64.RawURLEncoding.DecodeString(rawCode)
	if err != nil {
		t.Fatal(err)
	}
	var parsedOffer struct {
		DeviceToken string `json:"deviceToken"`
	}
	if err := json.Unmarshal(offerJSON, &parsedOffer); err != nil || parsedOffer.DeviceToken == "" {
		t.Fatalf("decode offer token: %v", err)
	}

	diskBytes, err := os.ReadFile(filepath.Join(dir, DevicesFileName))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(diskBytes), parsedOffer.DeviceToken) {
		t.Fatalf("SECURITY FAILURE: plaintext bearer token leaked to orca-devices.json: %s", string(diskBytes))
	}
	wantHash := sha256.Sum256([]byte(parsedOffer.DeviceToken))
	if !strings.Contains(string(diskBytes), hex.EncodeToString(wantHash[:])) {
		t.Fatalf("expected SHA-256 tokenHash on disk, got: %s", string(diskBytes))
	}

	// 2. ListSanitizedDevices returns `deviceId` and `lastSeenAt: null` before first connection!
	summaries := reg.ListSanitizedDevices()
	if len(summaries) != 1 || summaries[0].DeviceID != offer1.DeviceID || summaries[0].LastSeenAt != nil {
		t.Fatalf("unexpected pre-connect summary: %+v", summaries)
	}

	// 3. Reload from disk (where ONLY `tokenHash` exists, zero in-memory `sessionTokens`) and verify AuthenticateBearer + RevalidatePrincipal + ExchangeTicket!
	reloaded, err := LoadDeviceRegistry(dir)
	if err != nil {
		t.Fatal(err)
	}
	var transcript [32]byte
	principal, status := reloaded.AuthenticateBearer(parsedOffer.DeviceToken, "direct", "tailnet", transcript, nil, false)
	if status != AuthOK || principal.DeviceID != offer1.DeviceID {
		t.Fatalf("AuthenticateBearer against tokenHash-only disk file failed: status=%v principal=%+v", status, principal)
	}
	if !reloaded.RevalidatePrincipal(principal) {
		t.Fatal("RevalidatePrincipal failed for tokenHash-authenticated bearer principal")
	}

	// ExchangeTicket stores exchangeTokenHash (never plaintext) and promotes cleanly!
	exchangedToken := strings.Repeat("ab", 24)
	if _, err := reloaded.ExchangeTicket(principal, exchangedToken); err != nil {
		t.Fatalf("ExchangeTicket: %v", err)
	}
	diskAfterExchange, _ := os.ReadFile(filepath.Join(dir, DevicesFileName))
	if strings.Contains(string(diskAfterExchange), exchangedToken) {
		t.Fatalf("plaintext exchangeToken leaked to disk: %s", string(diskAfterExchange))
	}
	p2, st2 := reloaded.AuthenticateBearer(exchangedToken, "direct", "tailnet", transcript, nil, false)
	if st2 != AuthOK || p2.CredentialRevision != 2 || !reloaded.RevalidatePrincipal(p2) {
		t.Fatalf("promoted exchangeToken authentication failed: st=%v p2=%+v", st2, p2)
	}
	summariesAfter := reloaded.ListSanitizedDevices()
	if len(summariesAfter) != 1 || summariesAfter[0].LastSeenAt == nil || *summariesAfter[0].LastSeenAt <= 0 {
		t.Fatalf("expected non-null lastSeenAt after authentication, got %+v", summariesAfter)
	}
}
