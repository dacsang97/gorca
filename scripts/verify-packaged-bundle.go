//go:build ignore

package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/dacsang97/gorca/internal/orcad"
)

func main() {
	bundleDir := flag.String("bundle-dir", "", "Path to the packaged orcad directory to verify")
	target := flag.String("target", "", "Optional target platform in GOOS-GOARCH form (defaults to host)")
	deb := flag.String("deb", "", "Path to the Linux .deb package to verify (its gorcad bundle, desktop entry, icons, dependencies and ownership)")
	desktopDigest := flag.String("desktop-digest", "", "With -deb: the digest (scripts/desktop-digest.go) the desktop executable in the package must have")
	flag.Parse()

	if *deb != "" {
		if *bundleDir != "" || *target != "" {
			fmt.Fprintln(os.Stderr, "verify-packaged-bundle: -deb cannot be combined with -bundle-dir or -target")
			os.Exit(2)
		}
		if err := verifyDeb(*deb, strings.ToLower(strings.TrimSpace(*desktopDigest))); err != nil {
			fmt.Fprintf(os.Stderr, "verify-packaged-bundle: FAILED: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("Verified Linux package %s\n", *deb)
		return
	}

	if *bundleDir == "" {
		fmt.Fprintln(os.Stderr, "verify-packaged-bundle: -bundle-dir is required")
		os.Exit(2)
	}
	targetOS, targetArch := runtime.GOOS, runtime.GOARCH
	if trimmed := strings.TrimSpace(*target); trimmed != "" {
		parts := strings.SplitN(trimmed, "-", 2)
		if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
			fmt.Fprintf(os.Stderr, "verify-packaged-bundle: invalid -target %q (expected GOOS-GOARCH)\n", trimmed)
			os.Exit(2)
		}
		targetOS, targetArch = parts[0], parts[1]
	}
	b, err := orcad.VerifyPackagedOrcadForTarget(*bundleDir, targetOS, targetArch)
	if err != nil {
		fmt.Fprintf(os.Stderr, "verify-packaged-bundle: FAILED: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("Verified packaged Go orcad (%s-%s) at %s\n", targetOS, targetArch, b.Dir)
}

const installDir = "opt/gorca"

// verifyDeb unpacks the package of the GOrca desktop for linux-amd64 and checks what the release
// relies on: the sealed gorcad bundle in /opt/gorca/gorcad, the desktop executable (an ELF image
// whose digest is the one orcad was built to accept), the pinned libghostty, the desktop entry and
// icons a launcher shows, the package's dependencies, and that root owns, and nobody else can write,
// everything in /opt/gorca (what makes orcad trust the installed desktop).
func verifyDeb(debPath, desktopDigest string) error {
	raw, err := os.ReadFile(debPath)
	if err != nil {
		return err
	}
	members, err := readAr(raw)
	if err != nil {
		return err
	}
	if string(members["debian-binary"]) != "2.0\n" {
		return fmt.Errorf("debian-binary is %q, want \"2.0\\n\"", members["debian-binary"])
	}

	control, err := controlFile(members["control.tar.gz"])
	if err != nil {
		return err
	}
	version, err := mygoVersion()
	if err != nil {
		return err
	}
	if control["Package"] != "gorca" || control["Architecture"] != "amd64" || control["Version"] != version {
		return fmt.Errorf("control names %q %q %q, want gorca %s amd64", control["Package"], control["Version"], control["Architecture"], version)
	}
	for _, dep := range []string{"libgtk-4-1 (>= 4.14)", "libwebkitgtk-6.0-4", "git", "zenity"} {
		if !hasDepend(control["Depends"], dep) {
			return fmt.Errorf("Depends %q does not include %q", control["Depends"], dep)
		}
	}

	root, err := os.MkdirTemp("", "gorca-deb-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(root)
	entries, err := extractData(members["data.tar.gz"], root)
	if err != nil {
		return err
	}
	for name, hdr := range entries {
		switch {
		case strings.HasPrefix(name, installDir+"/") || name == installDir:
			if hdr.Uid != 0 || hdr.Gid != 0 || hdr.Mode&0o022 != 0 {
				return fmt.Errorf("%s is owned by %d:%d with mode %o: root must own everything in /%s and nobody else write it", name, hdr.Uid, hdr.Gid, hdr.Mode, installDir)
			}
			base := strings.ToLower(path.Base(name))
			if base == "node" || base == "bun" || base == "orcad.js" || strings.HasSuffix(base, ".cjs") {
				return fmt.Errorf("forbidden Node/Bun/JS artifact %s", name)
			}
		}
	}

	if _, err := orcad.VerifyPackagedOrcadForTarget(filepath.Join(root, installDir, "gorcad"), "linux", "amd64"); err != nil {
		return err
	}
	exe := filepath.Join(root, installDir, "gorca")
	if hdr, ok := entries[installDir+"/gorca"]; !ok || hdr.Mode&0o111 == 0 {
		return fmt.Errorf("/%s/gorca is missing or not executable", installDir)
	}
	if err := elfAMD64(exe); err != nil {
		return err
	}
	digest, err := orcad.SignatureInvariantDigestHex(exe)
	if err != nil {
		return err
	}
	if desktopDigest != "" && digest != desktopDigest {
		return fmt.Errorf("the desktop in the package has digest %s, not %s, the one orcad accepts", digest, desktopDigest)
	}
	// The linker ignores -X for a variable that does not exist, so check that orcad holds the digest.
	daemon, err := os.ReadFile(filepath.Join(root, installDir, "gorcad", "gorcad"))
	if err != nil {
		return err
	}
	if !bytes.Contains(daemon, []byte(digest)) {
		return fmt.Errorf("/%s/gorcad/gorcad was not built with the desktop's digest %s: it would accept no desktop", installDir, digest)
	}
	if _, ok := entries[installDir+"/libghostty-vt.so"]; !ok {
		return fmt.Errorf("/%s/libghostty-vt.so is missing", installDir)
	}

	desktop, err := os.ReadFile(filepath.Join(root, "usr/share/applications/gorca.desktop"))
	if err != nil {
		return err
	}
	fields := map[string]string{}
	for _, line := range strings.Split(string(desktop), "\n") {
		if k, v, ok := strings.Cut(line, "="); ok && !strings.Contains(k, "[") {
			fields[k] = v
		}
	}
	// Exec takes the gorca:// links that MimeType registers the app for.
	for k, want := range map[string]string{
		"Type": "Application", "Name": "GOrca", "Icon": "gorca", "Terminal": "false", "StartupWMClass": "gorca",
		"Exec": "/" + installDir + "/gorca %U", "MimeType": "x-scheme-handler/gorca;",
	} {
		if fields[k] != want {
			return fmt.Errorf("gorca.desktop has %s=%q, want %q", k, fields[k], want)
		}
	}
	for _, size := range []string{"256x256", "512x512"} {
		icon, err := os.ReadFile(filepath.Join(root, "usr/share/icons/hicolor", size, "apps/gorca.png"))
		if err != nil {
			return err
		}
		if !bytes.HasPrefix(icon, []byte("\x89PNG\r\n\x1a\n")) {
			return fmt.Errorf("the %s icon is not a PNG", size)
		}
	}
	return nil
}

// readAr reads the members of an ar archive (a .deb is one).
func readAr(raw []byte) (map[string][]byte, error) {
	const magic = "!<arch>\n"
	if !strings.HasPrefix(string(raw), magic) {
		return nil, fmt.Errorf("not an ar archive")
	}
	members := map[string][]byte{}
	for pos := len(magic); pos < len(raw); {
		if pos+60 > len(raw) || string(raw[pos+58:pos+60]) != "`\n" {
			return nil, fmt.Errorf("bad ar member header at %d", pos)
		}
		name := strings.TrimSuffix(strings.TrimSpace(string(raw[pos:pos+16])), "/")
		size, err := strconv.Atoi(strings.TrimSpace(string(raw[pos+48 : pos+58])))
		if err != nil || size < 0 || pos+60+size > len(raw) {
			return nil, fmt.Errorf("bad ar member %q size", name)
		}
		members[name] = raw[pos+60 : pos+60+size]
		pos += 60 + size + size%2
	}
	for _, name := range []string{"debian-binary", "control.tar.gz", "data.tar.gz"} {
		if _, ok := members[name]; !ok {
			return nil, fmt.Errorf("the package has no %s member (only gzip-compressed members are supported)", name)
		}
	}
	return members, nil
}

func controlFile(controlTarGz []byte) (map[string]string, error) {
	tr, err := openTarGz(controlTarGz)
	if err != nil {
		return nil, err
	}
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil, fmt.Errorf("control.tar.gz has no control file")
		}
		if err != nil {
			return nil, err
		}
		if path.Clean(hdr.Name) != "control" {
			continue
		}
		data, err := io.ReadAll(io.LimitReader(tr, 1<<20))
		if err != nil {
			return nil, err
		}
		fields := map[string]string{}
		for _, line := range strings.Split(string(data), "\n") {
			if k, v, ok := strings.Cut(line, ": "); ok && !strings.HasPrefix(line, " ") {
				fields[k] = v
			}
		}
		return fields, nil
	}
}

func hasDepend(depends, want string) bool {
	for _, d := range strings.Split(depends, ", ") {
		if strings.TrimSpace(d) == want {
			return true
		}
	}
	return false
}

func openTarGz(data []byte) (*tar.Reader, error) {
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	return tar.NewReader(zr), nil
}

// extractData unpacks data.tar.gz under root, refusing every entry that would land outside it, and
// returns each entry's header by its path relative to /.
func extractData(dataTarGz []byte, root string) (map[string]*tar.Header, error) {
	tr, err := openTarGz(dataTarGz)
	if err != nil {
		return nil, err
	}
	entries := map[string]*tar.Header{}
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return entries, nil
		}
		if err != nil {
			return nil, err
		}
		name := strings.TrimPrefix(path.Clean(hdr.Name), "./")
		if name == "." || name == "" {
			continue
		}
		if !filepath.IsLocal(filepath.FromSlash(name)) {
			return nil, fmt.Errorf("package entry %q lies outside the package", hdr.Name)
		}
		entries[name] = hdr
		dest := filepath.Join(root, filepath.FromSlash(name))
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(dest, 0o755); err != nil {
				return nil, err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
				return nil, err
			}
			data, err := io.ReadAll(io.LimitReader(tr, 512<<20))
			if err != nil {
				return nil, err
			}
			if err := os.WriteFile(dest, data, os.FileMode(hdr.Mode&0o777)|0o600); err != nil {
				return nil, err
			}
		case tar.TypeSymlink:
			if strings.HasPrefix(name, installDir+"/") {
				return nil, fmt.Errorf("%s is a symlink: nothing in /%s may be", name, installDir)
			}
		default:
			return nil, fmt.Errorf("package entry %q has type %q", hdr.Name, hdr.Typeflag)
		}
	}
}

// elfAMD64 checks the file is a little-endian 64-bit x86-64 ELF executable.
func elfAMD64(file string) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	var hdr [20]byte
	if _, err := io.ReadFull(f, hdr[:]); err != nil {
		return err
	}
	kind, machine := uint16(hdr[16])|uint16(hdr[17])<<8, uint16(hdr[18])|uint16(hdr[19])<<8
	if string(hdr[:4]) != "\x7fELF" || hdr[4] != 2 || hdr[5] != 1 || machine != 0x3e || (kind != 2 && kind != 3) {
		return fmt.Errorf("%s is not an x86-64 ELF executable", filepath.Base(file))
	}
	return nil
}

func mygoVersion() (string, error) {
	data, err := os.ReadFile("mygo.json")
	if err != nil {
		return "", err
	}
	var cfg struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(data, &cfg); err != nil || cfg.Version == "" {
		return "", fmt.Errorf("mygo.json has no version")
	}
	return cfg.Version, nil
}
