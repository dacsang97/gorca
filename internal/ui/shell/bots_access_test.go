package shell

import (
	"strings"
	"testing"

	"github.com/dacsang97/gorca/internal/ui/bots"
	"github.com/dacsang97/gorca/internal/ui/theme"
	"github.com/egoist/mygo/ui"
)

func renderPhase4Bots(state *bots.State, cb bots.Callbacks) (*ui.Tester, func() string) {
	tester := ui.NewTester(func(c *ui.Context) { bots.Render(c, state, cb) }, 1280, 6000)
	return tester, func() string { return strings.Join(tester.Texts(), "\n") }
}

func phase4State() *bots.State {
	s := bots.NewState()
	s.Bots = []bots.Bot{{ID: "b1", Name: "Alpha", Agent: "claude", PermissionMode: "fullAccess"}}
	s.SelectedID = "b1"
	s.Details = map[string]*bots.Detail{
		"b1": {Loaded: map[string]bool{}},
	}
	return s
}

func hasText(t *testing.T, texts string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(texts, w) {
			t.Fatalf("missing %q:\n%s", w, texts)
		}
	}
}

func TestWhoCanAskRendersReachWarningsAndOnlyClicksWrite(t *testing.T) {
	s := phase4State()
	s.Tab = bots.TabSettings
	s.Bots[0].Members = []bots.BotMember{
		{ID: "U1", Name: "Maya", Source: "slack"},
		{ID: "U2", Name: "Sam", Source: "slack"},
	}
	s.AccessRequests = []bots.AccessRequest{{
		RequestID: "areq_1", BotID: "b1", Source: "slack", WorkspaceName: "Acme",
		Requester: bots.AccessRequester{ID: "U3", Name: "Noor", Handle: "noor"},
	}}
	var added []bots.BotMember
	var removed []bots.BotMember
	keptOnlyMe := 0
	decisions := []string{}
	cb := bots.Callbacks{
		Palette:        theme.Dark,
		OnAddMember:    func(_ bots.Bot, m bots.BotMember) { added = append(added, m) },
		OnRemoveMember: func(_ bots.Bot, m bots.BotMember) { removed = append(removed, m) },
		OnKeepOnlyMe:   func(bots.Bot) { keptOnlyMe++ },
		OnDecideAccessRequest: func(_ bots.AccessRequest, d string) {
			decisions = append(decisions, d)
		},
	}
	tester, texts := renderPhase4Bots(s, cb)
	tester.Frame()
	got := texts()
	hasText(t, got,
		"Who can ask Alpha",
		"You and Maya (slack), Sam (slack) can ask Alpha.",
		"Anyone you add can use Alpha to work on this computer as you",
		"They act as you on this computer.",
		"What Alpha can reach",
		"New conversations start in Full access",
		"If it asks, whoever asked can approve its prompts.",
		"Keep only me",
		"Add only people you’d trust at their keyboard.",
		"Asking for access",
		"Noor",
		"Review",
	)
	// Rendering never fires a callback.
	if len(added)+len(removed)+keptOnlyMe+len(decisions) != 0 {
		t.Fatalf("callbacks fired during render: %v %v %d %v", added, removed, keptOnlyMe, decisions)
	}

	// Keep only me and Remove are click-driven.
	if err := tester.Click("Keep only me"); err != nil {
		t.Fatalf("Click(Keep only me): %v", err)
	}
	if keptOnlyMe != 1 {
		t.Fatalf("Keep only me fired %d times", keptOnlyMe)
	}
	if err := tester.Click("Remove"); err != nil {
		t.Fatalf("Click(Remove): %v", err)
	}
	if len(removed) != 1 || removed[0].ID != "U1" {
		t.Fatalf("removed = %+v", removed)
	}
	// Add person reads the draft and calls back only on click.
	s.MemberDraftID, s.MemberDraftName, s.MemberDraftSrc = "U9", "Rae", "github"
	tester.Frame()
	if err := tester.Click("Add person"); err != nil {
		t.Fatalf("Click(Add person): %v", err)
	}
	if len(added) != 1 || added[0].ID != "U9" || added[0].Source != "github" || added[0].Name != "Rae" {
		t.Fatalf("added = %+v", added)
	}
}

