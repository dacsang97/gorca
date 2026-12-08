package orcadserver

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"hash/fnv"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcadserver/profile"
	"github.com/dacsang97/gorca/internal/orcadserver/pushgateway"
	"github.com/dacsang97/gorca/internal/orcarpc"
	"golang.org/x/time/rate"
)

const (
	mobilePushRegistrationTTL = 7 * 24 * time.Hour
	mobilePushAlertTTL        = 5 * time.Minute
	mobilePushBatchLimit      = 20
	mobilePushRPCBudget       = 4500 * time.Millisecond // Orca Mobile waits 5s for registration.
)

type mobilePushGateway interface {
	Register(context.Context, string, string, string, string) (string, error)
	Send(context.Context, []string, any) ([]pushgateway.Result, error)
	Delete(context.Context, string) error
}

type mobilePush struct {
	server       *runtimeServer
	mode, origin string
	queue        chan mobileNotification
	wake         chan struct{}

	gatewayMu sync.Mutex
	key       *ecdh.PrivateKey
	gateway   mobilePushGateway

	// Use the same device lane for registration, unregister, and gateway deletion: a
	// re-registration may reuse its gateway ID, so it must not race a pending delete.
	devices [32]sync.Mutex

	mu            sync.Mutex
	registrations map[string]pushRegisterRate
	deliveries    map[[2]string]time.Time // coverage subject and token digest, for 5s after a queued send
}

type pushRegisterRate struct {
	recent  time.Time
	limiter *rate.Limiter
}

func newMobilePush(s *runtimeServer) *mobilePush {
	mode := strings.ToLower(strings.TrimSpace(os.Getenv("ORCA_MOBILE_PUSH_MODE")))
	if mode == "" {
		mode = "full"
	}
	if mode != "full" && mode != "redacted" {
		mode = "disabled"
	}
	origin := strings.TrimSpace(os.Getenv("ORCA_PUSH_GATEWAY_URL"))
	if origin == "" {
		origin = pushgateway.DefaultOrigin
	}
	return &mobilePush{
		server: s, mode: mode, origin: origin, queue: make(chan mobileNotification, 64), wake: make(chan struct{}, 1),
		registrations: make(map[string]pushRegisterRate), deliveries: make(map[[2]string]time.Time),
	}
}

func (p *mobilePush) activeGateway(key *ecdh.PrivateKey) mobilePushGateway {
	if key == nil {
		return nil
	}
	p.gatewayMu.Lock()
	defer p.gatewayMu.Unlock()
	if p.key != key {
		client, err := pushgateway.New(p.origin, key, nil)
		if err != nil {
			return nil
		}
		p.key, p.gateway = key, client
	}
	return p.gateway
}

func (p *mobilePush) withDevice(deviceID string, run func()) {
	h := fnv.New32a()
	_, _ = h.Write([]byte(deviceID))
	mu := &p.devices[h.Sum32()%uint32(len(p.devices))]
	mu.Lock()
	defer mu.Unlock()
	run()
}

func (p *mobilePush) allowRegistration(deviceID string) bool {
	now := time.Now()
	p.mu.Lock()
	defer p.mu.Unlock()
	for id, entry := range p.registrations {
		if now.Sub(entry.recent) >= time.Minute {
			delete(p.registrations, id)
		}
	}
	entry := p.registrations[deviceID]
	if entry.limiter == nil {
		entry.limiter = rate.NewLimiter(rate.Every(6*time.Second), 10)
	}
	entry.recent = now
	p.registrations[deviceID] = entry
	return entry.limiter.AllowN(now, 1)
}

func (p *mobilePush) enqueue(event mobileNotification) {
	if p.mode != "disabled" {
		select {
		case p.queue <- event:
		default:
			// A gateway outage must not delay the socket stream or agent hooks.
		}
	}
}

func (p *mobilePush) requestCleanup() {
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

func (p *mobilePush) run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case event := <-p.queue:
			p.deliver(ctx, event)
		}
	}
}

func (p *mobilePush) runCleanup(ctx context.Context) {
	p.requestCleanup()
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-p.wake:
		case <-ticker.C:
		}
		entries, err := p.server.registry.PendingPushUnregisters()
		if err != nil || len(entries) == 0 {
			continue
		}
		for _, entry := range entries {
			if ctx.Err() != nil {
				return
			}
			p.withDevice(entry.DeviceID, func() {
				_ = p.flushDeviceDeletes(ctx, entry.DeviceID)
			})
		}
	}
}

