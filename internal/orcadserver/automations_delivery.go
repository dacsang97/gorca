package orcadserver

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcadserver/profile"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

var errNoReplyThread = errors.New("This event has no conversation to reply to.")

func threadTarget(a Automation) bool {
	t := a.botTarget()
	return t != nil && t.ResultsTo == "thread" && t.RunsIn == "new" && t.Chat == nil
}

// An edit to the prompt or filters can change what gets published just as much as an edit to the target.
func (s *runtimeServer) authorizeThreadDelivery(ctx context.Context, principal *paired.Principal, fields map[string]json.RawMessage, next Automation) *orcarpc.RPCError {
	if target := next.botTarget(); target != nil && target.ResultsTo == "thread" {
		eligible := len(next.discordTriggers()) != 0
		for _, rule := range next.githubTriggers() {
			if rule.Event != "workflow_finished" {
				eligible = true
				break
			}
		}
		if !threadTarget(next) || !eligible {
			return rpcError("invalid_argument", "To reply to the source, choose a new chat per run and a GitHub or Discord event.")
		}
	}
	caller, err := s.automationCallerOf(ctx, principal, fields)
	if err != nil {
		return err
	}
	owner := caller.app || principal == nil && caller.localOwner()
	if principal != nil {
		owner = !principal.HasCapability(orcarpc.CLIAgentCallerClientCapability) && (caller.app || s.isBotPermissionPersonCaller(ctx))
	}
	if !owner || rawString(fields["callerToolToken"]) != "" {
		return rpcError("forbidden", "Only the owner can configure an automation that posts replies to GitHub or Discord.")
	}
	return nil
}

func threadReplyRequested(a Automation, r AutomationRun) bool {
	return r.Trigger == "event" && !isAutomationRerun(r) && r.Delivery != nil && r.Delivery.State == "requested" && r.Delivery.Revision == a.UpdatedAt && threadTarget(a)
}

// Persist the answer and consume the right to post before doing network IO. A restart after a
// provider accepted the request must never post again, even when the acknowledgement was lost.
func (svc *AutomationService) finishThreadReply(ctx context.Context, store *profile.Store, profileID string, auto Automation, run AutomationRun) AutomationRun {
	text, quiet := run.cleanBotOutput()
	var send bool
	err := mutateAutomationsInStore(ctx, store, profileID, false, true, func(autos []Automation, runs []AutomationRun) ([]Automation, []AutomationRun, bool, bool, error) {
		for i := range runs {
			r := &runs[i]
			if r.ID != run.ID || r.AutomationID != auto.ID {
				continue
			}
			if r.Status != "dispatched" || r.Delivery == nil || r.Delivery.State != "requested" || ctx.Err() != nil {
				return autos, runs, false, false, nil
			}
			current := automationByID(autos, auto.ID)
			receipt := &orcarpc.AutomationResultDelivery{State: "skipped"}
			switch {
			case quiet:
				receipt.Detail = "The bot requested a quiet result."
			case text == "" || run.OutputSnapshot.Truncated:
				receipt.Detail = "No complete answer was available to send."
			case current == nil || !current.Enabled || !threadReplyRequested(*current, *r) || !threadReplyRequested(auto, run) || r.Delivery.Revision != run.Delivery.Revision:
				receipt.Detail = "The automation changed or was paused before the reply was ready."
			default:
				send = true
				receipt.State, receipt.Detail = "unconfirmed", "Check the source conversation before posting again."
				run.ErrorCode = "resultUnconfirmed"
			}
			run.Delivery = receipt
			*r = run
			return autos, runs, false, true, nil
		}
		return autos, runs, false, false, nil
	})
	if err != nil {
		svc.s.logDiag("automation_reply_claim_failed", map[string]any{"runId": run.ID})
		return run
	}
	if !send {
		return run
	}
	destination, postErr := svc.s.postAutomationResult(ctx, store, profileID, auto, run, orcarpc.PlainItemLinks(text))
	run.ErrorCode = ""
	run.Delivery = &orcarpc.AutomationResultDelivery{Destination: destination, State: "sent"}
	if errors.Is(postErr, errNoReplyThread) {
		run.Delivery.State, run.Delivery.Detail = "skipped", postErr.Error()
	} else if postErr != nil {
		run.ErrorCode = "resultDeliveryFailed"
		run.Delivery.State, run.Delivery.Detail = "failed", postErr.Error()
	}
	if err := svc.saveRunMutation(context.Background(), store, profileID, run); err != nil {
		svc.s.logDiag("automation_reply_receipt_failed", map[string]any{"runId": run.ID})
	}
	return run
}

func (s *runtimeServer) postAutomationResult(ctx context.Context, store *profile.Store, profileID string, auto Automation, run AutomationRun, text string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if ctx.Err() != nil || s.catalog.currentStore() != store || store.ActiveProfileID() != profileID || !s.botsEnabled(ctx) {
		return "", errors.New("The bot’s host or profile is no longer active.")
	}
	target := auto.botTarget()
	b, err := s.resolveAutomationBot(ctx, target.BotID)
	if err != nil || botString(b, "id") != target.BotID || boolOfAny(b["paused"]) {
		return "", errors.New("The bot is paused or no longer available.")
	}
	if ev := run.githubEvent(); ev != nil {
		if ev.NotifyOnly {
			return "GitHub", errNoReplyThread
		}
		return s.postGithubAutomationResult(ctx, b, auto, *ev, run.ID, text)
	}
	if ev := run.discordEvent(); ev != nil {
		return s.postDiscordAutomationResult(ctx, b, auto, *ev, run.ID, text)
	}
	return "", errNoReplyThread
}
