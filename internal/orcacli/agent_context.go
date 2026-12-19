package orcacli

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
)

//go:embed agent-context.json
var agentContextJSON []byte

func printAgentContext(out io.Writer, jsonOut bool) int {
	if jsonOut {
		if _, err := out.Write(agentContextJSON); err != nil {
			return 1
		}
		return 0
	}
	var schema struct{ CommandCount, SchemaVersion int }
	if json.Unmarshal(agentContextJSON, &schema) != nil {
		return 1
	}
	_, err := fmt.Fprintf(out, "%d commands (schema v%d).\nRun `orca agent-context --json` for the full machine-readable command schema.\n", schema.CommandCount, schema.SchemaVersion)
	if err != nil {
		return 1
	}
	return 0
}
