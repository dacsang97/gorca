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

// A running daemon can exec itself to start workers after the desktop bundle has been replaced.
func stageRuntimeImage(profile, verifiedSource, digest string) (string, error) {
	cache := filepath.Join(profile, "runtime-images")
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
	verify := func() (string, error) {
		image, _, err := LstatRegularNoSymlink(cache, digest+"/"+name)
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
	if image, err := verify(); !errors.Is(err, os.ErrNotExist) {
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
		if image, verifyErr := verify(); verifyErr == nil {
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
