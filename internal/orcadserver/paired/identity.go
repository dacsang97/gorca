package paired

import (
	"crypto/ecdh"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

const (
	KeypairFileName              = "orca-e2ee-keypair.json"
	DevicesFileName              = "orca-devices.json"
	HostInstallationFileName     = "host-installation.json"
	HostInstanceFileName         = "orca-host-instance.json"
	FallbackPortFileName         = "mobile-ws-fallback-port.json"
	NetworkSourcePolicyFileName  = "runtime-network-source-policy.json"
	RelayRevokeOutboxFileName    = "mobile-relay-revoke-outbox.json"
	AltRelayRevokeOutboxFileName = "relay-revoke-outbox.json"
	PushUnregisterOutboxFileName = "mobile-push-unregister-outbox.json"
	RelayedPhoneServersFileName  = "relayed-phone-servers.json"

	DefaultOrcaWSPort   = 6768
	DevPinnedSkipWSPort = 6769
)

// ErrPinnedPortUnavailable indicates `--port` was explicitly pinned and could not be bound.
var ErrPinnedPortUnavailable = errors.New("paired: pinned WebSocket port is unavailable")

type storedKeypairFile struct {
	V            int    `json:"v"`
	PublicKeyB64 string `json:"publicKeyB64"`
	SecretKeyB64 string `json:"secretKeyB64"`
}

type storedHostInstallation struct {
	InstallationID string `json:"installationId"`
}

type storedHostInstance struct {
	V          int    `json:"v"`
	InstanceID string `json:"instanceId"`
	Rotating   bool   `json:"rotating,omitempty"`
	Backup     string `json:"backup,omitempty"`
}

type storedFallbackPort struct {
	Port int `json:"port"`
}

// NetworkSourcePolicy mirrors `runtime-network-source-policy.json`.
type NetworkSourcePolicy struct {
	AllowPublicSources bool  `json:"allowPublicSources"`
	GuardSince         int64 `json:"guardSince"`
}

// HostIdentity holds the durable X25519 E2EE keypair and `host-installation.json` descriptor for a profile root.
type HostIdentity struct {
	Root           string
	Key            *ecdh.PrivateKey
	PublicKeyB64   string
	InstallationID string
	Descriptor     orcarpc.HostDescriptor
}

// LoadOrCreateHostIdentity reconciles any interrupted `orca-host-instance.json` rotation in `root`,
// then loads (or creates on first boot) `orca-e2ee-keypair.json` and `host-installation.json`.
// Fails closed if an existing identity file is unreadable (`EACCES`) or corrupt so paired devices are never silently wiped.
func LoadOrCreateHostIdentity(root string) (*HostIdentity, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if err := orcad.EnsurePrivateDir(absRoot); err != nil {
		return nil, err
	}
	if err := ReconcileHostInstanceIdentity(absRoot); err != nil {
		return nil, err
	}

	key, pubB64, err := loadOrCreateE2EEKeypair(absRoot)
	if err != nil {
		return nil, err
	}
	instID, err := loadOrCreateHostInstallation(absRoot)
	if err != nil {
		return nil, err
	}
	desc := ComputeHostDescriptor(instID, absRoot)
	return &HostIdentity{
		Root:           absRoot,
		Key:            key,
		PublicKeyB64:   pubB64,
		InstallationID: instID,
		Descriptor:     desc,
	}, nil
}

// ComputeHostDescriptor computes `{ installationId, machineBinding }` matching upstream `host-installation.ts`.
func ComputeHostDescriptor(installationID, userDataPath string) orcarpc.HostDescriptor {
	desc := orcarpc.HostDescriptor{InstallationID: installationID}
	machineID := orcad.ReadMachineIdentity()
	if machineID == "" || installationID == "" {
		return desc
	}
	cleanRoot := filepath.Clean(userDataPath)
	mac := hmac.New(sha256.New, []byte(installationID))
	mac.Write([]byte(machineID))
	mac.Write([]byte{0})
	mac.Write([]byte(cleanRoot))
	desc.MachineBinding = base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return desc
}

func loadOrCreateE2EEKeypair(root string) (*ecdh.PrivateKey, string, error) {
	kpPath := filepath.Join(root, KeypairFileName)
	st, err := os.Lstat(kpPath)
	if err == nil {
		if !st.Mode().IsRegular() || st.Size() > 4096 {
			return nil, "", fmt.Errorf("paired: invalid %s", KeypairFileName)
		}
		raw, rErr := os.ReadFile(kpPath)
		if rErr != nil {
			// Fail closed on EACCES/read errors: NEVER regenerate keypair over an unreadable file!
			return nil, "", fmt.Errorf("paired: read %s: %w", KeypairFileName, rErr)
		}
		var doc storedKeypairFile
		if json.Unmarshal(raw, &doc) != nil || doc.V != 1 || doc.SecretKeyB64 == "" {
			return nil, "", fmt.Errorf("paired: malformed %s", KeypairFileName)
		}
		secBytes, dErr := base64.StdEncoding.DecodeString(doc.SecretKeyB64)
		if dErr != nil || len(secBytes) != 32 {
			return nil, "", fmt.Errorf("paired: invalid secretKeyB64 in %s", KeypairFileName)
		}
		key, kErr := ecdh.X25519().NewPrivateKey(secBytes)
		if kErr != nil {
			return nil, "", fmt.Errorf("paired: invalid X25519 secret key: %w", kErr)
		}
		derivedPub := base64.StdEncoding.EncodeToString(key.PublicKey().Bytes())
		if doc.PublicKeyB64 != derivedPub {
			doc.PublicKeyB64 = derivedPub
			if fixed, mErr := json.MarshalIndent(doc, "", "  "); mErr == nil {
				_ = orcad.WritePrivateFileAtomic(kpPath, fixed)
			}
		}
		return key, derivedPub, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, "", fmt.Errorf("paired: stat %s: %w", KeypairFileName, err)
	}

	// Legacy migration fallback from `candidate-host-state.json` if present in a candidate root.
	legacyPath := filepath.Join(root, "candidate-host-state.json")
	if rawLeg, lErr := os.ReadFile(legacyPath); lErr == nil {
		var leg struct {
			PrivateKeyB64 string `json:"privateKeyB64"`
		}
		if json.Unmarshal(rawLeg, &leg) == nil && leg.PrivateKeyB64 != "" {
			if sec, dErr := base64.StdEncoding.DecodeString(leg.PrivateKeyB64); dErr == nil && len(sec) == 32 {
				if key, kErr := ecdh.X25519().NewPrivateKey(sec); kErr == nil {
					pubB64 := base64.StdEncoding.EncodeToString(key.PublicKey().Bytes())
					doc := storedKeypairFile{V: 1, PublicKeyB64: pubB64, SecretKeyB64: leg.PrivateKeyB64}
					b, _ := json.MarshalIndent(doc, "", "  ")
					if err := orcad.WritePrivateFileAtomic(kpPath, b); err != nil {
						return nil, "", err
					}
					return key, pubB64, nil
				}
			}
		}
	}

	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, "", err
	}
	pubB64 := base64.StdEncoding.EncodeToString(key.PublicKey().Bytes())
	secB64 := base64.StdEncoding.EncodeToString(key.Bytes())
	doc := storedKeypairFile{V: 1, PublicKeyB64: pubB64, SecretKeyB64: secB64}
	encoded, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, "", err
	}
	if err := orcad.WritePrivateFileAtomic(kpPath, encoded); err != nil {
		return nil, "", err
	}
	return key, pubB64, nil
}

