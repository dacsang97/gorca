package orcad

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	runtimeImageDir        = "runtime-images"
	runtimeImageCurrentDir = "current"
	companionCLIDigestFile = "orca.sha256"
	conptyDigestFile       = "conpty.sha256"
)

func (s *Supervisor) managesRuntimeImages() bool {
	return s.CanRestart() && s.opts.RequireSignedManifest && s.opts.ResolveHelpers != nil && filepath.IsAbs(s.opts.GoCompanion)
}

// StagePackagedRuntimeImage prepares the candidate while the incumbent is still running.
func (s *Supervisor) StagePackagedRuntimeImage() error {
	if !s.managesRuntimeImages() {
		return errors.New("orcad: no managed runtime image")
	}
	dir, err := s.profilePath()
	if err != nil {
		return err
	}
	bundle, err := VerifyPackagedOrcad(filepath.Dir(s.opts.GoCompanion))
	if err != nil {
		return err
	}
	if _, err := stageRuntimeImage(dir, s.opts.GoCompanion, bundle.RuntimeImageSHA256); err != nil {
		return err
	}
	if bundle.CLIImageSHA256 != "" && bundle.OrcaCLIBinary != "" && bundle.OrcaCLIBinary != bundle.OrcadBinary {
		if _, err := stageCompanionCLIImage(dir, bundle.OrcaCLIBinary, bundle.RuntimeImageSHA256, bundle.CLIImageSHA256); err != nil {
			return err
		}
	}
	if bundle.ConPTYDir != "" && bundle.ConPTYDLLSHA256 != "" && bundle.OpenConsoleSHA256 != "" {
		if err := stageConPTYAssets(dir, bundle.ConPTYDir, bundle.RuntimeImageSHA256, bundle.ConPTYDLLSHA256, bundle.OpenConsoleSHA256); err != nil {
			return err
		}
	}
	return nil
}

// VerifyRuntimeImage checks that the incumbent can be relaunched before stopping it.
func (s *Supervisor) VerifyRuntimeImage(digest string) error {
	if !s.managesRuntimeImages() || !validRuntimeImageDigest(digest) {
		return errors.New("orcad: previous verified runtime image is unavailable")
	}
	dir, err := s.profilePath()
	if err != nil {
		return err
	}
	_, err = verifiedRuntimeImage(dir, digest, filepath.Base(s.opts.GoCompanion))
	return err
}

func validRuntimeImageDigest(digest string) bool {
	if len(digest) != sha256.Size*2 {
		return false
	}
	var decoded [sha256.Size]byte
	_, err := hex.Decode(decoded[:], []byte(digest))
	return err == nil
}

// RuntimeImageDigest identifies a runtime launched from this profile's image store.
func RuntimeImageDigest(profile, executable string) string {
	executable, err := filepath.EvalSymlinks(executable)
	if err != nil {
		return ""
	}
	base := filepath.Join(profile, runtimeImageDir)
	if resolved, err := filepath.EvalSymlinks(base); err == nil {
		base = resolved
	}
	rel, err := filepath.Rel(base, executable)
	generation := filepath.Dir(rel)
	if err != nil || filepath.Dir(generation) != "." {
		return ""
	}
	if digest := filepath.Base(generation); validRuntimeImageDigest(digest) {
		return digest
	}
	if filepath.Base(generation) == runtimeImageCurrentDir {
		if digest, err := fileSHA256Hex(executable); err == nil && validRuntimeImageDigest(digest) {
			return digest
		}
	}
	return ""
}

