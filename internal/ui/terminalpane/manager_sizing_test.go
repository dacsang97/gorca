package terminalpane

import (
	"testing"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

func TestManagerSizingOwnerFollowsDaemonOwnership(t *testing.T) {
	conn := NewOrcadTermConn(&fakeMuxSender{}, 7, func(int, int) {}, nil)
	defer conn.Close()

	m := NewManager(nil, ManagerCallbacks{})
	m.sessions["term"] = &PaneSession{Handle: "term", Conn: conn}

	if got := m.SizingOwner("term"); got != "" {
		t.Fatalf("initial sizing owner = %q, want empty", got)
	}
	if got := m.SizingOwner("missing"); got != "" {
		t.Fatalf("unknown terminal sizing owner = %q, want empty", got)
	}

	conn.HandleMultiplexEvent(orcarpc.MultiplexStreamEvent{Type: "fit-override-changed", StreamID: 7, Mode: "mobile-fit", Cols: 48, Rows: 28})
	conn.HandleMultiplexEvent(orcarpc.MultiplexStreamEvent{Type: "driver-changed", StreamID: 7, Driver: &orcarpc.MultiplexDriverInfo{Kind: "mobile", ClientID: "iphone-15"}})
	if got := m.SizingOwner("term"); got != "mobile" {
		t.Fatalf("phone-owned sizing owner = %q, want mobile", got)
	}

	// Disconnecting clears ownership even though the phone's fit stays held.
	conn.HandleMultiplexEvent(orcarpc.MultiplexStreamEvent{Type: "driver-changed", StreamID: 7, Driver: &orcarpc.MultiplexDriverInfo{Kind: "idle"}})
	if got := m.SizingOwner("term"); got != "" {
		t.Fatalf("disconnected phone sizing owner = %q, want empty", got)
	}

	conn.HandleMultiplexEvent(orcarpc.MultiplexStreamEvent{Type: "fit-override-changed", StreamID: 7, Mode: "remote-desktop-fit", Cols: 160, Rows: 45})
	if got := m.SizingOwner("term"); got != "desktop" {
		t.Fatalf("other-window sizing owner = %q, want desktop", got)
	}

	conn.HandleMultiplexEvent(orcarpc.MultiplexStreamEvent{Type: "fit-override-changed", StreamID: 7, Mode: "desktop-fit"})
	if got := m.SizingOwner("term"); got != "" {
		t.Fatalf("released sizing owner = %q, want empty", got)
	}
}