func loadOrCreateHostInstallation(root string) (string, error) {
	instPath := filepath.Join(root, HostInstallationFileName)
	st, err := os.Lstat(instPath)
	if err == nil {
		if !st.Mode().IsRegular() || st.Size() > 4096 {
			return "", fmt.Errorf("paired: invalid %s", HostInstallationFileName)
		}
		raw, rErr := os.ReadFile(instPath)
		if rErr != nil {
			return "", fmt.Errorf("paired: read %s: %w", HostInstallationFileName, rErr)
		}
		var doc storedHostInstallation
		if json.Unmarshal(raw, &doc) != nil || strings.TrimSpace(doc.InstallationID) == "" {
			return "", fmt.Errorf("paired: malformed %s", HostInstallationFileName)
		}
		return doc.InstallationID, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("paired: stat %s: %w", HostInstallationFileName, err)
	}
	newID, err := orcad.NewUUIDv4()
	if err != nil {
		return "", err
	}
	encoded, _ := json.MarshalIndent(storedHostInstallation{InstallationID: newID}, "", "  ")
	if err := orcad.WritePrivateFileAtomic(instPath, encoded); err != nil {
		return "", err
	}
	return newID, nil
}

// ReconcileHostInstanceIdentity finishes any interrupted `rotating: true` host-identity swap in `root`
// and rotates if `ORCA_INSTANCE_ID` changed, matching upstream `host-instance-identity.ts`.
func ReconcileHostInstanceIdentity(root string) error {
	markerPath := filepath.Join(root, HostInstanceFileName)
	var marker storedHostInstance
	hasMarker := false
	if raw, err := os.ReadFile(markerPath); err == nil {
		if json.Unmarshal(raw, &marker) != nil || marker.V != 1 {
			return fmt.Errorf("paired: malformed %s", HostInstanceFileName)
		}
		hasMarker = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	if hasMarker && marker.Rotating {
		backupName := marker.Backup
		if backupName == "" {
			backupName = time.Now().UTC().Format("2006-01-02T15-04-05-000Z") + "-reconcile"
		}
		if err := finishStagedIdentityRotation(root, marker.InstanceID, backupName); err != nil {
			return err
		}
	} else {
		for _, name := range []string{KeypairFileName, DevicesFileName, HostInstallationFileName} {
			_ = os.Remove(filepath.Join(root, name+".next"))
		}
	}

	envInst := strings.TrimSpace(os.Getenv("ORCA_INSTANCE_ID"))
	if envInst != "" {
		sum := sha256.Sum256([]byte("orca-host-instance\x00" + envInst))
		wantID := hex.EncodeToString(sum[:])
		if hasMarker && marker.InstanceID != "" && marker.InstanceID != wantID {
			return RotateHostIdentityUnderLock(root, wantID)
		}
		if !hasMarker || marker.InstanceID != wantID {
			b, _ := json.MarshalIndent(storedHostInstance{V: 1, InstanceID: wantID}, "", "  ")
			return orcad.WritePrivateFileAtomic(markerPath, b)
		}
	}
	return nil
}

// PreparedHostIdentityRotation holds pre-generated rotated keypair + installation JSON payloads
// so transactional cutover journals can record the exact expected rotated public key BEFORE mutating disk.
type PreparedHostIdentityRotation struct {
	PublicKeyB64     string `json:"publicKeyB64"`
	InstallationID   string `json:"installationId"`
	KeypairJSON      []byte `json:"keypairJson"`
	InstallationJSON []byte `json:"installationJson"`
}

// PrepareHostIdentityRotation generates a fresh X25519 host keypair + installation descriptor in memory.
func PrepareHostIdentityRotation() (PreparedHostIdentityRotation, error) {
	newKey, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return PreparedHostIdentityRotation{}, err
	}
	newInstallID, err := orcad.NewUUIDv4()
	if err != nil {
		return PreparedHostIdentityRotation{}, err
	}
	pubB64 := base64.StdEncoding.EncodeToString(newKey.PublicKey().Bytes())
	kpDoc := storedKeypairFile{
		V:            1,
		PublicKeyB64: pubB64,
		SecretKeyB64: base64.StdEncoding.EncodeToString(newKey.Bytes()),
	}
	kpBytes, _ := json.MarshalIndent(kpDoc, "", "  ")
	instBytes, _ := json.MarshalIndent(storedHostInstallation{InstallationID: newInstallID}, "", "  ")
	return PreparedHostIdentityRotation{
		PublicKeyB64:     pubB64,
		InstallationID:   newInstallID,
		KeypairJSON:      kpBytes,
		InstallationJSON: instBytes,
	}, nil
}

