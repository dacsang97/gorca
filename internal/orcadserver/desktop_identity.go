package orcadserver

// The owner's app on this computer (P9): the GOrca desktop, known by the file it runs from.
//   - orcad finds the desktop from where it runs itself (desktopCandidates): never from an
//     argument or a file it is given. No desktop found: a headless orcad.
//   - A local connection is the desktop when the image its peer runs, read once at accept from
//     the kernel (localrpc.PeerOf: device and file number, not a path), is a desktop candidate.
//     A copy is another file; a path swapped after the program started changes nothing.
//   - Its requests then carry the app principal (scope "desktop"), as a paired phone's do.
//   - This is an identity layer, not a boundary against code running as the same user: such code
//     could change the app on disk or drive it. Developer ID signing with hardened runtime and a
//     signature check of the peer (desktopCodeCheck) are separate release work; Linux has no
//     same-user boundary at all, so its sensitive actions go through a paired phone.

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sort"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

// desktopCodeCheck checks the desktop's code signature. A no-op until releases are signed with a
// Developer ID and hardened runtime (then: SecCodeCheckValidity against the team's requirement).
var desktopCodeCheck = func(path string) error { return nil }

// desktopNames are the only names a desktop executable has; anything else (a shell, an
// interpreter, another program put where the desktop goes) is never taken for it.
var desktopNames = map[string]bool{"GOrca": true, "gorca": true, "GOrca.exe": true, "gorca.exe": true}

// fixedDesktopPaths are where an installed GOrca lives. Tests replace it.
var fixedDesktopPaths = func() []string {
	switch runtime.GOOS {
	case "darwin":
		return []string{"/Applications/GOrca.app/Contents/MacOS/GOrca"}
	case "windows":
		var out []string
		if v := os.Getenv("LOCALAPPDATA"); v != "" {
			out = append(out, filepath.Join(v, "Programs", "GOrca", "gorca.exe"), filepath.Join(v, "Programs", "gorca", "gorca.exe"))
		}
		if v := os.Getenv("ProgramFiles"); v != "" {
			out = append(out, filepath.Join(v, "GOrca", "gorca.exe"))
		}
		return out
	}
	return nil
}

// desktopCandidates are the executables that may be the GOrca desktop for an orcad running from
// orcadPath, never anything orcad is told: the app bundle orcad sits in (Contents/Resources ->
// Contents/MacOS/GOrca), the install folder above orcad-payload, a desktop beside a development
// orcad, and the fixed install locations. A packaged orcad runs from its runtime image in the
// profile, so there only the fixed locations count. None found: a headless orcad.
func desktopCandidates(orcadPath string) []string {
	var cands []string
	if real, err := filepath.EvalSymlinks(orcadPath); err == nil {
		orcadPath = real
	}
	dir := filepath.Dir(orcadPath)
	switch {
	case filepath.Base(dir) == "Resources" && filepath.Base(filepath.Dir(dir)) == "Contents":
		cands = append(cands, filepath.Join(filepath.Dir(dir), "MacOS", "GOrca"))
	case filepath.Base(dir) == "orcad-payload":
		cands = append(cands, filepath.Join(filepath.Dir(dir), "gorca.exe"), filepath.Join(filepath.Dir(dir), "GOrca.exe"))
	case filepath.Base(filepath.Dir(dir)) == "runtime-images":
		// the profile's runtime image: only the fixed locations
	default:
		for name := range desktopNames {
			cands = append(cands, filepath.Join(dir, name))
		}
	}
	cands = append(cands, fixedDesktopPaths()...)
	var out []string
	seen := map[string]bool{}
	for _, c := range cands {
		real, err := filepath.EvalSymlinks(c)
		if err != nil || seen[real] || !desktopNames[filepath.Base(real)] {
			continue
		}
		if fi, err := os.Stat(real); err != nil || !fi.Mode().IsRegular() {
			continue
		}
		seen[real] = true
		out = append(out, real)
	}
	sort.Strings(out)
	return out
}

// initDesktopBinary finds the desktop from where orcad itself runs.
func (s *runtimeServer) initDesktopBinary() {
	self := s.orcadBinary
	if self == "" {
		self, _ = os.Executable()
	}
	s.desktopBinaries = desktopCandidates(self)
}

func (s *runtimeServer) hasDesktop() bool { return len(s.desktopBinaries) > 0 }

// isDesktopPeer: the local connection this request came on is the GOrca desktop: the image its
// peer runs (read at accept) is one of the desktop candidates.
func (s *runtimeServer) isDesktopPeer(ctx context.Context) bool {
	peer := localrpc.PeerOf(ctx)
	if peer == nil {
		return false
	}
	for _, path := range s.desktopBinaries {
		if id, err := orcad.FileIDOf(path); err == nil && id == peer.ID {
			return desktopCodeCheck(path) == nil
		}
	}
	return false
}

// pairingOfferConsent decides a pairing offer. The desktop's own local credential (runtime,
// this computer only) is made without asking and is never the owner's app. Any other pairing makes
// a device that acts as the owner, so:
//   - on a computer with the GOrca desktop, only the desktop offers it, and orcad asks the owner
//     in its own dialog first ("orca pairing" from a terminal there is refused);
//   - on a headless server, its terminal offers it, as before, and orcad asks too when it can
//     show a dialog.
//
// A pairing made so is the owner's app (ownerApp).
func (s *runtimeServer) pairingOfferConsent(ctx context.Context, scope, reach string) (bool, *orcarpc.RPCError) {
	selfLocal := scope == "runtime" && reach == "this-computer"
	if s.hasDesktop() && !s.isDesktopPeer(ctx) {
		return false, rpcError("forbidden", "Open the GOrca app on this computer to pair a device")
	}
	if selfLocal {
		return false, nil
	}
	what := "a phone"
	if scope == "runtime" {
		what = "another computer"
	}
	detail := "Pair " + what + " with Orca on this computer. Once paired, it acts as you in Orca: it can see webhook keys, approve tools and change your bots."
	switch err := askOwner(ctx, "Orca: pair a new device", detail); {
	case err == nil:
		return true, nil
	case errors.Is(err, errNoOwnerDialog) && !s.hasDesktop():
		return true, nil // a headless server with no screen: its terminal is the owner's
	default:
		return false, botsRPCError(ownerAskError(err))
	}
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
