package orcadserver

import (
	"net/url"
	"regexp"
	"strings"
)

// A look's gh may read github.com and nothing else: gh contacts whatever host a repo value or a
// URL argument names, so every argument is checked per subcommand. Known flags only; repo values
// and URLs only for github.com.

// ghFlag is one flag a look may pass: its short form (or "") and whether it takes a value.
type ghFlag struct {
	short string
	value bool
}

type ghSpec struct {
	flags      map[string]ghFlag // by long name
	positional int               // how many selectors (a number, branch, URL or run id) it takes
}

// No --jq/-q: gh's jq reads the environment (`env`, `$ENV`), which holds tokens. Flags are an
// allow-list, so every spelling of it (--jq x, --jq=x, -qx, -q x) is refused as an unknown flag.
// --template stays: gh's templates have no env function.
var ghCommonFlags = map[string]ghFlag{
	"repo": {"R", true}, "json": {"", true}, "template": {"t", true},
}

func ghFlags(extra map[string]ghFlag) map[string]ghFlag {
	out := map[string]ghFlag{}
	for k, v := range ghCommonFlags {
		out[k] = v
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

var lookGhSpecs = map[string]ghSpec{
	"pr view":    {ghFlags(map[string]ghFlag{"comments": {"c", false}}), 1},
	"pr list":    {ghFlags(map[string]ghFlag{"assignee": {"a", true}, "author": {"A", true}, "base": {"B", true}, "draft": {"d", false}, "head": {"H", true}, "label": {"l", true}, "limit": {"L", true}, "state": {"s", true}, "app": {"", true}}), 0},
	"pr checks":  {ghFlags(map[string]ghFlag{"required": {"", false}}), 1},
	"pr diff":    {ghFlags(map[string]ghFlag{"color": {"", true}, "name-only": {"", false}, "patch": {"", false}, "exclude": {"e", true}}), 1},
	"issue view": {ghFlags(map[string]ghFlag{"comments": {"c", false}}), 1},
	"issue list": {ghFlags(map[string]ghFlag{"assignee": {"a", true}, "author": {"A", true}, "label": {"l", true}, "limit": {"L", true}, "milestone": {"m", true}, "mention": {"", true}, "state": {"s", true}, "app": {"", true}}), 0},
	"run view":   {ghFlags(map[string]ghFlag{"job": {"j", true}, "log": {"", false}, "log-failed": {"", false}, "verbose": {"v", false}, "exit-status": {"", false}, "attempt": {"a", true}}), 1},
	"run list":   {ghFlags(map[string]ghFlag{"all": {"a", false}, "branch": {"b", true}, "commit": {"c", true}, "created": {"", true}, "event": {"e", true}, "limit": {"L", true}, "status": {"s", true}, "user": {"u", true}, "workflow": {"w", true}}), 0},
}

var ghRepoName = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)

// lookGhRepoOK: a -R/--repo value for github.com: OWNER/REPO, github.com/OWNER/REPO or
// https://github.com/OWNER/REPO.
func lookGhRepoOK(v string) bool {
	rest := v
	if low := strings.ToLower(v); strings.HasPrefix(low, "https://github.com/") {
		rest = v[len("https://github.com/"):]
	} else if strings.HasPrefix(low, "github.com/") {
		rest = v[len("github.com/"):]
	}
	return ghRepoName.MatchString(rest)
}

// lookGhURLOK: an https://github.com/... URL with no userinfo, port or odd host.
func lookGhURLOK(v string) bool {
	if strings.ContainsAny(v, "\\@ \t") {
		return false
	}
	u, err := url.Parse(v)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Opaque != "" {
		return false
	}
	return strings.EqualFold(u.Host, "github.com")
}

// lookGhSelectorOK: a pull request, issue or run selector: a number, a branch, or a github.com URL.
func lookGhSelectorOK(v string) bool {
	low := strings.ToLower(v)
	if strings.HasPrefix(low, "http:") || strings.HasPrefix(low, "https:") {
		return lookGhURLOK(v)
	}
	return !strings.Contains(v, "://")
}

// lookGhArgsOK checks what follows `gh <cmd> <sub>`.
func lookGhArgsOK(sub string, args []string) bool {
	spec, ok := lookGhSpecs[sub]
	if !ok {
		return false
	}
	short := map[byte]ghFlag{}
	for _, f := range spec.flags {
		if f.short != "" {
			short[f.short[0]] = f
		}
	}
	positionals := 0
	for i := 0; i < len(args); i++ {
		a := args[i]
		next := func() (string, bool) {
			if i+1 >= len(args) {
				return "", false
			}
			i++
			return args[i], true
		}
		var name, val string
		switch {
		case a == "-" || !strings.HasPrefix(a, "-"):
			positionals++
			if positionals > spec.positional || !lookGhSelectorOK(a) {
				return false
			}
			continue
		case a == "--" || a == "---":
			return false
		case strings.HasPrefix(a, "--"):
			name = a[2:]
			var has bool
			if k := strings.IndexByte(name, '='); k >= 0 {
				name, val, has = name[:k], name[k+1:], true
			}
			f, known := spec.flags[name]
			if !known {
				return false
			}
			if !f.value {
				if has && val != "true" && val != "false" {
					return false
				}
				continue
			}
			if !has {
				var got bool
				if val, got = next(); !got {
					return false
				}
			}
		default:
			// A cluster of short flags; a value flag takes the rest (or the next word), as pflag does.
			rest := a[1:]
			done := false
			for j := 0; j < len(rest) && !done; j++ {
				sf, known := short[rest[j]]
				if !known {
					return false
				}
				if !sf.value {
					continue
				}
				name, done = "", true
				val = strings.TrimPrefix(rest[j+1:], "=")
				if j+1 == len(rest) {
					var got bool
					if val, got = next(); !got {
						return false
					}
				}
				for k, ff := range spec.flags {
					if ff == sf {
						name = k
					}
				}
			}
			if !done {
				continue
			}
		}
		if name == "repo" && !lookGhRepoOK(val) {
			return false
		}
	}
	return true
}