// ReadExistingHostPublicKeyB64 reads `orca-e2ee-keypair.json` without creating one if absent.
func ReadExistingHostPublicKeyB64(root string) (string, bool, error) {
	kpPath := filepath.Join(root, KeypairFileName)
	raw, err := os.ReadFile(kpPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", false, nil
		}
		return "", false, err
	}
	var doc storedKeypairFile
	if err := json.Unmarshal(raw, &doc); err != nil || strings.TrimSpace(doc.PublicKeyB64) == "" {
		return "", false, fmt.Errorf("paired: malformed %s", KeypairFileName)
	}
	return doc.PublicKeyB64, true, nil
}

// ApplyPreparedHostIdentityRotationUnderLock atomically applies a pre-journaled `PreparedHostIdentityRotation` inside `root`.
func ApplyPreparedHostIdentityRotationUnderLock(root string, prep PreparedHostIdentityRotation, nextInstanceID string) error {
	if err := orcad.EnsurePrivateDir(root); err != nil {
		return err
	}
	if nextInstanceID == "" {
		if raw, err := os.ReadFile(filepath.Join(root, HostInstanceFileName)); err == nil {
			var cur storedHostInstance
			if json.Unmarshal(raw, &cur) == nil && cur.InstanceID != "" {
				nextInstanceID = cur.InstanceID
			}
		}
		if nextInstanceID == "" {
			uid, _ := orcad.NewUUIDv4()
			sum := sha256.Sum256([]byte("orca-host-instance\x00" + uid))
			nextInstanceID = hex.EncodeToString(sum[:])
		}
	}
	if err := orcad.WritePrivateFileAtomic(filepath.Join(root, KeypairFileName+".next"), prep.KeypairJSON); err != nil {
		return err
	}
	if err := orcad.WritePrivateFileAtomic(filepath.Join(root, DevicesFileName+".next"), []byte("[]\n")); err != nil {
		return err
	}
	if err := orcad.WritePrivateFileAtomic(filepath.Join(root, HostInstallationFileName+".next"), prep.InstallationJSON); err != nil {
		return err
	}
	nonce, _ := orcad.NewUUIDv4()
	backupStamp := time.Now().UTC().Format("2006-01-02T15-04-05-000Z") + "-" + nonce[:6]
	rotMarker, _ := json.MarshalIndent(storedHostInstance{
		V:          1,
		InstanceID: nextInstanceID,
		Rotating:   true,
		Backup:     backupStamp,
	}, "", "  ")
	if err := orcad.WritePrivateFileAtomic(filepath.Join(root, HostInstanceFileName), rotMarker); err != nil {
		return err
	}
	return finishStagedIdentityRotation(root, nextInstanceID, backupStamp)
}

