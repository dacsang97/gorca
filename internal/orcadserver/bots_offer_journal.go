package orcadserver

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

// Rows live in the active profile, not in the chat or in the new bot: deleting
// either one must not turn a replay into another creation. All accesses hold botsMu.
const (
	botOfferSourceDomain      = "botOfferSource"
	botOfferDestinationDomain = "botOfferDestination"
)

type botOfferDestinationRow struct {
	Reservation    orcarpc.BotOfferReservation `json:"reservation"`
	State          string                      `json:"state"`
	BotID          string                      `json:"botId,omitempty"`
	KickoffPending bool                        `json:"kickoffPending,omitempty"`
}

type botOfferDestinationRows map[string]botOfferDestinationRow

func offerSourceKey(k orcarpc.BotOfferKey) string {
	b, _ := json.Marshal([2]string{k.BotID, k.OfferID})
	return string(b)
}

func offerDestinationKey(r orcarpc.BotOfferReservation) string {
	b, _ := json.Marshal([4]string{r.SourceInstallationID, r.Offer.BotID, r.Offer.OfferID, r.AttemptID})
	return string(b)
}

func readBotOfferRows[T any](ctx context.Context, s *runtimeServer, domain string) (map[string]T, error) {
	store := s.catalog.currentStore()
	if store == nil {
		return nil, errBotsStoreUnavailable
	}
	b, err := store.ReadRawDomain(ctx, domain)
	if err != nil {
		return nil, err
	}
	rows := make(map[string]T)
	if len(b) != 0 && (json.Unmarshal(b, &rows) != nil || rows == nil) {
		return nil, errors.New("Could not read the bot offer journal")
	}
	return rows, nil
}

func (s *runtimeServer) saveBotOfferRows(ctx context.Context, domain string, rows any, bots []botRecord) error {
	store := s.catalog.currentStore()
	if store == nil {
		return errBotsStoreUnavailable
	}
	b, err := json.Marshal(rows)
	if err != nil {
		return err
	}
	updates := map[string]json.RawMessage{domain: b}
	if bots != nil {
		if updates["bots"], err = json.Marshal(bots); err != nil {
			return err
		}
	}
	_, err = store.MutateDomains(ctx, nil, func(map[string]json.RawMessage) (map[string]json.RawMessage, error) { return updates, nil })
	return err
}

// The missing local bot ID is also a fence for older versions which consult
// only acceptedOffers. Publish it atomically with the reservation.
func (s *runtimeServer) sourceBotOfferLocked(ctx context.Context, method string, r orcarpc.BotOfferReservation, result *orcarpc.BotOfferResult) (any, error) {
	rows, err := readBotOfferRows[orcarpc.BotOfferState](ctx, s, botOfferSourceDomain)
	if err != nil {
		return nil, err
	}
	key := offerSourceKey(r.Offer)
	current, found := rows[key]
	if method == "bots.offer.reservation" {
		if !found {
			return nil, nil
		}
		return current, nil
	}
	if method == "bots.offer.reserve" {
		bots, err := s.readBots(ctx)
		if err != nil {
			return nil, err
		}
		proposer, _, accepted := lookupAcceptedOfferLocked(bots, &r.Offer)
		if proposer == nil {
			return nil, botErr("invalid_argument", "The bot that proposed this bot is gone.")
		}
		if found {
			r.AttemptID = current.Reservation.AttemptID
			if current.Reservation != r {
				return nil, botErr("invalid_argument", "This offer already has a different reservation.")
			}
			return current, nil
		}
		if accepted {
			return nil, botErr("invalid_argument", "A bot was already created from this offer on this computer.")
		}
		r.AttemptID = newBotID()
		recordAcceptedOffer(proposer, r.Offer.OfferID, r.AttemptID)
		next := orcarpc.BotOfferState{Reservation: r}
		rows[key] = next
		return next, s.saveBotOfferRows(ctx, botOfferSourceDomain, rows, bots)
	}
	if !found && result.State == "abandoned" {
		return nil, nil
	}
	if !found || current.Reservation != r {
		return nil, botErr("invalid_argument", "The destination receipt does not match the current reservation.")
	}
	if result.State == "abandoned" {
		if current.Result != nil {
			return nil, botErr("invalid_argument", "This offer already created a bot.")
		}
		bots, err := s.readBots(ctx)
		if err != nil {
			return nil, err
		}
		if _, proposer := findBot(bots, r.Offer.BotID); proposer != nil {
			list, _ := proposer["acceptedOffers"].([]any)
			proposer["acceptedOffers"] = slices.DeleteFunc(list, func(e any) bool {
				m, _ := e.(map[string]any)
				return m["offerId"] == r.Offer.OfferID && m["botId"] == r.AttemptID
			})
		}
		delete(rows, key)
		return nil, s.saveBotOfferRows(ctx, botOfferSourceDomain, rows, bots)
	}
	if old := current.Result; old != nil {
		if old.BotID != result.BotID {
			return nil, botErr("invalid_argument", "The offer already created a different bot.")
		}
		if old.State == "deleted" || old.State == result.State {
			return current, nil
		}
	}
	current.Result = result
	rows[key] = current
	return current, s.saveBotOfferRows(ctx, botOfferSourceDomain, rows, nil)
}

