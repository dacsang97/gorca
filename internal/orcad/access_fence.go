package orcad

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	accessTokenPattern = regexp.MustCompile(`^[a-f0-9-]{36}$`)
	procIdentityRe     = regexp.MustCompile(`^(?:(?:linux-start-ticks|darwin-utc-start-ms|wall-time-ms):\d+|win32-creation-ms:[1-9]\d*)$`)
)

// AccessOwner mirrors upstream Orca's `.profile-state-access` `.owner` JSON contract byte-for-byte.
type AccessOwner struct {
	Token                string  `json:"token"`
	PID                  int     `json:"pid"`
	Host                 string  `json:"host"`
	Platform             string  `json:"platform"`
	PIDNamespace         *string `json:"pidNamespace"`
	BootIdentity         *string `json:"bootIdentity"`
	MachineIdentity      *string `json:"machineIdentity"`
	ProcessStartIdentity *string `json:"processStartIdentity"`
}

// LiveBlocker describes an active Orca Desktop / orcad / maintenance writer blocking exclusive migration.
type LiveBlocker struct {
	Role   string `json:"role"`
	PID    int    `json:"pid"`
	Host   string `json:"host"`
	Source string `json:"source"`
}

type profileStateAccessPaths struct {
	root         string
	participants string
	candidates   string
	maintenance  string
}

// AccessLease represents an active `.profile-state-access` participant or maintenance lease.
type AccessLease struct {
	token      string
	targetDir  string
	entryPath  string
	isReleased bool
}

// NewUUIDv4 generates an RFC 4122 lowercase UUID v4 string (`xxxxxxxx-xxxx-4xxx-yxxx-xxxxxxxxxxxx`).
func NewUUIDv4() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	var out [36]byte
	hex.Encode(out[0:8], b[0:4])
	out[8] = '-'
	hex.Encode(out[9:13], b[4:6])
	out[13] = '-'
	hex.Encode(out[14:18], b[6:8])
	out[18] = '-'
	hex.Encode(out[19:23], b[8:10])
	out[23] = '-'
	hex.Encode(out[24:36], b[10:16])
	return string(out[:]), nil
}

func openProfileStateAccessPaths(userDataPath string) (profileStateAccessPaths, error) {
	// Never mutate an existing source Orca root directory's DACL; only create it privately if missing!
	if st, err := os.Stat(userDataPath); err == nil {
		if !st.IsDir() {
			return profileStateAccessPaths{}, fmt.Errorf("orcad: userDataPath is not a directory: %s", userDataPath)
		}
	} else if errors.Is(err, os.ErrNotExist) {
		if err := EnsurePrivateDir(userDataPath); err != nil {
			return profileStateAccessPaths{}, err
		}
	} else {
		return profileStateAccessPaths{}, err
	}
	realRoot, err := filepath.EvalSymlinks(userDataPath)
	if err != nil {
		return profileStateAccessPaths{}, err
	}
	root := filepath.Join(realRoot, profileAccessFolderName)
	p := profileStateAccessPaths{
		root:         root,
		participants: filepath.Join(root, "participants"),
		candidates:   filepath.Join(root, "candidates"),
		maintenance:  filepath.Join(root, "maintenance"),
	}
	for _, dir := range []string{p.root, p.participants, p.candidates} {
		if err := EnsurePrivateDir(dir); err != nil {
			return profileStateAccessPaths{}, err
		}
	}
	return p, nil
}

func readAccessOwner(path string) (*AccessOwner, error) {
	st, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("%w: ownership unverifiable: %s: %v", ErrInstanceLockHeld, path, err)
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: owner is not a regular file: %s", ErrInstanceLockHeld, path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("%w: ownership unreadable: %s: %v", ErrInstanceLockHeld, path, err)
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil {
		return nil, fmt.Errorf("%w: ownership malformed: %s", ErrInstanceLockHeld, path)
	}
	if _, hasNS := obj["pidNamespace"]; !hasNS {
		return nil, fmt.Errorf("%w: ownership missing pidNamespace: %s", ErrInstanceLockHeld, path)
	}
	var owner AccessOwner
	if json.Unmarshal(raw, &owner) != nil {
		return nil, fmt.Errorf("%w: ownership malformed: %s", ErrInstanceLockHeld, path)
	}
	if !accessTokenPattern.MatchString(owner.Token) || owner.PID <= 0 || owner.Host == "" || owner.Platform == "" {
		return nil, fmt.Errorf("%w: ownership invalid fields: %s", ErrInstanceLockHeld, path)
	}
	if owner.ProcessStartIdentity != nil && !procIdentityRe.MatchString(*owner.ProcessStartIdentity) {
		owner.ProcessStartIdentity = nil
	}
	return &owner, nil
}