// RotateHostIdentityUnderLock atomically backs up and rotates `orca-e2ee-keypair.json`, `orca-devices.json`,
// and `host-installation.json` inside `root` (matching upstream `resetHostIdentityUnderLock` / `orca serve reset-identity --yes`).
func RotateHostIdentityUnderLock(root string, nextInstanceID string) error {
	prep, err := PrepareHostIdentityRotation()
	if err != nil {
		return err
	}
	return ApplyPreparedHostIdentityRotationUnderLock(root, prep, nextInstanceID)
}

func finishStagedIdentityRotation(root, instanceID, backupStamp string) error {
	backupDir := filepath.Join(root, "orca-identity-backups", backupStamp)
	if err := orcad.EnsurePrivateDir(backupDir); err != nil {
		return err
	}
	recordIdentityRotation(root, backupDir, backupStamp)
	members := []string{KeypairFileName, DevicesFileName, HostInstallationFileName}
	for _, name := range members {
		livePath := filepath.Join(root, name)
		nextPath := livePath + ".next"
		if _, err := os.Lstat(nextPath); err != nil {
			continue
		}
		backupPath := filepath.Join(backupDir, name)
		if _, bErr := os.Lstat(backupPath); errors.Is(bErr, os.ErrNotExist) {
			if _, lErr := os.Lstat(livePath); lErr == nil {
				_ = os.Rename(livePath, backupPath)
			}
		}
		if err := os.Rename(nextPath, livePath); err != nil {
			return err
		}
		_ = orcad.RestrictPathOwnerOnly(livePath, false)
	}
	// Clear fallback port on rotated source identity so a reopened source Orca never steals Gorca's fallback port!
	_ = os.Remove(filepath.Join(root, FallbackPortFileName))

	doneMarker, _ := json.MarshalIndent(storedHostInstance{
		V:          1,
		InstanceID: instanceID,
	}, "", "  ")
	return orcad.WritePrivateFileAtomic(filepath.Join(root, HostInstanceFileName), doneMarker)
}

// ListenerOptions configures WebSocket host/port binding and TCP source admission.
type ListenerOptions struct {
	PinnedBind            string // `--bind` explicit IP/host
	PinnedPort            int    // `--port` explicit port (>0 requires exact port)
	PairingAddress        string // `--pairing-address`
	AllowPublic           bool   // `--allow-public`
	RefusePublic          bool   // `--refuse-public`
	HasNetDevices         bool   // true when `orca-devices.json` has any non-ephemeral network device with `lastSeenAt > 0`
	EphemeralLoopbackOnly bool   // true while deferred migration is pending or after rollback so port 6768 is not held
	ExcludePorts          []int  // ports known to be shadowed or excluded during a live rebind
}

// DynamicListener wraps a `net.Listener` so an unpinned `127.0.0.1:<port>` listener can widen
// seamlessly to `0.0.0.0:<port>` on the exact same port when a network `pairing.createOffer` is requested.
type DynamicListener struct {
	mu         sync.Mutex
	ln         net.Listener
	bindHost   string
	port       int
	pinnedBind bool
	closed     bool
	swapWake   chan struct{}
}

// OpenHostListener binds the E2EE WebSocket listener following upstream Orca's exact port ladder
// (`[persistedFallbackPort, 6768, 6770..6799, 0]`, skipping `6769`) and bind-host policy.
func OpenHostListener(root string, opts ListenerOptions) (*DynamicListener, error) {
	chosenLn, bindHost, boundPort, pinnedBind, err := bindHostTCPListener(root, opts)
	if err != nil {
		return nil, err
	}
	return &DynamicListener{
		ln:         chosenLn,
		bindHost:   bindHost,
		port:       boundPort,
		pinnedBind: pinnedBind,
		swapWake:   make(chan struct{}, 1),
	}, nil
}

