package orcadserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/orcad"
	"github.com/dacsang97/gorca/internal/orcadserver/agentwire"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

// ---------- Model catalogs: what each chat agent's CLI offers ----------

const (
	// modelCatalogTTL is how long a CLI's listing is trusted, as in Orca.
	modelCatalogTTL        = 15 * time.Minute
	modelCatalogFailureTTL = time.Minute
	modelProbeTimeout      = 25 * time.Second
	modelCatalogMaxWait    = 12 * time.Second
)

// modelCatalogEntry is one agent's last listing.
type modelCatalogEntry struct {
	Catalog   agentwire.Catalog `json:"catalog"`
	FetchedAt int64             `json:"fetchedAt"`
	// Origin is "probe" for a listing the CLI printed, "live-session" for
	// one a running chat reported.
	Origin string `json:"origin"`
	// Unavailable says why the CLI could not list: "cliMissing" or "notSignedIn".
	Unavailable string `json:"unavailable,omitempty"`

	probing    chan struct{}
	retryAfter time.Time
}

// modelCatalogs remembers each agent's models across restarts. A listing
// past its TTL is still served while a new one is fetched.
type modelCatalogs struct {
	mu      sync.Mutex
	path    string
	entries map[string]*modelCatalogEntry
}

func newModelCatalogs(root string) *modelCatalogs {
	c := &modelCatalogs{path: filepath.Join(root, "agent-model-catalogs.json"), entries: make(map[string]*modelCatalogEntry)}
	if raw, err := os.ReadFile(c.path); err == nil {
		_ = json.Unmarshal(raw, &c.entries)
	}
	for agent, entry := range c.entries {
		if entry == nil || chatAgentFor(agent) == nil {
			delete(c.entries, agent)
		}
	}
	return c
}

func (c *modelCatalogs) saveLocked() {
	if raw, err := json.Marshal(c.entries); err == nil {
		_ = orcad.WritePrivateFileAtomic(c.path, raw)
	}
}

// noteLive records the models a running chat reported, which are at least
// as current as any probe.
func (c *modelCatalogs) noteLive(agent string, catalog agentwire.Catalog) {
	if len(catalog.Models) == 0 {
		return
	}
	// The choices in force belong to that chat, not to the agent.
	catalog.Model, catalog.Effort = "", ""
	c.mu.Lock()
	entry := c.entries[agent]
	if entry == nil {
		entry = &modelCatalogEntry{}
		c.entries[agent] = entry
	}
	entry.Catalog = withCatalogDefaults(entry.Catalog, catalog)
	entry.FetchedAt = time.Now().UnixMilli()
	entry.Origin = "live-session"
	entry.Unavailable = ""
	entry.retryAfter = time.Time{}
	c.saveLocked()
	c.mu.Unlock()
}

// listed returns the models the agent's CLI or a live chat last reported,
// without asking again; ok is false while neither has.
func (c *modelCatalogs) listed(agent string) (catalog agentwire.Catalog, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry := c.entries[agent]
	if entry == nil || len(entry.Catalog.Models) == 0 {
		return agentwire.Catalog{}, false
	}
	return entry.Catalog, true
}

// withCatalogDefaults keeps what an earlier listing knew of a model that
// the newer one does not say: its default mark, efforts and fast mode.
func withCatalogDefaults(old, fresh agentwire.Catalog) agentwire.Catalog {
	known := make(map[string]agentwire.Model, len(old.Models))
	for _, model := range old.Models {
		known[model.ID] = model
	}
	// The caller's listing stays as its source gave it.
	fresh.Models = slices.Clone(fresh.Models)
	for i, model := range fresh.Models {
		prev, ok := known[model.ID]
		if !ok {
			continue
		}
		if len(model.Efforts) == 0 {
			fresh.Models[i].Efforts = prev.Efforts
			fresh.Models[i].DefaultEffort = prev.DefaultEffort
		}
		fresh.Models[i].Default = model.Default || prev.Default
		fresh.Models[i].Fast = model.Fast || prev.Fast
	}
	return fresh
}

// catalogAnswer is what `agentSession.modelCatalog` reports for an agent.
type catalogAnswer struct {
	catalog     agentwire.Catalog
	origin      string
	fetchedAt   int64
	unavailable string
	listing     bool
}

