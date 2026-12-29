//go:build !windows

package sshhost

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

func TestDeployInstallsTheServerOnceAndReadsItsAnswer(t *testing.T) {
	home := useFakeSSH(t)
	dir := t.TempDir()
	t.Setenv(ServersVariable, dir)
	write := func(answer string) {
		script := "#!/bin/sh\necho noise\necho '" + servePrefix + answer + "'\necho \"$@\" > \"$HOME/args\"\n"
		if err := os.WriteFile(filepath.Join(dir, "gorcad-"+runtime.GOOS+"-"+runtime.GOARCH), []byte(script), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"port":4321,"link":"orca://pair"}`)
	s := open(t, nil, 0, 0)
	copies := 0
	steps := Steps{Deploying: func(p int) {
		if p == 0 {
			copies++
		}
	}, Starting: func() {}}
	for range 2 {
		got, err := s.Deploy(t.Context(), &Servers{Dir: t.TempDir()}, 4000, "it's me", steps)
		if err != nil || got != (Served{Port: 4321, Link: "orca://pair"}) {
			t.Fatalf("Deploy = %+v, %v", got, err)
		}
	}
	if copies != 1 {
		t.Fatalf("the server was copied %d times", copies)
	}
	args, _ := os.ReadFile(filepath.Join(home, "args"))
	if want := ServeFlag + " -data-dir " + home + "/" + remoteDir + "/profile -port 4000 -device it's me\n"; string(args) != want {
		t.Fatalf("started with %q, want %q", args, want)
	}
	write(`{"port":0,"error":"no luck"}`)
	if _, err := s.Deploy(t.Context(), &Servers{Dir: t.TempDir()}, 4000, "", steps); err == nil || err.Error() != "no luck" {
		t.Fatalf("the host's failure came as %v", err)
	}
	if copies != 2 {
		t.Fatal("a new version was not copied")
	}
}

func TestServersComeFromTheReleaseAndAreChecked(t *testing.T) {
	packed, err := (&Servers{Dir: t.TempDir()}).pack(os.Args[0], "x")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(packed.path)
	sum := sha256.Sum256(raw)
	digest, downloads := hex.EncodeToString(sum[:]), 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/tags/") {
			_ = json.NewEncoder(w).Encode(map[string]any{"assets": []any{map[string]any{
				"name": AssetName("9.9.9", "linux-riscv64"), "digest": "sha256:" + digest, "size": len(raw), "browser_download_url": "http://" + r.Host + "/file",
			}}})
			return
		}
		downloads++
		_, _ = w.Write(raw)
	}))
	defer srv.Close()
	servers := func(dir string) *Servers { return &Servers{Dir: dir, client: srv.Client(), api: srv.URL + "/tags/v"} }
	if _, err := servers(t.TempDir()).For(t.Context(), "linux", "riscv64"); err == nil || !strings.Contains(err.Error(), ServersVariable) {
		t.Fatalf("a development build gave %v", err)
	}
	ReleaseVersion = "9.9.9"
	t.Cleanup(func() { ReleaseVersion = "" })
	dir := t.TempDir()
	for range 2 {
		got, err := servers(dir).For(t.Context(), "linux", "riscv64")
		if err != nil || got.Digest != packed.Digest {
			t.Fatalf("For = %+v, %v", got, err)
		}
	}
	if downloads != 1 {
		t.Fatalf("downloaded %d times", downloads)
	}
	if _, err := servers(dir).For(t.Context(), "plan9", "amd64"); !AsFailure(err).Permanent {
		t.Fatalf("a platform the release lacks gave %v", err)
	}
	digest = strings.Repeat("0", 64)
	if _, err := servers(t.TempDir()).For(t.Context(), "linux", "riscv64"); err == nil || !strings.Contains(err.Error(), "damaged") {
		t.Fatalf("another file than the release's gave %v", err)
	}
}

func TestDestinationLeavesTheRestToTheSSHConfig(t *testing.T) {
	for _, tt := range []struct {
		in   orcarpc.SSHTarget
		want string
	}{
		{orcarpc.SSHTarget{Host: "box", Port: 22}, "-- box"},
		{orcarpc.SSHTarget{Host: "10.0.0.2", ConfigHost: "box", Port: 2222, Username: "dev"}, "-p 2222 -l dev -- box"},
		{orcarpc.SSHTarget{Host: "box", IdentityFile: "/k", ProxyCommand: "nc %h %p", JumpHost: "me@hop"}, "-i /k -o ProxyCommand=nc %h %p -o ProxyJump=me@hop -- box"},
	} {
		if got := strings.Join(destinationArgs(tt.in), " "); got != tt.want {
			t.Errorf("%+v: %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestConfigHostsFollowsIncludesAndSkipsPatterns(t *testing.T) {
	home := t.TempDir()
	ssh := filepath.Join(home, ".ssh")
	if err := os.MkdirAll(filepath.Join(ssh, "conf.d"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{
		"config":        "Include conf.d/*\n# note\nHost box \"other box\"\n  HostName = 10.0.0.2\n  Port 2222\n  User dev\nHost *\n  User nobody\nHost box\n  User late\nMatch all\n  User x\n",
		"conf.d/a.conf": "Host work !not *.dev\n\tHostname %h.example\n",
	} {
		if err := os.WriteFile(filepath.Join(ssh, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want := []orcarpc.SSHConfigHost{
		{Alias: "work", Host: "work.example"},
		{Alias: "box", Host: "10.0.0.2", Port: 2222, Username: "dev"},
		{Alias: "other box", Host: "10.0.0.2", Port: 2222, Username: "dev"},
	}
	if got := configHosts(filepath.Join(ssh, "config"), home); !reflect.DeepEqual(got, want) {
		t.Fatalf("hosts = %+v", got)
	}
}
