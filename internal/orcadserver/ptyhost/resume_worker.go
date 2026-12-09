package ptyhost

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
)

const (
	resumeTokenEnv       = "OSC7577_TOKEN"
	resumeOwnerGrace     = 2 * time.Second
	maxResumeOwners      = 64
	maxResumeAtStamp     = 16
	maxEarlyResumeFrames = 16
	maxResumeRecord      = 64 * 1024
)

type resumePresence uint8

const (
	resumeUnknown resumePresence = iota
	resumeAlive
	resumeGone
)

type resumeProcessID struct {
	PID   int
	Start uint64
}

func (p resumeProcessID) valid() bool {
	return p.PID > 0 && p.PID <= 1<<31-1 && p.Start != 0
}

type resumeProcess struct {
	resumeProcessID
	parent int
	owned  bool
}

type resumeScope struct {
	Boot      string
	Namespace string
	Machine   string
}

type savedResume struct {
	Source      ResumeSource
	Epoch       string
	Generation  string
	UID         int
	Scope       resumeScope
	Worker      resumeProcessID
	Root        resumeProcessID
	Owner       resumeProcessID
	Argv        []string
	CWD         string
	CWDReported bool
}

type verifiedResumeReport struct {
	resumeReport
	mac [sha256.Size]byte
}

type resumeStamp struct {
	stamp int64
	seen  [][sha256.Size]byte
}

type resumePane struct {
	// Immutable after publication.
	source     ResumeSource
	file       string
	token      string
	generation string

	// The resume worker lock protects the remainder of this state.
	root      resumeProcessID
	started   bool
	closed    bool
	pending   []verifiedResumeReport
	lastClock int64
	stamps    map[int]resumeStamp
	owner     resumeProcessID
	goneAt    time.Time
}

type resumeWorker struct {
	dir    *os.Root
	uid    int
	epoch  string
	scope  resumeScope
	worker resumeProcessID
	probe  func(int, int) (resumeProcess, resumePresence)

	// No code under this lock calls the daemon, bridge, or VT. The live VT
	// callback can take it; the janitor only visits panes with saved records.
	mu     sync.Mutex
	active map[*resumePane]struct{}
}

func scrubResumeToken() {
	for _, pair := range os.Environ() {
		if key, _, ok := strings.Cut(pair, "="); ok && strings.EqualFold(key, resumeTokenEnv) {
			_ = os.Unsetenv(key)
		}
	}
}

func newResumeWorker(stateDir string) *resumeWorker {
	if !resumeUnelevated() {
		return nil
	}
	uid := os.Getuid()
	self, status := resumeProbeProcess(os.Getpid(), uid)
	boot, ns := resumeBootScope()
	if status != resumeAlive || !self.owned || boot == "" {
		return nil
	}
	dir, err := os.OpenRoot(stateDir)
	if err != nil {
		return nil
	}
	info, err := dir.Stat(".")
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 || !resumeOwnedFile(info, uid) {
		_ = dir.Close()
		return nil
	}
	return &resumeWorker{
		dir: dir, uid: uid, epoch: rand.Text(), worker: self.resumeProcessID,
		scope: resumeScope{Boot: boot, Namespace: ns, Machine: orcad.ReadMachineIdentity()},
		probe: resumeProbeProcess, active: make(map[*resumePane]struct{}),
	}
}

func resumeFile(source ResumeSource) string {
	if !strings.HasPrefix(source.Handle, "term_") || len(source.Handle) < 6 ||
		!resumeSafeID(source.Handle) || !resumeSafeID(source.IncarnationID) {
		return ""
	}
	digest := sha256.Sum256([]byte(source.Handle + ":" + source.IncarnationID))
	return "osc7577-" + hex.EncodeToString(digest[:]) + ".json"
}

