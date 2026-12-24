package orcadserver

// The owner's app on this computer (P9): the GOrca desktop, known by the file it runs from.
//   - orcad finds the desktop from where it runs itself (desktopCandidates): never from an
//     argument or a file it is given. No desktop found: a headless orcad.
//   - A local connection is the desktop when the image its peer runs, read once at accept from
//     the kernel (localrpc.PeerOf: device and file number, not a path), is a desktop candidate.
//     A copy is another file; a path swapped after the program started changes nothing.
//   - Its requests then carry the app principal (scope "desktop"), as a paired phone's do.
//   - What makes a file the release's desktop is expectedDesktopDigest, the signature-independent
//     digest of its main executable, embedded in orcad when the release is packaged (the desktop is
//     built first). A release orcad without one accepts no desktop (fail closed). Without it (a
//     development build), the desktop is recognised by location only, and an ad-hoc signed bundle
//     passing codesign (bundleIntact) is an integrity check, not a boundary: a same-user program can
//     write a runtime-image desktop-source.json and a fake signed bundle and be taken for the
//     desktop. Even with the digest this is an identity layer, not a boundary against code running
//     as the same user (it could drive the real app); Developer ID signing and a signature check of
//     the peer (desktopCodeCheck) are separate release work. An ELF desktop has no signature, so its
//     digest is that of the whole file, and what makes the .deb's desktop trusted in /opt/gorca is
//     that only root could have put it there (fileOwnedByRoot). X11 lets a program of the same user
//     drive any window, so on Linux the owner's own confirmation is a prompt, not a boundary,
//     like Windows's.

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"sync"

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
var fixedDesktopPaths = func() []string { return fixedDesktopPathsFor(runtime.GOOS) }

func fixedDesktopPathsFor(goos string) []string {
	switch goos {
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
	case "linux":
		// The Debian package's folder (scripts/package-linux.sh): root's, so the file passes
		// fileOwnedByRoot. A copy anywhere else is known only by being the desktop that made the
		// runtime image orcad runs from.
		return []string{"/opt/gorca/gorca"}
	}
	return nil
}

// expectedDesktopDigest is the signature-independent digest of the desktop shipped in the same
// release (set at build time: -ldflags -X ...expectedDesktopDigest=, by scripts/stage-native-orcad.go
// from the built desktop). Set, no other file is taken for the desktop; empty in a release build,
// no file is.
var expectedDesktopDigest string

type digestStamp struct {
	expected string
	id       orcad.FileID
	ctime    int64
	size     int64
}

var (
	digestMu    sync.Mutex
	digestCache = map[digestStamp]bool{}
)

// desktopDigestHolds: the file at path, opened once, is the file the peer runs (id), and, with a
// release's expectedDesktopDigest, has that digest. Identity, size, change time and the hashing
// all come from the one opened file, never from the path again, so a path flipped between files
// (a hard link and an atomic rename) changes nothing. Hashed again only when that file changes,
// and a file that changes while hashed does not hold. Windows has no inode-change time here
// (changeStamp falls back to the modification time), so nothing is cached there.
func desktopDigestHolds(path string, id orcad.FileID) bool {
	f, fi, opened, err := orcad.OpenRegular(path)
	if err != nil {
		return false
	}
	defer f.Close()
	if opened != id {
		return false
	}
	expected := expectedDesktopDigest
	if expected == "" {
		return true
	}
	_, ct := changeStamp(fi)
	stamp := digestStamp{expected, opened, ct, fi.Size()}
	cacheable := runtime.GOOS != "windows"
	if cacheable {
		digestMu.Lock()
		held, seen := digestCache[stamp]
		digestMu.Unlock()
		if seen {
			return held
		}
	}
	d, err := orcad.SignatureInvariantDigestOfFile(f, fi.Size())
	after, aerr := f.Stat()
	if err != nil || aerr != nil {
		return false
	}
	if _, ct2 := changeStamp(after); ct2 != ct || after.Size() != fi.Size() {
		return false
	}
	held := d == expected
	if cacheable {
		digestMu.Lock()
		if len(digestCache) > 64 {
			digestCache = map[digestStamp]bool{}
		}
		digestCache[stamp] = held
		digestMu.Unlock()
	}
	return held
}

