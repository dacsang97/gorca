package sshhost

import (
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
)

const (
	releaseAPI  = "https://api.github.com/repos/dacsang97/gorca/releases/tags/v"
	maxDownload = 128 << 20
	maxServer   = 512 << 20
	// ServersVariable names a folder with gorcad-<os>-<arch> files to use instead of a release's.
	ServersVariable = "GORCA_SSH_SERVERS"
)

// ReleaseVersion is the release this program is part of, set when it is built.
var ReleaseVersion string

// Server is GOrca's server for one platform, compressed.
type Server struct {
	Digest string // SHA-256 of the program itself
	path   string
	size   int64
}

func (s Server) open() (io.ReadCloser, error) { return os.Open(s.path) }

// Servers finds the server for a host's platform: this program itself where it fits, and the
// file its release publishes for the platform otherwise.
type Servers struct {
	Dir string // where they are kept

	mu     sync.Mutex
	ready  map[string]Server
	client *http.Client
	api    string
}

// For returns the server for a platform.
func (s *Servers) For(ctx context.Context, goos, goarch string) (Server, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	target := goos + "-" + goarch
	if server, ok := s.ready[target]; ok {
		if _, err := os.Stat(server.path); err == nil {
			return server, nil
		}
	}
	if err := orcad.EnsurePrivateDir(s.Dir); err != nil {
		return Server{}, err
	}
	var server Server
	var err error
	if dir := os.Getenv(ServersVariable); dir != "" {
		server, err = s.pack(filepath.Join(dir, "gorcad-"+target), target)
	} else if goos == runtime.GOOS && goarch == runtime.GOARCH {
		var self string
		if self, err = os.Executable(); err == nil {
			server, err = s.pack(self, target)
		}
	} else {
		server, err = s.download(ctx, target)
	}
	if err != nil {
		return Server{}, err
	}
	if s.ready == nil {
		s.ready = map[string]Server{}
	}
	s.ready[target] = server
	return server, nil
}

// pack compresses a program of this computer.
func (s *Servers) pack(program, target string) (Server, error) {
	in, err := os.Open(program)
	if err != nil {
		return Server{}, err
	}
	defer in.Close()
	return s.keep(target, func(w io.Writer) error {
		zw, err := gzip.NewWriterLevel(w, gzip.BestSpeed)
		if err != nil {
			return err
		}
		if _, err := io.Copy(zw, in); err != nil {
			return err
		}
		return zw.Close()
	})
}

// keep stores what write makes, and reads it back whole.
func (s *Servers) keep(target string, write func(io.Writer) error) (Server, error) {
	f, err := os.CreateTemp(s.Dir, "server-*")
	if err != nil {
		return Server{}, err
	}
	defer os.Remove(f.Name())
	err = write(f)
	if cErr := f.Close(); err == nil {
		err = cErr
	}
	if err != nil {
		return Server{}, err
	}
	path := filepath.Join(s.Dir, target+".gz")
	if err := os.Rename(f.Name(), path); err != nil {
		return Server{}, err
	}
	return inspect(path)
}

func inspect(path string) (Server, error) {
	f, err := os.Open(path)
	if err != nil {
		return Server{}, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return Server{}, err
	}
	zr, err := gzip.NewReader(f)
	if err != nil {
		return Server{}, err
	}
	h := sha256.New()
	if n, err := io.Copy(h, io.LimitReader(zr, maxServer+1)); err != nil {
		return Server{}, err
	} else if n > maxServer {
		return Server{}, errors.New("GOrca’s server is larger than expected")
	}
	return Server{Digest: hex.EncodeToString(h.Sum(nil)), path: path, size: st.Size()}, nil
}

// AssetName is the file a release publishes for a platform.
func AssetName(version, target string) string {
	return "gorca-server-" + version + "-" + target + ".gz"
}

func (s *Servers) download(ctx context.Context, target string) (Server, error) {
	platform := strings.ReplaceAll(target, "-", "/")
	if ReleaseVersion == "" {
		return Server{}, permanent("This development build has no GOrca server for " + platform + ". Set " + ServersVariable + " to a folder that holds gorcad-" + target + ".")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	failed := func(err error) error {
		return fmt.Errorf("could not download GOrca’s server for %s: %w", platform, err)
	}
	var release struct {
		Assets []struct {
			Name, Digest string
			Size         int64
			URL          string `json:"browser_download_url"`
		}
	}
	api := s.api
	if api == "" {
		api = releaseAPI
	}
	body, err := s.get(ctx, api+ReleaseVersion)
	if err != nil {
		return Server{}, failed(err)
	}
	err = json.NewDecoder(io.LimitReader(body, 4<<20)).Decode(&release)
	body.Close()
	if err != nil {
		return Server{}, failed(err)
	}
	name := AssetName(ReleaseVersion, target)
	for _, asset := range release.Assets {
		if asset.Name != name {
			continue
		}
		want, ok := strings.CutPrefix(asset.Digest, "sha256:")
		if !ok || asset.Size <= 0 || asset.Size > maxDownload {
			return Server{}, failed(errors.New("the release does not vouch for it"))
		}
		// The one kept from before will do, if it is this one.
		if path := filepath.Join(s.Dir, target+".gz"); fileDigest(path) == want {
			return inspect(path)
		}
		body, err := s.get(ctx, asset.URL)
		if err != nil {
			return Server{}, failed(err)
		}
		defer body.Close()
		server, err := s.keep(target, func(w io.Writer) error {
			h := sha256.New()
			n, err := io.Copy(io.MultiWriter(w, h), io.LimitReader(body, asset.Size+1))
			if err == nil && (n != asset.Size || hex.EncodeToString(h.Sum(nil)) != want) {
				err = errors.New("the download is damaged")
			}
			return err
		})
		if err != nil {
			return Server{}, failed(err)
		}
		return server, nil
	}
	return Server{}, permanent("GOrca " + ReleaseVersion + " has no server for " + platform + ".")
}

func fileDigest(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (s *Servers) get(ctx context.Context, address string) (io.ReadCloser, error) {
	client := s.client
	if client == nil {
		client = &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > 5 || !githubURL(req.URL) {
				return errors.New("unexpected redirect")
			}
			return nil
		}}
	}
	u, err := url.Parse(address)
	if err != nil || s.client == nil && !githubURL(u) {
		return nil, errors.New("unexpected address")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		res.Body.Close()
		return nil, fmt.Errorf("GitHub answered HTTP %d", res.StatusCode)
	}
	return res.Body, nil
}

func githubURL(u *url.URL) bool {
	host := u.Hostname()
	return u.Scheme == "https" && (host == "github.com" || host == "api.github.com" || strings.HasSuffix(host, ".githubusercontent.com"))
}
