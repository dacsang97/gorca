package orcadserver

// Look around's consent marker. A bot looks only while its record says on AND this marker exists
// for it: the marker is written when the owner turns Look around on (bots.update, or the owner
// asking in the bot's own chat) and removed when it is turned off. It is tied to this computer
// (its machine id), this profile (installation id and folder) and the bot, keyed by a random
// secret, and kept in the user's config folder, outside the profile folder. A bot record that
// arrives from anywhere else (an import, a copied profile folder, a backup, a bot saved before this
// existed) carries `lookAround.on` without it, so it is off until its owner turns it on here.
//
// The mark is not tamper-proof: its secret sits in the same file, so a process of the same user can
// write a valid mark. It keeps a copied or imported record from acting as on; it is not a defence
// against code running as the owner.

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"

	"github.com/dacsang97/gorca/internal/orcad"
)

// lookAroundConsentDir is where consent marks live. Tests replace it.
var lookAroundConsentDir = func() string {
	d, err := os.UserConfigDir()
	if err != nil || d == "" {
		return ""
	}
	return filepath.Join(d, "GOrca", "look-around-consent")
}

var lookConsentMu sync.Mutex

type lookConsentFile struct {
	V      int               `json:"v"`
	Secret string            `json:"secret"`
	Bots   map[string]string `json:"bots"`
}

// lookConsentPath is this profile's marker file, named by a hash of its folder and installation.
func (s *runtimeServer) lookConsentPath() (path, installation string) {
	dir := lookAroundConsentDir()
	if dir == "" || s.root == "" {
		return "", ""
	}
	if ident := s.currentIdentity(); ident != nil {
		installation = ident.InstallationID
	}
	root, err := filepath.Abs(s.root)
	if err != nil {
		return "", ""
	}
	sum := sha256.Sum256([]byte(filepath.Clean(root) + "\x00" + installation))
	return filepath.Join(dir, hex.EncodeToString(sum[:12])+".json"), installation
}

func lookConsentMark(secret []byte, machine, installation, root, botID string) string {
	mac := hmac.New(sha256.New, secret)
	for _, part := range []string{"look-around", machine, installation, filepath.Clean(root), botID} {
		mac.Write([]byte(part))
		mac.Write([]byte{0})
	}
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (s *runtimeServer) readLookConsent(path string) (lookConsentFile, []byte) {
	var f lookConsentFile
	raw, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(raw, &f) != nil || f.V != 1 {
		return lookConsentFile{V: 1, Bots: map[string]string{}}, nil
	}
	secret, err := base64.RawURLEncoding.DecodeString(f.Secret)
	if err != nil || len(secret) < 16 {
		return lookConsentFile{V: 1, Bots: map[string]string{}}, nil
	}
	if f.Bots == nil {
		f.Bots = map[string]string{}
	}
	return f, secret
}

// lookConsentHas reports whether the owner turned Look around on for this bot on this computer
// and profile.
func (s *runtimeServer) lookConsentHas(botID string) bool {
	path, installation := s.lookConsentPath()
	if path == "" || botID == "" {
		return false
	}
	lookConsentMu.Lock()
	defer lookConsentMu.Unlock()
	f, secret := s.readLookConsent(path)
	mark := f.Bots[botID]
	if secret == nil || mark == "" {
		return false
	}
	root, _ := filepath.Abs(s.root)
	want := lookConsentMark(secret, orcad.ReadMachineIdentity(), installation, root, botID)
	return hmac.Equal([]byte(mark), []byte(want))
}

// lookConsentGrant records the owner's yes for this bot.
func (s *runtimeServer) lookConsentGrant(botID string) error {
	path, installation := s.lookConsentPath()
	if path == "" {
		return errors.New("no folder for Look around's consent outside the profile")
	}
	lookConsentMu.Lock()
	defer lookConsentMu.Unlock()
	f, secret := s.readLookConsent(path)
	if secret == nil {
		secret = make([]byte, 32)
		if _, err := rand.Read(secret); err != nil {
			return err
		}
		f = lookConsentFile{V: 1, Secret: base64.RawURLEncoding.EncodeToString(secret), Bots: map[string]string{}}
	}
	root, _ := filepath.Abs(s.root)
	f.Bots[botID] = lookConsentMark(secret, orcad.ReadMachineIdentity(), installation, root, botID)
	return s.writeLookConsent(path, f)
}

// lookConsentRevoke removes the mark: a bot turned off, or deleted, is off wherever its record
// shows up again.
func (s *runtimeServer) lookConsentRevoke(botID string) {
	path, _ := s.lookConsentPath()
	if path == "" {
		return
	}
	lookConsentMu.Lock()
	defer lookConsentMu.Unlock()
	f, secret := s.readLookConsent(path)
	if secret == nil || f.Bots[botID] == "" {
		return
	}
	delete(f.Bots, botID)
	_ = s.writeLookConsent(path, f)
}

func (s *runtimeServer) writeLookConsent(path string, f lookConsentFile) error {
	if err := orcad.EnsurePrivateDir(filepath.Dir(path)); err != nil {
		return err
	}
	raw, err := json.Marshal(f)
	if err != nil {
		return err
	}
	return orcad.WritePrivateFileAtomic(path, raw)
}