func bindHostTCPListener(root string, opts ListenerOptions) (net.Listener, string, int, bool, error) {
	if opts.EphemeralLoopbackOnly && opts.PinnedPort <= 0 {
		ln, err := listenTCP4Exclusive("127.0.0.1:0")
		if err != nil {
			return nil, "", 0, false, fmt.Errorf("paired: bind ephemeral loopback listener: %w", err)
		}
		return ln, "127.0.0.1", ln.Addr().(*net.TCPAddr).Port, false, nil
	}

	bindHost := strings.TrimSpace(opts.PinnedBind)
	pinnedBind := bindHost != ""
	if bindHost == "" {
		if opts.HasNetDevices {
			bindHost = "0.0.0.0"
		} else {
			bindHost = "127.0.0.1"
		}
	}

	if opts.PinnedPort > 0 {
		if bindHost == "0.0.0.0" {
			if err := probeSpecificIPv4sUnshadowed(opts.PinnedPort, true); err != nil {
				return nil, "", 0, false, fmt.Errorf("%w (%s:%d shadowed): %v", ErrPinnedPortUnavailable, bindHost, opts.PinnedPort, err)
			}
		}
		ln, err := listenTCP4Exclusive(net.JoinHostPort(bindHost, strconv.Itoa(opts.PinnedPort)))
		if err != nil {
			return nil, "", 0, false, fmt.Errorf("%w (%s:%d): %v", ErrPinnedPortUnavailable, bindHost, opts.PinnedPort, err)
		}
		return ln, bindHost, ln.Addr().(*net.TCPAddr).Port, pinnedBind, nil
	}

	fallbackPath := filepath.Join(root, FallbackPortFileName)
	persistedFallback := 0
	if raw, err := os.ReadFile(fallbackPath); err == nil {
		var fp storedFallbackPort
		if json.Unmarshal(raw, &fp) == nil && fp.Port > 0 && fp.Port <= 65535 && fp.Port != DevPinnedSkipWSPort {
			persistedFallback = fp.Port
		}
	}

	candidates := make([]int, 0, 34)
	if persistedFallback > 0 && persistedFallback != DefaultOrcaWSPort && !slices.Contains(opts.ExcludePorts, persistedFallback) {
		candidates = append(candidates, persistedFallback)
	}
	if !slices.Contains(opts.ExcludePorts, DefaultOrcaWSPort) {
		candidates = append(candidates, DefaultOrcaWSPort)
	}
	for p := 6770; p <= 6799; p++ {
		if p != persistedFallback && !slices.Contains(opts.ExcludePorts, p) {
			candidates = append(candidates, p)
		}
	}
	candidates = append(candidates, 0)

	var (
		chosenLn  net.Listener
		boundPort int
		lastErr   error
	)
	for _, port := range candidates {
		if port > 0 {
			// Prevent BSD/macOS/Windows wildcard vs specific-IP port shadowing:
			// verify no other process owns ANY local interface IPv4 `<ip>:<port>` OR wildcard `0.0.0.0:<port>`
			// before claiming `port`!
			if err := probeCandidatePortUnshadowed(port, bindHost, pinnedBind); err != nil {
				lastErr = err
				continue
			}
		}
		ln, err := listenTCP4Exclusive(net.JoinHostPort(bindHost, strconv.Itoa(port)))
		if err == nil {
			chosenLn = ln
			boundPort = ln.Addr().(*net.TCPAddr).Port
			break
		}
		lastErr = err
	}
	if chosenLn == nil {
		return nil, "", 0, false, fmt.Errorf("paired: could not bind WebSocket listener on %s: %w", bindHost, lastErr)
	}

	if boundPort == DefaultOrcaWSPort {
		if persistedFallback != 0 {
			_ = os.Remove(fallbackPath)
		}
	} else {
		b, _ := json.MarshalIndent(storedFallbackPort{Port: boundPort}, "", "  ")
		_ = orcad.WritePrivateFileAtomic(fallbackPath, b)
	}

	return chosenLn, bindHost, boundPort, pinnedBind, nil
}

// probeCandidatePortUnshadowed ensures `port` is not shadowed on any local IPv4 interface or wildcard `0.0.0.0`.
// Each probe listener is closed BEFORE opening the next so probes never collide with ourselves under SO_EXCLUSIVEADDRUSE.
func probeCandidatePortUnshadowed(port int, bindHost string, pinnedBind bool) error {
	if !pinnedBind || bindHost == "0.0.0.0" {
		if err := probeSpecificIPv4sUnshadowed(port, true); err != nil {
			return err
		}
		if bindHost != "0.0.0.0" {
			probeLn, err := listenTCP4Exclusive(net.JoinHostPort("0.0.0.0", strconv.Itoa(port)))
			if err != nil {
				if isPortInUseError(err) {
					return err
				}
			} else {
				_ = probeLn.Close()
			}
		}
		return nil
	}
	// Pinned specific IP with unpinned port: also check wildcard 0.0.0.0 and loopback 127.0.0.1
	// so we don't share a port number with an existing wildcard or local listener on BSD/macOS.
	probeWild, err := listenTCP4Exclusive(net.JoinHostPort("0.0.0.0", strconv.Itoa(port)))
	if err != nil {
		if isPortInUseError(err) {
			return err
		}
	} else {
		_ = probeWild.Close()
	}
	if bindHost != "127.0.0.1" {
		probeLoop, lErr := listenTCP4Exclusive(net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		if lErr != nil {
			if isPortInUseError(lErr) {
				return lErr
			}
		} else {
			_ = probeLoop.Close()
		}
	}
	return nil
}

func probeSpecificIPv4sUnshadowed(port int, includeLoopback bool) error {
	for _, ip := range localActiveIPv4Strings(includeLoopback) {
		ln, err := listenTCP4Exclusive(net.JoinHostPort(ip, strconv.Itoa(port)))
		if err != nil {
			if isPortInUseError(err) {
				return fmt.Errorf("%s:%d already in use: %w", ip, port, err)
			}
			continue
		}
		_ = ln.Close()
	}
	return nil
}

func localActiveIPv4Strings(includeLoopback bool) []string {
	var out []string
	if includeLoopback {
		out = append(out, "127.0.0.1")
	}
	ifaces, err := net.Interfaces()
	if err != nil {
		return out
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, aErr := iface.Addrs()
		if aErr != nil {
			continue
		}
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok || ipNet == nil || ipNet.IP == nil {
				continue
			}
			v4 := ipNet.IP.To4()
			if v4 == nil || v4.IsLoopback() || v4.IsUnspecified() {
				continue
			}
			s := v4.String()
			if !slices.Contains(out, s) {
				out = append(out, s)
			}
		}
	}
	return out
}

