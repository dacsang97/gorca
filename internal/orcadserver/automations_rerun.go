package orcadserver

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

type automationRerunRequest struct {
	AutomationID, RunID, ClientWriteID string
	ExpectedOwner                      *AutomationOwnerPrecondition
}

func isAutomationRerun(run AutomationRun) bool { return rawJSONSet(run.ExtraFields["rerun"]) }

func rerunOrigin(run AutomationRun) orcarpc.AutomationRerunInfo {
	var info orcarpc.AutomationRerunInfo
	if isAutomationRerun(run) {
		_ = json.Unmarshal(run.ExtraFields["rerun"], &info)
	}
	return info
}

// Keep only the occurrence, never the old session, permissions or result.
func (p automationRerunRequest) prepare(run *AutomationRun, runs []AutomationRun) (*AutomationRun, *orcarpc.RPCError) {
	var source *AutomationRun
	for i := range runs {
		r := &runs[i]
		if r.AutomationID != p.AutomationID {
			continue
		}
		if r.ID == p.RunID {
			source = r
		}
		if p.ClientWriteID != "" && rawString(r.ExtraFields["rerunWriteId"]) == p.ClientWriteID {
			if rerunOrigin(*r).SourceRunID != p.RunID {
				return nil, rpcError("conflict", "This request already retried a different run.")
			}
			return r, nil
		}
	}
	if source == nil {
		return nil, rpcError("not_found", "That run is no longer in this automation’s history.")
	}
	if !IsFinalAutomationRunStatus(source.Status) {
		return nil, rpcError("conflict", "That run has not finished yet.")
	}
	if source.ErrorCode == "mailSenderNotConfirmed" {
		return nil, rpcError("forbidden", "An unconfirmed sender’s message cannot be rerun.")
	}
	origin := firstNonempty(rerunOrigin(*source).OriginalRunID, source.ID)
	for i := range runs {
		r := &runs[i]
		if r.AutomationID == p.AutomationID && !IsFinalAutomationRunStatus(r.Status) && rerunOrigin(*r).OriginalRunID == origin {
			if p.ClientWriteID != "" {
				// Only acknowledge writes whose receipt is durably associated with this run.
				return nil, rpcError("conflict", "This occurrence is already being rerun.")
			}
			return r, nil
		}
	}
	run.ScheduledFor = source.ScheduledFor
	if source.OccurrenceCount > 1 && source.LastOccurrenceAt != nil {
		run.ScheduledFor = max(run.ScheduledFor, *source.LastOccurrenceAt)
	}
	run.ScheduledTimezone = source.ScheduledTimezone
	ref, _ := json.Marshal(orcarpc.AutomationRerunInfo{SourceRunID: source.ID, OriginalRunID: origin})
	run.ExtraFields = map[string]json.RawMessage{"rerun": ref}
	if p.ClientWriteID != "" {
		run.ExtraFields["rerunWriteId"], _ = json.Marshal(p.ClientWriteID)
	}
	if event := source.ExtraFields["event"]; rawJSONSet(event) {
		run.ExtraFields["event"] = event
	} else if source.Trigger == "event" {
		return nil, rpcError("not_found", "The original event is no longer available.")
	}
	return nil, nil
}

func automationRerunPrompt(prompt string, run AutomationRun) string {
	if !isAutomationRerun(run) || (!rawJSONSet(run.ExtraFields["event"]) && automationSlashCommand.MatchString(strings.TrimSpace(prompt))) {
		return prompt
	}
	zone := "The original time zone was not recorded. Ask if a local date is ambiguous."
	if run.ScheduledTimezone != "" {
		zone = fmt.Sprintf("The original time zone was %q.", run.ScheduledTimezone)
	}
	return fmt.Sprintf("%s\n\n[GOrca: retry of run %q. Interpret relative dates at %s, not now. %s]", prompt, rerunOrigin(run).OriginalRunID, time.UnixMilli(run.ScheduledFor).UTC().Format(time.RFC3339), zone)
}
