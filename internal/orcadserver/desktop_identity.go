package orcadserver

// The owner's app on this computer (P9): the GOrca desktop, known by the file it runs from.
//   - The desktop tells orcad its executable when it launches it (--desktop-binary); orcad keeps
//     it (desktop-binary.json) for a later start that did not come from the desktop.
//   - A local connection is the desktop when the kernel's view of its peer, read once at accept
//     (localrpc.PeerOf), is that very file (os.SameFile: device and inode). A copy is another
//     file; a link resolves to what really runs. Nothing the peer sends counts.
//   - Its requests then carry the app principal (scope "desktop"), as a paired phone's do.
//   - This is an identity layer, not a boundary against code running as the same user: such code
//     could change the app on disk or drive it. Developer ID signing with hardened runtime and a
//     signature check of the peer (desktopCodeCheck) are separate release work; Linux has no
//     same-user boundary at all, so its sensitive actions go through a paired phone.

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

// desktopCodeCheck checks the desktop's code signature. A no-op until releases are signed with a
// Developer ID and hardened runtime (then: SecCodeCheckValidity against the team's requirement).
var desktopCodeCheck = func(path string) error { return nil }

func (s *runtimeServer) desktopBinaryFile() string {
	return filepath.Join(s.root, "desktop-binary.json")
}

// initDesktopBinary records the desktop orcad was launched by, or reads the one recorded before.
func (s *runtimeServer) initDesktopBinary(given string) {
	if s.root == "" {
		return
	}
	if given = strings.TrimSpace(given); given != "" {
		if real, err := filepath.EvalSymlinks(given); err == nil {
			given = real
		}
		b, _ := json.Marshal(map[string]string{"path": given})
		_ = orcad.WritePrivateFileAtomic(s.desktopBinaryFile(), b)
		s.desktopBinary = given
		return
	}
	var rec struct {
		Path string `json:"path"`
	}
	if data, err := os.ReadFile(s.desktopBinaryFile()); err == nil && json.Unmarshal(data, &rec) == nil {
		s.desktopBinary = rec.Path
	}
}

// isDesktopPeer: the local connection this request came on is the GOrca desktop.
func (s *runtimeServer) isDesktopPeer(ctx context.Context) bool {
	peer := localrpc.PeerOf(ctx)
	if peer == nil || peer.File == nil || s.desktopBinary == "" {
		return false
	}
	want, err := os.Stat(s.desktopBinary)
	if err != nil || !os.SameFile(peer.File, want) {
		return false
	}
	return desktopCodeCheck(peer.Path) == nil
}

// pairingOfferRefusal: a phone's pairing makes the owner's app. On a computer with the GOrca
// desktop, only the desktop offers one (a shell an agent runs in must not mint it); a headless
// server, with no desktop, pairs its phone from its terminal as before.
func (s *runtimeServer) pairingOfferRefusal(ctx context.Context, scope string) *orcarpc.RPCError {
	if scope == "mobile" && s.desktopBinary != "" && !s.isDesktopPeer(ctx) {
		return rpcError("forbidden", "Pair a phone from the GOrca app on this computer")
	}
	return nil
}

type desktopAppKey struct{}

var desktopPrincipal = &paired.Principal{Scope: "desktop", DeviceID: "gorca-desktop"}

func withDesktopApp(ctx context.Context) context.Context {
	return context.WithValue(ctx, desktopAppKey{}, true)
}

func fromDesktopApp(ctx context.Context) bool {
	v, _ := ctx.Value(desktopAppKey{}).(bool)
	return v
}
