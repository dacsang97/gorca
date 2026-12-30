package shell

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/dacsang97/gorca/internal/orcarpc"
)

// Resolve the destination from the owner's connected machines. In particular,
// neither a label nor a saved-environment ID on the source is a local address.
func (a *App) acceptPairedBotOffer(machineID string, card orcarpc.ChatBotCreateOffer, create map[string]any, done func()) {
	targets := a.botMachineTargets()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), machineActionTimeout)
		defer cancel()
		id, err := a.createOfferedBotOn(ctx, machineID, targets, card, create)
		a.postUI(func() {
			if err != nil {
				a.PostToast("Could not accept bot offer: " + err.Error())
				return
			}
			if done != nil {
				done()
			}
			a.PostToast(card.Proposal.Name + " was created on " + card.Proposal.Destination.Label)
			a.refreshBots(false, id)
			a.InvalidateViews()
		})
	}()
}

func (a *App) createOfferedBotOn(ctx context.Context, machineID string, targets []botMachineTarget, card orcarpc.ChatBotCreateOffer, create map[string]any) (string, error) {
	// Keep the desktop's local socket when available: its loopback WebSocket
	// credential alone cannot authorize an owner action.
	connect := func(id string) (orcarpc.BotOfferRPC, string, error) {
		c, err := a.botClientFor(ctx, id)
		if err != nil {
			return nil, "", err
		}
		var status orcarpc.StatusResult
		probe, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		if err = a.callBotRPC(probe, c, "status.get", map[string]any{}, &status); err != nil {
			return nil, "", err
		}
		if status.HostDescriptor == nil || !slices.Contains(status.Capabilities, "bots.remote-offer-accept.v1") {
			return nil, "", fmt.Errorf("Update %s to accept remote bot offers", a.botMachineName(id))
		}
		return func(method string, params any, out any) error { return a.callBotRPC(ctx, c, method, params, out) }, status.HostDescriptor.InstallationID, nil
	}
	source, sourceID, err := connect(machineID)
	if err != nil {
		return "", err
	}
	d := card.Proposal.Destination
	for _, target := range targets {
		if target.id == machineID {
			continue
		}
		dest, id, err := connect(target.id)
		if err != nil || id != d.InstallationID {
			continue
		}
		return orcarpc.AcceptRemoteBotOffer(source, dest, sourceID, card, create)
	}
	return "", fmt.Errorf("Connect to %s and check that it supports remote bot offers", d.Label)
}
