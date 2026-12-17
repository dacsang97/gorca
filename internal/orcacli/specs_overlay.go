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
// to the SHA-256-locked `getCommandSpecs()` catalog while keeping the exact 454-spec count intact.
var effectiveCommandSpecs = sync.OnceValue(func() []CommandSpec {
	base := getCommandSpecs()
	out := make([]CommandSpec, len(base))
	for i, s := range base {
		cp := s
		if len(cp.Path) >= 2 && cp.Path[0] == "automations" {
			switch cp.Path[1] {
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
		// Orca's bot create takes --model/--effort (GOrca's bots.create honours both), and GOrca's
		// import/offer flows add the import flags and the --offer boolean.
		if slices.Equal(cp.Path, []string{"bot", "create"}) {
			cp.AllowedFlags = appendUniqueSortedStrings(cp.AllowedFlags, "import", "import-agent", "import-path", "model", "effort")
			cp.BooleanFlags = appendUniqueStrings(cp.BooleanFlags, "offer")
		}
		out[i] = cp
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