// IsLocalInterfaceIP reports whether `host` resolves to loopback or an active IPv4/IPv6 address owned by this machine.
func IsLocalInterfaceIP(host string) bool {
	h := strings.Trim(strings.TrimSpace(host), "[]")
	ip := net.ParseIP(h)
	if ip == nil {
		return false
	}
	if ip.IsLoopback() {
		return true
	}
	ifaces, err := net.Interfaces()
	if err != nil {
		return false
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 {
			continue
		}
		addrs, _ := iface.Addrs()
		for _, a := range addrs {
			if ipNet, ok := a.(*net.IPNet); ok && ipNet != nil && ipNet.IP != nil && ipNet.IP.Equal(ip) {
				return true
			}
		}
	}
	return false
}

func (d *DynamicListener) Accept() (net.Conn, error) {
	for {
		d.mu.Lock()
		if d.closed {
			d.mu.Unlock()
			return nil, net.ErrClosed
		}
		cur := d.ln
		d.mu.Unlock()

		conn, err := cur.Accept()
		if err == nil {
			return conn, nil
		}
		d.mu.Lock()
		closed := d.closed
		swapped := d.ln != cur
		d.mu.Unlock()
		if closed {
			return nil, net.ErrClosed
		}
		if swapped {
			continue
		}
		return nil, err
	}
}

func (d *DynamicListener) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil
	}
	d.closed = true
	return d.ln.Close()
}

func (d *DynamicListener) Addr() net.Addr {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.ln.Addr()
}

func (d *DynamicListener) Port() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.port
}

func (d *DynamicListener) BindHost() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.bindHost
}

// WidenToNetwork widens an unpinned `127.0.0.1:<port>` listener to `0.0.0.0:<port>` on the exact same port,
// verifying first that no non-loopback local IPv4 `<ip>:<port>` is shadowed by another process.
func (d *DynamicListener) WidenToNetwork() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed || d.pinnedBind {
		return nil
	}
	if d.bindHost == "0.0.0.0" {
		return nil
	}
	if err := probeSpecificIPv4sUnshadowed(d.port, false); err != nil {
		return fmt.Errorf("paired: widen listener to 0.0.0.0:%d blocked by shadowed interface: %w", d.port, err)
	}
	oldLn := d.ln
	_ = oldLn.Close()
	newLn, err := listenTCP4Exclusive(net.JoinHostPort("0.0.0.0", strconv.Itoa(d.port)))
	if err != nil {
		// Restore loopback listener if widening fails so local UI stays alive!
		if restoreLn, rErr := listenTCP4Exclusive(net.JoinHostPort("127.0.0.1", strconv.Itoa(d.port))); rErr == nil {
			d.ln = restoreLn
		} else if emergLn, eErr := listenTCP4Exclusive("127.0.0.1:0"); eErr == nil {
			d.ln = emergLn
			d.port = emergLn.Addr().(*net.TCPAddr).Port
		}
		return fmt.Errorf("paired: widen listener to 0.0.0.0:%d: %w", d.port, err)
	}
	d.ln = newLn
	d.bindHost = "0.0.0.0"
	return nil
}

// Rebind swaps the underlying listening TCP socket (e.g. claiming 6768/fallback upon deferred cutover
// or releasing 6768 back to ephemeral loopback upon rollback) without dropping active HTTP/WebSocket sessions!
func (d *DynamicListener) Rebind(root string, opts ListenerOptions) (string, int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return "", 0, net.ErrClosed
	}
	oldLn := d.ln
	_ = oldLn.Close()
	if opts.EphemeralLoopbackOnly {
		_ = os.Remove(filepath.Join(root, FallbackPortFileName))
	}
	newLn, bindHost, boundPort, pinnedBind, err := bindHostTCPListener(root, opts)
	if err != nil {
		if emergLn, eErr := net.Listen("tcp4", "127.0.0.1:0"); eErr == nil {
			d.ln = emergLn
			d.bindHost = "127.0.0.1"
			d.port = emergLn.Addr().(*net.TCPAddr).Port
		}
		return d.bindHost, d.port, err
	}
	d.ln = newLn
	d.bindHost = bindHost
	d.port = boundPort
	d.pinnedBind = pinnedBind
	return bindHost, boundPort, nil
}