// read returns the agent's models: its last listing, else its seed. It
// starts a probe when the listing is missing, stale, or relist is asked,
// and with wait holds the answer for that probe.
func (c *modelCatalogs) read(m *agentSessionManager, spec *chatAgent, wait, relist bool) catalogAnswer {
	c.mu.Lock()
	entry := c.entries[spec.id]
	if entry == nil {
		entry = &modelCatalogEntry{}
		c.entries[spec.id] = entry
	}
	now := time.Now()
	stale := entry.FetchedAt == 0 || now.Sub(time.UnixMilli(entry.FetchedAt)) >= modelCatalogTTL
	if (relist || stale && !now.Before(entry.retryAfter)) && entry.probing == nil {
		entry.probing = make(chan struct{})
		go c.probe(m, spec, entry)
	}
	probing := entry.probing
	c.mu.Unlock()

	if probing != nil && wait {
		select {
		case <-probing:
		case <-time.After(modelCatalogMaxWait):
		}
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	out := catalogAnswer{
		catalog: entry.Catalog, origin: entry.Origin, fetchedAt: entry.FetchedAt,
		unavailable: entry.Unavailable, listing: entry.probing != nil,
	}
	if len(out.catalog.Models) == 0 && spec.seed != nil {
		out.catalog = spec.seed()
		out.origin = "unknown"
	}
	if out.origin == "" {
		out.origin = "unknown"
	}
	return out
}

// probe asks the agent's CLI for its models.
func (c *modelCatalogs) probe(m *agentSessionManager, spec *chatAgent, entry *modelCatalogEntry) {
	catalog, unavailable, err := runModelProbe(m, spec)
	c.mu.Lock()
	now := time.Now()
	if err == nil {
		entry.Catalog = catalog
		entry.Origin = "probe"
		entry.Unavailable = ""
		entry.FetchedAt = now.UnixMilli()
		entry.retryAfter = time.Time{}
		c.saveLocked()
	} else {
		// Keep the last successful listing and its age. Automatic reads
		// share the retry hold; an explicit refresh can bypass it.
		entry.Unavailable = unavailable
		entry.retryAfter = now.Add(modelCatalogFailureTTL)
	}
	close(entry.probing)
	entry.probing = nil
	c.mu.Unlock()
}

// runModelProbe runs the agent's model-listing command. It reports why the
// CLI is unavailable when that is the reason for failing.
func runModelProbe(m *agentSessionManager, spec *chatAgent) (catalog agentwire.Catalog, unavailable string, err error) {
	binPath, ok := m.resolveAgentBinary(spec.id)
	if !ok {
		return catalog, "cliMissing", errors.New("agent CLI not installed")
	}
	probe := spec.probe()
	env := chatChildShellEnv(loginShellEnv.get())
	for k, v := range probe.Env {
		env[k] = v
	}
	ctx, cancel := context.WithTimeout(context.Background(), modelProbeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, binPath, probe.Args...)
	// As a chat's provider starts: without the host's own credentials.
	childEnv, envToDelete := BuildChildProcessEnv(ChildEnvParams{
		UserDataRoot: m.server.root, LauncherPath: m.server.cliLauncher, RuntimeID: m.server.id,
		StructuredSession: true, ExtraEnv: env,
	})
	cmd.Env = buildMergedExecEnv(childEnv, envToDelete)
	if home, hErr := os.UserHomeDir(); hErr == nil {
		// Not a workspace: a listing must not pick up one project's settings.
		cmd.Dir = home
	}
	cmd.Stdin = strings.NewReader(probe.Stdin)
	cmd.WaitDelay = time.Second
	orcad.HideConsoleWindow(cmd)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout := &probeOutput{parse: spec.parseModels, done: cancel}
	if spec.probeAnswersInline {
		// A server that answers on stdout and then waits for more input is
		// done once its answer parses.
		cmd.Stdout = stdout
	} else {
		cmd.Stdout = &stdout.buf
	}
	runErr := cmd.Run()
	if stdout.parsed {
		return stdout.catalog, "", nil
	}
	catalog, err = spec.parseModels(stdout.buf.Bytes())
	if err == nil && len(catalog.Models) > 0 {
		return catalog, "", nil
	}
	if err == nil {
		err = errors.Join(errors.New("the CLI listed no models"), runErr)
	}
	said := strings.ToLower(err.Error() + "\n" + stderr.String())
	for _, sign := range []string{"sign in", "signed in", "logged in", "log in", "login", "unauthorized", "no api key", "authenticat"} {
		if strings.Contains(said, sign) {
			return catalog, "notSignedIn", err
		}
	}
	return catalog, "", err
}

// probeOutput collects a probe's stdout and stops the probe once the
// models parse out of it.
type probeOutput struct {
	buf     bytes.Buffer
	parse   func([]byte) (agentwire.Catalog, error)
	done    context.CancelFunc
	parsed  bool
	catalog agentwire.Catalog
}

func (p *probeOutput) Write(b []byte) (int, error) {
	p.buf.Write(b)
	if !p.parsed && bytes.HasSuffix(b, []byte{'\n'}) {
		if catalog, err := p.parse(p.buf.Bytes()); err == nil && len(catalog.Models) > 0 {
			p.parsed, p.catalog = true, catalog
			p.done()
		}
	}
	return len(b), nil
}

func catalogChoicesWire(choices []agentwire.Choice) []map[string]string {
	out := make([]map[string]string, 0, len(choices))
	for _, choice := range choices {
		out = append(out, map[string]string{"value": choice.ID, "label": firstNonempty(choice.Label, choice.ID)})
	}
	return out
}

// catalogModelsWire answers Orca AgentSessionModelOption rows. Every row
// carries `efforts`: paired clients spread it without checking.
func catalogModelsWire(spec *chatAgent, catalog agentwire.Catalog) []map[string]any {
	out := make([]map[string]any, 0, len(catalog.Models))
	for _, model := range catalog.Models {
		row := map[string]any{
			"id":        model.ID,
			"label":     firstNonempty(model.Label, model.ID),
			"isDefault": model.Default,
			"efforts":   catalogChoicesWire(model.Efforts),
		}
		if model.Description != "" {
			row["description"] = model.Description
		}
		if model.DefaultEffort != "" {
			row["defaultEffort"] = model.DefaultEffort
		}
		if spec.fast {
			row["supportsFastMode"] = model.Fast
		}
		out = append(out, row)
	}
	return out
}

// modelCatalogResult answers `agentSession.modelCatalog`.
func (m *agentSessionManager) modelCatalogResult(spec *chatAgent, wait, relist bool) map[string]any {
	answer := m.catalogs.read(m, spec, wait, relist)
	out := map[string]any{
		"origin":          answer.origin,
		"models":          catalogModelsWire(spec, answer.catalog),
		"fetchedAt":       answer.fetchedAt,
		"fastModeSupport": map[string]any{"supported": spec.fast},
	}
	if answer.listing {
		out["listingInProgress"] = true
	}
	if answer.unavailable != "" {
		out["unavailable"] = map[string]any{"reason": answer.unavailable}
	}
	return out
}

// sessionOptionsResult answers `agentSession.options`: the chat's models,
// its picks, and what its live conversation reports is in force.
func (m *agentSessionManager) sessionOptionsResult(sessionID string) (map[string]any, *orcarpc.RPCError) {
	m.mu.Lock()
	rec := m.sessions[sessionID]
	if rec == nil {
		m.mu.Unlock()
		return nil, rpcError("not_found", "Session not found")
	}
	agent := rec.Agent
	picks := make(map[string]string, len(rec.Options))
	for k, v := range rec.Options {
		picks[k] = v
	}
	var live *agentwire.Catalog
	if rec.Catalog != nil {
		cp := *rec.Catalog
		live = &cp
	}
	staged := stagedTargetWire(rec)
	m.mu.Unlock()

	spec := chatAgentFor(agent)
	if spec == nil {
		return map[string]any{"agent": agent, "models": []any{}, "modelsKnown": false, "current": picks}, nil
	}
	catalog := m.catalogs.read(m, spec, false, false).catalog
	current := map[string]any{}
	if staged != nil {
		current["stagedTarget"] = staged
	}
	if live != nil && len(live.Models) > 0 {
		catalog = withCatalogDefaults(catalog, *live)
		if live.Model != "" {
			current["reportedModel"] = live.Model
		}
		if live.Effort != "" {
			current["reportedEffort"] = live.Effort
		}
	}
	if v := picks["model"]; v != "" {
		current["model"] = v
	}
	if v := picks["effort"]; v != "" {
		current["effort"] = v
	}
	if v := picks["fastMode"]; v != "" {
		current["fastMode"] = v == "true"
	}
	if v := string(chatPermission(picks["permissionMode"])); v != "" {
		current["permissionMode"] = v
	}
	permissions := make([]string, 0, len(spec.permissions))
	for _, p := range spec.permissions {
		permissions = append(permissions, string(p))
	}
	return map[string]any{
		"agent":           agent,
		"models":          catalogModelsWire(spec, catalog),
		"current":         current,
		"fastModeSupport": map[string]any{"supported": spec.fast},
		"permissionModes": permissions,
		"steering":        "queue",
		"acceptsImages":   true,
	}, nil
}
