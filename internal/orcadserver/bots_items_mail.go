package orcadserver

// Item mail and upkeep. An owner's change to an item (a comment, an answer, a status, a handoff)
// and Orca's own check-backs owe the item's bot mail: an item_events row marked mail='owed',
// written in the same transaction as the change. deliverOwedItemMail turns each owed event into
// one orchestration message whose id is fixed by the event (msg_item_<event id>), marks the event
// sent, and delivers it as bot mail. A restart at any point sends it at most once: the message is
// created only if it does not exist yet, and delivery itself skips ids the chat already has.

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

type owedItemEvent struct {
	ID                     int64
	Kind, Actor, Body      string
	ItemUID, BotID, ChatID string
	Number                 int64
	Title, Status          string
}

// deliverOwedItemMail sends every owed item event to its bot's chat (as recorded on the item).
func (s *runtimeServer) deliverOwedItemMail(ctx context.Context) {
	h := s.orchestration
	if h == nil {
		return
	}
	db, err := s.botItemsDB()
	if err != nil {
		return
	}
	s.itemsMu.Lock()
	rows, err := db.QueryContext(ctx, `SELECT e.id, e.kind, e.actor, e.body, i.uid, i.owner_bot_id, i.chat_id, i.number, i.title, i.status
		FROM item_events e JOIN items i ON i.uid = e.item_uid WHERE e.mail = 'owed' ORDER BY e.id LIMIT 200`)
	var owed []owedItemEvent
	if err == nil {
		for rows.Next() {
			var e owedItemEvent
			if rows.Scan(&e.ID, &e.Kind, &e.Actor, &e.Body, &e.ItemUID, &e.BotID, &e.ChatID, &e.Number, &e.Title, &e.Status) == nil {
				owed = append(owed, e)
			}
		}
		_ = rows.Close()
	}
	s.itemsMu.Unlock()
	if len(owed) == 0 {
		return
	}
	// Read from the same handle as the events: ids must name the file the events came from. With no
	// name the events stay owed and the next pass tries again.
	dbUID := botItemsDBUID(ctx, db)
	if dbUID == "" {
		s.logDiag("bot_item_mail_no_db_uid", map[string]any{"owed": len(owed)})
		return
	}
	// A closed item, or one whose chat is gone, tells the bot's Home Chat.
	for i := range owed {
		e := &owed[i]
		closed := e.Status == "done" || e.Status == "canceled"
		live := s.agentSessions != nil && s.agentSessions.botChatLive(e.ChatID)
		if closed || !live {
			if home, _, err := s.ensureBotHomeChat(ctx, e.BotID); err == nil {
				e.ChatID = home
			}
		}
	}
	// 1. One message per event, id fixed by the event: created only if it is not there yet.
	mailboxes := map[string]bool{}
	h.mu.Lock()
	for _, e := range owed {
		id := fmt.Sprintf("msg_item_%s_%d", dbUID, e.ID)
		if h.messageLocked(id) != nil {
			continue
		}
		subject, body, attachments := itemMailText(e)
		var actor itemActor
		_ = json.Unmarshal([]byte(e.Actor), &actor)
		h.state.Messages = append(h.state.Messages, &orchMessage{
			ID: id, From: itemMailSender(e.Actor), To: sessionMailbox(e.ChatID), Type: "item",
			Subject: subject, Body: body, BotID: e.BotID, ItemNumber: e.Number, ItemAttachments: attachments,
			// Verified only for Orca's own notes and an owner on a paired device.
			SenderVerified: actor.Kind == "orca" || actor.Via == "app", CreatedAt: time.Now().UnixMilli(),
		})
		mailboxes[sessionMailbox(e.ChatID)] = true
	}
	saveErr := h.saveLockedErr()
	h.mu.Unlock()
	if saveErr != nil {
		// The messages are not on disk: the events stay owed and go again on the next pass.
		s.logDiag("bot_item_mail_save_failed", map[string]any{"error": saveErr.Error()})
		return
	}
	// 2. Only now is the event sent.
	s.itemsMu.Lock()
	for _, e := range owed {
		_, _ = db.ExecContext(ctx, `UPDATE item_events SET mail = 'sent' WHERE id = ? AND mail = 'owed'`, e.ID)
		mailboxes[sessionMailbox(e.ChatID)] = true
	}
	s.itemsMu.Unlock()
	// 3. Delivery, as any bot mail.
	for mb := range mailboxes {
		s.deliverSessionMail(ctx, mb)
	}
}

func itemMailSender(actor string) string {
	var a itemActor
	_ = json.Unmarshal([]byte(actor), &a)
	switch {
	case a.Kind == "orca":
		return "orca"
	case a.Via == "app":
		return "owner"
	}
	return "owner (via local CLI)"
}