func TestAccessRequestConfirmAndDeclineUpdateSameQueue(t *testing.T) {
	s := phase4State()
	s.Tab = bots.TabSettings
	s.AccessRequests = []bots.AccessRequest{{
		RequestID: "areq_1", BotID: "b1", Source: "slack", WorkspaceName: "Acme",
		Requester: bots.AccessRequester{ID: "U3", Name: "Noor", Handle: "noor"},
	}}
	type decision struct {
		id, decision string
	}
	var got []decision
	cb := bots.Callbacks{Palette: theme.Dark, OnDecideAccessRequest: func(r bots.AccessRequest, d string) {
		got = append(got, decision{r.RequestID, d})
	}}
	tester, texts := renderPhase4Bots(s, cb)
	tester.Frame()
	if err := tester.Click("Review"); err != nil {
		t.Fatalf("Click(Review): %v", err)
	}
	if s.AccessConfirmID != "areq_1" {
		t.Fatalf("modal did not open: %q", s.AccessConfirmID)
	}
	tester.Frame()
	gotText := texts()
	hasText(t, gotText,
		"Give Noor access to Alpha?",
		"They’ll act as you on this computer.",
		"Run commands and change files",
		"Their requests use your access, not their own.",
		"Give access",
		"Decline",
	)
	if len(got) != 0 {
		t.Fatalf("decision fired during render: %v", got)
	}
	if err := tester.Click("Give access"); err != nil {
		t.Fatalf("Click(Give access): %v", err)
	}
	if len(got) != 1 || got[0].id != "areq_1" || got[0].decision != "granted" {
		t.Fatalf("decision = %+v", got)
	}
	// Decline from the inline row answers the same request without opening the modal.
	s.AccessRequests = []bots.AccessRequest{{
		RequestID: "areq_2", BotID: "b1", Source: "linear",
		Requester: bots.AccessRequester{ID: "U4", Name: "Rio"},
	}}
	tester.Frame()
	if err := tester.Click("Decline"); err != nil {
		t.Fatalf("Click(Decline): %v", err)
	}
	if len(got) != 2 || got[1].id != "areq_2" || got[1].decision != "declined" {
		t.Fatalf("decline decision = %+v", got)
	}
}

func TestSharedLinksSectionShowsTransportBlocksSecretsAndClicks(t *testing.T) {
	s := phase4State()
	s.Tab = bots.TabSettings
	s.Details["b1"].ShareCandidate = &bots.ShareCandidate{
		CandidateID: "cand_1", Blocked: true,
		Bot:   bots.ShareCandidateBot{Purpose: "Shares release notes."},
		Flags: []bots.ShareFlag{{Where: "SOUL.md", Line: 3, Kind: "secret"}},
	}
	var published int
	var stopped string
	cb := bots.Callbacks{
		Palette:        theme.Dark,
		OnPublishShare: func(_ bots.Bot, id, _ string) { published++; _ = id },
		OnPrepareShare: func(bots.Bot) {},
		OnUpdateShare:  func(bots.Bot, bots.OwnedShare) {},
		OnStopShare:    func(_ bots.Bot, id string) { stopped = id },
	}
	tester, texts := renderPhase4Bots(s, cb)
	tester.Frame()
	got := texts()
	hasText(t, got,
		"Shared links",
		"GOrca shares a sanitized local snapshot file on this computer.",
		"Prepared share",
		"Shares release notes.",
		"Secret found: secret in SOUL.md, line 3",
		"Remove the secret to publish.",
	)
	if err := tester.Click("Publish link"); err == nil {
		if published != 0 {
			t.Fatalf("blocked share published: %d", published)
		}
	}

	// Clean candidate can be published only on click.
	s.Details["b1"].ShareCandidate = &bots.ShareCandidate{CandidateID: "cand_2", Bot: bots.ShareCandidateBot{Purpose: "Clean."}}
	tester.Frame()
	if published != 0 {
		t.Fatalf("render published share")
	}
	if err := tester.Click("Publish link"); err != nil {
		t.Fatalf("Click(Publish link): %v", err)
	}
	if published != 1 {
		t.Fatalf("publish fired %d times", published)
	}

	// A live share shows its local URL with Update link and Stop sharing.
	s.Details["b1"].ShareCandidate = nil
	s.Details["b1"].Shares = []bots.OwnedShare{{
		ID: "share_1", BotID: "b1", URL: "file:///tmp/profile/bot-shares/share_1/ver_1.json",
		Name: "bot-b1", PinnedVersionID: "ver_1", DisplayName: "Alpha", Canonical: true,
	}}
	tester.Frame()
	got = texts()
	hasText(t, got, "Alpha is shared", "Anyone with the link can make a copy of Alpha.", "file:///tmp/profile/bot-shares/share_1/ver_1.json", "Update link", "Stop sharing")
	if err := tester.Click("Stop sharing"); err != nil {
		t.Fatalf("Click(Stop sharing): %v", err)
	}
	if stopped != "share_1" {
		t.Fatalf("stopped = %q", stopped)
	}
}