func accessOwnerExited(owner *AccessOwner, path string) bool {
	if owner == nil {
		return true
	}
	curBoot := readBootIdentity()
	curMachine := readMachineIdentity()
	curHost, _ := os.Hostname()
	curPlatform := nodePlatformName()

	sameBoot := owner.BootIdentity != nil && curBoot != nil && *owner.BootIdentity == *curBoot
	sameMachine := owner.MachineIdentity != nil && curMachine != nil && *owner.MachineIdentity == *curMachine
	sameHost := owner.Host == curHost

	if (curPlatform == "win32" && !sameHost) ||
		(!sameBoot && !sameHost) ||
		owner.Platform != curPlatform ||
		(!sameBoot && owner.MachineIdentity != nil && curMachine != nil && !sameMachine) {
		return false
	}
	if sameHost && sameMachine && owner.BootIdentity != nil && curBoot != nil && *owner.BootIdentity != *curBoot {
		return !writtenThisBoot(path)
	}
	if curPlatform == "linux" {
		curNS := readPIDNamespace()
		if owner.PIDNamespace == nil || curNS == nil || *owner.PIDNamespace != *curNS {
			return false
		}
	}
	// Check whether PID is absent from the OS process table (or already exited on Windows).
	// When OS access is denied (unverifiable == true), fail closed and treat the process as live!
	alive, unverifiable := ProbeProcessAlive(owner.PID)
	if !alive {
		return true
	}
	if unverifiable {
		return false
	}
	canCompareStart := sameBoot || (curPlatform == "win32" && sameMachine && sameHost)
	if !canCompareStart || owner.ProcessStartIdentity == nil {
		return false
	}
	actualStart := readProcessStartIdentity(owner.PID)
	if actualStart == nil {
		return false
	}
	recParts := strings.SplitN(*owner.ProcessStartIdentity, ":", 2)
	actParts := strings.SplitN(*actualStart, ":", 2)
	if len(recParts) != 2 || len(actParts) != 2 || recParts[0] != actParts[0] {
		return false
	}
	if actParts[0] == "darwin-utc-start-ms" {
		recMS, err1 := strconv.ParseInt(recParts[1], 10, 64)
		actMS, err2 := strconv.ParseInt(actParts[1], 10, 64)
		if err1 != nil || err2 != nil {
			return false
		}
		return !StartTimesWithinTolerance(actMS, recMS)
	}
	return *actualStart != *owner.ProcessStartIdentity
}

func reclaimExitedOwnerDir(dir string) error {
	st, err := os.Lstat(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if !st.IsDir() {
		return fmt.Errorf("%w: owner entry is not a directory: %s", ErrInstanceLockHeld, dir)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".owner") {
			return fmt.Errorf("%w: unexpected file in owner dir %s: %s", ErrInstanceLockHeld, dir, name)
		}
		token := strings.TrimSuffix(name, ".owner")
		if !accessTokenPattern.MatchString(token) {
			return fmt.Errorf("%w: invalid owner token in %s: %s", ErrInstanceLockHeld, dir, name)
		}
		entryPath := filepath.Join(dir, name)
		owner, err := readAccessOwner(entryPath)
		if err != nil {
			return err
		}
		if owner == nil {
			continue
		}
		if owner.Token != token || !accessOwnerExited(owner, entryPath) {
			return fmt.Errorf("%w: profile state in use by pid=%d on %s (%s)", ErrInstanceLockHeld, owner.PID, owner.Host, entryPath)
		}
		_ = os.Remove(entryPath)
	}
	_ = os.Remove(dir) // Removes dir only if empty.
	return nil
}

