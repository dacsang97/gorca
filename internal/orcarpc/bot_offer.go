package orcarpc

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
)

const BotOfferDestinationFrame = "bot-create-offer:destination.v1"

// The display label is never a route. Each side checks its installation ID before writing.
type BotOfferDestination struct {
	Version        int    `json:"version"`
	InstallationID string `json:"installationId"`
	Label          string `json:"label"`
}

type BotOfferKey struct {
	BotID   string `json:"botId"`
	OfferID string `json:"offerId"`
}

type BotOfferReservation struct {
	Offer                     BotOfferKey `json:"offer"`
	SourceInstallationID      string      `json:"sourceInstallationId"`
	DestinationInstallationID string      `json:"destinationInstallationId"`
	AttemptID                 string      `json:"attemptId"`
	Digest                    string      `json:"digest"`
}

type BotOfferResult struct {
	State string `json:"state"`
	BotID string `json:"botId,omitempty"`
}

// BotOfferState is a source reservation until Result is present, then a receipt.
type BotOfferState struct {
	Reservation BotOfferReservation `json:"reservation"`
	Result      *BotOfferResult     `json:"result,omitempty"`
}

type BotOfferReadiness struct {
	BotsEnabled  bool `json:"botsEnabled"`
	NameTaken    bool `json:"nameTaken"`
	AccountReady bool `json:"accountReady"`
}

type BotOfferChoices struct {
	Agents      []string                   `json:"agents"`
	Unavailable map[string]json.RawMessage `json:"unavailable"`
	Offer       *BotOfferReadiness         `json:"offer"`
}

func (c BotOfferChoices) Check(label, name, agent string) error {
	switch {
	case c.Offer == nil:
		return fmt.Errorf("Update %s to check remote bot offers", label)
	case !c.Offer.BotsEnabled:
		return fmt.Errorf("Bots are turned off on %s", label)
	case c.Offer.NameTaken:
		return fmt.Errorf("%s already has a bot named %s", label, name)
	case !c.Offer.AccountReady:
		return fmt.Errorf("Sign in on %s before creating a bot there", label)
	case !slices.Contains(c.Agents, agent) || len(c.Unavailable[agent]) != 0:
		return fmt.Errorf("%s cannot run %s. Choose an agent available there with --agent", label, agent)
	}
	return nil
}

// An older client must see only an inert notice, not a card it might create locally.
type BotOfferFrame struct {
	Provider string      `json:"provider"`
	Kind     string      `json:"kind"`
	Payload  ChatBounded `json:"payload"`
}

func (f *BotOfferFrame) offer() *ChatBotCreateOffer {
	if f == nil || f.Provider != "orca" || f.Kind != BotOfferDestinationFrame || f.Payload.Truncated || f.Payload.ByteLength != len(f.Payload.Head) || len(f.Payload.Head) > 16<<10 {
		return nil
	}
	var card ChatBotCreateOffer
	if json.Unmarshal([]byte(f.Payload.Head), &card) != nil || card.BotID == "" || card.OfferID == "" {
		return nil
	}
	d := card.Proposal.Destination
	if d == nil || d.Version != 1 || d.InstallationID == "" || d.Label == "" || card.Proposal.Agent == "" || len(card.Proposal.Worktrees) > 0 {
		return nil
	}
	return &card
}

// BotOfferRPC is the owner's connection to one specific host. Both connections
// stay pinned during acceptance, even if the active machine changes.
type BotOfferRPC func(method string, params any, out any) error

// AcceptRemoteBotOffer recovers a lost reply before considering another attempt.
// On an ambiguous failure we leave the fence in place until the destination has
// acknowledged creation or written an abandonment tombstone.
func AcceptRemoteBotOffer(source, destination BotOfferRPC, sourceID string, card ChatBotCreateOffer, create map[string]any) (string, error) {
	d := card.Proposal.Destination
	if d == nil || d.Version != 1 || d.InstallationID == "" || d.InstallationID == sourceID || sourceID == "" {
		return "", errors.New("Could not confirm the computers for this offer")
	}
	key := BotOfferKey{BotID: card.BotID, OfferID: card.OfferID}
	var state *BotOfferState
	if err := source("bots.offer.reservation", key, &state); err != nil {
		return "", err
	}
	if state == nil {
		var choices BotOfferChoices
		if err := destination("bots.agentChoices", map[string]string{"proposedName": card.Proposal.Name}, &choices); err != nil {
			return "", err
		}
		if err := choices.Check(d.Label, card.Proposal.Name, card.Proposal.Agent); err != nil {
			return "", err
		}
		if err := source("bots.offer.reserve", map[string]any{"offer": key, "destinationInstallationId": d.InstallationID, "create": create}, &state); err != nil {
			return "", err
		}
	}
	if state == nil || state.Reservation.Offer != key || state.Reservation.SourceInstallationID != sourceID || state.Reservation.DestinationInstallationID != d.InstallationID {
		return "", errors.New("This reservation belongs to another offer or computer")
	}
	r := state.Reservation
	var receipt *BotOfferState
	if err := destination("bots.offer.lookup", r, &receipt); err != nil {
		return "", err
	}
	var createErr error
	if receipt == nil {
		if state.Result != nil {
			return "", errors.New("The destination has no record of the accepted offer")
		}
		createErr = destination("bots.offer.create", map[string]any{"reservation": r, "create": create}, &receipt)
		if createErr != nil {
			// A concurrent create may have committed before the transport failed.
			// Abandon returns that receipt rather than removing a committed bot.
			if err := destination("bots.offer.abandon", r, &receipt); err != nil {
				return "", createErr
			}
		}
	}
	if receipt == nil || receipt.Reservation != r || receipt.Result == nil {
		return "", errors.New("The destination did not confirm this reservation")
	}
	var settled *BotOfferState
	if err := source("bots.offer.settle", receipt, &settled); err != nil {
		return "", err
	}
	if settled == nil && createErr != nil {
		return "", createErr
	}
	if settled == nil || settled.Reservation != r || settled.Result == nil {
		return "", errors.New("This attempt was abandoned. Try creating the bot again")
	}
	if settled.Result.State != "created" || settled.Result.BotID == "" {
		return "", errors.New("The bot made from this offer was deleted")
	}
	return settled.Result.BotID, nil
}