func TestOfferCardCreatesOnlyOnClick(t *testing.T) {
	s := phase4State()
	s.Tab = bots.TabChat
	s.Details["b1"].Offers = []bots.BotOffer{{
		OfferID: "offer_1", BotID: "b1", Kind: "create", Status: "offered",
		Proposal: map[string]any{"name": "Helper", "purpose": "Keeps the changelog.", "agent": "codex"},
	}}
	var accepted []bots.BotOffer
	var dismissed []bots.BotOffer
	cb := bots.Callbacks{
		Palette:       theme.Dark,
		RenderChat:    func(c *ui.Context, b bots.Bot) {},
		OnAcceptOffer: func(_ bots.Bot, o bots.BotOffer) { accepted = append(accepted, o) },
		OnDismissOffer: func(_ bots.Bot, o bots.BotOffer) {
			dismissed = append(dismissed, o)
		},
	}
	tester, texts := renderPhase4Bots(s, cb)
	tester.Frame()
	got := texts()
	hasText(t, got,
		"Helper",
		"Keeps the changelog.",
		"Proposed by Alpha · runs on codex",
		"Create bot",
		"Not now",
	)
	if len(accepted)+len(dismissed) != 0 {
		t.Fatalf("offer callbacks fired during render: %v %v", accepted, dismissed)
	}
	if err := tester.Click("Create bot"); err != nil {
		t.Fatalf("Click(Create bot): %v", err)
	}
	if len(accepted) != 1 || accepted[0].OfferID != "offer_1" {
		t.Fatalf("accepted = %+v", accepted)
	}
	tester.Frame()
	if err := tester.Click("Not now"); err != nil {
		t.Fatalf("Click(Not now): %v", err)
	}
	if len(dismissed) != 1 || dismissed[0].OfferID != "offer_1" {
		t.Fatalf("dismissed = %+v", dismissed)
	}
}

func TestPhase4PayloadShapeParsing(t *testing.T) {
	requests := bots.AccessRequestsFrom(map[string]any{
		"ok": true,
		"value": []any{map[string]any{
			"requestId": "areq_1", "botId": "b1", "source": "slack", "workspaceId": "T1", "workspaceName": "Acme",
			"requester": map[string]any{"id": "U1", "name": "Maya", "handle": "maya", "detail": "Maya P"},
			"createdAt": float64(1), "expiresAt": float64(2),
		}},
	})
	if len(requests) != 1 || requests[0].RequestID != "areq_1" || requests[0].Requester.Name != "Maya" || requests[0].DisplayName() != "Maya" {
		t.Fatalf("access request parse: %+v", requests)
	}
	if reqs := bots.AccessRequestsFrom(map[string]any{"ok": false, "error": "failed"}); len(reqs) != 0 {
		t.Fatalf("refusal should be empty: %+v", reqs)
	}
	cand := bots.ShareCandidateFrom(map[string]any{"candidate": map[string]any{
		"candidateId": "cand_1", "blocked": true,
		"bot":   map[string]any{"purpose": "P", "tools": []any{map[string]any{"id": "t", "name": "t", "url": "https://x"}}},
		"flags": []any{map[string]any{"where": "SOUL.md", "line": float64(2), "kind": "secret"}},
	}})
	if cand == nil || cand.CandidateID != "cand_1" || !cand.Blocked || len(cand.Flags) != 1 || cand.Flags[0].Kind != "secret" || cand.Bot.Purpose != "P" {
		t.Fatalf("candidate parse: %+v", cand)
	}
	shares := bots.SharesFrom(map[string]any{"status": "ok", "value": []any{map[string]any{
		"id": "share_1", "botId": "b1", "url": "file:///x", "packageId": "p", "name": "bot-b1",
		"createdAt": "2026-12-17T00:00:00Z", "canonical": true, "pinnedVersionId": "ver_1",
		"pinnedPublishedAt": "2026-12-17T00:00:00Z", "pinnedDigest": "abc",
	}}})
	if len(shares) != 1 || shares[0].ID != "share_1" || shares[0].PinnedVersionID != "ver_1" || len(bots.SharesForBot(shares, "b2")) != 0 {
		t.Fatalf("shares parse: %+v", shares)
	}
	members := bots.MembersFromRecord([]any{map[string]any{"id": "U1", "name": "Maya", "source": "slack", "workspaceId": "T1"}})
	if len(members) != 1 || members[0].Source != "slack" || members[0].WorkspaceID != "T1" {
		t.Fatalf("members parse: %+v", members)
	}
	offers := bots.OffersFrom(map[string]any{"offers": []any{map[string]any{
		"offerId": "offer_1", "botId": "b1", "kind": "create", "status": "offered",
		"proposal": map[string]any{"name": "Helper", "purpose": "Does it.", "agent": "codex"}, "offeredAt": float64(1),
	}}})
	if len(offers) != 1 || offers[0].Name() != "Helper" || offers[0].Purpose() != "Does it." || offers[0].Agent() != "codex" {
		t.Fatalf("offers parse: %+v", offers)
	}
}
