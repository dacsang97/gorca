package automations

import (
	"fmt"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

// ImportFromOrcaSummary turns an "Import from Orca" result into one toast line.
func ImportFromOrcaSummary(res orcarpc.OrcaAutomationImportResult) string {
	if res.Found == 0 {
		return "No automations found in Orca"
	}
	skipped := ""
	if n := len(res.Skipped); n > 0 {
		first := res.Skipped[0]
		skipped = fmt.Sprintf("Skipped %s: %s", first.Name, first.Reason)
		if n > 1 {
			skipped += fmt.Sprintf(" (+%d more)", n-1)
		}
	}
	if res.Imported == 0 {
		if skipped != "" {
			return "No automations imported. " + skipped
		}
		return "All Orca automations are already in GOrca"
	}
	msg := fmt.Sprintf("Imported %d %s from Orca, paused. Turn %s on after pausing %s in Orca.",
		res.Imported, plural(res.Imported, "automation", "automations"),
		plural(res.Imported, "it", "them"), plural(res.Imported, "the original", "the originals"))
	if skipped != "" {
		msg += " " + skipped
	}
	return msg
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
