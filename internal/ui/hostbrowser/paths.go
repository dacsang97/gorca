package hostbrowser

import (
	"path"
	"strings"
)

// Paths are spelled as the host spells them, whatever this computer runs.

func isDrive(p string) bool {
	return len(p) >= 2 && p[1] == ':' && (p[0]|0x20 >= 'a' && p[0]|0x20 <= 'z')
}

func isWindows(p string) bool { return isDrive(p) || strings.HasPrefix(p, `\\`) }

// clean drops what a path repeats: separators, "." and "..".
func clean(p string) string {
	if !isDrive(p) {
		if isWindows(p) {
			return p
		}
		return path.Clean(p)
	}
	rest := path.Clean("/" + strings.ReplaceAll(p[2:], `\`, "/"))
	return strings.ToUpper(p[:1]) + ":" + strings.ReplaceAll(rest, "/", `\`)
}

func join(dir, name string) string {
	if isWindows(dir) {
		return clean(strings.TrimRight(dir, `\/`) + `\` + name)
	}
	return clean(dir + "/" + name)
}

// parent is the folder above p. Above a drive are the drives, which a Windows host lists as "/".
func parent(p string) string {
	if isDrive(p) && len(clean(p)) == 3 {
		return "/"
	}
	return join(p, "..")
}

type crumb struct{ Name, Path string }

// crumbs are the folders from the root to p.
func crumbs(p string) []crumb {
	if p == "" {
		return nil
	}
	root, sep := "/", "/"
	if isWindows(p) {
		sep = `\`
		root = ""
		if isDrive(p) {
			root = p[:2] + sep
		}
	}
	var out []crumb
	if root != "" {
		out = append(out, crumb{root, root})
	}
	at := root
	for name := range strings.SplitSeq(strings.TrimPrefix(p, root), sep) {
		if name == "" {
			continue
		}
		switch {
		case at == "":
			at = `\\` + name
		case strings.HasSuffix(at, sep):
			at += name
		default:
			at += sep + name
		}
		out = append(out, crumb{name, at})
	}
	return out
}

// splitTyped reads the field as a path: the folder it names and what is typed after it, which
// filters that folder. isPath is false for a plain filter.
func splitTyped(text string, windows bool) (dir, rest string, isPath bool) {
	text = strings.TrimSpace(text)
	if text == "~" || text == ".." {
		return text, "", true
	}
	seps := "/"
	if windows || isWindows(text) || strings.HasPrefix(text, "~") {
		seps = `/\`
	}
	at := strings.LastIndexAny(text, seps)
	if at < 0 {
		return "", text, false
	}
	return text[:at+1], text[at+1:], true
}

func isAbs(p string) bool { return strings.HasPrefix(p, "/") || isWindows(p) }

// ExpandHome puts home in place of a leading "~".
func ExpandHome(path, home string) string {
	if path == "~" || strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
		return resolve(path, home, home)
	}
	return path
}

// resolve makes a typed folder absolute. It needs home only for a path starting with "~".
func resolve(typed, base, home string) string {
	rest, inHome := strings.CutPrefix(typed, "~")
	switch {
	case inHome && (rest == "" || strings.ContainsAny(rest[:1], `/\`)):
		return join(home, rest)
	case isAbs(typed):
		return clean(typed)
	}
	return join(base, typed)
}