// itemMailText says what changed on the item, for the bot that owns it.
func itemMailText(e owedItemEvent) (string, string, []string) {
	var b struct {
		Images []string `json:"images"`
		Text   string   `json:"text"`
		From   string   `json:"from"`
		To     string   `json:"to"`
		Answer *struct {
			Ask    int    `json:"ask"`
			Option string `json:"option"`
		} `json:"answer"`
		StatusTo string `json:"statusTo"`
	}
	_ = json.Unmarshal([]byte(e.Body), &b)
	subject := fmt.Sprintf("Item %d: %s", e.Number, e.Title)
	var parts []string
	switch e.Kind {
	case "commented":
		if itemMailSender(e.Actor) == "orca" {
			parts = append(parts, b.Text)
			break
		}
		who := "Your owner"
		if itemMailSender(e.Actor) != "owner" {
			who = "Your owner (via the local CLI)"
		}
		if b.Answer != nil {
			parts = append(parts, fmt.Sprintf("%s answered question %d: %s", who, b.Answer.Ask+1, b.Answer.Option))
		}
		if strings.TrimSpace(b.Text) != "" {
			parts = append(parts, who+" commented:\n"+b.Text)
		}
		if len(b.Images) != 0 {
			parts = append(parts, fmt.Sprintf("%s attached %d file(s).", who, len(b.Images)))
		}
		if b.StatusTo != "" {
			parts = append(parts, "The item is back to "+b.StatusTo+".")
		}
	case "status":
		parts = append(parts, fmt.Sprintf("Your owner moved it from %s to %s.", b.From, b.To))
	case "reassigned":
		parts = append(parts, "Your owner handed this item to you.")
	default:
		parts = append(parts, "The item changed ("+e.Kind+").")
	}
	return subject, strings.Join(parts, "\n\n"), b.Images
}

// ---------- check-backs ----------

