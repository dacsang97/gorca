package chatpane

import (
	"fmt"
	"strings"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

// foldCount summarizes the intermediate rows folded behind a settled turn bar.
type foldCount struct {
	tools, thoughts, approvals, other int
}

func (c foldCount) total() int {
	return c.tools + c.thoughts + c.approvals + c.other
}

func (c *foldCount) add(it *orcarpc.ChatItem) {
	switch it.Body.Kind {
	case "tool-call":
		c.tools++
	case "message":
		if it.Body.Role == "reasoning" {
			c.thoughts++
			return
		}
		c.other++
	case "approval":
		c.approvals++
	default:
		c.other++
	}
}

func (c foldCount) summary() string {
	var parts []string
	add := func(n int, one, many string) {
		switch {
		case n == 1:
			parts = append(parts, "1 "+one)
		case n > 1:
			parts = append(parts, fmt.Sprintf("%d %s", n, many))
		}
	}
	add(c.tools, "tool call", "tool calls")
	add(c.thoughts, "thought", "thoughts")
	add(c.approvals, "approval", "approvals")
	add(c.other, "step", "steps")
	return strings.Join(parts, ", ")
}

// timeline is the journal's rows as the pane draws them.
type timeline struct {
	// rows are the visible rows of the list, top to bottom, ids their
	// ItemIDs, and at the place of each in the list.
	rows []*orcarpc.ChatItem
	ids  []string
	at   map[string]int
	// prompts are the ItemIDs of the messages the user wrote.
	prompts []string
	// children are the rows drawn inside a tool row, by its ItemID.
	children map[string][]*orcarpc.ChatItem
	// byID holds every journal row, including ones folded behind a turn bar,
	// so individual row disclosure state survives collapsing a turn.
	byID map[string]*orcarpc.ChatItem
	// foldable marks settled turn rows that hide intermediate work; foldCounts
	// summarizes what each foldable turn hides.
	foldable   map[string]bool
	foldCounts map[string]foldCount
	// activity maps each member of a bot's work run to its disclosure.
	activity map[string]*workRun
	updates  map[string]botUpdate
	// botAnswers and botOutcomes index incoming ReplyTo answers/statuses by request MessageID
	// so BotRequestCards display matched replies immediately, including in historical transcripts.
	botAnswers  map[string]string
	botOutcomes map[string]string
	// A later message carrying the same run also settles a card from an older host.
	runSentAgain map[string]bool
	// asking says an approval or a question waits for the user.
	asking bool
	// closes marks, by row, the reply that ends the agent's answer to a
	// message: the one that takes the answer's actions.
	closes []bool
	// latest is the row of the reply no message came after, or -1.
	latest int
}

// buildTimeline arranges journal rows for drawing: a row that came out of
// a tool goes under that tool, a settled turn with intermediate work folds
// those steps behind its turn bar right above the answer, and a running or
// non-foldable turn's row stays after its rows.
func buildTimeline(rows []*orcarpc.ChatItem, expanded map[string]bool, botChat bool) timeline {
	t := timeline{
		rows:        make([]*orcarpc.ChatItem, 0, len(rows)),
		children:    make(map[string][]*orcarpc.ChatItem),
		byID:        make(map[string]*orcarpc.ChatItem, len(rows)),
		foldable:    make(map[string]bool),
		foldCounts:  make(map[string]foldCount),
		botAnswers:  make(map[string]string),
		botOutcomes: make(map[string]string),
	}
	turns := make(map[string]*orcarpc.ChatItem)
	seenReqMsgIDs := make(map[string]bool)
	reqByMsgID := make(map[string]*orcarpc.ChatBotRequest)
	explicitReqTurns := make(map[string]bool)
	turnHasHumanPrompt := make(map[string]bool)
	turnHasNonHumanPrompt := make(map[string]bool)
	turnHasBotRequest := make(map[string]bool)
	turnHasBotAction := make(map[string]bool)
	incomingEnvByID := make(map[string]orcarpc.ChatMailEnvelope)
	incomingSenderByAddr := make(map[string]orcarpc.ChatMessageSender)

	for _, it := range rows {
		t.byID[it.ItemID] = it
		turnID := it.TurnItemID()
		switch it.Body.Kind {
		case "turn":
			turns[it.ItemID] = it
		case "approval", "question":
			if promptState(&it.Body) == "pending" {
				t.asking = true
			}
		case "status":
			if it.Body.Presentation == "bot-request" && it.Body.BotRequest != nil {
				if turnID != "" {
					explicitReqTurns[turnID] = true
					turnHasBotRequest[turnID] = true
					turnHasBotAction[turnID] = true
				}
				if id := it.Body.BotRequest.MessageID; id != "" {
					seenReqMsgIDs[id] = true
					reqByMsgID[id] = it.Body.BotRequest
				}
			}
			if it.Body.BotCreateOfferOf() != nil && turnID != "" {
				turnHasBotAction[turnID] = true
			}
		case "automation-run-not-started":
			if card := it.Body.ChatRunNotStarted; card != nil && card.Run != nil {
				if t.runSentAgain == nil {
					t.runSentAgain = make(map[string]bool)
				}
				t.runSentAgain[card.Run.RunID] = card.SentAgain
			}
		case "message":
			if run := it.Body.AutomationRun; run != nil && it.Body.Role == "user" {
				if _, hasCard := t.runSentAgain[run.RunID]; hasCard {
					t.runSentAgain[run.RunID] = true
				}
			}
			if it.Body.Role == "assistant" && it.Body.BotReply && turnID != "" {
				turnHasBotAction[turnID] = true
			}
			if it.Body.Role == "user" && (it.Body.Origin == "card-answer" || it.Body.AutomationRun != nil || botCreated(&it.Body) || orcarpc.IsAgentMailBody(&it.Body)) {
				if turnID != "" {
					turnHasNonHumanPrompt[turnID] = true
				}
				if orcarpc.IsAgentMailBody(&it.Body) {
					if orch, senders, ok := orcarpc.ParseAgentMailBody(&it.Body); ok && orch != nil {
						for _, s := range senders {
							if addr := s.EffectiveAddress(); addr != "" {
								incomingSenderByAddr[addr] = s
							}
						}
						for _, env := range orch.Messages {
							if env.MessageID != "" {
								incomingEnvByID[env.MessageID] = env
							}
						}
					}
				}
			} else if it.Body.Role == "user" && turnID != "" {
				turnHasHumanPrompt[turnID] = true
			}
		}
	}

	// Collect top-level rows in drawing order, identifying children of tools
	// and synthesizing retroactive BotRequestCards for historical orchestration send tool calls.
	rawTop := make([]*orcarpc.ChatItem, 0, len(rows))
	for _, it := range rows {
		if parent := t.byID[it.ParentItemID]; parent != nil && parent.Body.Kind == "tool-call" {
			t.children[parent.ItemID] = append(t.children[parent.ItemID], it)
			continue
		}
		if it.Body.Kind != "turn" && blank(it) {
			continue
		}
		rawTop = append(rawTop, it)
		if it.Body.Kind == "tool-call" {
			turnID := it.TurnItemID()
			if turnID != "" && len(it.Body.Input) > 0 {
				rawIn := string(it.Body.Input)
				if strings.Contains(rawIn, "worker-start") || strings.Contains(rawIn, "worker start") || strings.Contains(rawIn, "bot item ") || strings.Contains(rawIn, "bot reply") {
					turnHasBotAction[turnID] = true
				}
			}
			if req := orcarpc.ExtractToolBotRequest(&it.Body); req != nil {
				dup := (req.MessageID != "" && seenReqMsgIDs[req.MessageID]) || (req.MessageID == "" && explicitReqTurns[turnID])
				if !dup {
					if req.MessageID != "" {
						seenReqMsgIDs[req.MessageID] = true
						reqByMsgID[req.MessageID] = req
					}
					if turnID != "" {
						turnHasBotRequest[turnID] = true
						turnHasBotAction[turnID] = true
					}
					synthID := it.ItemID + ":botreq"
					synth := &orcarpc.ChatItem{
						ItemID:     synthID,
						TurnScope:  it.TurnScope,
						ObservedAt: it.ObservedAt,
						Body: orcarpc.ChatBody{
							Kind:         "status",
							Presentation: "bot-request",
							BotRequest:   req,
						},
					}
					t.byID[synthID] = synth
					rawTop = append(rawTop, synth)
				}
			} else if rep := orcarpc.ExtractToolBotReply(&it.Body); rep != nil {
				if turnID != "" {
					turnHasBotAction[turnID] = true
				}
				if rep.ReplyTo != "" {
					if orig, ok := incomingEnvByID[rep.ReplyTo]; ok {
						if rep.ToAddress == "" {
							rep.ToAddress = orig.From
						}
						if rep.ToName == "" {
							rep.ToName = orig.FromName
						}
						if rep.Subject == "" && orig.Subject != "" {
							rep.Subject = "Re: " + orig.Subject
						}
					}
				}
				if rep.ToAddress != "" {
					if snd, ok := incomingSenderByAddr[rep.ToAddress]; ok {
						if rep.ToBotID == "" {
							rep.ToBotID = snd.BotID
						}
						if rep.ToName == "" {
							rep.ToName = snd.Name
						}
						if rep.ChatID == "" {
							rep.ChatID = snd.ChatID
						}
					}
				}
				synthID := it.ItemID + ":botreply"
				synth := &orcarpc.ChatItem{
					ItemID:     synthID,
					TurnScope:  it.TurnScope,
					ObservedAt: it.ObservedAt,
					Body: orcarpc.ChatBody{
						Kind:         "status",
						Presentation: "bot-reply",
						BotReplyCard: rep,
					},
				}
				t.byID[synthID] = synth
				rawTop = append(rawTop, synth)
			}
		}
	}

	// Match verified incoming ReplyTo answers/statuses against recorded BotRequestCards in this chat.
	matchesRequestSender := func(env orcarpc.ChatMailEnvelope) bool {
		if !env.Verified || env.ReplyTo == "" {
			return false
		}
		req := reqByMsgID[env.ReplyTo]
		if req != nil && req.ChatID != "" && strings.HasPrefix(env.From, "orca_session_id:") {
			return strings.TrimPrefix(env.From, "orca_session_id:") == req.ChatID
		}
		return true
	}
	for _, it := range rawTop {
		if it.Body.Kind == "message" && it.Body.Role == "user" && orcarpc.IsAgentMailBody(&it.Body) {
			if orch, _, ok := orcarpc.ParseAgentMailBody(&it.Body); ok && orch != nil {
				for _, env := range orch.Messages {
					if !matchesRequestSender(env) {
						continue
					}
					switch {
					case env.Type == "answer" && strings.TrimSpace(env.Body) != "":
						t.botAnswers[env.ReplyTo] = strings.TrimSpace(orcarpc.StripQuietBotMarker(env.Body))
						t.botOutcomes[env.ReplyTo] = "answered"
					case strings.HasPrefix(env.Subject, "Unanswered:"):
						if t.botOutcomes[env.ReplyTo] == "" {
							t.botOutcomes[env.ReplyTo] = "unanswered"
						}
					case strings.HasPrefix(env.Subject, "Could not finish:"):
						if t.botOutcomes[env.ReplyTo] == "" {
							t.botOutcomes[env.ReplyTo] = "could_not_finish"
						}
					}
				}
			}
		}
	}

	// Derive each settled turn's kept answer row(s): the last real assistant prose
	// (excluding quiet NO_REPLY markers) before a user steer, a question, or the end of the turn.
	answers := make(map[string]bool)
	latestAnswer := make(map[string]string)
	turnHasVisibleProse := make(map[string]bool)
	quietFallbackAnswer := make(map[string]string)
	for _, it := range rawTop {
		turnID := it.TurnItemID()
		if turnID == "" {
			continue
		}
		turnRow := turns[turnID]
		if turnRow == nil || turnRow.Body.State == "running" {
			continue
		}
		body := &it.Body
		switch {
		case body.Kind == "message" && body.Role == "user":
			if id := latestAnswer[turnID]; id != "" {
				answers[id] = true
				delete(latestAnswer, turnID)
			}
		case body.Kind == "question":
			if id := latestAnswer[turnID]; id != "" {
				answers[id] = true
				delete(latestAnswer, turnID)
			}
		case body.Kind == "message" && body.Role == "assistant":
			if isQuietAssistantItem(it) {
				quietFallbackAnswer[turnID] = it.ItemID
				continue
			}
			if strings.TrimSpace(orcarpc.StripQuietBotMarker(body.MessageText())) != "" || len(pictures(body.Blocks)) > 0 {
				latestAnswer[turnID] = it.ItemID
				turnHasVisibleProse[turnID] = true
			}
		}
	}
	for _, id := range latestAnswer {
		answers[id] = true
	}
	// If a human directly messaged a bot and the entire settled turn ended only in NO_REPLY with
	// no visible prose and no BotRequestCard, keep the item as a muted "Nothing to report" fallback.
	for turnID, qID := range quietFallbackAnswer {
		if turnHasHumanPrompt[turnID] && !turnHasNonHumanPrompt[turnID] && !turnHasVisibleProse[turnID] && !turnHasBotRequest[turnID] && !turnHasBotAction[turnID] {
			if tr := turns[turnID]; tr != nil && tr.Body.Outcome != "failure" {
				answers[qID] = true
			}
		}
	}

	// Filter out suppressed NO_REPLY assistant rows and redundant folded single-reply mail rows,
	// and mark quiet 0-step ack turns so they don't clutter the timeline with empty "Worked for" bars.
	quietSettledTurn := make(map[string]bool)
	for turnID, tr := range turns {
		if tr.Body.State != "running" && tr.Body.Outcome != "failure" && tr.Body.Outcome != "cancellation" && tr.Body.State != "interrupted" {
			if (turnHasNonHumanPrompt[turnID] || !turnHasHumanPrompt[turnID]) && !turnHasVisibleProse[turnID] {
				quietSettledTurn[turnID] = true
			}
		}
	}
	foldedReplyTurns := make(map[string]bool)
	top := make([]*orcarpc.ChatItem, 0, len(rawTop))
	for _, it := range rawTop {
		turnID := it.TurnItemID()
		if isQuietAssistantItem(it) && !answers[it.ItemID] {
			continue
		}
		// Fold a pure single-envelope answer or request-outcome notice mail row when its ReplyTo
		// already attaches to a BotRequestCard in this chat and its turn stayed quiet.
		if it.Body.Kind == "message" && it.Body.Role == "user" && orcarpc.IsAgentMailBody(&it.Body) {
			if orch, _, ok := orcarpc.ParseAgentMailBody(&it.Body); ok && orch != nil && len(orch.Messages) == 1 {
				env := orch.Messages[0]
				isFoldableOutcome := env.Type == "answer" ||
					(env.Type == "status" && (strings.HasPrefix(env.Subject, "Unanswered:") || strings.HasPrefix(env.Subject, "Could not finish:")))
				if isFoldableOutcome && env.ReplyTo != "" && seenReqMsgIDs[env.ReplyTo] && matchesRequestSender(env) && turnID != "" && quietSettledTurn[turnID] && !turnHasBotRequest[turnID] {
					foldedReplyTurns[turnID] = true
					continue
				}
			}
		}
		top = append(top, it)
	}

	// Mark intermediate rows inside settled turns as foldable.
	foldedItem := make(map[string]bool)
	for _, it := range top {
		if it.Body.Kind == "turn" {
			continue
		}
		turnID := it.TurnItemID()
		if turnID == "" {
			continue
		}
		turnRow := turns[turnID]
		if turnRow == nil || turnRow.Body.State == "running" {
			continue
		}
		if keepsOutsideTurnFold(it, answers) {
			continue
		}
		foldedItem[it.ItemID] = true
		c := t.foldCounts[turnID]
		c.add(it)
		t.foldCounts[turnID] = c
	}
	for turnID, c := range t.foldCounts {
		if c.total() > 0 {
			t.foldable[turnID] = true
		}
	}

	if botChat {
		t.collectUpdates(top, foldedItem, expanded)
	}

	// Emit visible rows. A foldable settled turn places its bar right before
	// its first folded row (under the prompt, above the final answer); other
	// turns keep their bar after their rows.
	var turn *orcarpc.ChatItem
	emittedTurn := make(map[string]bool)
	flush := func() {
		if turn != nil {
			if !emittedTurn[turn.ItemID] {
				t.rows = append(t.rows, turn)
				emittedTurn[turn.ItemID] = true
			}
			turn = nil
		}
	}
	for _, it := range top {
		if it.Body.Kind == "turn" {
			flush()
			if (quietSettledTurn[it.ItemID] && !t.foldable[it.ItemID]) || (foldedReplyTurns[it.ItemID] && !t.foldable[it.ItemID]) {
				emittedTurn[it.ItemID] = true
				continue
			}
			if t.foldable[it.ItemID] {
				// Placed at the turn's first folded row below.
				continue
			}
			turn = it
			continue
		}
		if turn != nil {
			// A running turn keeps rows that name no turn above its line.
			if scope := it.TurnItemID(); scope != turn.ItemID && (scope != "" || turn.Body.State != "running") {
				flush()
			}
		}
		if turnID := it.TurnItemID(); foldedItem[it.ItemID] {
			if !emittedTurn[turnID] && turns[turnID] != nil {
				t.rows = append(t.rows, turns[turnID])
				emittedTurn[turnID] = true
			}
			if !expanded[turnID] {
				if botChat {
					if _, ok := t.updates[it.ItemID]; ok || it.Body.Kind == "diff" {
						t.rows = append(t.rows, it)
					}
					for _, child := range t.children[it.ItemID] {
						if child.Body.Kind == "diff" {
							t.rows = append(t.rows, child)
						}
					}
				}
				continue
			}
		}
		if it.Body.Kind == "message" && it.Body.Role == "user" && it.Body.AutomationRun == nil && !botCreated(&it.Body) && !orcarpc.IsAgentMailBody(&it.Body) {
			t.prompts = append(t.prompts, it.ItemID)
		}
		t.rows = append(t.rows, it)
	}
	flush()
	for turnID := range t.foldable {
		if !emittedTurn[turnID] && turns[turnID] != nil {
			t.rows = append(t.rows, turns[turnID])
		}
	}

	if botChat {
		t.groupActivity(expanded)
	}
	t.ids, t.at = make([]string, len(t.rows)), make(map[string]int, len(t.rows))
	for i, it := range t.rows {
		t.ids[i], t.at[it.ItemID] = it.ItemID, i
	}
	t.closes, t.latest = make([]bool, len(t.rows)), -1
	answered, last := false, true
	for i := len(t.rows) - 1; i >= 0; i-- {
		body := &t.rows[i].Body
		switch {
		case body.Kind != "message":
		case body.Role == "user":
			answered, last = false, false
		case body.Role == "assistant" && !answered && strings.TrimSpace(body.MessageText()) != "":
			t.closes[i], answered = true, true
			if last {
				t.latest = i
			}
		}
	}
	return t
}

// keepsOutsideTurnFold reports rows that remain visible even when their
// settled turn is collapsed behind its duration bar.
func keepsOutsideTurnFold(it *orcarpc.ChatItem, answers map[string]bool) bool {
	if answers[it.ItemID] {
		return true
	}
	body := &it.Body
	switch body.Kind {
	case "message":
		return body.Role == "user" || (body.Role == "assistant" && body.BotReply)
	case "question", "automation-run-not-started":
		return true
	case "approval":
		return promptState(body) == "pending"
	case "status":
		return body.Presentation == "plan-document" || body.Presentation == "bot-request" || body.Presentation == "bot-reply" || body.BotCreateOfferOf() != nil || body.Presentation == "automation-result" || body.Tone == "error" || switchesAgent(body)
	}
	return false
}

// isQuietAssistantItem reports a settled assistant message consisting solely of Orca's NO_REPLY marker.
func isQuietAssistantItem(it *orcarpc.ChatItem) bool {
	if it == nil {
		return false
	}
	body := &it.Body
	return body.Kind == "message" && body.Role == "assistant" && body.State != "running" &&
		len(pictures(body.Blocks)) == 0 && orcarpc.IsQuietBotResult(body.MessageText())
}

// botCreatedNotice stands in for the runtime's first turn to a new bot, in the chat and in lists.
const botCreatedNotice = "Getting set up"

// botCreated reports the runtime's own first turn to a new bot.
func botCreated(body *orcarpc.ChatBody) bool {
	return body.Kind == "message" && body.Role == "user" && body.Origin == "bot-created"
}

// blank reports rows that would draw nothing.
func blank(it *orcarpc.ChatItem) bool {
	body := &it.Body
	switch body.Kind {
	case "message":
		if body.Role == "user" && body.Origin == "card-answer" {
			return true
		}
		if body.Role == "reasoning" || body.State == "running" {
			return false
		}
		return strings.TrimSpace(body.MessageText()) == "" && len(pictures(body.Blocks)) == 0
	case "status":
		return strings.TrimSpace(body.Text) == "" && !switchesAgent(body) &&
			!(body.Presentation == "bot-request" && body.BotRequest != nil) &&
			!(body.Presentation == "bot-reply" && body.BotReplyCard != nil) &&
			body.BotCreateOfferOf() == nil &&
			!(body.Presentation == "automation-result" && body.AutomationResult != nil)
	case "automation-run-not-started":
		return body.ChatRunNotStarted == nil || body.Run == nil
	case "tool-call", "diff", "approval", "question":
		return false
	}
	return true
}
