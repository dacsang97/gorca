package paired

import (
	"testing"
	"time"
)

func TestOfferExpiryReuseAndFirstPairing(t *testing.T) {
	r, err := LoadDeviceRegistry(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	offer := func(req CreateOfferRequest) (id string, left time.Duration, token string) {
		t.Helper()
		out, err := r.CreateOffer(req, "ws://192.0.2.1:1", "key", nil)
		if err != nil {
			t.Fatal(err)
		}
		return out.DeviceID, time.Until(time.UnixMilli(out.ExpiresAt)), r.sessionTokens[out.DeviceID]
	}
	long, left, _ := offer(CreateOfferRequest{Scope: "runtime"})
	if left < 23*time.Hour {
		t.Fatalf("default offer ends in %v", left)
	}
	short, left, token := offer(CreateOfferRequest{Scope: "runtime", TTL: RuntimeOfferTTL})
	if short == long || left > time.Hour || left < 59*time.Minute {
		t.Fatalf("an hour's offer reused a day's (%v) or ends in %v", short == long, left)
	}
	if again, _, _ := offer(CreateOfferRequest{Scope: "runtime", TTL: RuntimeOfferTTL}); again != short {
		t.Fatal("an unused offer was not reused")
	}

	paired := make(chan PairedDevice, 4)
	r.SetPairedObserver(func(d PairedDevice) { paired <- d })
	for range 2 {
		if _, st := r.AuthenticateBearer(token, "ws", "tailnet", [32]byte{}, nil, false); st != AuthOK {
			t.Fatalf("authenticate: %v", st)
		}
	}
	_, _, own := offer(CreateOfferRequest{Scope: "runtime", Reach: "this-computer"})
	if _, st := r.AuthenticateBearer(own, "ws", "loopback", [32]byte{}, nil, false); st != AuthOK {
		t.Fatalf("own credential: %v", st)
	}
	select {
	case d := <-paired:
		if d.DeviceID != short || d.Source != "tailnet" || d.Scope != "runtime" {
			t.Fatalf("paired: %+v", d)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the first connection was not reported")
	}
	select {
	case d := <-paired:
		t.Fatalf("reported again, or this computer's own credential: %+v", d)
	case <-time.After(50 * time.Millisecond):
	}
}