// The caller owns the device lane. Check the durable outbox before re-registering;
// an older delete must never remove a newly registered phone with the same ID.
func (p *mobilePush) flushDeviceDeletes(ctx context.Context, deviceID string) error {
	registry := p.server.registry
	entries, err := registry.PendingPushUnregisters()
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.DeviceID != deviceID {
			continue
		}
		gateway := p.activeGateway(p.server.currentE2EEKey())
		if gateway == nil {
			return errors.New("push gateway unavailable")
		}
		if err := gateway.Delete(ctx, entry.RegistrationID); err != nil {
			return err
		}
		if err := registry.CompletePushUnregister(entry.RequestID); err != nil {
			return err
		}
	}
	return nil
}

type mobilePushRegistrationInput struct {
	Platform        string          `json:"platform"`
	Token           string          `json:"token"`
	APNSEnvironment string          `json:"apnsEnvironment"`
	Filter          json.RawMessage `json:"filter"`
}

func mobilePushResult(field, reason string) map[string]any {
	if reason == "" {
		return map[string]any{field: true}
	}
	return map[string]any{field: false, "reason": reason}
}

func (p *mobilePush) dispatch(ctx context.Context, principal *paired.Principal, req localrpc.Request) (any, *orcarpc.RPCError) {
	isMobile := principal != nil && principal.DeviceID != "" && principal.Scope == "mobile" && !principal.Delegated
	switch req.Method {
	case "notifications.registerPush":
		if !isMobile {
			return mobilePushResult("registered", "not_mobile"), nil
		}
		var input mobilePushRegistrationInput
		dec := json.NewDecoder(bytes.NewReader(req.Params))
		dec.DisallowUnknownFields()
		if dec.Decode(&input) != nil || !json.Valid(req.Params) ||
			(input.Platform != "android" && input.Platform != "ios") || len(input.Token) == 0 || len(input.Token) > 4096 ||
			(input.Platform == "ios" && input.APNSEnvironment != "sandbox" && input.APNSEnvironment != "production") ||
			(input.Platform == "android" && input.APNSEnvironment != "") {
			return nil, rpcError("invalid_argument", "Invalid mobile push registration")
		}
		filter := paired.PushFilter{Sound: true}
		if len(input.Filter) == 0 || bytes.Equal(input.Filter, []byte("null")) || json.Unmarshal(input.Filter, &filter) != nil {
			return nil, rpcError("invalid_argument", "A valid push filter is required")
		}
		return p.register(ctx, *principal, input, filter), nil
	case "notifications.unregisterPush":
		var removed bool
		var err error
		if isMobile {
			p.withDevice(principal.DeviceID, func() {
				removed, err = p.server.registry.ClearPushRegistration(principal.DeviceID, "")
			})
			if removed {
				profile.RecordPostCutoverMutation(p.server.root, "push_unregistered")
			}
			if removed || err != nil {
				p.requestCleanup()
			}
		}
		if err != nil {
			return nil, rpcError("runtime_error", "Could not persist push unregistration")
		}
		return map[string]bool{"unregistered": removed}, nil
	case "notifications.testPush":
		if !isMobile {
			return mobilePushResult("accepted", "not_registered"), nil
		}
		return p.test(ctx, principal.DeviceID), nil
	default:
		return nil, rpcError("method_not_found", "Unknown mobile push method")
	}
}

func (p *mobilePush) register(ctx context.Context, principal paired.Principal, input mobilePushRegistrationInput, filter paired.PushFilter) map[string]any {
	if p.mode == "disabled" {
		return mobilePushResult("registered", "gateway_rejected")
	}
	if !p.allowRegistration(principal.DeviceID) {
		return mobilePushResult("registered", "throttled")
	}
	ctx, cancel := context.WithTimeout(ctx, mobilePushRPCBudget)
	defer cancel()
	var result map[string]any
	p.withDevice(principal.DeviceID, func() {
		result = p.registerDevice(ctx, principal, input, filter)
	})
	return result
}

