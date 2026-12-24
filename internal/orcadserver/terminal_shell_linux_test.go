//go:build linux

package orcadserver

import (
	"os"
	"strconv"
	"testing"
)

func TestPasswdShell(t *testing.T) {
	db := "root:x:0:0:root:/root:/bin/bash\n" +
		"alice:x:1000:1000:Alice,,,:/home/alice:/usr/bin/zsh\r\n" +
		"short:x:1001:1001\n" +
		"nologin:x:1002:1002::/nonexistent:\n"
	for uid, want := range map[string]string{"0": "/bin/bash", "1000": "/usr/bin/zsh", "1001": "", "1002": "", "4242": ""} {
		if got := passwdShell(db, uid); got != want {
			t.Errorf("passwdShell(uid %s) = %q, want %q", uid, got, want)
		}
	}
}

func TestDefaultLoginShellLookupMatchesThePasswdFile(t *testing.T) {
	data, err := os.ReadFile("/etc/passwd")
	if err != nil {
		t.Skipf("no /etc/passwd to compare with: %v", err)
	}
	want := passwdShell(string(data), strconv.Itoa(os.Getuid()))
	if want == "" {
		t.Skipf("uid %d has no shell in /etc/passwd (a directory-service or bare container account)", os.Getuid())
	}
	got, err := defaultLoginShellLookup()
	if err != nil || got != want {
		t.Fatalf("defaultLoginShellLookup() = %q, %v; /etc/passwd says %q", got, err, want)
	}
}
