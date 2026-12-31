package orcadserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// The normalized rule ID binds the original filters. Recheck its destination
// independently; links, comment text and the run's prompt are never routing data.
func githubReplyRoute(auto Automation, ev githubRunEvent) (destination, path string, err error) {
	const unknown = "GitHub thread"
	if ev.Source != "github" || ev.TriggerID == "" || ev.Place == "" || githubRepoOf(ev.Place) != ev.Place {
		return unknown, "", errors.New("Invalid GitHub event or repository")
	}
	owner, name, _ := strings.Cut(ev.Place, "/")
	if owner == "." || name == "." {
		return unknown, "", errors.New("Invalid GitHub repository")
	}
	bound := false
	for _, rule := range auto.githubTriggers() {
		if rule.ID == ev.TriggerID && rule.Event == ev.Event &&
			(rule.Subject == "" || strings.EqualFold(rule.Subject, ev.Subject)) &&
			(len(rule.In) == 0 || containsFold(rule.In, ev.Place)) &&
			(rule.Subject != "" || len(rule.In) > 0 || githubNotificationEvents[rule.Event]) {
			bound = true
			break
		}
	}
	if !bound {
		return unknown, "", errors.New("GitHub event does not match the automation's rule")
	}
	if ev.Subject == "" && (ev.Event == "workflow_finished" || githubNotificationEvents[ev.Event]) {
		return "GitHub " + ev.Place, "", errNoReplyThread
	}
	repo, number := splitSubject(ev.Subject)
	if ev.Event == "workflow_finished" || number <= 0 || !strings.EqualFold(repo, ev.Place) || ev.Subject != fmt.Sprintf("%s#%d", repo, number) {
		return unknown, "", errors.New("Invalid GitHub issue or pull request")
	}
	destination = "GitHub " + ev.Subject
	if ev.Event == "review_comment" || ev.ReviewRootID != 0 {
		destination += " review thread"
		if ev.ReviewRootID <= 0 || !oneOf(ev.Event, "review_comment", "mentioned") {
			return destination, "", errors.New("Cannot verify the GitHub review thread")
		}
		return destination, fmt.Sprintf("repos/%s/pulls/%d/comments/%d/replies", repo, number, ev.ReviewRootID), nil
	}
	// GitHub uses the issue comments endpoint for PR conversations too.
	return destination, fmt.Sprintf("repos/%s/issues/%d/comments", repo, number), nil
}

// The original asker must still be allowed to ask. Don't use a cached write
// permission to authorize a public reply after a possibly long turn.
func (s *runtimeServer) githubReplyAllowed(ctx context.Context, b botRecord, ev githubRunEvent) bool {
	if ev.NotifyOnly {
		return false
	}
	if githubNoAskerEvents[ev.Event] {
		return ev.Asker == "" && ev.Actor == "" && !ev.FromOwner
	}
	if ev.Actor == "" || ghLogin(ev.Actor) != ev.Actor {
		return false
	}
	if ev.FromOwner || ev.Actor == ev.OwnerLogin {
		return ev.Asker == "owner" && ev.FromOwner && ev.Actor == ev.OwnerLogin
	}
	switch ev.Asker {
	case "member":
		return githubBotMember(b, ev.ActorID)
	case "collaborator":
		allowed, _ := s.githubWritePermission(ctx, ev.Place, ev.Actor)
		return allowed
	}
	return false
}

// The run has already claimed its single delivery attempt. Never retry a POST
// after an ambiguous failure, or fall back from an inline review to the whole PR.
func (s *runtimeServer) postGithubAutomationResult(ctx context.Context, b botRecord, auto Automation, ev githubRunEvent, runID, text string) (string, error) {
	destination, path, err := githubReplyRoute(auto, ev)
	if err != nil {
		return destination, err
	}
	target := auto.botTarget()
	if target == nil || target.BotID != botString(b, "id") || target.RunsIn != "new" || target.ResultsTo != "thread" || runID == "" || strings.TrimSpace(text) == "" {
		return destination, errors.New("No GitHub reply was authorized for this run")
	}
	if ev.OwnerID <= 0 || !ghLoginText.MatchString(ev.OwnerLogin) {
		return destination, errors.New("The event's GitHub account could not be verified")
	}
	if !s.githubReplyAllowed(ctx, b, ev) {
		return destination, errors.New("This GitHub event is not authorized for a reply")
	}
	marker := botMarkerPrefix + target.BotID + " -->"
	if !strings.HasSuffix(strings.TrimSpace(text), marker) {
		text += "\n\n" + marker
	}
	body, _ := json.Marshal(map[string]string{"body": text})
	owner, why := s.githubAccount(ctx, true)
	if why != "" {
		return destination, errors.New(why)
	}
	if owner.ID != ev.OwnerID || owner.Login != ev.OwnerLogin {
		return destination, errors.New("The signed-in GitHub account changed since this event")
	}
	reply, err := s.ghCall(ctx, ghRequest{Path: path, PostJSON: body})
	if errors.Is(err, errGhRateLimited) {
		return destination, errGhRateLimited
	}
	if err != nil {
		return destination, errors.New("Could not confirm the GitHub reply; check the thread before posting again")
	}
	if reply.Status != http.StatusCreated {
		return destination, fmt.Errorf("GitHub did not confirm the reply (HTTP %d)", reply.Status)
	}
	return destination, nil
}