func (p *mobilePush) registerDevice(ctx context.Context, principal paired.Principal, input mobilePushRegistrationInput, filter paired.PushFilter) map[string]any {
	registry, deviceID := p.server.registry, principal.DeviceID
	if !registry.RevalidatePrincipal(principal) {
		return mobilePushResult("registered", "not_mobile")
	}
	key := p.server.currentE2EEKey()
	gateway := p.activeGateway(key)
	if gateway == nil || p.flushDeviceDeletes(ctx, deviceID) != nil {
		return mobilePushResult("registered", "gateway_unreachable")
	}
	id, err := gateway.Register(ctx, deviceID, input.Platform, input.Token, input.APNSEnvironment)
	if errors.Is(err, pushgateway.ErrRejected) {
		return mobilePushResult("registered", "gateway_rejected")
	}
	if err != nil {
		return mobilePushResult("registered", "gateway_unreachable")
	}
	if p.server.currentE2EEKey() != key {
		_ = gateway.Delete(ctx, id)
		return mobilePushResult("registered", "gateway_unreachable")
	}
	digest := sha256.Sum256([]byte(input.Platform + "\x00" + input.Token))
	stored, err := registry.SetPushRegistration(deviceID, paired.PushRegistration{
		RegistrationID: id, TokenDigest: base64.RawURLEncoding.EncodeToString(digest[:]),
		ExpiresAt: time.Now().Add(mobilePushRegistrationTTL).UnixMilli(), Filter: filter,
	})
	if err != nil || !stored {
		if registry.QueuePushUnregister(deviceID, id) == nil {
			profile.RecordPostCutoverMutation(p.server.root, "push_unregister_queued")
			p.requestCleanup()
		}
		if err != nil {
			return mobilePushResult("registered", "registration_storage_failed")
		}
		return mobilePushResult("registered", "not_mobile")
	}
	profile.RecordPostCutoverMutation(p.server.root, "push_registered")
	return map[string]any{"registered": true, "registrationId": id}
}

type mobilePushPayload struct {
	ID         string  `json:"notificationId"`
	Seq        uint64  `json:"notificationSeq"`
	Epoch      string  `json:"notificationEpoch"`
	Source     string  `json:"source"`
	ExpiresAt  int64   `json:"expiresAt"`
	Title      string  `json:"title"`
	Body       string  `json:"body"`
	AgentState *string `json:"agentState"`
	Sound      bool    `json:"sound"`
	WorktreeID string  `json:"worktreeId,omitempty"`
	PaneKey    string  `json:"paneKey,omitempty"`
}

func (p *mobilePush) test(ctx context.Context, deviceID string) map[string]any {
	ctx, cancel := context.WithTimeout(ctx, mobilePushRPCBudget)
	defer cancel()
	for _, target := range p.server.registry.PushTargets() {
		if target.DeviceID != deviceID {
			continue
		}
		gateway := p.activeGateway(p.server.currentE2EEKey())
		if p.mode == "disabled" || gateway == nil {
			return mobilePushResult("accepted", "unavailable")
		}
		id := strconv.FormatInt(time.Now().UnixNano(), 36)
		results, err := gateway.Send(ctx, []string{target.Registration.RegistrationID}, mobilePushPayload{
			ID: "test:" + id, Epoch: "test:" + id, Source: "terminal-bell", Title: "Test notification",
			Sound: target.Registration.Filter.Sound, ExpiresAt: time.Now().Add(mobilePushAlertTTL).UnixMilli(),
		})
		for _, result := range results {
			if result.RegistrationID != target.Registration.RegistrationID {
				continue
			}
			switch result.Status {
			case "queued":
				return mobilePushResult("accepted", "")
			case "dead":
				p.dropDead(target)
				return mobilePushResult("accepted", "not_registered")
			case "rate_limited":
				return mobilePushResult("accepted", "rate_limited")
			case "error":
				return mobilePushResult("accepted", "rejected")
			}
		}
		if errors.Is(err, pushgateway.ErrRejected) {
			return mobilePushResult("accepted", "rejected")
		}
		return mobilePushResult("accepted", "unavailable")
	}
	return mobilePushResult("accepted", "not_registered")
}

