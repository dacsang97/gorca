package orcadserver

// `agentSession.subscribe` as Orca's TS clients (1s-cli, Orca Mobile) read it: a snapshot, then
// batches of whole journal rows under a rising cursor, resets, and an end only when the stream
// closes (src/shared/agent-session/agent-session-wire.ts). GOrca's own UI reads an older dialect
// (item, delta, end per turn) and asks for it with legacyFramesCapability; every other subscriber
// gets the TS contract.
//
// The producers keep emitting the legacy events through broadcastSessionEvent. That one choke
// point also advances the journal: it stamps the rows an event changed with a fresh write
// sequence (so a reconnecting client can resume from a cursor), then sends each subscriber the
// frames of its dialect, in order, under one lock per session.

import (
	"context"
	"encoding/json"
	"hash/fnv"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

const (
	// legacyFramesCapability is sent by GOrca's own UI client: it reads item/delta/end frames.
	legacyFramesCapability = orcarpc.LegacyAgentSessionFramesCapability
	// turnItemClientCapability: the client reads `turn` rows; others get none, as in Orca.
	turnItemClientCapability = "agent-session.turn-item.v1"
	// A reply growing in the stream: how many unfinished replies one stream holds a text base for
	// (MAX_REPLY_APPEND_BASES in agent-session-text-append.ts).
	wireMaxReplyAppendBases = 8
)

// ---------- journal rows ----------

func turnRowID(turnID string) string { return "turn:" + turnID }

func journalWireTurnScope(it *agentRenderItem) map[string]any {
	if it.TurnID == "" {
		return map[string]any{"kind": "thread"}
	}
	return map[string]any{"kind": "turn", "turnItemId": turnRowID(it.TurnID)}
}

// journalReplyEndedAt is when a reply stopped growing: the end of its turn, once the turn has a
// receipt and the row is no longer streaming. 0 while it may still grow.
func journalReplyEndedAt(rec *persistedAgentSession, it *agentRenderItem) int64 {
	if it.Streaming || it.TurnID == "" {
		return 0
	}
	return rec.TurnReceipts[it.TurnID].FinishedAt
}

// journalWireRevision is the row's revision on the wire. A prompt keeps its own revision (answers
// name it); any other row's revision rises with each write of it, so a client that keeps the
// highest revision takes every streamed change.
func journalWireRevision(it *agentRenderItem) int {
	if it.Kind == "approval" || it.Kind == "question" || it.Seq <= 0 {
		return it.Revision
	}
	return it.Seq
}

func positionOfItemLocked(rec *persistedAgentSession, id string) int {
	for i := len(rec.Items) - 1; i >= 0; i-- {
		if rec.Items[i] != nil && rec.Items[i].ID == id {
			return i
		}
	}
	return -1
}

// ---------- turns ----------

type wireTurn struct {
	id        string
	first     int // position of the turn's first row
	userID    string
	state     string // running | completed
	outcome   string
	startedAt int64
	endedAt   int64
}

// wireTurnLocked reads one turn off the session: where it starts, which row opened it and how it
// ended. A turn with no receipt that is not the one running is a settled turn from before turns
// were recorded: completed, with no verdict (never success).
func wireTurnLocked(rec *persistedAgentSession, turnID string, now int64) (wireTurn, bool) {
	t := wireTurn{id: turnID, first: -1}
	for i := len(rec.Items) - 1; i >= 0; i-- {
		it := rec.Items[i]
		if it == nil {
			continue
		}
		if it.TurnID == turnID {
			t.first = i
			if it.Kind == "user" {
				t.userID = it.ID
			}
		} else if t.first >= 0 && it.TurnID != "" {
			break
		}
	}
	if t.first < 0 {
		return t, false
	}
	if receipt, ok := rec.TurnReceipts[turnID]; ok {
		t.state, t.endedAt = "completed", receipt.FinishedAt
		switch receipt.Status {
		case "completed":
			t.outcome = "success"
		case "failed":
			t.outcome = "failure"
		case "cancelled":
			t.outcome = "cancellation"
		}
	} else if turnID == rec.ActiveTurnID && rec.AwaitingTurnEnd {
		t.state = "running"
	} else {
		t.state = "completed"
	}
	if now > 0 && t.state == "running" && rec.TurnStarts[turnID] == 0 {
		if rec.TurnStarts == nil {
			rec.TurnStarts = map[string]int64{}
		}
		rec.TurnStarts[turnID] = now
	}
	t.startedAt = rec.TurnStarts[turnID]
	return t, true
}

func (t wireTurn) lifecycle() map[string]any {
	body := map[string]any{"turnId": t.id, "state": t.state}
	if t.outcome != "" {
		body["outcome"] = t.outcome
	}
	if t.userID != "" {
		body["userItemId"] = t.userID
	}
	if t.startedAt > 0 {
		body["startedAt"] = t.startedAt
	}
	if t.endedAt > 0 {
		body["completedAt"] = t.endedAt
	}
	return body
}

func wireTurnSig(t wireTurn) string {
	raw, _ := json.Marshal(t.lifecycle())
	return string(raw)
}

// wireRowHash identifies what a row says on the wire (its body, not its revision).
func wireRowHash(rec *persistedAgentSession, it *agentRenderItem) uint64 {
	body := journalWireBody(rec, it)
	// resolvedAt is read off the session's last update, so it moves with writes that are not this row's.
	if res, ok := body["resolution"].(map[string]any); ok {
		cp := make(map[string]any, len(res))
		for k, v := range res {
			cp[k] = v
		}
		delete(cp, "resolvedAt")
		body["resolution"] = cp
	}
	raw, _ := json.Marshal(body)
	h := fnv.New64a()
	_, _ = h.Write(raw)
	return h.Sum64() | 1 // never 0, which marks a row with unsent changes
}

func (t wireTurn) observedAt(rec *persistedAgentSession) int64 {
	if t.startedAt > 0 {
		return t.startedAt
	}
	return rec.UpdatedAt
}

// wireTurnRowLocked is the turn's own journal row. It sits at the position of the turn's first
// row, after it (sequenceIndex 1), and belongs to no turn.
func wireTurnRowLocked(rec *persistedAgentSession, t wireTurn) map[string]any {
	body := t.lifecycle()
	body["kind"] = "turn"
	revision := 1
	if t.state != "running" {
		revision = 2
	}
	return map[string]any{
		"itemId": turnRowID(t.id), "revision": revision, "observedAt": t.observedAt(rec),
		"sequence": t.first + 1, "sequenceIndex": 1, "body": body, "turnScope": map[string]any{"kind": "thread"},
	}
}

// wireLatestTurnLocked is the newest turn across the whole journal, or nil when no turn ran.
func wireLatestTurnLocked(rec *persistedAgentSession) map[string]any {
	for i := len(rec.Items) - 1; i >= 0; i-- {
		if it := rec.Items[i]; it != nil && it.TurnID != "" {
			t, ok := wireTurnLocked(rec, it.TurnID, 0)
			if !ok {
				return nil
			}
			return map[string]any{"itemId": turnRowID(t.id), "observedAt": t.observedAt(rec), "turn": t.lifecycle()}
		}
	}
	return nil
}

// wireActionablePromptIDsLocked: the approvals and questions the live agent can still be answered
// on. An ended agent cannot receive an answer.
func wireActionablePromptIDsLocked(rec *persistedAgentSession) []string {
	ids := []string{}
	if !rec.AwaitingTurnEnd {
		return ids
	}
	for id, p := range rec.PendingPrompts {
		if p != nil && !p.Resolved {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids
}

func wireWorkingLocked(rec *persistedAgentSession) bool {
	return rec.AwaitingTurnEnd || rec.Status == "running"
}

// ---------- frames ----------

// wireSnapshotLocked is the TS snapshot: the tail page, whole.
func (m *agentSessionManager) wireSnapshotLocked(rec *persistedAgentSession) map[string]any {
	return map[string]any{
		"type": "snapshot", "sessionId": rec.SessionID, "fence": rec.Fence,
		"page": agentSessionHistoryPageLocked(rec, "tail", nil, journalHistoryInitialLimit),
	}
}

func (m *agentSessionManager) wireResetLocked(rec *persistedAgentSession, reason string) map[string]any {
	switch reason {
	case "epoch_changed", "cursor_ahead", "cursor_compacted", "journal_gap", "schema_unreadable":
	default:
		// A rewind (or any other cause of a new journal) starts a new epoch.
		reason = "epoch_changed"
	}
	return map[string]any{
		"type": "reset", "sessionId": rec.SessionID, "reset": reason, "fence": rec.Fence,
		"page": agentSessionHistoryPageLocked(rec, "tail", nil, journalHistoryInitialLimit),
	}
}

// wireBatchLocked is one TS batch of the rows at positions, with the turn rows of turns (their
// current state) after them: Orca's own clients stop reading a batch at its first completed turn
// row, so what that turn finished must come first. With bump it also writes the rows: they take
// a new write sequence, which is the batch's cursor and the rows' revision.
func (m *agentSessionManager) wireBatchLocked(rec *persistedAgentSession, positions []int, turnIDs []string, bump, settle bool, now int64) map[string]any {
	sort.Ints(positions)
	var seq int
	if bump {
		rec.Sequence++
		seq = rec.Sequence
	}
	items := make([]any, 0, len(positions)+len(turnIDs))
	last := -1
	for _, p := range positions {
		if p == last || p < 0 || p >= len(rec.Items) {
			continue
		}
		last = p
		it := rec.Items[p]
		if bump {
			it.Seq = seq
			// A settled write is what a later turn end need not send again; a streamed delta is
			// not settled until the row's own write or the turn's end.
			if settle {
				it.wireHash = wireRowHash(rec, it)
			} else {
				it.wireHash = 0
			}
		}
		items = append(items, journalWireItem(rec, it, p+1))
	}
	for _, id := range turnIDs {
		if t, ok := wireTurnLocked(rec, id, now); ok {
			items = append(items, wireTurnRowLocked(rec, t))
			if bump {
				if m.wireTurnSent == nil {
					m.wireTurnSent = map[string]map[string]string{}
				}
				if m.wireTurnSent[rec.SessionID] == nil {
					m.wireTurnSent[rec.SessionID] = map[string]string{}
				}
				m.wireTurnSent[rec.SessionID][id] = wireTurnSig(t)
			}
		}
	}
	frame := map[string]any{
		"type": "batch", "sessionId": rec.SessionID, "fence": rec.Fence,
		"batch": map[string]any{
			"cursor":         journalCursor{Epoch: rec.Epoch, Sequence: rec.Sequence},
			"items":          items,
			"removedItemIds": []string{},
			"submissions":    []any{},
		},
		"actionablePromptIds": wireActionablePromptIDsLocked(rec),
		"working":             wireWorkingLocked(rec),
	}
	if lt := wireLatestTurnLocked(rec); lt != nil {
		frame["latestTurn"] = lt
	}
	return frame
}

// wireFramesForEventLocked advances the journal for one producer event and returns the TS frames
// it makes. It runs for every event, subscribers or not, so rows always carry the sequence of
// their latest write.
func (m *agentSessionManager) wireFramesForEventLocked(rec *persistedAgentSession, event map[string]any, now int64) []map[string]any {
	typ, _ := event["type"].(string)
	switch typ {
	case "reset":
		reason, _ := event["reset"].(string)
		delete(m.wireTurnSent, rec.SessionID)
		return []map[string]any{m.wireResetLocked(rec, reason)}
	case "item", "delta":
		id := ""
		if typ == "delta" {
			id, _ = event["itemId"].(string)
		} else {
			switch it := event["item"].(type) {
			case *agentRenderItem:
				if it != nil {
					id = it.ID
				}
			case agentRenderItem:
				id = it.ID
			}
		}
		p := positionOfItemLocked(rec, id)
		if p < 0 {
			return nil
		}
		var turns []string
		// A text delta changes no turn, so its batch carries no turn row.
		if typ == "item" && rec.Items[p].TurnID != "" {
			turns = []string{rec.Items[p].TurnID}
		}
		return []map[string]any{m.wireBatchLocked(rec, []int{p}, turns, true, typ == "item", now)}
	case "end":
		// A turn ended: the rows of the newest turn that changed since they were last sent (a
		// reply stops streaming, a prompt nobody answered is cancelled), then its turn row. The
		// provider's result and the relay's exit both report an end: the second restates nothing.
		latest := wireLatestTurnLocked(rec)
		if latest == nil {
			return nil
		}
		turnID := strings.TrimPrefix(latest["itemId"].(string), "turn:")
		var positions []int
		for i, it := range rec.Items {
			if it != nil && it.TurnID == turnID && it.wireHash != wireRowHash(rec, it) {
				positions = append(positions, i)
			}
		}
		var turns []string
		if t, ok := wireTurnLocked(rec, turnID, now); ok && m.wireTurnSent[rec.SessionID][turnID] != wireTurnSig(t) {
			turns = []string{turnID}
		}
		if len(positions) == 0 && len(turns) == 0 {
			return nil
		}
		return []map[string]any{m.wireBatchLocked(rec, positions, turns, true, true, now)}
	}
	return nil
}

// wireCatchUpLocked answers a subscribe that names a cursor: a batch of the rows written after it,
// an empty batch when it is the head, or a reset when this journal cannot continue it.
func (m *agentSessionManager) wireCatchUpLocked(rec *persistedAgentSession, cursor journalCursor) map[string]any {
	switch {
	case cursor.Epoch != rec.Epoch:
		return m.wireResetLocked(rec, "epoch_changed")
	case cursor.Sequence > rec.Sequence:
		return m.wireResetLocked(rec, "cursor_ahead")
	}
	var positions []int
	turns := map[string]bool{}
	var turnIDs []string
	for i, it := range rec.Items {
		if it != nil && it.Seq > cursor.Sequence {
			positions = append(positions, i)
			if it.TurnID != "" && !turns[it.TurnID] {
				turns[it.TurnID] = true
				turnIDs = append(turnIDs, it.TurnID)
			}
		}
	}
	// Too much to restate row by row: the page is the cheaper way back.
	if len(positions) > journalHistoryMaxLimit {
		return m.wireSnapshotLocked(rec)
	}
	return m.wireBatchLocked(rec, positions, turnIDs, false, false, 0)
}

// ---------- text appends ----------

type wireTextBase struct {
	text     string
	released bool
}

// wireTextBases is one stream's sender side of the textAppend rules in agent-session-text-append.ts.
// The reader runs the same rules over the same frames, so both hold the same base for each row
// and an append names only the text the reader already has.
type wireTextBases struct {
	order  []string
	bases  map[string]*wireTextBase
	turnOf map[string]string
	epoch  string
	set    bool
}

func newWireTextBases() *wireTextBases {
	return &wireTextBases{bases: map[string]*wireTextBase{}, turnOf: map[string]string{}}
}

func (b *wireTextBases) clear() {
	b.order, b.bases, b.turnOf = nil, map[string]*wireTextBase{}, map[string]string{}
}

func (b *wireTextBases) drop(id string) {
	if _, ok := b.bases[id]; !ok {
		return
	}
	delete(b.bases, id)
	delete(b.turnOf, id)
	for i, o := range b.order {
		if o == id {
			b.order = append(b.order[:i], b.order[i+1:]...)
			break
		}
	}
}

// wireGrowth reads a row of ours the way growingText/isFinished do: the one text block of a reply
// or reasoning message, and whether the row has ended.
func wireGrowth(item map[string]any) (text string, growing bool, finished bool) {
	body, _ := item["body"].(map[string]any)
	if body["kind"] != "message" || (body["role"] != "assistant" && body["role"] != "reasoning") {
		return "", false, false
	}
	blocks, _ := body["blocks"].([]any)
	if len(blocks) != 1 {
		return "", false, false
	}
	block, _ := blocks[0].(map[string]any)
	if block["type"] != "text" {
		return "", false, false
	}
	text, _ = block["text"].(string)
	return text, true, body["completedAt"] != nil
}

func (b *wireTextBases) note(item map[string]any) {
	id, _ := item["itemId"].(string)
	b.drop(id)
	text, growing, finished := wireGrowth(item)
	if !growing || finished {
		return
	}
	b.bases[id] = &wireTextBase{text: text}
	b.order = append(b.order, id)
	if scope, _ := item["turnScope"].(map[string]any); scope["kind"] == "turn" {
		b.turnOf[id], _ = scope["turnItemId"].(string)
	}
	if len(b.order) > wireMaxReplyAppendBases {
		b.drop(b.order[0])
	}
}

// release lets go of every base, or of those of rows the given turns own. A released base keeps
// its place so eviction matches the reader's.
func (b *wireTextBases) release(turns map[string]bool) {
	for _, id := range b.order {
		turn, owned := b.turnOf[id]
		if turns == nil || (owned && turns[turn]) {
			b.bases[id].released = true
			delete(b.turnOf, id)
		}
	}
}

func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		if r >= 0x10000 {
			n += 2
		} else {
			n++
		}
	}
	return n
}

// withText copies a message row with its one text block replaced.
func wireWithText(item map[string]any, text string) map[string]any {
	body, _ := item["body"].(map[string]any)
	cp := make(map[string]any, len(item))
	for k, v := range item {
		cp[k] = v
	}
	nb := make(map[string]any, len(body))
	for k, v := range body {
		nb[k] = v
	}
	nb["blocks"] = []any{map[string]any{"type": "text", "text": text}}
	cp["body"] = nb
	return cp
}

// project turns a frame into what this stream's reader takes: no turn rows for a client that does
// not read them, and with textAppend, a growing reply as only its new text.
func (sub *sessionStreamSub) project(frame map[string]any) map[string]any {
	typ, _ := frame["type"].(string)
	if typ == "batch" {
		batch, _ := frame["batch"].(map[string]any)
		items, _ := batch["items"].([]any)
		changed := false
		out := make([]any, 0, len(items))
		for _, v := range items {
			it, _ := v.(map[string]any)
			if body, _ := it["body"].(map[string]any); body["kind"] == "turn" && !sub.turnItems {
				changed = true
				continue
			}
			out = append(out, v)
		}
		if sub.bases != nil {
			cursor, _ := batch["cursor"].(journalCursor)
			if !sub.bases.set || sub.bases.epoch != cursor.Epoch {
				// A new journal epoch renumbers rows: nothing from the old one is a base.
				sub.bases.clear()
				sub.bases.epoch, sub.bases.set = cursor.Epoch, true
			}
			for _, id := range asStrings(batch["removedItemIds"]) {
				sub.bases.drop(id)
			}
			for i, v := range out {
				it, _ := v.(map[string]any)
				id, _ := it["itemId"].(string)
				text, growing, _ := wireGrowth(it)
				base, held := sub.bases.bases[id]
				if held && !base.released && growing && strings.HasPrefix(text, base.text) {
					appended := wireWithText(it, "")
					appended["textAppend"] = map[string]any{"from": utf16Len(base.text), "text": text[len(base.text):]}
					out[i] = appended
					changed = true
				}
				sub.bases.note(it)
			}
			// A finished turn's replies no longer grow: the sender lets go of that turn's bases.
			ended := map[string]bool{}
			for _, v := range out {
				if it, _ := v.(map[string]any); it != nil {
					if body, _ := it["body"].(map[string]any); body["kind"] == "turn" && body["state"] != "running" {
						ended[asString(it["itemId"])] = true
					}
				}
			}
			if len(ended) > 0 {
				sub.bases.release(ended)
			}
		}
		if !changed {
			return frame
		}
		nf := make(map[string]any, len(frame))
		for k, v := range frame {
			nf[k] = v
		}
		nb := make(map[string]any, len(batch))
		for k, v := range batch {
			nb[k] = v
		}
		nb["items"] = out
		nf["batch"] = nb
		return nf
	}
	if sub.bases != nil && (typ == "snapshot" || typ == "reset") {
		sub.bases.clear()
		page, _ := frame["page"].(map[string]any)
		sub.bases.epoch, sub.bases.set = asString(page["epoch"]), true
		for _, v := range asAnyList(page["items"]) {
			it, _ := v.(map[string]any)
			sub.bases.note(it)
		}
		// A replacement page with no turn running holds only finished replies.
		lt, _ := page["latestTurn"].(map[string]any)
		if turn, _ := lt["turn"].(map[string]any); turn["state"] != "running" {
			sub.bases.release(nil)
		}
	}
	return frame
}

func asAnyList(v any) []any { l, _ := v.([]any); return l }

func asStrings(v any) []string { l, _ := v.([]string); return l }

func asString(v any) string { s, _ := v.(string); return s }

// ---------- sending ----------

func (m *agentSessionManager) sessionSendLock(sessionID string) *sync.Mutex {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sendLocks == nil {
		m.sendLocks = map[string]*sync.Mutex{}
	}
	l := m.sendLocks[sessionID]
	if l == nil {
		l = &sync.Mutex{}
		m.sendLocks[sessionID] = l
	}
	return l
}

func (m *agentSessionManager) sendStreamFrame(sub *sessionStreamSub, raw []byte) {
	env, _ := json.Marshal(orcarpc.Response{
		ID: sub.reqID, OK: true, Streaming: true, Result: raw,
		Meta: &orcarpc.EnvelopeMeta{RuntimeID: m.server.id},
	})
	_ = sub.conn.SendText(sub.conn.Context(), env)
}

func (m *agentSessionManager) sendProjected(sub *sessionStreamSub, frame map[string]any) {
	raw, err := json.Marshal(sub.project(frame))
	if err != nil {
		return
	}
	m.sendStreamFrame(sub, raw)
}

// subscribeSession opens one `agentSession.subscribe` stream: registers it and sends its first
// frame (the legacy snapshot, the TS snapshot, a catch-up batch or a reset) before any live frame
// can, because the session's send lock is held across both.
func (m *agentSessionManager) subscribeSession(c *paired.Connection, req localrpc.Request, sessionID string) error {
	var p struct {
		Cursor       *journalCursor `json:"cursor"`
		Capabilities struct {
			TextAppend int `json:"textAppend"`
		} `json:"capabilities"`
	}
	_ = json.Unmarshal(req.Params, &p)
	caps := c.Principal().ClientCapabilities
	sub := &sessionStreamSub{conn: c, reqID: req.ID, sessionID: sessionID}
	for _, cap := range caps {
		switch cap {
		case legacyFramesCapability:
			sub.legacy = true
		case turnItemClientCapability:
			sub.turnItems = true
		}
	}
	if !sub.legacy && p.Capabilities.TextAppend == 1 {
		sub.bases = newWireTextBases()
	}
	lock := m.sessionSendLock(sessionID)
	lock.Lock()
	defer lock.Unlock()
	m.mu.Lock()
	rec := m.sessions[sessionID]
	if rec == nil {
		m.mu.Unlock()
		b, _ := json.Marshal(orcarpc.Response{ID: req.ID, OK: false, Error: rpcError("not_found", "Agent session not found"), Meta: &orcarpc.EnvelopeMeta{RuntimeID: m.server.id}})
		return c.SendText(c.Context(), b)
	}
	first := m.sessionSubs[c] == nil
	m.sessionSubs[c] = append(m.sessionSubs[c], sub)
	var open any
	switch {
	case sub.legacy:
		open = m.snapshotEventLocked(rec)
	case p.Cursor != nil:
		open = m.wireCatchUpLocked(rec, *p.Cursor)
	default:
		open = m.wireSnapshotLocked(rec)
	}
	m.mu.Unlock()
	if first {
		context.AfterFunc(c.Context(), func() {
			m.mu.Lock()
			delete(m.sessionSubs, c)
			m.mu.Unlock()
		})
	}
	if frame, ok := open.(map[string]any); ok && !sub.legacy {
		m.sendProjected(sub, frame)
		return nil
	}
	raw, _ := json.Marshal(open)
	m.sendStreamFrame(sub, raw)
	return nil
}

// unsubscribeSession closes this connection's streams of a session (or just one, by its request
// id) and tells each reader its stream ended.
func (m *agentSessionManager) unsubscribeSession(c *paired.Connection, sessionID, subscriptionID string) {
	lock := m.sessionSendLock(sessionID)
	lock.Lock()
	defer lock.Unlock()
	var closed []*sessionStreamSub
	m.mu.Lock()
	keep := m.sessionSubs[c][:0:0]
	for _, sub := range m.sessionSubs[c] {
		if sub.sessionID == sessionID && (subscriptionID == "" || sub.reqID == subscriptionID) {
			closed = append(closed, sub)
		} else {
			keep = append(keep, sub)
		}
	}
	if len(keep) == 0 {
		delete(m.sessionSubs, c)
	} else {
		m.sessionSubs[c] = keep
	}
	m.mu.Unlock()
	for _, sub := range closed {
		if !sub.legacy {
			m.sendStreamFrame(sub, []byte(`{"type":"end"}`))
		}
	}
}

// endSessionStreams ends every stream of a session that is going away.
func (m *agentSessionManager) endSessionStreams(sessionID string) {
	lock := m.sessionSendLock(sessionID)
	lock.Lock()
	defer lock.Unlock()
	var closed []*sessionStreamSub
	m.mu.Lock()
	for c, subs := range m.sessionSubs {
		keep := subs[:0:0]
		for _, sub := range subs {
			if sub.sessionID == sessionID {
				closed = append(closed, sub)
			} else {
				keep = append(keep, sub)
			}
		}
		if len(keep) == 0 {
			delete(m.sessionSubs, c)
		} else {
			m.sessionSubs[c] = keep
		}
	}
	delete(m.sendLocks, sessionID)
	m.mu.Unlock()
	for _, sub := range closed {
		if !sub.legacy {
			m.sendStreamFrame(sub, []byte(`{"type":"end"}`))
		}
	}
}

// broadcastSessionEvent is where every producer's event reaches the session's subscribers.
func (m *agentSessionManager) broadcastSessionEvent(sessionID string, event map[string]any) {
	lock := m.sessionSendLock(sessionID)
	lock.Lock()
	defer lock.Unlock()
	now := time.Now().UnixMilli()
	var frames []map[string]any
	var targets []*sessionStreamSub
	m.mu.Lock()
	if rec := m.sessions[sessionID]; rec != nil {
		frames = m.wireFramesForEventLocked(rec, event, now)
	}
	var legacy []byte
	for _, subs := range m.sessionSubs {
		for _, sub := range subs {
			if sub.sessionID == sessionID {
				targets = append(targets, sub)
				if sub.legacy && legacy == nil {
					// Events carry live rows: they are read while no producer is writing them.
					legacy, _ = json.Marshal(event)
				}
			}
		}
	}
	m.mu.Unlock()
	for _, sub := range targets {
		if sub.legacy {
			m.sendStreamFrame(sub, legacy)
			continue
		}
		for _, frame := range frames {
			m.sendProjected(sub, frame)
		}
	}
}