// activateRuntimeImage publishes a verified staged image at the stable
// <profile>/runtime-images/current/<name> path so macOS TCC permissions
// (Accessibility, Screen Recording, etc.) survive GOrca updates without
// changing executable path on every release.
func activateRuntimeImage(profile, stagedImage, digest string) (string, error) {
	if !validRuntimeImageDigest(digest) {
		return "", errors.New("orcad: invalid runtime image digest")
	}
	cache := filepath.Join(profile, runtimeImageDir)
	if err := os.Mkdir(cache, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	currentDir := filepath.Join(cache, runtimeImageCurrentDir)
	if err := os.Mkdir(currentDir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	if info, err := os.Lstat(currentDir); err != nil || !info.IsDir() {
		return "", fmt.Errorf("not a runtime current directory: %s", currentDir)
	}
	if err := restrictPathOwnerOnly(currentDir, true); err != nil {
		return "", err
	}
	name := filepath.Base(stagedImage)
	if current, _, err := LstatRegularNoSymlink(profile, runtimeImageDir+"/"+runtimeImageCurrentDir+"/"+name); err == nil {
		if got, hashErr := fileSHA256Hex(current); hashErr == nil && got == digest {
			return current, nil
		}
	}

	tmpDir, err := os.MkdirTemp(currentDir, ".activate-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmpDir)
	tmpFile := filepath.Join(tmpDir, name)
	if err := copyRuntimeImage(stagedImage, tmpFile, digest); err != nil {
		return "", err
	}
	target := filepath.Join(currentDir, name)
	if err := replacePrivateFile(tmpFile, target); err != nil {
		return "", err
	}
	return target, nil
}

func verifiedRuntimeImage(profile, digest, name string) (string, error) {
	image, _, err := LstatRegularNoSymlink(profile, runtimeImageDir+"/"+digest+"/"+name)
	// Pre-rename generations still carry the original name. The same pinned digest is mandatory.
	if errors.Is(err, os.ErrNotExist) && (name == "gorcad" || name == "gorcad.exe") {
		image, _, err = LstatRegularNoSymlink(profile, runtimeImageDir+"/"+digest+"/"+strings.TrimPrefix(name, "g"))
	}
	if err != nil {
		return "", err
	}
	got, err := fileSHA256Hex(image)
	if err != nil {
		return "", err
	}
	if got != digest {
		return "", fmt.Errorf("runtime image does not match the packaged executable: %s", image)
	}
	return image, nil
}

// A running daemon can exec itself to start workers after the desktop bundle has been replaced.
func stageRuntimeImage(profile, verifiedSource, digest string) (string, error) {
	cache := filepath.Join(profile, runtimeImageDir)
	if err := os.Mkdir(cache, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	if info, err := os.Lstat(cache); err != nil || !info.IsDir() {
		return "", fmt.Errorf("not a runtime image directory: %s", cache)
	}
	if err := restrictPathOwnerOnly(cache, true); err != nil {
		return "", err
	}
	name := filepath.Base(verifiedSource)
	if image, err := verifiedRuntimeImage(profile, digest, name); !errors.Is(err, os.ErrNotExist) {
		return image, err
	}

	staging, err := os.MkdirTemp(cache, ".stage-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(staging)
	if err := copyRuntimeImage(verifiedSource, filepath.Join(staging, name), digest); err != nil {
		return "", err
	}
	generation := filepath.Join(cache, digest)
	if err := replacePrivateFile(staging, generation); err != nil {
		// Another launcher may have published the same generation first.
		if image, verifyErr := verifiedRuntimeImage(profile, digest, name); verifyErr == nil {
			return image, nil
		}
		return "", err
	}
	return filepath.Join(generation, name), nil
}

// pruneRuntimeImages deletes the staged generations no rollback can need. It
// keeps running, replaced (the one an update rolls back to) and the newest
// other one, which a second desktop may just have staged. Processes run from
// the current directory, which is never touched. Best effort: whatever cannot
// be deleted now is tried again at the next start.
func pruneRuntimeImages(profile, running, replaced string) {
	cache := filepath.Join(profile, runtimeImageDir)
	if info, err := os.Lstat(cache); err != nil || !info.IsDir() {
		return
	}
	entries, err := os.ReadDir(cache)
	if err != nil {
		return
	}
	newest := ""
	var newestAt time.Time
	var old []string
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() || !validRuntimeImageDigest(name) || name == running || name == replaced {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		old = append(old, name)
		if newest == "" || info.ModTime().After(newestAt) {
			newest, newestAt = name, info.ModTime()
		}
	}
	for _, name := range old {
		if name != newest {
			removeRuntimeImage(filepath.Join(cache, name))
		}
	}
}

// removeRuntimeImage deletes one generation, executables first: Windows refuses
// to delete one that still runs, and then the generation stays whole.
func removeRuntimeImage(dir string) {
	for _, name := range []string{"gorcad", "gorcad.exe", "orcad", "orcad.exe"} {
		if err := os.Remove(filepath.Join(dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return
		}
	}
	_ = os.RemoveAll(dir)
}

func companionCLIName() string {
	if runtime.GOOS == "windows" {
		return "gorca.exe"
	}
	return "gorca"
}

func verifiedCompanionCLIImage(profile, runtimeDigest string) (string, string, error) {
	if !validRuntimeImageDigest(runtimeDigest) {
		return "", "", errors.New("orcad: invalid runtime image digest")
	}
	digestPath, _, err := LstatRegularNoSymlink(profile, runtimeImageDir+"/"+runtimeDigest+"/"+companionCLIDigestFile)
	if err != nil {
		return "", "", err
	}
	rawDigest, err := os.ReadFile(digestPath)
	if err != nil {
		return "", "", err
	}
	cliDigest := strings.TrimSpace(string(rawDigest))
	if !validRuntimeImageDigest(cliDigest) {
		return "", "", errors.New("orcad: invalid companion CLI digest")
	}
	name := companionCLIName()
	cliPath, _, err := LstatRegularNoSymlink(profile, runtimeImageDir+"/"+runtimeDigest+"/"+name)
	if errors.Is(err, os.ErrNotExist) {
		cliPath, _, err = LstatRegularNoSymlink(profile, runtimeImageDir+"/"+runtimeDigest+"/"+strings.TrimPrefix(name, "g"))
	}
	if err != nil {
		return "", "", err
	}
	got, err := fileSHA256Hex(cliPath)
	if err != nil {
		return "", "", err
	}
	if got != cliDigest {
		return "", "", fmt.Errorf("companion CLI image does not match sealed digest: %s", cliPath)
	}
	return cliPath, cliDigest, nil
}

func stageCompanionCLIImage(profile, verifiedSource, runtimeDigest, cliDigest string) (string, error) {
	if !validRuntimeImageDigest(runtimeDigest) || !validRuntimeImageDigest(cliDigest) {
		return "", errors.New("orcad: invalid runtime or companion CLI digest")
	}
	if existing, gotDigest, err := verifiedCompanionCLIImage(profile, runtimeDigest); err == nil && gotDigest == cliDigest {
		return existing, nil
	}
	genDir := filepath.Join(profile, runtimeImageDir, runtimeDigest)
	if info, err := os.Lstat(genDir); err != nil || !info.IsDir() {
		return "", fmt.Errorf("runtime generation directory unavailable: %s", genDir)
	}
	name := companionCLIName()
	tmpDir, err := os.MkdirTemp(genDir, ".cli-stage-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmpDir)
	tmpBin := filepath.Join(tmpDir, name)
	if err := copyRuntimeImage(verifiedSource, tmpBin, cliDigest); err != nil {
		return "", err
	}
	targetBin := filepath.Join(genDir, name)
	if err := replacePrivateFile(tmpBin, targetBin); err != nil {
		if existing, gotDigest, vErr := verifiedCompanionCLIImage(profile, runtimeDigest); vErr == nil && gotDigest == cliDigest {
			return existing, nil
		}
		return "", err
	}
	if err := WritePrivateFileAtomic(filepath.Join(genDir, companionCLIDigestFile), []byte(cliDigest+"\n")); err != nil {
		return "", err
	}
	return targetBin, nil
}

func stageConPTYAssets(profile, sourceDir, runtimeDigest, dllDigest, openConsoleDigest string) error {
	if !validRuntimeImageDigest(runtimeDigest) || !validRuntimeImageDigest(dllDigest) || !validRuntimeImageDigest(openConsoleDigest) {
		return errors.New("orcad: invalid ConPTY asset digest")
	}
	genDir := filepath.Join(profile, runtimeImageDir, runtimeDigest)
	if info, err := os.Lstat(genDir); err != nil || !info.IsDir() {
		return fmt.Errorf("runtime generation directory unavailable: %s", genDir)
	}
	if err := syncConPTYDir(sourceDir, filepath.Join(genDir, "conpty"), dllDigest, openConsoleDigest); err != nil {
		return err
	}
	return WritePrivateFileAtomic(filepath.Join(genDir, conptyDigestFile), []byte(dllDigest+"\n"+openConsoleDigest+"\n"))
}

// activateStagedConPTYAssets publishes the ConPTY assets staged with a runtime
// generation next to current/orcad. Restarts that launch a staged digest skip
// the packaged bundle, so without this the runtime falls back to the inbox
// kernel32 ConPTY, which drops Kitty keyboard, OSC 5522 paste and OSC 7 ST.
func activateStagedConPTYAssets(profile, runtimeDigest string) error {
	if !validRuntimeImageDigest(runtimeDigest) {
		return errors.New("orcad: invalid runtime image digest")
	}
	genDir := filepath.Join(profile, runtimeImageDir, runtimeDigest)
	sourceDir := filepath.Join(genDir, "conpty")
	if info, err := os.Lstat(sourceDir); err != nil || !info.IsDir() {
		return nil // a generation packaged without ConPTY assets
	}
	var dllDigest, openConsoleDigest string
	if raw, err := os.ReadFile(filepath.Join(genDir, conptyDigestFile)); err == nil {
		fields := strings.Fields(string(raw))
		if len(fields) != 2 {
			return errors.New("orcad: invalid ConPTY digest file")
		}
		dllDigest, openConsoleDigest = fields[0], fields[1]
	} else if errors.Is(err, os.ErrNotExist) {
		// Generations staged before the digest file existed: their assets were
		// copied with digest verification into this owner-only directory.
		if dllDigest, err = fileSHA256Hex(filepath.Join(sourceDir, "conpty.dll")); err != nil {
			return err
		}
		if openConsoleDigest, err = fileSHA256Hex(filepath.Join(sourceDir, "OpenConsole.exe")); err != nil {
			return err
		}
	} else {
		return err
	}
	return activateConPTYAssets(profile, sourceDir, dllDigest, openConsoleDigest)
}

func activateConPTYAssets(profile, sourceDir, dllDigest, openConsoleDigest string) error {
	if sourceDir == "" || !validRuntimeImageDigest(dllDigest) || !validRuntimeImageDigest(openConsoleDigest) {
		return nil
	}
	currentDir := filepath.Join(profile, runtimeImageDir, runtimeImageCurrentDir)
	if info, err := os.Lstat(currentDir); err != nil || !info.IsDir() {
		return fmt.Errorf("runtime current directory unavailable: %s", currentDir)
	}
	return syncConPTYDir(sourceDir, filepath.Join(currentDir, "conpty"), dllDigest, openConsoleDigest)
}

func syncConPTYDir(sourceDir, targetDir, dllDigest, openConsoleDigest string) error {
	if err := os.MkdirAll(targetDir, 0o700); err != nil {
		return err
	}
	_ = restrictPathOwnerOnly(targetDir, true)
	for _, pair := range [][2]string{
		{"conpty.dll", dllDigest},
		{"OpenConsole.exe", openConsoleDigest},
	} {
		name, want := pair[0], pair[1]
		dst := filepath.Join(targetDir, name)
		if got, err := fileSHA256Hex(dst); err == nil && got == want {
			continue
		}
		tmpDir, err := os.MkdirTemp(targetDir, ".conpty-stage-")
		if err != nil {
			return err
		}
		tmpFile := filepath.Join(tmpDir, name)
		err = copyRuntimeImage(filepath.Join(sourceDir, name), tmpFile, want)
		if err == nil {
			err = replacePrivateFile(tmpFile, dst)
		}
		_ = os.RemoveAll(tmpDir)
		if err != nil {
			// On Windows a running orcad may still hold the same conpty.dll open;
			// succeed if the destination already matches the desired digest.
			if got, hErr := fileSHA256Hex(dst); hErr == nil && got == want {
				continue
			}
			return err
		}
	}
	return nil
}

func copyRuntimeImage(source, target, digest string) error {
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o700)
	if err != nil {
		return err
	}
	h := sha256.New()
	_, copyErr := io.Copy(io.MultiWriter(out, h), in)
	if copyErr == nil && hex.EncodeToString(h.Sum(nil)) != digest {
		copyErr = errors.New("packaged runtime changed during staging")
	}
	if copyErr == nil {
		copyErr = out.Sync()
	}
	return errors.Join(copyErr, out.Close())
}

// DesktopSourceFile, beside a runtime image, records the GOrca desktop that made it (device and
// file number): orcad takes an installed desktop for its app only when it is that one.
const DesktopSourceFile = "desktop-source.json"

// recordDesktopSource writes which desktop (this process) activated the image at image.
func recordDesktopSource(image string) {
	self, err := os.Executable()
	if err != nil {
		return
	}
	if real, err := filepath.EvalSymlinks(self); err == nil {
		self = real
	}
	id, err := FileIDOf(self)
	if err != nil {
		return
	}
	b, _ := json.Marshal(map[string]any{"path": self, "dev": id.Dev, "ino": id.Ino})
	_ = WritePrivateFileAtomic(filepath.Join(filepath.Dir(image), DesktopSourceFile), b)
}

// ReadDesktopSource is the desktop recorded beside the runtime image orcadPath runs from.
func ReadDesktopSource(orcadPath string) (FileID, bool) {
	var rec struct {
		Dev uint64 `json:"dev"`
		Ino uint64 `json:"ino"`
	}
	data, err := os.ReadFile(filepath.Join(filepath.Dir(orcadPath), DesktopSourceFile))
	if err != nil || json.Unmarshal(data, &rec) != nil || rec.Ino == 0 {
		return FileID{}, false
	}
	return FileID{Dev: rec.Dev, Ino: rec.Ino}, true
}
