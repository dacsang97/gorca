package sshhost

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

// ServeFlag starts this program on the host, where it sees to the server and ends.
const ServeFlag = "--ssh-serve"

const (
	servePrefix = "gorca-ssh-serve "
	// Beside the profile, which holds only what the server puts there.
	serverLog   = "server.log"
	serverImage = "server-image.json"
)

type serveOptions struct {
	dataDir, device string
	port            int
}

// Served is what the host tells of its server.
type Served struct {
	Port int `json:"port"`
	// Link pairs with the server; empty when the device asked about is still paired.
	Link string `json:"link,omitempty"`
	// UpdateWaiting says why an older server keeps running.
	UpdateWaiting string `json:"updateWaiting,omitempty"`
	Error         string `json:"error,omitempty"`
}

// ServeMain is this program on the host: it starts the server unless one runs, replaces an older
// one when that interrupts nothing, and prints how to reach it.
func ServeMain(args []string, out io.Writer) int {
	var o serveOptions
	fs := flag.NewFlagSet(ServeFlag, flag.ContinueOnError)
	fs.StringVar(&o.dataDir, "data-dir", "", "profile of the server")
	fs.StringVar(&o.device, "device", "", "device that may be paired already")
	fs.IntVar(&o.port, "port", 0, "loopback port to prefer")
	if err := fs.Parse(args); err != nil || o.dataDir == "" {
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	res, err := serve(ctx, o)
	if err != nil {
		res.Error = err.Error()
	}
	raw, _ := json.Marshal(res)
	fmt.Fprintf(out, "%s%s\n", servePrefix, raw)
	return 0
}

type imageRecord struct {
	PID       int    `json:"pid"`
	StartedAt int64  `json:"startedAt"`
	Path      string `json:"path"`
}

func serve(ctx context.Context, o serveOptions) (Served, error) {
	var res Served
	self, err := os.Executable()
	if err != nil {
		return res, err
	}
	// The server makes its profile itself: a folder that is there already must be one.
	if err := orcad.EnsurePrivateDir(filepath.Dir(o.dataDir)); err != nil {
		return res, err
	}
	meta := liveServer(o.dataDir)
	if meta != nil && !startedFrom(o.dataDir, meta, self) {
		if err := retire(ctx, meta); err != nil {
			res.UpdateWaiting = err.Error()
		} else {
			meta = nil
		}
	}
	if meta == nil {
		if meta, err = start(ctx, self, o); err != nil {
			return res, err
		}
	}
	transport, ok := meta.FindTransport("websocket")
	if !ok {
		return res, errors.New("GOrca’s server on the host has no address")
	}
	endpoint, err := url.Parse(transport.Endpoint)
	if err != nil {
		return res, err
	}
	if res.Port, err = strconv.Atoi(endpoint.Port()); err != nil {
		return res, err
	}
	owner, err := orcarpc.NewLocalClientFromMetadata(meta)
	if err != nil {
		return res, err
	}
	defer owner.Close()
	if o.device != "" {
		devices, err := owner.ListPairedDevices(ctx)
		if err != nil {
			return res, err
		}
		for _, d := range devices {
			if d.DeviceID == o.device {
				return res, nil
			}
		}
	}
	offer, err := owner.CreatePairingOffer(ctx, orcarpc.CreatePairingOfferParams{Scope: "runtime", Reach: "network", Address: "127.0.0.1"})
	if err != nil {
		return res, err
	}
	if !offer.Available || offer.PairingURL == "" {
		return res, errors.New(cmp.Or(offer.Guidance, "GOrca’s server on the host could not be paired"))
	}
	res.Link = offer.PairingURL
	return res, nil
}

func liveServer(dataDir string) *orcad.RuntimeMetadata {
	meta, err := orcad.ReadRuntimeMetadata(dataDir)
	if err != nil || !orcad.IsSameLiveProcess(meta.PID, meta.StartedAt) {
		return nil
	}
	return meta
}

func startedFrom(dataDir string, meta *orcad.RuntimeMetadata, self string) bool {
	var image imageRecord
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(dataDir), serverImage))
	return err == nil && json.Unmarshal(raw, &image) == nil && image.PID == meta.PID && image.StartedAt == meta.StartedAt && image.Path == self
}

// retire ends an older server that has nothing only it can finish. Its terminals live on: they
// belong to a process of their own, which the next server takes over.
func retire(ctx context.Context, meta *orcad.RuntimeMetadata) error {
	owner, err := orcarpc.NewLocalClientFromMetadata(meta)
	if err != nil {
		return err
	}
	defer owner.Close()
	if err := owner.Call(ctx, "gorca.update.restartIfIdle", nil, nil); err != nil {
		return err
	}
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if !orcad.IsSameLiveProcess(meta.PID, meta.StartedAt) {
			return nil
		}
	}
	return errors.New("the older server is still closing")
}

func start(ctx context.Context, self string, o serveOptions) (*orcad.RuntimeMetadata, error) {
	port := o.port
	if port > 0 {
		probe, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		if err != nil {
			port = 0
		} else {
			_ = probe.Close()
		}
	}
	logPath := filepath.Join(filepath.Dir(o.dataDir), serverLog)
	mode := os.O_CREATE | os.O_WRONLY | os.O_APPEND
	if st, err := os.Stat(logPath); err == nil && st.Size() > 5<<20 {
		mode |= os.O_TRUNC
	}
	log, err := os.OpenFile(logPath, mode, 0o600)
	if err != nil {
		return nil, err
	}
	defer log.Close()
	args := []string{"-ns-dev=false", "-data-dir", o.dataDir, "-empty-profile", "-bind", "127.0.0.1", "-refuse-public", "-no-pairing", "-gorca-cli", self}
	if port > 0 {
		args = append(args, "-port", strconv.Itoa(port))
	}
	cmd := exec.Command(self, args...)
	cmd.Stdout, cmd.Stderr = log, log
	cmd.Dir, _ = os.UserHomeDir()
	for _, variable := range os.Environ() {
		if !strings.HasPrefix(variable, "GORCA_") && !strings.HasPrefix(variable, "ORCA_") {
			cmd.Env = append(cmd.Env, variable)
		}
	}
	if err := orcad.StartCompanionDetached(cmd); err != nil {
		return nil, err
	}
	exited := make(chan struct{})
	go func() { _ = cmd.Wait(); close(exited) }()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			_ = cmd.Process.Kill()
			return nil, errors.New("GOrca’s server did not start in time; see " + logPath)
		case <-exited:
			// Another connection may have started one at the same moment.
			if meta := liveServer(o.dataDir); meta != nil {
				return meta, nil
			}
			return nil, errors.New("GOrca’s server could not start: " + endOf(logPath))
		case <-ticker.C:
		}
		if meta := liveServer(o.dataDir); meta != nil && meta.PID == cmd.Process.Pid {
			raw, _ := json.Marshal(imageRecord{PID: meta.PID, StartedAt: meta.StartedAt, Path: self})
			return meta, orcad.WritePrivateFileAtomic(filepath.Join(filepath.Dir(o.dataDir), serverImage), raw)
		}
	}
}

func endOf(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "see " + path
	}
	return cmp.Or(lastReason(string(raw)), "see "+path)
}
