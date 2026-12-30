package orcadserver

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

// Only a proven local chat or its dispatched worker can write a status note.
func (s *runtimeServer) botMailCreator(mailbox, terminal string) (sid, dispatch string) {
	if terminal != "" && mailbox == "" {
		h := s.orchestration
		h.mu.Lock()
		if w := h.workerLocked(terminal); w != nil && w.TerminalHandle == terminal {
			mailbox, dispatch = w.CoordinatorTerminal, w.DispatchID
		}
		h.mu.Unlock()
	}
	if !strings.HasPrefix(mailbox, botMailboxPrefix) {
		return "", ""
	}
	sid = strings.TrimPrefix(mailbox, botMailboxPrefix)
	if s.botOfChat(sid) == "" {
		return "", ""
	}
	return sid, dispatch
}

type statusAsk struct {
	id, purpose string
	item        int64
}

// Snapshot mail before entering the item transaction. A sibling chat waits only
// on its own asks; a different bot may have asked from any of its chats.
func (s *runtimeServer) statusContext(sid, target, reader, dispatch string, named bool) (int64, []statusAsk) {
	m := s.agentSessions
	m.mu.Lock()
	var askers map[string]bool
	if reader == "" && dispatch == "" {
		askers = make(map[string]bool)
		for id, rec := range m.sessions {
			if rec.Bot != nil && rec.Bot.BotID == target {
				askers[sessionMailbox(id)] = true
			}
		}
	}
	var wakeID string
	if rec := m.sessions[sid]; rec != nil && rec.Bot != nil && rec.AwaitingTurnEnd {
		if ids := rec.Bot.TurnMail[rec.ActiveTurnID]; len(ids) == 1 {
			wakeID = ids[0]
		}
	}
	m.mu.Unlock()
	h := s.orchestration
	h.mu.Lock()
	defer h.mu.Unlock()
	var woken int64
	if wakeID != "" {
		if msg := h.messageLocked(wakeID); msg != nil && msg.Type == "item" {
			woken = msg.ItemNumber
		}
	}
	if dispatch != "" {
		return woken, nil
	}
	cutoff := time.Now().Add(-24 * time.Hour).UnixMilli()
	var asks []statusAsk
	for i := len(h.state.Messages) - 1; i >= 0; i-- {
		msg := h.state.Messages[i]
		if msg.CreatedAt < cutoff || !msg.SenderVerified || msg.To != sessionMailbox(sid) || (msg.Type != "question" && msg.Type != "handoff") {
			continue
		}
		from := msg.From
		if !strings.HasPrefix(from, botMailboxPrefix) {
			w := h.workerLocked(from)
			if w == nil || w.TerminalHandle != from {
				continue
			}
			if msg.BotOutcome == "answered" {
				continue
			}
			from = w.CoordinatorTerminal
		}
		if reader != "" {
			if from != reader {
				continue
			}
		} else if !askers[from] {
			continue
		}
		// Acceptance need not be the result. An answered, unlinked question
		// does not hold a status that explicitly names another piece of work.
		if named && msg.ItemNumber == 0 && msg.Type == "question" && msg.BotOutcome == "answered" {
			continue
		}
		asks = append(asks, statusAsk{msg.ID, msg.Type, msg.ItemNumber})
	}
	return woken, asks
}

