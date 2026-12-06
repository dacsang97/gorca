package orcarpc

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/dacsang97/gorca/internal/orcad"
)

// RemoveSavedRemote forgets a direct remote without revoking its host-side grant.
// Orca-managed transports must be removed through their owning app.
func RemoveSavedRemote(root, id string) error {
	if id == "" {
		return errors.New("A remote machine ID is required")
	}
	addRemoteMu.Lock()
	defer addRemoteMu.Unlock()
	dir, err := os.OpenRoot(root)
	if err != nil {
		return errors.New("Cannot open the Orca machine catalog")
	}
	defer dir.Close()
	const file = "orca-environments.json"
	const overlay = "orca-environment-sidecar.json"
	registry, err := readRemoteFile(dir, file)
	if err != nil {
		return err
	}
	sidecar, err := readRemoteFile(dir, overlay)
	if err != nil {
		return err
	}
	catalog, err := decodeSavedRemotes(registry, sidecar)
	if err != nil {
		return err
	}
	if _, err := catalog.Resolve(id); err != nil {
		return errors.New("This machine cannot be removed here; use the app that manages its connection")
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(registry, &doc); err != nil {
		return err
	}
	var records []json.RawMessage
	if err := json.Unmarshal(doc["environments"], &records); err != nil {
		return err
	}
	for i, raw := range records {
		var entry struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(raw, &entry) != nil || entry.ID != id {
			continue
		}
		records = append(records[:i], records[i+1:]...)
		doc["environments"], err = json.Marshal(records)
		if err != nil {
			return err
		}
		data, err := json.Marshal(doc)
		if err != nil {
			return err
		}
		current, err := readRemoteFile(dir, file)
		if err != nil {
			return err
		}
		currentOverlay, err := readRemoteFile(dir, overlay)
		if err != nil {
			return err
		}
		if !bytes.Equal(current, registry) || !bytes.Equal(currentOverlay, sidecar) {
			return errors.New("Orca machine catalog changed; try again")
		}
		return orcad.WritePrivateFileAtomic(filepath.Join(root, file), data)
	}
	return errors.New("Saved machine not found")
}