func (p *mobilePush) deliver(ctx context.Context, event mobileNotification) {
	expires := time.UnixMilli(event.EmittedAt).Add(mobilePushAlertTTL)
	if time.Now().After(expires) {
		return
	}
	key := p.server.currentE2EEKey()
	targets := p.server.registry.PushTargets()
	if len(targets) == 0 || key != p.server.currentE2EEKey() {
		return
	}
	gateway := p.activeGateway(key)
	if gateway == nil {
		return
	}
	// A phone can have several pairings. The latest one owns its current preferences.
	slices.SortStableFunc(targets, func(a, b paired.PushTarget) int {
		if a.Registration.ExpiresAt > b.Registration.ExpiresAt {
			return -1
		}
		if a.Registration.ExpiresAt < b.Registration.ExpiresAt {
			return 1
		}
		return 0
	})
	seen := make(map[string]bool, len(targets))
	var audible, silent []paired.PushTarget
	for _, target := range targets {
		reg := target.Registration
		if reg.TokenDigest != "" {
			if seen[reg.TokenDigest] {
				continue
			}
			seen[reg.TokenDigest] = true
		}
		if (reg.Filter.OnlyWhenAgentNeedsInput && event.AgentState != "needs-input") ||
			(reg.Filter.OnlyWhenDesktopAway && !event.DesktopAway) {
			continue
		}
		if reg.Filter.Sound {
			audible = append(audible, target)
		} else {
			silent = append(silent, target)
		}
	}
	payload := mobilePushPayload{
		ID: event.ID, Seq: event.Seq, Epoch: event.Epoch, Source: event.Source, ExpiresAt: expires.UnixMilli(),
		// Orca's mobilePushAlertContent clips push text (src/shared/mobile-push-alert.ts:84-85).
		Title:      normalizeNotificationText(event.Title, mobilePushTitleMaxLength),
		Body:       normalizeNotificationText(event.Body, mobilePushBodyMaxLength),
		AgentState: &event.AgentState,
	}
	if p.mode != "redacted" && len(event.WorktreeID) <= 2048 {
		payload.WorktreeID = event.WorktreeID
		if len(event.PaneKey) <= 2048 {
			payload.PaneKey = event.PaneKey
		}
		if body, _ := json.Marshal(payload); len(body) > 3000 {
			payload.PaneKey = ""
			if body, _ = json.Marshal(payload); len(body) > 3000 {
				payload.WorktreeID = ""
			}
		}
	}
	for _, group := range [][]paired.PushTarget{audible, silent} {
		for batch := range slices.Chunk(group, mobilePushBatchLimit) {
			payload.Sound = batch[0].Registration.Filter.Sound
			p.sendBatch(ctx, key, gateway, event.WorktreeID, batch, payload)
		}
	}
}

func (p *mobilePush) sendBatch(ctx context.Context, key *ecdh.PrivateKey, gateway mobilePushGateway, subject string, batch []paired.PushTarget, payload mobilePushPayload) {
	ids := make([]string, 0, len(batch))
	for attempt := range 2 {
		if ctx.Err() != nil || key != p.server.currentE2EEKey() || time.Now().UnixMilli() >= payload.ExpiresAt {
			return
		}
		ids = ids[:0]
		live := p.server.registry.PushTargets()
		for _, target := range batch {
			if slices.Contains(live, target) {
				ids = append(ids, target.Registration.RegistrationID)
			}
		}
		if len(ids) == 0 {
			return
		}
		results, err := gateway.Send(ctx, ids, payload)
		if err == nil {
			for _, status := range results {
				if !slices.Contains(ids, status.RegistrationID) {
					continue
				}
				for _, target := range batch {
					if target.Registration.RegistrationID != status.RegistrationID {
						continue
					}
					switch status.Status {
					case "queued":
						p.recordCoverage(subject, target.Registration.TokenDigest)
					case "dead":
						p.dropDead(target)
					}
					break
				}
			}
			return
		}
		if attempt != 0 || errors.Is(err, pushgateway.ErrRejected) {
			return
		}
		timer := time.NewTimer(2 * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func (p *mobilePush) dropDead(target paired.PushTarget) {
	p.withDevice(target.DeviceID, func() {
		// The phone might have refreshed the same registration ID while send was in flight.
		if slices.Contains(p.server.registry.PushTargets(), target) {
			if removed, err := p.server.registry.ClearPushRegistration(target.DeviceID, target.Registration.RegistrationID); err == nil && removed {
				profile.RecordPostCutoverMutation(p.server.root, "push_unregistered")
				p.requestCleanup()
			}
		}
	})
}

func (p *mobilePush) recordCoverage(subject, digest string) {
	if digest == "" {
		return
	}
	now := time.Now()
	p.mu.Lock()
	defer p.mu.Unlock()
	for key, sent := range p.deliveries {
		if now.Sub(sent) >= mobileNotificationCooldown {
			delete(p.deliveries, key)
		}
	}
	p.deliveries[[2]string{subject, digest}] = now
}

func (p *mobilePush) covered(subject string, digests []string) []string {
	now := time.Now()
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]string, 0, len(digests))
	for _, digest := range digests {
		if sent, ok := p.deliveries[[2]string{subject, digest}]; ok && now.Sub(sent) < mobileNotificationCooldown {
			out = append(out, digest)
		}
	}
	return out
}
