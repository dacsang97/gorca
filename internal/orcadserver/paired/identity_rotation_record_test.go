package paired

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Rotating drops every paired device, so each rotation must leave a record of
// the process and call path that did it, beside the backup and in the log.
func TestIdentityRotationRecordsWhoRotated(t *testing.T) {
	root := t.TempDir()
	if _, err := LoadOrCreateHostIdentity(root); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "orcad-go.log"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := RotateHostIdentityUnderLock(root, ""); err != nil {
		t.Fatal(err)
	}
	backups, _ := filepath.Glob(filepath.Join(root, "orca-identity-backups", "*", "rotation.json"))
	if len(backups) != 1 {
		t.Fatalf("rotation records: %v", backups)
	}
	raw, _ := os.ReadFile(backups[0])
	var rec struct {
		By struct {
			PID    int      `json:"pid"`
			Caller []string `json:"caller"`
		} `json:"by"`
	}
	if err := json.Unmarshal(raw, &rec); err != nil || rec.By.PID != os.Getpid() || len(rec.By.Caller) == 0 ||
		!strings.Contains(strings.Join(rec.By.Caller, " "), "RotateHostIdentityUnderLock") {
		t.Fatalf("rotation record does not name the rotating process: %s", raw)
	}
	logged, _ := os.ReadFile(filepath.Join(root, "orcad-go.log"))
	if !strings.Contains(string(logged), `"event":"host_identity_rotated"`) {
		t.Fatalf("rotation missing from orcad-go.log: %s", logged)
	}
}
