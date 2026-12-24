package orcadserver

import (
	"errors"
	"os"
	"path/filepath"
)

// threadHomeRequest is what folderWorkspace.create takes as projectGroupId to
// ask for the profile's Home, as Orca does: a request, never a stored group ID.
const threadHomeRequest = "orca:thread-home"

// ensureThreadHome makes <root>/profiles/<profile>/threads/home and returns it.
func ensureThreadHome(root, profileID string) (string, error) {
	if profileID == "" || !isValidSafeIdentifier(profileID) {
		return "", errors.New("no profile is open")
	}
	home := filepath.Join(root, "profiles", profileID, "threads", "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		return "", err
	}
	return home, nil
}
