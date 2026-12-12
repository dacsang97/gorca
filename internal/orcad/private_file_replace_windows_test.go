package orcad

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestWritePrivateFileAtomicWindowsRetry(t *testing.T) {
	for _, tc := range []struct {
		name         string
		renameErrors []error
		replaceAt    int
		wantErr      error
		wantContents string
		wantAttempts int
	}{
		{
			name: "recovers on last attempt",
			renameErrors: []error{
				windows.ERROR_SHARING_VIOLATION, windows.ERROR_LOCK_VIOLATION,
				windows.ERROR_SHARING_VIOLATION, windows.ERROR_LOCK_VIOLATION, windows.ERROR_SHARING_VIOLATION,
			},
			wantContents: "pending registry", wantAttempts: 6,
		},
		{
			name: "returns last error when exhausted",
			renameErrors: []error{
				windows.ERROR_SHARING_VIOLATION, windows.ERROR_SHARING_VIOLATION, windows.ERROR_LOCK_VIOLATION,
				windows.ERROR_SHARING_VIOLATION, windows.ERROR_SHARING_VIOLATION, windows.ERROR_LOCK_VIOLATION,
			},
			wantErr: windows.ERROR_LOCK_VIOLATION, wantContents: "old registry", wantAttempts: 6,
		},
		{
			name:         "does not retry access denied",
			renameErrors: []error{windows.ERROR_ACCESS_DENIED},
			wantErr:      windows.ERROR_ACCESS_DENIED, wantContents: "old registry", wantAttempts: 1,
		},
		{
			name:         "stops on missing source after a transient failure",
			renameErrors: []error{windows.ERROR_LOCK_VIOLATION, windows.ERROR_FILE_NOT_FOUND},
			wantErr:      windows.ERROR_FILE_NOT_FOUND, wantContents: "old registry", wantAttempts: 2,
		},
		{
			name: "does not publish over a replacement before the last attempt",
			renameErrors: []error{
				windows.ERROR_SHARING_VIOLATION, windows.ERROR_SHARING_VIOLATION, windows.ERROR_SHARING_VIOLATION,
				windows.ERROR_SHARING_VIOLATION, windows.ERROR_SHARING_VIOLATION,
			},
			replaceAt: 5, wantErr: errPrivateReplaceTargetChanged, wantContents: "new registry", wantAttempts: 5,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			target := filepath.Join(dir, "devices.json")
			if err := WritePrivateFileAtomic(target, []byte("old registry")); err != nil {
				t.Fatal(err)
			}

			attempts, pauses := 0, 0
			err := writePrivateFileAtomic(target, []byte("pending registry"), func(source, target string) error {
				return retryPrivateFileReplace(source, target, func(old, new string) error {
					attempts++
					if attempts <= len(tc.renameErrors) {
						return &os.LinkError{Op: "rename", Old: old, New: new, Err: tc.renameErrors[attempts-1]}
					}
					return os.Rename(old, new)
				}, func(time.Duration) {
					pauses++
					if pauses == tc.replaceAt {
						if err := WritePrivateFileAtomic(target, []byte("new registry")); err != nil {
							t.Fatal(err)
						}
					}
				})
			})
			if !errors.Is(err, tc.wantErr) || attempts != tc.wantAttempts {
				t.Fatalf("publish attempts = %d, error = %v; want %d, %v", attempts, err, tc.wantAttempts, tc.wantErr)
			}
			wantPauses := tc.wantAttempts - 1
			if tc.replaceAt != 0 {
				wantPauses = tc.replaceAt
			}
			if pauses != wantPauses {
				t.Fatalf("backoff pauses = %d; want %d", pauses, wantPauses)
			}
			if data, err := os.ReadFile(target); err != nil || string(data) != tc.wantContents {
				t.Fatalf("published contents = %q, error = %v; want %q", data, err, tc.wantContents)
			}
			entries, err := os.ReadDir(dir)
			if err != nil || len(entries) != 1 || entries[0].Name() != filepath.Base(target) {
				t.Fatalf("staged file leaked: directory entries = %v, error = %v", entries, err)
			}
		})
	}
}
