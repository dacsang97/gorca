package orcad

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const runtimeImageDir = "runtime-images"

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
	_, err = stageRuntimeImage(dir, s.opts.GoCompanion, bundle.RuntimeImageSHA256)
	return err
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
	rel, err := filepath.Rel(filepath.Join(profile, runtimeImageDir), executable)
	generation := filepath.Dir(rel)
	if err != nil || filepath.Dir(generation) != "." {
		return ""
	}
	if digest := filepath.Base(generation); validRuntimeImageDigest(digest) {
		return digest
	}
	return ""
}

func verifiedRuntimeImage(profile, digest, name string) (string, error) {
	image, _, err := LstatRegularNoSymlink(profile, runtimeImageDir+"/"+digest+"/"+name)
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
	if err := os.Rename(staging, generation); err != nil {
		// Another launcher may have published the same generation first.
		if image, verifyErr := verifiedRuntimeImage(profile, digest, name); verifyErr == nil {
			return image, nil
		}
		return "", err
	}
	return filepath.Join(generation, name), nil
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
