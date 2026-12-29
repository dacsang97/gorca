package orcarpc

// DesktopPairingEvent is the client event that carries a DesktopPairingNotice, sent only to the
// desktop on the same computer.
const DesktopPairingEvent = "gorcaPairingNotice"

// The kinds of a DesktopPairingNotice.
const (
	PairingOfferedByCLI = "cli-offer-created"
	PairingDevicePaired = "device-paired"
)

// DesktopPairingNotice mirrors ref/orca DesktopPairingNotification.
type DesktopPairingNotice struct {
	Type       string `json:"type"`
	Kind       string `json:"kind"`
	DeviceID   string `json:"deviceId"`
	DeviceName string `json:"deviceName,omitempty"`
	Scope      string `json:"scope"`
	Source     string `json:"source,omitempty"` // "loopback" | "private" | "tailnet" | "public" | "relay"
}
