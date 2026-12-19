package orcadserver

import (
	"context"
	"strconv"
	"strings"
	"time"
)

func toAnySliceStrings(list []string) []any {
	out := make([]any, len(list))
	for i, v := range list {
		out[i] = v
	}
	return out
}

func toAnySlice(list []map[string]any) []any {
	out := make([]any, len(list))
	for i, m := range list {
		out[i] = m
	}
	return out
}

func botHandle(b botRecord) string {
	name := strings.ToLower(strings.TrimSpace(botString(b, "name")))
	var out strings.Builder
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			out.WriteRune(r)
		} else if out.Len() > 0 {
			break
		}
	}
	if out.Len() == 0 {
		return "bot"
	}
	return out.String()
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// botProjectNote tells the agent which registered project the bot is bound to, or that it no
// longer is. The path is Orca's own text, not a person's.
func (s *runtimeServer) botProjectNote(projectID string) string {
	if projectID == "" {
		return "[Orca: this bot is no longer bound to a project.]"
	}
	repo, ok := namedBotSkillRepo(s.catalog.currentRepos(), projectID)
	if !ok || !localBotSkillRepo(repo) {
		return "[Orca: this bot's bound project is not registered on this computer, so there is no project context. Tell your owner if it matters.]"
	}
	return "[Orca: this bot is bound to the project " + strconv.Quote(repo.Label()) + " at " + strconv.Quote(repo.Path) + ". Use that folder for project work; secrets are granted only by your owner in Settings.]"
}