// sweepBotItems adds a check-back to each item that has waited itemCheckBackAge with nothing set
// to wake its bot (no automation linked) and no check-back since, then delivers owed mail.
func (s *runtimeServer) sweepBotItems(ctx context.Context) {
	if _, err := s.botItemsDB(); err != nil {
		return
	}
	s.reconcileBotWork(ctx)
	cutoff := time.Now().Add(-itemCheckBackAge).UnixMilli()
	// Only an automation that still exists and is on counts as something that will wake the bot.
	liveIDs := []string{}
	if store := s.catalog.currentStore(); store != nil {
		if autos, _, err := loadAutomationSnapshotFromStore(ctx, store); err == nil {
			for _, a := range autos {
				if a.Enabled {
					liveIDs = append(liveIDs, a.ID)
				}
			}
		}
	}
	liveJSON, _ := json.Marshal(liveIDs)
	liveAutos := string(liveJSON)
	_ = s.itemTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT `+itemColumns+` FROM items i WHERE status = 'waiting'
			AND NOT EXISTS (SELECT 1 FROM item_links l WHERE l.item_uid = i.uid AND l.kind = 'automation' AND l.ref IN (SELECT value FROM json_each(?)))
			AND (SELECT at FROM item_events WHERE id = i.wait_event) < ?
			AND NOT EXISTS (SELECT 1 FROM item_events c WHERE c.item_uid = i.uid AND c.id > i.wait_event AND c.kind = 'commented'
				AND json_extract(c.actor, '$.why') = 'check_back')`, liveAutos, cutoff)
		if err != nil {
			return err
		}
		var due []botItem
		for rows.Next() {
			if it, err := scanItem(rows); err == nil {
				due = append(due, it)
			}
		}
		_ = rows.Close()
		for i := range due {
			text := fmt.Sprintf("Orca: item %d has waited %d days with nothing set to wake you. Check what it waits on, and either pick it up, set a wait, or close it.", due[i].Number, int(itemCheckBackAge.Hours()/24))
			// One item failing must not undo or hold up the others' check-backs.
			if err := addCheckBackTx(ctx, tx, &due[i], text); err != nil {
				s.logDiag("bot_item_check_back_failed", map[string]any{"item": due[i].Number, "error": err.Error()})
				continue
			}
		}
		return nil
	})
	s.deliverOwedItemMail(ctx)
}

// addCheckBackTx adds one check-back inside a savepoint, so a failure leaves the rest of the sweep's
// transaction as it was.
func addCheckBackTx(ctx context.Context, tx *sql.Tx, it *botItem, text string) error {
	if _, err := tx.ExecContext(ctx, `SAVEPOINT check_back`); err != nil {
		return err
	}
	_, err := addItemEventTx(ctx, tx, it, "commented", itemActor{Kind: "orca", Why: "check_back"}, map[string]any{"text": text}, true)
	if err == nil && checkBackHookForTest != nil {
		err = checkBackHookForTest(it.UID)
	}
	if err != nil {
		_, _ = tx.ExecContext(ctx, `ROLLBACK TO check_back`)
		_, _ = tx.ExecContext(ctx, `RELEASE check_back`)
		return err
	}
	_, err = tx.ExecContext(ctx, `RELEASE check_back`)
	return err
}

// checkBackHookForTest, when set, can fail one item's check-back after it is written.
var checkBackHookForTest func(itemUID string) error

// startBotItemsSweep runs owed-mail delivery and check-backs every minute.
func (s *runtimeServer) startBotItemsSweep(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
			if !s.botsEnabled(ctx) {
				continue
			}
			passCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
			s.sweepBotItems(passCtx)
			cancel()
			// Tidy-ups run apart from the sweep (one may take minutes), one tick at a time.
			if s.tidyTicking.CompareAndSwap(false, true) {
				go func() {
					defer s.tidyTicking.Store(false)
					s.tickTidyUps(ctx, time.Now())
				}()
			}
			// Looks start here and run in the background (one at a time per bot).
			lookCtx, cancelLook := context.WithTimeout(ctx, 20*time.Second)
			s.tickLookArounds(lookCtx, time.Now())
			cancelLook()
		}
	}()
}

// ---------- orchestration with --item ----------

// botItemRoute resolves --item for mail to bot:<name>: the item must be that bot's, and the mail
// goes to the chat that owns it. A status is recorded on the item instead of mailed.
func (s *runtimeServer) botItemRoute(ctx context.Context, botID, item string) (botItem, error) {
	db, err := s.botItemsDB()
	if err != nil {
		return botItem{}, err
	}
	it, err := loadItemTx(ctx, db, item)
	if err != nil {
		return it, err
	}
	if it.OwnerBotID != botID {
		return it, botErr("not_found", fmt.Sprintf("Item %s is not this bot's", item))
	}
	return it, nil
}

// recordItemStatusMail keeps a --type status --item note as a comment on the item: nothing wakes
// the bot for it; it reads it with bot item show.
func (s *runtimeServer) recordItemStatusMail(ctx context.Context, it botItem, from, subject, body string) error {
	text := strings.TrimSpace(strings.Join([]string{subject, body}, "\n\n"))
	return s.itemTx(ctx, func(tx *sql.Tx) error {
		cur, err := loadItemTx(ctx, tx, it.UID)
		if err != nil {
			return err
		}
		_, err = addItemEventTx(ctx, tx, &cur, "commented", itemActor{Kind: "agent", From: from}, map[string]any{"text": text}, false)
		return err
	})
}

// linkWorkerToItem links a worker's dispatch to the item of the bot that started it and moves the
// item to working.
func (s *runtimeServer) linkWorkerToItem(ctx context.Context, botID, sid, item, dispatchID string) error {
	return s.itemTx(ctx, func(tx *sql.Tx) error {
		it, err := loadItemTx(ctx, tx, item)
		if err != nil {
			return err
		}
		if it.OwnerBotID != botID {
			return botErr("forbidden", "Start workers only for your own items")
		}
		actor := itemActor{Kind: "bot", BotID: botID, SessionID: sid}
		if err := addItemLinkTx(ctx, tx, &it, "dispatch", dispatchID, actor); err != nil {
			return err
		}
		if it.Status == "planned" || it.Status == "waiting" {
			if _, err := addItemEventTx(ctx, tx, &it, "status", actor, map[string]any{"from": it.Status, "to": "working", "why": "worker started"}, false); err != nil {
				return err
			}
			if err := setItemStatusTx(ctx, tx, &it, "working"); err != nil {
				return err
			}
			_, err = tx.ExecContext(ctx, `UPDATE items SET wait_event = NULL WHERE uid = ?`, it.UID)
		}
		return err
	})
}

// resolveHostExecutable finds bin in the daemon PATH, then the login shell
// PATH, and finally standard Homebrew directories on macOS (outside tests)
// when launched from a GUI app with a minimal PATH.
func resolveHostExecutable(bin string) string {
	if p, err := exec.LookPath(bin); err == nil {
		return p
	}
	if p := lookPathIn(bin, loginShellEnv.get()["PATH"]); p != "" {
		return p
	}
	if runtime.GOOS == "darwin" && !testing.Testing() {
		for _, dir := range []string{"/opt/homebrew/bin", "/usr/local/bin"} {
			if p := lookPathIn(bin, dir); p != "" {
				if abs, err := filepath.Abs(p); err == nil {
					return abs
				}
				return p
			}
		}
	}
	return ""
}

func ghExecutablePath() string {
	return resolveHostExecutable("gh")
}

// runGH runs the host's gh with the given arguments.
func runGH(ctx context.Context, args ...string) (string, error) {
	gh := ghExecutablePath()
	if gh == "" {
		gh = "gh"
	}
	out, err := exec.CommandContext(ctx, gh, args...).Output()
	return string(out), err
}

// ghCommand is the host's gh with the given arguments, for callers that set its folder.
func ghCommand(ctx context.Context, args ...string) *exec.Cmd {
	gh := ghExecutablePath()
	if gh == "" {
		gh = "gh"
	}
	return exec.CommandContext(ctx, gh, args...)
}