// SourceAdmissionGuard enforces `runtime-network-source-policy.json` (`PublicSourceRefusal`).
type SourceAdmissionGuard struct {
	root           string
	allowPublicCLI bool
	refusePublic   bool
	pairingAddress string

	mu        sync.Mutex
	policy    NetworkSourcePolicy
	onMutated func(kind string)
}

func (g *SourceAdmissionGuard) SetMutationObserver(fn func(kind string)) {
	if g == nil {
		return
	}
	g.mu.Lock()
	g.onMutated = fn
	g.mu.Unlock()
}

// LoadSourceAdmissionGuard loads or initializes `runtime-network-source-policy.json` without ever widening permissions when missing.
func LoadSourceAdmissionGuard(root string, allowPublicCLI, refusePublicCLI bool, pairingAddress string) (*SourceAdmissionGuard, error) {
	pPath := filepath.Join(root, NetworkSourcePolicyFileName)
	var pol NetworkSourcePolicy
	if raw, err := os.ReadFile(pPath); err == nil {
		if json.Unmarshal(raw, &pol) != nil {
			pol = NetworkSourcePolicy{AllowPublicSources: false, GuardSince: time.Now().UnixMilli()}
		}
	} else if errors.Is(err, os.ErrNotExist) {
		pol = NetworkSourcePolicy{AllowPublicSources: false, GuardSince: time.Now().UnixMilli()}
		if encoded, mErr := json.MarshalIndent(pol, "", "  "); mErr == nil {
			_ = orcad.WritePrivateFileAtomic(pPath, encoded)
		}
	} else {
		return nil, err
	}
	if pol.GuardSince <= 0 {
		pol.GuardSince = time.Now().UnixMilli()
	}
	return &SourceAdmissionGuard{
		root:           root,
		allowPublicCLI: allowPublicCLI,
		refusePublic:   refusePublicCLI,
		pairingAddress: strings.TrimSpace(pairingAddress),
		policy:         pol,
	}, nil
}

// ClassifyRemoteAddr classifies a TCP peer `host:port` into `"loopback"`, `"tailnet"`, `"private"`, or `"public"`.
func ClassifyRemoteAddr(remoteAddr string) string {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	host = strings.Trim(host, "[]")
	if zoneIdx := strings.IndexByte(host, '%'); zoneIdx >= 0 {
		host = host[:zoneIdx]
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return "public"
	}
	return ClassifyPeerIP(ip, localOnLinkSubnets())
}

// Reload refreshes `runtime-network-source-policy.json` from disk under `g.mu` without copying the mutex.
func (g *SourceAdmissionGuard) Reload() {
	if g == nil {
		return
	}
	pPath := filepath.Join(g.root, NetworkSourcePolicyFileName)
	raw, err := os.ReadFile(pPath)
	if err != nil {
		return
	}
	var pol NetworkSourcePolicy
	if json.Unmarshal(raw, &pol) != nil {
		return
	}
	g.mu.Lock()
	if pol.GuardSince <= 0 {
		pol.GuardSince = g.policy.GuardSince
	}
	g.policy = pol
	g.mu.Unlock()
}

// NotePublicAuthenticated persists `allowPublicSources: true` once an authorized peer completes E2EE auth from a public IP.
func (g *SourceAdmissionGuard) NotePublicAuthenticated() {
	if g == nil || g.refusePublic {
		return
	}
	g.mu.Lock()
	if g.policy.AllowPublicSources {
		g.mu.Unlock()
		return
	}
	g.policy.AllowPublicSources = true
	if encoded, err := json.MarshalIndent(g.policy, "", "  "); err == nil {
		_ = orcad.WritePrivateFileAtomic(filepath.Join(g.root, NetworkSourcePolicyFileName), encoded)
	}
	obs := g.onMutated
	g.mu.Unlock()
	if obs != nil {
		obs("network_source_policy_widened")
	}
}