// GOrca installs template files before publishing the home and workspace. The
// created row joins that same transaction, so no pending draft can be observed.
func (s *runtimeServer) destinationBotOfferLocked(ctx context.Context, method string, r orcarpc.BotOfferReservation, create *botCreateParams) (any, error) {
	rows, err := readBotOfferRows[botOfferDestinationRow](ctx, s, botOfferDestinationDomain)
	if err != nil {
		return nil, err
	}
	key := offerDestinationKey(r)
	row, found := rows[key]
	if found && row.Reservation != r {
		return nil, botErr("invalid_argument", "The request does not match the saved reservation.")
	}
	if !found {
		switch method {
		case "bots.offer.lookup":
			return nil, nil
		case "bots.offer.abandon":
			row = botOfferDestinationRow{Reservation: r, State: "abandoned"}
			rows[key] = row
			if err := s.saveBotOfferRows(ctx, botOfferDestinationDomain, rows, nil); err != nil {
				return nil, err
			}
		case "bots.offer.create":
			commit := botOfferCommit{reservation: r, rows: rows}
			if _, err := s.createBotLocked(ctx, *create, nil, &commit); err != nil {
				return nil, err
			}
			row = rows[key]
		}
	}
	result := &orcarpc.BotOfferResult{State: row.State, BotID: row.BotID}
	if row.State == "created" {
		bots, err := s.readBots(ctx)
		if err != nil {
			return nil, err
		}
		if _, bot := findBot(bots, row.BotID); bot == nil {
			result.State = "deleted"
		} else if row.KickoffPending && method != "bots.offer.abandon" {
			s.resumeOfferKickoff(row, botString(bot, "chatSessionId"))
		}
	}
	return orcarpc.BotOfferState{Reservation: r, Result: result}, nil
}

type botOfferCommit struct {
	reservation orcarpc.BotOfferReservation
	rows        botOfferDestinationRows
}

func (s *runtimeServer) resumeOfferKickoff(row botOfferDestinationRow, sid string) {
	if s.runCtx == nil || !botKickoffOnCreate || s.agentSessions == nil {
		return
	}
	if _, busy := botKickoffRetrying.LoadOrStore(row.BotID, true); busy {
		return
	}
	s.botWork.Add(1)
	go func() {
		defer s.botWork.Done()
		defer botKickoffRetrying.Delete(row.BotID)
		ctx := s.runCtx
		// The daemon may have stopped after admitting the first turn but before
		// it acknowledged delivery in the journal.
		m := s.agentSessions
		m.mu.Lock()
		sent := false
		if rec := m.sessions[sid]; rec != nil {
			sent = slices.ContainsFunc(rec.Items, func(it *agentRenderItem) bool { return it != nil && it.Kind == rowUser }) || slices.ContainsFunc(rec.QueuedMessages, func(q queuedUserMessage) bool { return q.Kickoff })
		}
		m.mu.Unlock()
		if !sent {
			if err := s.sendBotKickoff(ctx, row.BotID); err != nil {
				s.logDiag("bot_kickoff_failed", map[string]any{"botId": row.BotID, "error": err.Error()})
				return
			}
		}
		s.botsMu.Lock()
		defer s.botsMu.Unlock()
		rows, err := readBotOfferRows[botOfferDestinationRow](ctx, s, botOfferDestinationDomain)
		key := offerDestinationKey(row.Reservation)
		if err == nil && rows[key] == row {
			row.KickoffPending = false
			rows[key] = row
			err = s.saveBotOfferRows(ctx, botOfferDestinationDomain, rows, nil)
		}
		if err != nil {
			s.logDiag("bot_offer_ack_failed", map[string]any{"botId": row.BotID, "error": err.Error()})
		}
	}()
}
