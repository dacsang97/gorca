package orcarpc

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
)

// SetSavedRemoteEndpoint changes where a saved server is reached, as when the local end of its
// tunnel had to move to another port. Its identity and credentials stay.
func SetSavedRemoteEndpoint(root, id, endpoint string) error {
	addRemoteMu.Lock()
	defer addRemoteMu.Unlock()
	dir, err := os.OpenRoot(root)
	if err != nil {
		return errors.New("Cannot open the Orca machine catalog")
	}
	defer dir.Close()
	const file = "orca-environments.json"
	registry, err := readRemoteFile(dir, file)
	if err != nil {
		return err
	}
	var doc map[string]json.RawMessage
	var records []json.RawMessage
	if registry == nil || json.Unmarshal(registry, &doc) != nil || json.Unmarshal(doc["environments"], &records) != nil {
		return errors.New("Unreadable Orca server catalog")
	}
	for i, raw := range records {
		var record map[string]json.RawMessage
		var recordID string
		if json.Unmarshal(raw, &record) != nil || json.Unmarshal(record["id"], &recordID) != nil || recordID != id {
			continue
		}
		var endpoints []map[string]json.RawMessage
		if json.Unmarshal(record["endpoints"], &endpoints) != nil || len(endpoints) != 1 {
			return errors.New("This machine's connection cannot be changed here")
		}
		if endpoints[0]["endpoint"], err = json.Marshal(endpoint); err != nil {
			return err
		}
		if record["endpoints"], err = json.Marshal(endpoints); err != nil {
			return err
		}
		if record["updatedAt"], err = json.Marshal(time.Now().UnixMilli()); err != nil {
			return err
		}
		if records[i], err = json.Marshal(record); err != nil {
			return err
		}
		if doc["environments"], err = json.Marshal(records); err != nil {
			return err
		}
		data, err := json.Marshal(doc)
		if err != nil {
			return err
		}
		if current, err := readRemoteFile(dir, file); err != nil {
			return err
		} else if !bytes.Equal(current, registry) {
			return errors.New("Orca machine catalog changed; try again")
		}
		return orcad.WritePrivateFileAtomic(filepath.Join(root, file), data)
	}
	return errors.New("Saved machine not found")
}