// ClassifyPeerIP matches upstream `classifySourceAddress` + `OnLinkPrefixes`.
func ClassifyPeerIP(ip net.IP, onLink []*net.IPNet) string {
	if ip == nil {
		return "public"
	}
	if ip.IsLoopback() {
		return "loopback"
	}
	if v4 := ip.To4(); v4 != nil {
		if v4[0] == 127 {
			return "loopback"
		}
		if v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127 {
			return "tailnet"
		}
		if v4[0] == 10 ||
			(v4[0] == 172 && v4[1] >= 16 && v4[1] <= 31) ||
			(v4[0] == 192 && v4[1] == 168) ||
			(v4[0] == 169 && v4[1] == 254) {
			return "private"
		}
		for _, sub := range onLink {
			if sub != nil && sub.Contains(v4) {
				return "private"
			}
		}
		return "public"
	}
	// IPv6 checks
	tailscaleULA := &net.IPNet{IP: net.ParseIP("fd7a:115c:a1e0::"), Mask: net.CIDRMask(48, 128)}
	if tailscaleULA.Contains(ip) {
		return "tailnet"
	}
	if ip.IsPrivate() || ip.IsLinkLocalUnicast() {
		return "private"
	}
	for _, sub := range onLink {
		if sub != nil && sub.Contains(ip) {
			return "private"
		}
	}
	return "public"
}

// Admit reports whether `remoteAddr` is allowed to connect under the active source-admission policy,
// returning `(sourceClass, allowed)`.
func (g *SourceAdmissionGuard) Admit(remoteAddr string, reg *DeviceRegistry) (string, bool) {
	cls := ClassifyRemoteAddr(remoteAddr)
	if g == nil || cls != "public" {
		return cls, true
	}
	if g.refusePublic {
		return cls, false
	}
	if g.allowPublicCLI {
		return cls, true
	}
	g.mu.Lock()
	pol := g.policy
	g.mu.Unlock()
	if pol.AllowPublicSources {
		return cls, true
	}
	if g.pairingAddress != "" {
		if pIP := net.ParseIP(g.pairingAddress); pIP == nil || ClassifyPeerIP(pIP, nil) == "public" {
			return cls, true
		}
	}
	if reg != nil && reg.HasGrandfatheredDevice(pol.GuardSince) {
		return cls, true
	}
	return cls, false
}

func localOnLinkSubnets() []*net.IPNet {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []*net.IPNet
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			if ipNet, ok := a.(*net.IPNet); ok && ipNet != nil {
				ones, bits := ipNet.Mask.Size()
				if ones > 0 && ones < bits {
					out = append(out, ipNet)
				}
			}
		}
	}
	return out
}

// CandidateAdvertisedHost picks the best LAN/Tailscale IPv4 address for pairing offers (`--pairing-address` -> Tailscale -> private LAN -> 127.0.0.1).
func CandidateAdvertisedHost(explicitAddress, bindHost string) string {
	return CandidateAdvertisedHostWithTailscale(explicitAddress, bindHost, orcad.DetectTailscaleIPv4)
}

// CandidateAdvertisedHostWithTailscale resolves the best advertised host using a customizable Tailscale IPv4 detector.
func CandidateAdvertisedHostWithTailscale(explicitAddress, bindHost string, detectTailscale func() string) string {
	if s := strings.TrimSpace(explicitAddress); s != "" {
		return s
	}
	if bindHost != "" && bindHost != "0.0.0.0" && bindHost != "::" {
		return bindHost
	}
	if detectTailscale == nil {
		detectTailscale = orcad.DetectTailscaleIPv4
	}
	if ts := detectTailscale(); ts != "" {
		return ts
	}
	ifaces, _ := net.Interfaces()
	return candidatePairingLANHost(ifaces, (*net.Interface).Addrs)
}

func candidatePairingLANHost(ifaces []net.Interface, interfaceAddrs func(*net.Interface) ([]net.Addr, error)) string {
	var vpn net.IP
	for i := range ifaces {
		iface := &ifaces[i]
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		name := iface.Name
		if end := strings.IndexAny(name, " \t-"); end >= 0 {
			name = name[:end]
		}
		isSSLCon := strings.EqualFold(name, "SSLCon")
		addrs, _ := interfaceAddrs(iface)
		for _, addr := range addrs {
			ipNet, ok := addr.(*net.IPNet)
			if !ok {
				continue
			}
			if v4 := ipNet.IP.To4(); v4 != nil && v4.IsPrivate() {
				if !isSSLCon {
					return v4.String()
				}
				if vpn == nil {
					vpn = v4
				}
			}
		}
	}
	if vpn != nil {
		return vpn.String()
	}
	return "127.0.0.1"
}

// recordIdentityRotation notes who rotated the host identity. Rotating drops
// every paired device, so the record names the process and call path, both
// beside the backup and in the profile's log.
func recordIdentityRotation(root, backupDir, backupStamp string) {
	trace := orcad.TraceCurrentProcess(1)
	if raw, err := json.MarshalIndent(struct {
		At     string             `json:"at"`
		Backup string             `json:"backup"`
		By     orcad.ProcessTrace `json:"by"`
	}{time.Now().Format(time.RFC3339Nano), backupStamp, trace}, "", "  "); err == nil {
		_ = orcad.WritePrivateFileAtomic(filepath.Join(backupDir, "rotation.json"), raw)
	}
	orcad.AppendLifecycleLog(root, "host_identity_rotated", map[string]any{"backup": backupStamp, "by": trace})
}