func resumeSafeID(id string) bool {
	if len(id) == 0 || len(id) > 96 {
		return false
	}
	for i := range len(id) {
		c := id[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

func (r *resumeWorker) generation() string {
	return orcad.ProgramResumeGeneration(r.dir.ReadFile(orcad.ProgramResumeSettingFile))
}

func (r *resumeWorker) newPane(handle, incarnation string) *resumePane {
	generation := r.generation()
	if generation == "" {
		return nil
	}
	source := ResumeSource{Handle: handle, IncarnationID: incarnation}
	if file := resumeFile(source); file != "" {
		return &resumePane{source: source, file: file, token: rand.Text(), generation: generation}
	}
	return nil
}

func (r *resumeWorker) ready(pane *resumePane, root resumeProcessID) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if pane.closed {
		return
	}
	pane.root, pane.started = root, true
	for _, report := range pane.pending {
		r.applyLocked(pane, report, pane.lastClock)
	}
	pane.pending = nil
}

func (r *resumeWorker) capture(pane *resumePane, body string, now int64) {
	parsed, ok := parseResumeReport(body, pane.token, now)
	if !ok {
		return
	}
	report := verifiedResumeReport{resumeReport: parsed}
	_, _ = hex.Decode(report.mac[:], []byte(body[len(body)-sha256.Size*2:])) // The parser authenticated the final hex MAC.
	r.mu.Lock()
	defer r.mu.Unlock()
	if pane.closed || now < pane.lastClock {
		return
	}
	pane.lastClock = now
	if !pane.started {
		// Bridge output can arrive before the spawn reply reaches its caller.
		// Do not trust even a MAC-valid report until we know the exact PTY root.
		if len(pane.pending) == maxEarlyResumeFrames {
			pane.pending = nil
			pane.started = true // Overflow fails closed until the real spawn reply.
			return
		}
		pane.pending = append(pane.pending, report)
		return
	}
	r.applyLocked(pane, report, now)
}

func (r *resumeWorker) applyLocked(pane *resumePane, report verifiedResumeReport, now int64) {
	if r.generation() != pane.generation {
		r.forgetLocked(pane)
		return
	}
	if max(now, report.stamp)-min(now, report.stamp) > resumeTimeSkew {
		return
	}
	prev, seen := pane.stamps[report.pid]
	if seen && report.stamp < prev.stamp {
		return
	}
	if seen && report.stamp == prev.stamp {
		for _, mac := range prev.seen {
			if mac == report.mac {
				return
			}
		}
	} else {
		prev = resumeStamp{stamp: report.stamp}
	}
	owner, ok := r.terminalOwner(report.pid, pane.root)
	if !ok {
		return
	}
	if len(report.argv) == 0 && owner == pane.owner {
		r.forgetLocked(pane)
	}
	if len(report.argv) == 0 && !report.clear {
		return // A malformed report withdraws this owner's command but does not advance the stamp.
	}
	if !seen && len(pane.stamps) == maxResumeOwners {
		for id, stamp := range pane.stamps {
			if stamp.stamp < now-resumeTimeSkew {
				delete(pane.stamps, id)
			}
		}
		if len(pane.stamps) == maxResumeOwners {
			return
		}
	}
	if len(prev.seen) == maxResumeAtStamp {
		return
	}
	if len(report.argv) != 0 {
		saved := savedResume{
			Source: pane.source, Epoch: r.epoch, UID: r.uid, Scope: r.scope, Worker: r.worker,
			Root: pane.root, Owner: owner, Argv: report.argv, CWD: report.cwd, CWDReported: report.cwd != "",
			Generation: pane.generation,
		}
		if saved.CWD == "" {
			saved.CWD = resumeOwnerCWD(owner)
		}
		if !r.save(pane.file, &saved) {
			r.forgetLocked(pane)
			return
		}
		pane.owner, pane.goneAt = owner, time.Time{}
		r.active[pane] = struct{}{}
	}
	prev.seen = append(prev.seen, report.mac)
	if pane.stamps == nil {
		pane.stamps = make(map[int]resumeStamp)
	}
	pane.stamps[report.pid] = prev
}

func (r *resumeWorker) terminalOwner(pid int, root resumeProcessID) (resumeProcessID, bool) {
	if !root.valid() || pid <= 0 || pid > 1<<31-1 {
		return resumeProcessID{}, false
	}
	var owner resumeProcessID
	var childStart uint64
	for depth := range 128 {
		if pid <= 0 {
			break
		}
		p, status := r.probe(pid, r.uid)
		if status != resumeAlive || !p.owned || !p.resumeProcessID.valid() || p.PID != pid ||
			(childStart != 0 && p.Start > childStart) || p.Start < root.Start {
			break
		}
		if depth == 0 {
			owner = p.resumeProcessID
		}
		if pid == root.PID {
			if p.resumeProcessID != root {
				break
			}
			if owner != root {
				current, status := r.probe(owner.PID, r.uid)
				if status != resumeAlive || !current.owned || current.resumeProcessID != owner {
					break
				}
			}
			return owner, true
		}
		childStart, pid = p.Start, p.parent
	}
	return resumeProcessID{}, false
}

func (r *resumeWorker) forgetLocked(pane *resumePane) {
	if pane.owner.valid() {
		_ = r.remove(pane.file)
		delete(r.active, pane)
		pane.owner, pane.goneAt = resumeProcessID{}, time.Time{}
	}
}

func (w *daemonWorker) closeResume(sess *workerSession) {
	if pane := sess.resume; pane != nil {
		r := w.resume
		r.mu.Lock()
		pane.closed, pane.pending, pane.stamps = true, nil, nil
		r.forgetLocked(pane)
		r.mu.Unlock()
	}
}

func (r *resumeWorker) prune(now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for pane := range r.active {
		if r.presence(pane.owner) != resumeGone {
			pane.goneAt = time.Time{}
			continue
		}
		if pane.goneAt.IsZero() {
			pane.goneAt = now
		} else if now.Sub(pane.goneAt) >= resumeOwnerGrace {
			r.forgetLocked(pane)
		}
	}
}

func (r *resumeWorker) presence(id resumeProcessID) resumePresence {
	if !id.valid() {
		return resumeUnknown
	}
	p, status := r.probe(id.PID, -1)
	if status == resumeAlive && p.resumeProcessID != id {
		if p.PID == id.PID && p.resumeProcessID.valid() {
			return resumeGone // Numeric PID was reused.
		}
		return resumeUnknown
	}
	return status
}

func (r *resumeWorker) save(file string, record *savedResume) bool {
	data, err := json.Marshal(record)
	if err != nil || len(data) > maxResumeRecord {
		return false
	}
	name := ".osc7577-" + rand.Text()
	f, err := r.dir.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return false
	}
	err = f.Chmod(0o600)
	if err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil || closeErr != nil || r.dir.Rename(name, file) != nil {
		_ = r.dir.Remove(name)
		return false
	}
	r.syncDir()
	return true
}

func (r *resumeWorker) remove(file string) bool {
	if err := r.dir.Remove(file); err != nil {
		return false
	}
	r.syncDir()
	return true
}

func (r *resumeWorker) syncDir() {
	if dir, err := r.dir.Open("."); err == nil {
		_ = dir.Sync()
		_ = dir.Close()
	}
}

func (r *resumeWorker) consume(source *ResumeSource) *savedResume {
	if source == nil {
		return nil
	}
	name := resumeFile(*source)
	if name == "" {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	generation := r.generation()
	if generation == "" {
		return nil
	}
	f, err := r.dir.OpenFile(name, os.O_RDONLY|resumeReadFlags, 0)
	if err != nil {
		return nil
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 ||
		!resumeOwnedFile(info, r.uid) || info.Size() > maxResumeRecord {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(f, maxResumeRecord+1))
	var saved savedResume
	if err != nil || len(data) > maxResumeRecord || json.Unmarshal(data, &saved) != nil ||
		(saved.Generation != generation && !(saved.Generation == "" && generation == "environment")) ||
		saved.Source != *source || saved.UID != r.uid || saved.Epoch == "" || saved.Epoch == r.epoch ||
		!saved.Worker.valid() || !saved.Root.valid() || !saved.Owner.valid() || len(saved.Argv) == 0 ||
		saved.Scope.Boot == "" || saved.Scope.Machine != r.scope.Machine || saved.Scope.Namespace != r.scope.Namespace {
		return nil
	}
	if saved.Scope.Boot == r.scope.Boot {
		if r.presence(saved.Worker) != resumeGone ||
			r.presence(saved.Root) != resumeGone || (saved.Owner != saved.Root && r.presence(saved.Owner) != resumeGone) {
			return nil
		}
	} else if r.scope.Machine == "" {
		return nil // A different boot proves old processes gone only on this machine.
	}
	// Retire the command before launching anything. A retry must see no record.
	if !r.remove(name) {
		return nil
	}
	return &saved
}

// Shell source is constant. Absolute names never resolve to a builtin; bare
// names are handed to the system env's execvp, not to the shell command lookup.
const resumeShellScript = `set +x
gorca_shell=$1 gorca_cwd=$2 gorca_required=$3
shift 3
gorca_fallback=$PWD
if { [ -z "$gorca_cwd" ] || CDPATH= cd -P "$gorca_cwd" || [ -z "$gorca_required" ]; } 2>/dev/null; then
  case "$1" in
    /*) if [ -f "$1" ] && [ -x "$1" ]; then exec "$@"; fi ;;
    *=*) ;; # env would treat the program name as an assignment
    *)
      gorca_path=${PATH-/usr/bin:/bin}
      while :; do
        gorca_dir=${gorca_path%%:*}
        gorca_candidate=${gorca_dir:-.}/$1
        if [ -f "$gorca_candidate" ] && [ -x "$gorca_candidate" ] && [ -x /usr/bin/env ]; then
          PATH=${PATH-/usr/bin:/bin} exec /usr/bin/env -- "$@"
        fi
        case "$gorca_path" in *:*) gorca_path=${gorca_path#*:} ;; *) break ;; esac
      done ;;
  esac
fi
CDPATH= cd -P "$gorca_fallback" 2>/dev/null
exec "$gorca_shell" -l`

func resumeShellArgs(shell string, saved *savedResume) []string {
	if !filepath.IsAbs(shell) {
		return nil
	}
	switch filepath.Base(shell) {
	case "sh", "bash", "zsh", "dash", "ksh":
	default:
		return nil
	}
	// A private-path check protects the on-disk record; never expose it as
	// executable shell input even if its contents have been corrupted.
	if len(saved.Argv) == 0 || !validResumeCommand(saved.Argv[0]) ||
		(saved.CWD != "" && !filepath.IsAbs(saved.CWD)) {
		return nil
	}
	args := make([]string, 6, 6+len(saved.Argv))
	args[0], args[1], args[2], args[3], args[4] = "-lic", resumeShellScript, "gorca-resume", shell, saved.CWD
	if saved.CWDReported {
		info, err := os.Stat(saved.CWD)
		if err != nil || !info.IsDir() {
			return nil
		}
		args[5] = "1"
	}
	return append(args, saved.Argv...)
}
