package paired

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
)

// Revocation takes effect immediately in the registry. Retry the remote
// notification after reconnects, preserving entries for other accounts.
func (c *relayControl) flushRevocations() {
	r := c.host.opts.Registry
	path := filepath.Join(r.root, RelayRevokeOutboxFileName)
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for c.ctx.Err() == nil {
		var queue []json.RawMessage
		raw, err := os.ReadFile(path)
		if err == nil && json.Unmarshal(raw, &queue) == nil {
			for _, item := range queue {
				var entry struct {
					relayBinding
					ReqID string `json:"reqId"`
				}
				if json.Unmarshal(item, &entry) != nil || entry.Host != c.hostID || entry.Owner != c.owner || entry.ReqID == "" || entry.Device == "" {
					continue
				}
				if _, err = c.request(c.ctx, map[string]any{"type": "device-revoke", "reqId": entry.ReqID, "relayDeviceId": entry.Device}, "device-revoked"); err != nil {
					break
				}
				r.removeRevocation(path, entry.ReqID)
			}
		}
		select {
		case <-c.ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (r *DeviceRegistry) removeRevocation(path, id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	raw, err := os.ReadFile(path)
	var items []json.RawMessage
	if err != nil || json.Unmarshal(raw, &items) != nil {
		return
	}
	for i, item := range items {
		var entry struct{ ReqID string }
		if json.Unmarshal(item, &entry) == nil && entry.ReqID == id {
			data, err := json.Marshal(append(items[:i], items[i+1:]...))
			if err == nil {
				_ = orcad.WritePrivateFileAtomic(path, data)
			}
			return
		}
	}
}