func (s *runtimeServer) recordBotStatus(ctx context.Context, p *orchSendParams, to, sid, dispatch string) *orcarpc.RPCError {
	if len(p.attachedFiles()) != 0 {
		return rpcError("invalid_argument", "A status recorded on an item takes no files. Use bot item comment --file instead.")
	}
	sender := s.botOfChat(sid)
	bots, readErr := s.normalizedBots(ctx)
	if readErr != nil {
		return botsRPCError(readErr)
	}
	want := strings.TrimSpace(strings.TrimPrefix(to, "bot:"))
	var recipient botRecord
	for _, b := range bots {
		if botString(b, "id") == want || strings.EqualFold(botString(b, "name"), want) {
			recipient = b
			break
		}
	}
	if recipient == nil {
		return rpcError("not_found", "No bot named "+want)
	}
	target, targetName := botString(recipient, "id"), botString(recipient, "name")
	if paused, _ := recipient["paused"].(bool); paused {
		return rpcError("bot_paused", "The recipient is paused; nothing was recorded")
	}
	// Validate a named chat, but never start a new chat just to record a note.
	chat := strings.TrimSpace(p.Chat)
	switch chat {
	case "", "home":
		chat = botString(recipient, "chatSessionId")
	case "new":
	default:
		var err error
		chat, err = s.botChatForMail(ctx, target, chat)
		if err != nil {
			return botsRPCError(err)
		}
	}
	if chat == sid {
		return rpcError("bot_mail_to_own_chat", "This chat cannot mail itself; do the work here")
	}
	reader := ""
	if sender == target {
		reader = sessionMailbox(chat)
	}
	named := strings.TrimSpace(p.Item)
	if named != "" {
		number, err := strconv.ParseUint(named, 10, 63)
		if err != nil {
			return rpcError("not_found", "No item "+named)
		}
		named = strconv.FormatUint(number, 10)
	}
	_, source := findBot(bots, sender)
	woken, asks := s.statusContext(sid, target, reader, dispatch, named != "")
	text := fmt.Sprintf("Status from %s for %s: %s", botString(source, "name"), targetName, p.Subject)
	if body := strings.TrimSpace(firstNonempty(p.Body, p.Message, p.Question)); body != "" {
		text += "\n\n" + body
	}
	var it botItem
	err := s.itemTx(ctx, func(tx *sql.Tx) error {
		for _, ask := range asks {
			if ask.item != 0 {
				if named != "" && named != strconv.FormatInt(ask.item, 10) {
					continue
				}
				var open int
				if err := tx.QueryRowContext(ctx, `SELECT 1 FROM items WHERE number=? AND status NOT IN ('done','canceled')`, ask.item).Scan(&open); errors.Is(err, sql.ErrNoRows) {
					continue
				} else if err != nil {
					return err
				}
			}
			return botErr("bot_ask_waiting", fmt.Sprintf("%s is waiting on your answer to its %s %s. Nothing was sent. Use orchestration reply --id %s --body '...' to wake it.", targetName, ask.purpose, ask.id, ask.id))
		}
		var err error
		it, err = statusItemTx(ctx, tx, named, sender, sid, dispatch, woken)
		if err != nil {
			return err
		}
		_, err = addItemEventTx(ctx, tx, &it, "commented", itemActor{Kind: "orca", Why: "bot-status"}, map[string]any{"text": text}, false)
		return err
	})
	if err != nil {
		return botsRPCError(err)
	}
	if sender == target {
		targetName = "your other chat"
	}
	_, owner := findBot(bots, it.OwnerBotID)
	p.statusReceipt = map[string]any{
		"recorded": map[string]any{"item": it.Number, "bot": firstNonempty(botString(owner, "name"), "its bot")},
		"messages": []any{}, "recipients": 0,
		"next": fmt.Sprintf("Recorded on item %d; NOT delivered. %s won't see it until it reads that item. If it must act, send a handoff instead.", it.Number, targetName),
	}
	return nil
}

func statusItemTx(ctx context.Context, tx *sql.Tx, named, sender, sid, dispatch string, woken int64) (botItem, error) {
	if named != "" {
		it, err := loadItemTx(ctx, tx, named)
		if err == nil && (it.Status == "done" || it.Status == "canceled") {
			return it, botErr("item_closed", "Item "+named+" is closed; nothing was recorded")
		}
		return it, err
	}
	const base = `SELECT ` + itemColumns + ` FROM items WHERE owner_bot_id=? AND status NOT IN ('done','canceled') AND `
	pick := func(where string, arg any) (botItem, error) {
		rows, err := tx.QueryContext(ctx, base+where+` ORDER BY number LIMIT 6`, sender, arg)
		if err != nil {
			return botItem{}, err
		}
		defer rows.Close()
		var it botItem
		var names []string
		for rows.Next() {
			it, err = scanItem(rows)
			if err != nil {
				return it, err
			}
			names = append(names, fmt.Sprintf("%d (%s)", it.Number, it.Title))
		}
		if err := rows.Err(); err != nil {
			return it, err
		}
		if len(names) > 1 {
			return it, botErr("invalid_argument", "Several open items: "+strings.Join(names, ", ")+". Nothing was sent; specify --item <n>.")
		}
		return it, nil
	}
	if dispatch != "" {
		it, err := pick(`uid IN (SELECT item_uid FROM item_links WHERE kind='dispatch' AND ref=?)`, dispatch)
		if err != nil || it.UID != "" {
			return it, err
		}
	}
	if woken != 0 {
		it, err := pick(`number=?`, woken)
		if err != nil || it.UID != "" {
			return it, err
		}
	}
	it, err := pick(`chat_id=?`, sid)
	if err == nil && it.UID == "" {
		err = botErr("invalid_argument", "No open item to record this status on. Nothing was sent. Specify --item <n>, reply to a pending ask, or use a question or handoff if action is needed.")
	}
	return it, err
}
