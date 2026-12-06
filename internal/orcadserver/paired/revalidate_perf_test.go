package paired

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

func TestRevalidatePrincipalFailClosedOnDeleteAndCorrupt(t *testing.T) {
	dir := t.TempDir()
	ident, err := LoadOrCreateHostIdentity(dir)
	if err != nil {
		t.Fatalf("LoadOrCreateHostIdentity: %v", err)
	}
	reg, err := LoadDeviceRegistry(dir)
	if err != nil {
		t.Fatalf("LoadDeviceRegistry: %v", err)
	}
	offerRes, err := reg.CreateOffer(CreateOfferRequest{
		Scope:               "runtime",
		Reach:               "this-computer",
		GrantDesktopControl: true,
	}, "ws://127.0.0.1:6768", ident.PublicKeyB64, nil)
	if err != nil || !offerRes.Available {
		t.Fatalf("CreateOffer: %v", err)
	}
	decoded, err := orcarpc.DecodePairingOffer(offerRes.PairingURL)
	if err != nil {
		t.Fatalf("DecodePairingOffer: %v", err)
	}
	var th [32]byte
	p, st := reg.AuthenticateBearer(decoded.DeviceToken, "direct", "loopback", th, nil, false)
	if st != AuthOK {
		t.Fatalf("AuthenticateBearer status = %v", st)
	}
	if len(p.TokenHash) != 64 {
		t.Fatalf("expected 64-char precomputed TokenHash, got %q", p.TokenHash)
	}
	if !reg.RevalidatePrincipal(p) {
		t.Fatal("expected initial RevalidatePrincipal to succeed")
	}

	// Short/malformed TokenHash must fail closed.
	bad := p
	bad.TokenHash = "short"
	if reg.RevalidatePrincipal(bad) {
		t.Fatal("expected malformed TokenHash to fail closed")
	}

	// Externally deleting orca-devices.json must fail closed after reload.
	if err := os.Remove(filepath.Join(dir, DevicesFileName)); err != nil {
		t.Fatalf("remove devices file: %v", err)
	}
	reg.Reload()
	if reg.RevalidatePrincipal(p) {
		t.Fatal("expected deleted registry to fail closed")
	}

	// Corrupt JSON must also fail closed.
	if err := os.WriteFile(filepath.Join(dir, DevicesFileName), []byte("{corrupt"), 0o600); err != nil {
		t.Fatalf("write corrupt devices file: %v", err)
	}
	reg.Reload()
	if reg.RevalidatePrincipal(p) {
		t.Fatal("expected corrupt registry to fail closed")
	}
}