func publishAccessOwner(paths profileStateAccessPaths, exclusive bool) (*AccessLease, error) {
	token, err := NewUUIDv4()
	if err != nil {
		return nil, err
	}
	candidate := filepath.Join(paths.candidates, token)
	target := filepath.Join(paths.participants, token)
	if exclusive {
		target = paths.maintenance
	}
	entryName := token + ".owner"
	if err := EnsurePrivateDir(candidate); err != nil {
		return nil, err
	}
	published := false
	defer func() {
		if !published {
			_ = os.Remove(filepath.Join(candidate, entryName))
			_ = os.Remove(candidate)
		}
	}()

	host, _ := os.Hostname()
	if host == "" {
		host = "localhost"
	}
	pid := os.Getpid()
	owner := AccessOwner{
		Token:                token,
		PID:                  pid,
		Host:                 host,
		Platform:             nodePlatformName(),
		PIDNamespace:         readPIDNamespace(),
		BootIdentity:         readBootIdentity(),
		MachineIdentity:      readMachineIdentity(),
		ProcessStartIdentity: readProcessStartIdentity(pid),
	}
	raw, err := json.Marshal(owner)
	if err != nil {
		return nil, err
	}
	candEntry := filepath.Join(candidate, entryName)
	f, err := os.OpenFile(candEntry, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	if err := restrictPathOwnerOnly(candEntry, false); err != nil {
		_ = f.Close()
		return nil, err
	}
	if _, err := f.Write(raw); err != nil {
		_ = f.Close()
		return nil, err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return nil, err
	}
	if err := f.Close(); err != nil {
		return nil, err
	}

	retryBackoffs := []time.Duration{15 * time.Millisecond, 30 * time.Millisecond, 60 * time.Millisecond}
	for attempt := 0; ; attempt++ {
		if err := os.Rename(candidate, target); err == nil {
			published = true
			break
		} else {
			if attempt >= len(retryBackoffs) {
				return nil, fmt.Errorf("%w: publish access owner (%v)", ErrInstanceLockHeld, err)
			}
			if exclusive {
				if recErr := reclaimExitedOwnerDir(target); recErr != nil {
					return nil, recErr
				}
			}
			time.Sleep(retryBackoffs[attempt])
		}
	}
	return &AccessLease{
		token:     token,
		targetDir: target,
		entryPath: filepath.Join(target, entryName),
	}, nil
}

// AcquireProfileStateRuntimeAdmission registers a shared participant lease in `.profile-state-access/participants/<uuid>`,
// failing closed if a live maintenance owner holds `.profile-state-access/maintenance`.
func AcquireProfileStateRuntimeAdmission(userDataPath string) (*AccessLease, error) {
	paths, err := openProfileStateAccessPaths(userDataPath)
	if err != nil {
		return nil, err
	}
	if err := reclaimExitedOwnerDir(paths.maintenance); err != nil {
		return nil, err
	}
	lease, err := publishAccessOwner(paths, false)
	if err != nil {
		return nil, err
	}
	if err := reclaimExitedOwnerDir(paths.maintenance); err != nil {
		lease.Release()
		return nil, err
	}
	return lease, nil
}

// AcquireProfileStateMaintenance acquires exclusive maintenance ownership in `.profile-state-access/maintenance`
// and verifies every participant in `.profile-state-access/participants/*` AND `orcad.lock` has exited.
func AcquireProfileStateMaintenance(userDataPath string) (*AccessLease, error) {
	paths, err := openProfileStateAccessPaths(userDataPath)
	if err != nil {
		return nil, err
	}
	lease, err := publishAccessOwner(paths, true)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(paths.participants)
	if err != nil {
		lease.Release()
		return nil, err
	}
	for _, entry := range entries {
		name := entry.Name()
		if !accessTokenPattern.MatchString(name) {
			lease.Release()
			return nil, fmt.Errorf("%w: unverifiable participant entry: %s", ErrInstanceLockHeld, name)
		}
		if err := reclaimExitedOwnerDir(filepath.Join(paths.participants, name)); err != nil {
			lease.Release()
			return nil, err
		}
	}
	// Also verify no live detached orcad holds `orcad.lock` on userDataPath.
	if lockBlocker := inspectOrcadLockBlocker(userDataPath); lockBlocker != nil {
		lease.Release()
		return nil, fmt.Errorf("%w: live orcad (pid=%d) holds %s", ErrInstanceLockHeld, lockBlocker.PID, OrcadLockFileName)
	}
	if err := lease.AssertActive(); err != nil {
		lease.Release()
		return nil, err
	}
	return lease, nil
}

// AssertActive verifies this lease has not been released or replaced on disk.
func (l *AccessLease) AssertActive() error {
	if l == nil || l.isReleased {
		return fmt.Errorf("%w: profile state access lease already released", ErrInstanceLockHeld)
	}
	owner, err := readAccessOwner(l.entryPath)
	if err != nil {
		return err
	}
	if owner == nil || owner.Token != l.token {
		return fmt.Errorf("%w: profile state access lease was lost: %s", ErrInstanceLockHeld, l.entryPath)
	}
	return nil
}

// Release removes the `.owner` file and its empty container directory.
func (l *AccessLease) Release() {
	if l == nil || l.isReleased {
		return
	}
	_ = os.Remove(l.entryPath)
	_ = os.Remove(l.targetDir)
	l.isReleased = true
}

// InspectLiveProfileBlockers non-destructively inspects a source Orca root for live Desktop/orcad/maintenance processes.
func InspectLiveProfileBlockers(userDataPath string) []LiveBlocker {
	var out []LiveBlocker
	seenBlockers := make(map[string]bool)
	blockerKey := func(host string, pid int) string {
		return strings.ToLower(host) + ":" + strconv.Itoa(pid)
	}

	if b := inspectOrcadLockBlocker(userDataPath); b != nil && !seenBlockers[blockerKey(b.Host, b.PID)] {
		seenBlockers[blockerKey(b.Host, b.PID)] = true
		out = append(out, *b)
	}
	realRoot, err := filepath.EvalSymlinks(userDataPath)
	if err != nil {
		realRoot = userDataPath
	}
	accessRoot := filepath.Join(realRoot, profileAccessFolderName)
	maintDir := filepath.Join(accessRoot, "maintenance")
	if entries, err := os.ReadDir(maintDir); err == nil {
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".owner") {
				p := filepath.Join(maintDir, e.Name())
				if owner, err := readAccessOwner(p); err == nil && owner != nil && !accessOwnerExited(owner, p) && !seenBlockers[blockerKey(owner.Host, owner.PID)] {
					seenBlockers[blockerKey(owner.Host, owner.PID)] = true
					out = append(out, LiveBlocker{Role: "maintenance", PID: owner.PID, Host: owner.Host, Source: p})
				}
			}
		}
	}
	partDir := filepath.Join(accessRoot, "participants")
	if entries, err := os.ReadDir(partDir); err == nil {
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			p := filepath.Join(partDir, e.Name(), e.Name()+".owner")
			if owner, err := readAccessOwner(p); err == nil && owner != nil && !accessOwnerExited(owner, p) && !seenBlockers[blockerKey(owner.Host, owner.PID)] {
				seenBlockers[blockerKey(owner.Host, owner.PID)] = true
				out = append(out, LiveBlocker{Role: "participant", PID: owner.PID, Host: owner.Host, Source: p})
			}
		}
	}
	return out
}

func inspectOrcadLockBlocker(root string) *LiveBlocker {
	lockPath := filepath.Join(root, OrcadLockFileName)
	raw, _, err := readLimitedRegularFile(lockPath, maxOrcadLockBytes)
	if err != nil {
		return nil
	}
	var rec OrcadLockRecord
	if json.Unmarshal(raw, &rec) == nil && rec.PID > 0 && isOrcadLockRecordLive(&rec) {
		role := rec.Role
		if role == "" {
			role = "orcad"
		}
		return &LiveBlocker{Role: role, PID: rec.PID, Host: rec.Host, Source: lockPath}
	}
	return nil
}
