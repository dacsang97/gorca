package sshhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// remoteDir holds GOrca's server on the host, apart from a GOrca the host may run itself.
const remoteDir = ".gorca/ssh-server"

// platform is what a host runs, in Go's names.
type platform struct{ os, arch, home string }

func (p platform) String() string { return p.os + "/" + p.arch }

func (s *Session) platform(ctx context.Context) (platform, error) {
	out, err := s.Run(ctx, `uname -s; uname -m; printf '%s\n' "$HOME"`)
	if err != nil {
		return platform{}, err
	}
	lines := strings.Split(out, "\n")
	if len(lines) != 3 || !strings.HasPrefix(lines[2], "/") {
		return platform{}, permanent("GOrca could not tell what this host runs. It needs Linux or macOS.")
	}
	p := platform{home: lines[2]}
	switch lines[0] {
	case "Linux":
		p.os = "linux"
	case "Darwin":
		p.os = "darwin"
	}
	switch lines[1] {
	case "x86_64", "amd64":
		p.arch = "amd64"
	case "aarch64", "arm64":
		p.arch = "arm64"
	}
	if p.os == "" || p.arch == "" {
		return platform{}, permanent(fmt.Sprintf("GOrca’s server does not run on this host (%s %s). It needs Linux or macOS on x64 or ARM64.", lines[0], lines[1]))
	}
	return p, nil
}

// Steps are told how far Deploy is.
type Steps struct {
	Deploying func(percent int)
	Starting  func()
}

// Deploy sees that the host has GOrca's server and that it runs, preferably on port, and returns
// how to reach it. device is the one this computer paired as before, if it did.
func (s *Session) Deploy(ctx context.Context, servers *Servers, port int, device string, steps Steps) (Served, error) {
	p, err := s.platform(ctx)
	if err != nil {
		return Served{}, err
	}
	server, err := servers.For(ctx, p.os, p.arch)
	if err != nil {
		return Served{}, err
	}
	base := p.home + "/" + remoteDir
	dir := base + "/bin/" + server.Digest[:16]
	program := dir + "/gorcad"
	if out, err := s.Run(ctx, "[ -x "+quote(program)+" ] && echo present || echo missing"); err != nil {
		return Served{}, err
	} else if out != "present" {
		if err := s.install(ctx, server, dir, steps.Deploying); err != nil {
			return Served{}, err
		}
	}
	steps.Starting()
	out, err := s.Run(ctx, fmt.Sprintf("%s %s -data-dir %s -port %d -device %s", quote(program), ServeFlag, quote(base+"/profile"), port, quote(device)))
	if err != nil {
		return Served{}, err
	}
	for line := range strings.SplitSeq(out, "\n") {
		if raw, ok := strings.CutPrefix(line, servePrefix); ok {
			var res Served
			if err := json.Unmarshal([]byte(raw), &res); err != nil {
				return res, err
			}
			if res.Error != "" {
				return res, errors.New(res.Error)
			}
			return res, nil
		}
	}
	return Served{}, errors.New("GOrca’s server on the host gave no answer")
}

// install copies the server beside the ones before it, which may still run.
func (s *Session) install(ctx context.Context, server Server, dir string, progress func(int)) error {
	if progress != nil {
		progress(0)
	}
	if out, err := s.Run(ctx, "umask 077; mkdir -p "+quote(dir)+" && command -v gzip"); err != nil {
		return fmt.Errorf("could not prepare %s on the host: %s", dir, lastReason(out+"\n"+err.Error()))
	}
	r, err := server.open()
	if err != nil {
		return err
	}
	defer r.Close()
	part := dir + "/gorcad.part"
	if err := s.upload(ctx, "umask 077; gzip -dc > "+quote(part), r, server.size, progress); err != nil {
		return fmt.Errorf("could not copy GOrca’s server to the host: %w", err)
	}
	// Named only once it is whole. Three versions stay, as an older one may still hold terminals.
	_, err = s.Run(ctx, fmt.Sprintf(`f=%s
if command -v sha256sum >/dev/null; then sum=$(sha256sum "$f"); elif command -v shasum >/dev/null; then sum=$(shasum -a 256 "$f"); else sum=%s; fi
[ "${sum%%%% *}" = %s ] || { rm -f "$f"; echo "the copy is damaged; connect again"; exit 1; }
chmod 700 "$f" && mv -f "$f" %s || exit 1
cd %s/.. && ls -t | tail -n +4 | while IFS= read -r old; do rm -rf "./$old"; done`,
		quote(part), server.Digest, server.Digest, quote(dir+"/gorcad"), quote(dir)))
	return err
}
