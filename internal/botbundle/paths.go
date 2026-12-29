package botbundle

import (
	"path"
	"regexp"
	"strings"
)

// CarriedFile lists the files of a bot's home that go with it, whether copied from Orca or carried in
// an export: the soul, memory notes and skills, without the files and folders that hold sign-ins.
func CarriedFile(rel string) bool {
	switch {
	case rel == SoulName, rel == MemoryName:
	case strings.HasPrefix(rel, "memory/") && strings.HasSuffix(strings.ToLower(rel), ".md"):
	case strings.HasPrefix(rel, "skills/"):
	default:
		return false
	}
	for dir := path.Dir(rel); dir != "."; dir = path.Dir(dir) {
		if PrivateName(dir, true) {
			return false
		}
	}
	return !PrivateName(rel, false)
}

// PrivateName matches what an import and an export never read: files generated for one home, and
// files and folders named for keys, logins or chat history. rel is slash-separated.
func PrivateName(rel string, isDir bool) bool {
	base := strings.ToLower(path.Base(rel))
	if isDir {
		switch base {
		case "credentials", "devices", "identity", "sessions", "vault", "mcp-tokens", "logs", "sandboxes",
			".git", "node_modules", ".ssh", ".aws", ".kube", ".gnupg", ".docker":
			return true
		}
		return false
	}
	switch rel {
	case "bot.json", "AGENTS.md", "CLAUDE.md", "tools.json":
		return true
	}
	switch base {
	case "auth.json", ".npmrc", ".netrc", ".pypirc", ".pgpass", "kubeconfig", "known_hosts", "authorized_keys":
		return true
	}
	for _, suffix := range []string{".pem", ".key", ".enc", ".p12", ".pfx", ".jks", ".keystore", ".kdbx", ".ppk"} {
		if strings.HasSuffix(base, suffix) {
			return true
		}
	}
	for _, prefix := range []string{".env", "auth-profiles", "id_rsa", "id_dsa", "id_ecdsa", "id_ed25519", "id_"} {
		if strings.HasPrefix(base, prefix) {
			return true
		}
	}
	for _, word := range []string{"secret", "token", "credential", "keychain", "vault", "password", "kubeconfig"} {
		if strings.Contains(base, word) {
			return true
		}
	}
	return false
}

// windowsDevice matches names Windows opens as a device whatever folder they are in.
var windowsDevice = regexp.MustCompile(`(?i)^(con|prn|aux|nul|com[0-9]|lpt[0-9])(\..*)?$`)

// SafePath reports whether a zip entry's name is a plain relative path that means the same file on
// every system GOrca runs on.
func SafePath(name string) bool {
	if name == "" || len(name) > 400 || path.IsAbs(name) || path.Clean(name) != name {
		return false
	}
	for _, r := range name {
		if r < ' ' || r == 0x7f || strings.ContainsRune(`\:*?"<>|`, r) || r == '\uFFFD' {
			return false
		}
	}
	for _, part := range strings.Split(name, "/") {
		if part == "." || part == ".." || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") || windowsDevice.MatchString(part) {
			return false
		}
	}
	return true
}