// fileOwnedByRoot: an installed file only an administrator could have put there (Unix).
var fileOwnedByRoot = func(path string) bool { return ownedByRoot(path) }

// desktopCandidates are the executables that may be the GOrca desktop for an orcad running from
// orcadPath, never anything orcad is told:
//   - the app bundle orcad sits in (Contents/Resources -> Contents/MacOS/GOrca), or the install
//     folder above orcad-payload;
//   - a desktop beside a development orcad (development builds only);
//   - an installed desktop (fixed locations), only when it is the one that made the runtime image
//     orcad runs from (its device and file number, recorded then) or a file only root could put
//     there.
//
// With expectedDesktopDigest set (a release), each must also be the release's own desktop. None
// found: a headless orcad.
func desktopCandidates(orcadPath string) []string {
	if real, err := filepath.EvalSymlinks(orcadPath); err == nil {
		orcadPath = real
	}
	dir := filepath.Dir(orcadPath)
	var direct []string
	var devApp string
	switch {
	case filepath.Base(dir) == "Resources" && filepath.Base(filepath.Dir(dir)) == "Contents":
		direct = append(direct, filepath.Join(filepath.Dir(dir), "MacOS", "GOrca"))
	case filepath.Base(dir) == "orcad-payload":
		direct = append(direct, filepath.Join(filepath.Dir(dir), "gorca.exe"), filepath.Join(filepath.Dir(dir), "GOrca.exe"))
	case devBuild && filepath.Base(filepath.Dir(dir)) != "runtime-images":
		// ns dev builds its daemon and the MyGo app in sibling output trees.
		if filepath.Base(dir) == "bin" && filepath.Base(filepath.Dir(dir)) == ".ns-dev" {
			built := filepath.Join(filepath.Dir(filepath.Dir(dir)), ".mygo", "dev", runtime.GOOS+"-"+runtime.GOARCH)
			switch {
			case runtime.GOOS == "darwin" && filepath.Base(orcadPath) == "gorcad-dev":
				devApp = filepath.Join(built, "GOrca Dev.app", "Contents", "MacOS", "GOrca Dev")
			case runtime.GOOS == "windows" && filepath.Base(orcadPath) == "gorcad-dev.exe":
				devApp = filepath.Join(built, "GOrca Dev.exe")
			}
			if devApp != "" {
				direct = append(direct, devApp)
			}
		}
		for name := range desktopNames {
			direct = append(direct, filepath.Join(dir, name))
		}
	}
	source, hasSource := orcad.ReadDesktopSource(orcadPath)
	var out []string
	seen := map[string]bool{}
	add := func(c string, installed bool) {
		real, err := filepath.EvalSymlinks(c)
		if err != nil || seen[real] || (!desktopNames[filepath.Base(real)] && (real != devApp || installed)) {
			return
		}
		if fi, err := os.Stat(real); err != nil || !fi.Mode().IsRegular() {
			return
		}
		if installed {
			id, err := orcad.FileIDOf(real)
			if err != nil || !((hasSource && id == source) || fileOwnedByRoot(real)) {
				return
			}
		}
		if !bundleIntact(real) {
			return
		}
		switch {
		case expectedDesktopDigest == "" && !devBuild:
			// A release that does not know its desktop's digest accepts no desktop (fail closed).
			return
		case expectedDesktopDigest != "":
			if d, err := orcad.SignatureInvariantDigestHex(real); err != nil || d != expectedDesktopDigest {
				return
			}
		}
		seen[real] = true
		out = append(out, real)
	}
	for _, c := range direct {
		add(c, false)
	}
	for _, c := range fixedDesktopPaths() {
		add(c, true)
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
		// The file the peer runs is the one at the path (opened once, below), still the release's
		// desktop (the path may have been replaced since orcad started), and its whole bundle
		// holds: code it may load from there is the desktop's as well.
		if desktopDigestHolds(path, peer.ID) {
			return bundleIntact(path) && desktopCodeCheck(path) == nil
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
	switch err := askOwner(ctx, "GOrca: pair a new device", "pair "+what, detail); {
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
