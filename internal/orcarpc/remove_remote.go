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
func RemoveSavedRemote(root, id string) error { return removeSavedRemote(root, id, false) }

// ForgetSavedRemote also forgets a link this app cannot use, such as one that needs an
// Orca-managed transport, along with the state saved beside it. It is for a catalog this app
// alone owns: in a catalog shared with Orca Desktop that link still belongs to Orca.
func ForgetSavedRemote(root, id string) error { return removeSavedRemote(root, id, true) }

func removeSavedRemote(root, id string, unusable bool) error {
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
	if _, err := catalog.Resolve(id); err != nil && !(unusable && catalog.has(id)) {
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
		if err := orcad.WritePrivateFileAtomic(filepath.Join(root, file), data); err != nil {
			return err
		}
		// The link is gone; state left beside it would only be an orphan, so a failure here is not one.
		if cleaned, ok := withoutSidecarEntry(sidecar, id); ok {
			_ = orcad.WritePrivateFileAtomic(filepath.Join(root, overlay), cleaned)
		}
		return nil
	}
	return errors.New("Saved machine not found")
}

// withoutSidecarEntry is the sidecar without id's entry; ok is false when it holds none.
func withoutSidecarEntry(sidecar []byte, id string) ([]byte, bool) {
	var doc map[string]json.RawMessage
	var entries map[string]json.RawMessage
	if sidecar == nil || json.Unmarshal(sidecar, &doc) != nil || json.Unmarshal(doc["entries"], &entries) != nil {
		return nil, false
	}
	if _, ok := entries[id]; !ok {
		return nil, false
	}
	delete(entries, id)
	raw, err := json.Marshal(entries)
	if err != nil {
		return nil, false
	}
	doc["entries"] = raw
	data, err := json.Marshal(doc)
	return data, err == nil
}
