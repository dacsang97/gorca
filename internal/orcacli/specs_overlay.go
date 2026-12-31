package orcacli

import (
	"slices"
	"sort"
	"sync"
)

var (
	automationSpecBooleanFlags = []string{
		"disabled",
		"enabled",
		"fresh-session",
		"once",
		"reuse-session",
	}

	automationSpecExtraFlags = []string{
		"keep-clean-workspaces",
		"permission-mode",
		"prompt-file",
		"run-timeout-minutes",
		"setup-trust-hash",
		"surface",
	}
)

// effectiveCommandSpecs applies runtime overlays (BooleanFlags, aliases, and GOrca guardrail flags)
// to the pinned catalog. Keep older commands working when replacing the reference checkout.
var effectiveCommandSpecs = sync.OnceValue(func() []CommandSpec {
	base := getCommandSpecs()
	out := make([]CommandSpec, len(base))
	for i, s := range base {
		cp := s
		if len(cp.Path) >= 2 && cp.Path[0] == "automations" {
			switch cp.Path[1] {
			case "cancel-run":
				rerun := cp
				rerun.Path = []string{"automations", "rerun"}
				out = append(out, rerun)
			case "create":
				cp.BooleanFlags = appendUniqueStrings(cp.BooleanFlags, automationSpecBooleanFlags...)
				cp.AllowedFlags = appendUniqueSortedStrings(cp.AllowedFlags, automationSpecExtraFlags...)
			case "edit":
				cp.Aliases = appendAliasIfMissing(cp.Aliases, []string{"automations", "update"})
				cp.BooleanFlags = appendUniqueStrings(cp.BooleanFlags, automationSpecBooleanFlags...)
				cp.AllowedFlags = appendUniqueSortedStrings(cp.AllowedFlags, automationSpecExtraFlags...)
			case "remove":
				cp.Aliases = appendAliasIfMissing(cp.Aliases, []string{"automations", "rm"})
			}
		}
		// GOrca has no bots UI yet: the owner makes a bot to take over another app's from here (P14).
		if slices.Equal(cp.Path, []string{"bot", "create"}) {
			cp.AllowedFlags = appendUniqueSortedStrings(cp.AllowedFlags, "import", "import-agent", "import-path")
		}
		out[i] = cp
	}
	for _, delta := range referenceSpecDelta {
		if slices.Equal(delta.Path, []string{"bot", "set"}) {
			delta.AllowedFlags = appendUniqueSortedStrings(delta.AllowedFlags, "all-bots", "code-work", "questions")
			delta.BooleanFlags = appendUniqueStrings(delta.BooleanFlags, "all-bots")
		}
		i := slices.IndexFunc(out, func(s CommandSpec) bool { return slices.Equal(s.Path, delta.Path) })
		if i < 0 {
			out = append(out, delta)
			continue
		}
		spec := &out[i]
		spec.AllowedFlags = appendUniqueSortedStrings(spec.AllowedFlags, delta.AllowedFlags...)
		spec.BooleanFlags = appendUniqueStrings(spec.BooleanFlags, delta.BooleanFlags...)
		spec.ValueFlags = appendUniqueStrings(spec.ValueFlags, delta.ValueFlags...)
		spec.RepeatableFlags = appendUniqueStrings(spec.RepeatableFlags, delta.RepeatableFlags...)
		spec.PositionalArgs = appendUniqueStrings(spec.PositionalArgs, delta.PositionalArgs...)
		spec.Destructive = spec.Destructive || delta.Destructive
		spec.BrowserPageTarget = spec.BrowserPageTarget || delta.BrowserPageTarget
		spec.VariadicPositional = spec.VariadicPositional || delta.VariadicPositional
		for _, alias := range delta.Aliases {
			spec.Aliases = appendAliasIfMissing(spec.Aliases, alias)
		}
	}
	return out
})

func appendUniqueStrings(dst []string, items ...string) []string {
	out := slices.Clone(dst)
	for _, it := range items {
		if !slices.Contains(out, it) {
			out = append(out, it)
		}
	}
	return out
}

func appendUniqueSortedStrings(dst []string, items ...string) []string {
	out := appendUniqueStrings(dst, items...)
	sort.Strings(out)
	return out
}

func appendAliasIfMissing(aliases [][]string, candidate []string) [][]string {
	for _, existing := range aliases {
		if slices.Equal(existing, candidate) {
			return aliases
		}
	}
	out := slices.Clone(aliases)
	return append(out, candidate)
}
