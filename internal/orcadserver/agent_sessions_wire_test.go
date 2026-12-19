package orcadserver

// `agentSession.subscribe` live streaming, driven end to end: a real E2EE v2 websocket (the same
// orcarpc client 1s-cli vendors) against the stream handler, with a fake agent playing a turn
// (user message, streaming text, a tool call, an approval, completion). The frames are checked
// against what Orca's TS wire types allow (src/shared/agent-session/agent-session-wire.ts).

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/orcadserver/localrpc"
	"github.com/dacsang97/gorca/internal/orcadserver/paired"
	"github.com/dacsang97/gorca/internal/orcarpc"
)

// tsClientCaps is what 1s-cli and Orca Mobile send: the turn item, never the legacy-frames cap.
var tsClientCaps = []string{"agent-session.structured.v1", "agent-session.structured.claude.v1", "agent-session.turn-item.v1"}

type wireStream struct {
	t      *testing.T
	ctx    context.Context
	client *orcarpc.WSClient
	events <-chan json.RawMessage
	pend   []map[string]any
}

// serveWire serves e.m's streaming handler over a loopback E2EE websocket and returns a client
// that connected with caps.
func (e *botChatEnv) serveWire(t *testing.T, caps []string) (*orcarpc.WSClient, context.Context) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	t.Cleanup(cancel)
	key, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	token := rand.Text()
	srv := httptest.NewServer(paired.NewStreaming(key, func(candidate string) bool { return candidate == token }, func(ctx context.Context, c *paired.Connection, msg paired.Message) error {
		var req localrpc.Request
		if json.Unmarshal(msg.Payload, &req) != nil || req.ID == "" {
			return nil
		}
		if handled, err := e.m.handleStreamingRPC(ctx, c, req); handled || err != nil {
			return err
		}
		out, rpcErr, handled := e.m.dispatch(ctx, nil, req)
		resp := orcarpc.Response{ID: req.ID, OK: true}
		switch {
		case !handled:
			resp = orcarpc.Response{ID: req.ID, Error: rpcError("method_not_found", req.Method)}
		case rpcErr != nil:
			resp = orcarpc.Response{ID: req.ID, Error: rpcErr}
		default:
			resp.Result, _ = json.Marshal(out)
		}
		b, _ := json.Marshal(resp)
		return c.SendText(ctx, b)
	}))
	t.Cleanup(srv.Close)
	client := orcarpc.NewWSClient(orcarpc.WSClientConfig{
		Endpoint: "ws" + strings.TrimPrefix(srv.URL, "http"), DeviceToken: token, PinnedDesktopPub: key.PublicKey().Bytes(),
		ClientCapabilities: caps, DisableReconnect: true,
	})
	t.Cleanup(func() { _ = client.Close() })
	if err := client.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	return client, ctx
}

func (e *botChatEnv) subscribeWire(t *testing.T, caps []string, params map[string]any) *wireStream {
	t.Helper()
	client, ctx := e.serveWire(t, caps)
	events, err := client.Subscribe(ctx, "agentSession.subscribe", params)
	if err != nil {
		t.Fatal(err)
	}
	return &wireStream{t: t, ctx: ctx, client: client, events: events}
}

// next is the stream's next frame, decoded.
func (w *wireStream) next() map[string]any {
	w.t.Helper()
	select {
	case raw, ok := <-w.events:
		if !ok {
			w.t.Fatal("the stream closed")
		}
		var f map[string]any
		if err := json.Unmarshal(raw, &f); err != nil {
			w.t.Fatalf("frame: %v: %s", err, raw)
		}
		return f
	case <-time.After(5 * time.Second):
		w.t.Fatal("no frame within 5s")
	}
	return nil
}

// until reads frames up to and including the first one want accepts.
func (w *wireStream) until(want func(map[string]any) bool) []map[string]any {
	w.t.Helper()
	var got []map[string]any
	for {
		f := w.next()
		got = append(got, f)
		if want(f) {
			return got
		}
	}
}

func (w *wireStream) quiet() {
	w.t.Helper()
	select {
	case raw := <-w.events:
		w.t.Fatalf("unexpected frame: %s", raw)
	case <-time.After(300 * time.Millisecond):
	}
}

func wmap(v any) map[string]any { m, _ := v.(map[string]any); return m }
func asList(v any) []any        { l, _ := v.([]any); return l }
func num(v any) int             { f, _ := v.(float64); return int(f) }

func batchItems(f map[string]any) []map[string]any {
	var out []map[string]any
	for _, v := range asList(wmap(f["batch"])["items"]) {
		out = append(out, wmap(v))
	}
	return out
}

func itemByID(items []map[string]any, id string) map[string]any {
	for _, it := range items {
		if it["itemId"] == id {
			return it
		}
	}
	return nil
}

func bodyOf(it map[string]any) map[string]any { return wmap(it["body"]) }

func firstText(it map[string]any) string {
	blocks := asList(bodyOf(it)["blocks"])
	if len(blocks) == 0 {
		return ""
	}
	t, _ := wmap(blocks[0])["text"].(string)
	return t
}

func turnRows(f map[string]any) []map[string]any {
	var rows []map[string]any
	for _, it := range batchItems(f) {
		if bodyOf(it)["kind"] == "turn" {
			rows = append(rows, it)
		}
	}
	return rows
}

// assertTSFrame checks one frame against agent-session-wire.ts: the type is one of the four, a
// batch names a cursor, items and the two arrays, every row names its id, revision, sequence and
// body kind, and nothing of the legacy item/delta dialect is left on it.
func assertTSFrame(t *testing.T, f map[string]any) {
	t.Helper()
	typ, _ := f["type"].(string)
	for _, legacy := range []string{"item", "delta", "itemId", "status"} {
		if _, has := f[legacy]; has {
			t.Fatalf("a %s frame carries the legacy %q key: %v", typ, legacy, f)
		}
	}
	switch typ {
	case "snapshot", "reset":
		if f["sessionId"] == "" || num(f["fence"]) < 1 {
			t.Fatalf("%s needs sessionId and a fence: %v", typ, f)
		}
		if _, has := f["items"]; has {
			t.Fatalf("a %s frame must not carry the legacy items list: %v", typ, f)
		}
		page := wmap(f["page"])
		if page == nil || page["epoch"] == "" || wmap(page["window"]) == nil || wmap(page["liveCursor"]) == nil {
			t.Fatalf("%s page is not an AgentSessionHistoryPage: %v", typ, f["page"])
		}
		if typ == "reset" && f["reset"] == "" {
			t.Fatalf("a reset names its reason: %v", f)
		}
		for _, it := range asList(page["items"]) {
			assertTSRow(t, wmap(it))
		}
	case "batch":
		b := wmap(f["batch"])
		cur := wmap(b["cursor"])
		if f["sessionId"] == "" || cur == nil || cur["epoch"] == "" || cur["sequence"] == nil {
			t.Fatalf("batch needs a sessionId and cursor: %v", f)
		}
		for _, k := range []string{"items", "removedItemIds", "submissions"} {
			if _, ok := b[k].([]any); !ok {
				t.Fatalf("batch.%s must be an array, got %T: %v", k, b[k], f)
			}
		}
		for _, it := range batchItems(f) {
			assertTSRow(t, it)
		}
	case "end":
		if len(f) > 3 {
			t.Fatalf("end carries nothing but its type (sessionId/fence at most): %v", f)
		}
	default:
		t.Fatalf("frame type %q is not snapshot, batch, reset or end: %v", typ, f)
	}
}

func assertTSRow(t *testing.T, it map[string]any) {
	t.Helper()
	body := bodyOf(it)
	kind, _ := body["kind"].(string)
	switch kind {
	case "message", "tool-call", "diff", "approval", "question", "status", "turn":
	default:
		t.Fatalf("row body kind %q: %v", kind, it)
	}
	if it["itemId"] == "" || it["revision"] == nil || it["sequence"] == nil || it["observedAt"] == nil {
		t.Fatalf("row needs itemId, revision, sequence and observedAt: %v", it)
	}
	scope := wmap(it["turnScope"])
	if scope == nil {
		t.Fatalf("row carries no turnScope: %v", it)
	}
	switch scope["kind"] {
	case "thread":
	case "turn":
		if scope["turnItemId"] == "" {
			t.Fatalf("a turn scope names its turn: %v", it)
		}
	default:
		t.Fatalf("turnScope kind: %v", scope)
	}
	if kind == "turn" {
		if scope["kind"] != "thread" {
			t.Fatalf("a turn record has no owning turn: %v", it)
		}
		switch body["state"] {
		case "running", "completed", "interrupted", "unverifiable":
		default:
			t.Fatalf("turn state: %v", body)
		}
	}
}

// cursorWatch checks every batch cursor of a stream is in one epoch and strictly rising.
type cursorWatch struct {
	t     *testing.T
	epoch string
	last  int
}

func (c *cursorWatch) see(f map[string]any) {
	c.t.Helper()
	if f["type"] != "batch" {
		return
	}
	cur := wmap(wmap(f["batch"])["cursor"])
	epoch, _ := cur["epoch"].(string)
	seq := num(cur["sequence"])
	if c.epoch == "" {
		c.epoch = epoch
	}
	if epoch != c.epoch || seq <= c.last {
		c.t.Fatalf("cursor went %s/%d -> %s/%d", c.epoch, c.last, epoch, seq)
	}
	c.last = seq
}

func claudeLine(v map[string]any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func claudeDelta(text string) string {
	return claudeLine(map[string]any{"type": "stream_event", "event": map[string]any{"type": "content_block_delta", "delta": map[string]any{"type": "text_delta", "text": text}}})
}

func newWireSession(t *testing.T) (*botChatEnv, string) {
	t.Helper()
	e := newBotChatEnv(t)
	bot := e.mustCall(t, "bots.create", map[string]any{"name": "Streamer"})["bot"].(map[string]any)
	sid := e.mustCall(t, "bots.chat.open", map[string]any{"botId": bot["id"]})["sessionId"].(string)
	return e, sid
}

// playTurn runs one turn through the real relay-line parser: user message, streaming text, a tool
// call and its result, an approval the caller resolves, the final answer, completion.
func (e *botChatEnv) approvalLine(id string) string {
	return fmt.Sprintf(`{"type":"control_request","request_id":%q,"session_id":"prov-1","request":{"subtype":"can_use_tool","tool_name":"Bash","tool_use_id":"tu-%s","input":{"command":"ls"}}}`, id, id)
}

func (e *botChatEnv) respondApproval(t *testing.T, sid, itemID string, rev int, op string) {
	t.Helper()
	params, _ := json.Marshal(map[string]any{
		"envelope": map[string]any{"sessionId": sid, "clientOperationId": op, "payloadFingerprint": "fp-" + op},
		"itemId":   itemID, "expectedRevision": rev, "optionId": "allow",
	})
	out, rpcErr, handled := e.m.dispatch(context.Background(), nil, localrpc.Request{ID: op, Method: "agentSession.respondToApproval", Params: params})
	if !handled || rpcErr != nil {
		t.Fatalf("respondToApproval: handled=%v err=%+v", handled, rpcErr)
	}
	if m, _ := out.(map[string]any); m["ok"] != true {
		t.Fatalf("respondToApproval refused: %v", out)
	}
}

func TestAgentSessionSubscribeStreamsTSBatchesThroughATurn(t *testing.T) {
	e, sid := newWireSession(t)
	w := e.subscribeWire(t, tsClientCaps, map[string]any{"sessionId": sid})
	watch := &cursorWatch{t: t}

	snap := w.next()
	assertTSFrame(t, snap)
	if snap["type"] != "snapshot" || snap["sessionId"] != sid || num(snap["fence"]) < 1 {
		t.Fatalf("the first frame is the snapshot: %v", snap)
	}
	page := wmap(snap["page"])
	if len(asList(page["items"])) != 0 || page["latestTurn"] != nil {
		t.Fatalf("a chat with no turn has no rows and no latestTurn: %v", page)
	}

	// The person asks.
	turn := e.send(t, context.Background(), sid, "hello there")
	var frames []map[string]any
	frames = append(frames, w.until(func(f map[string]any) bool {
		return len(batchItems(f)) > 0 && itemByID(batchItems(f), "asst_"+strings.TrimPrefix(turn, "turn_")) != nil
	})...)
	for _, f := range frames {
		assertTSFrame(t, f)
		watch.see(f)
	}
	var user, row map[string]any
	for _, f := range frames {
		for _, it := range batchItems(f) {
			switch {
			case bodyOf(it)["role"] == "user":
				user = it
			case bodyOf(it)["kind"] == "turn":
				row = it
			}
		}
	}
	if user == nil || firstText(user) != "hello there" || bodyOf(user)["kind"] != "message" {
		t.Fatalf("the user message row: %v", user)
	}
	if row == nil || bodyOf(row)["state"] != "running" || bodyOf(row)["turnId"] != turn || bodyOf(row)["userItemId"] != user["itemId"] {
		t.Fatalf("the turn opens running on the user message: %v (user %v)", row, user)
	}
	scope := wmap(user["turnScope"])
	if scope["kind"] != "turn" || scope["turnItemId"] != row["itemId"] {
		t.Fatalf("the user row belongs to its turn: %v / %v", scope, row["itemId"])
	}
	last := frames[len(frames)-1]
	lt := wmap(last["latestTurn"])
	if lt == nil || lt["itemId"] != row["itemId"] || wmap(lt["turn"])["state"] != "running" {
		t.Fatalf("latestTurn rides the batch and names the running turn: %v", last)
	}

	// The agent streams text: each batch holds the whole row, revision rising.
	e.claude(sid, claudeInit, claudeDelta("Hel"), claudeDelta("lo!"))
	asst := "asst_" + strings.TrimPrefix(turn, "turn_")
	var texts []string
	var revs []int
	for len(texts) < 2 {
		f := w.next()
		assertTSFrame(t, f)
		watch.see(f)
		if it := itemByID(batchItems(f), asst); it != nil && firstText(it) != "" {
			texts = append(texts, firstText(it))
			revs = append(revs, num(it["revision"]))
			if len(turnRows(f)) != 0 {
				t.Fatalf("a text delta changes no turn, so it carries no turn row: %v", f)
			}
		}
	}
	if texts[0] != "Hel" || texts[1] != "Hello!" || revs[1] <= revs[0] {
		t.Fatalf("streamed rows: %v revisions %v", texts, revs)
	}

	// A tool call, its result, an approval, and its answer.
	e.claude(sid, claudeLine(map[string]any{"type": "assistant", "message": map[string]any{"content": []any{
		map[string]any{"type": "tool_use", "id": "toolu_1", "name": "Bash", "input": map[string]any{"command": "ls"}},
	}}}))
	f := w.until(func(f map[string]any) bool { return itemByID(batchItems(f), "toolu_1") != nil })
	tool := itemByID(batchItems(f[len(f)-1]), "toolu_1")
	assertTSFrame(t, f[len(f)-1])
	watch.see(f[len(f)-1])
	if bodyOf(tool)["kind"] != "tool-call" || bodyOf(tool)["state"] != "running" || bodyOf(tool)["name"] != "Bash" {
		t.Fatalf("running tool call: %v", tool)
	}
	e.claude(sid, claudeLine(map[string]any{"type": "user", "message": map[string]any{"content": []any{
		map[string]any{"type": "tool_result", "tool_use_id": "toolu_1", "content": "file.txt"},
	}}}))
	f = w.until(func(f map[string]any) bool {
		it := itemByID(batchItems(f), "toolu_1")
		return it != nil && bodyOf(it)["state"] == "completed"
	})
	watch.see(f[len(f)-1])
	done := itemByID(batchItems(f[len(f)-1]), "toolu_1")
	if num(done["revision"]) <= num(tool["revision"]) || wmap(bodyOf(done)["output"])["head"] != "file.txt" {
		t.Fatalf("completed tool call revises the row: %v then %v", tool, done)
	}

	e.claude(sid, e.approvalLine("r1"))
	f = w.until(func(f map[string]any) bool { return itemByID(batchItems(f), "prompt_r1") != nil })
	last = f[len(f)-1]
	assertTSFrame(t, last)
	watch.see(last)
	ap := itemByID(batchItems(last), "prompt_r1")
	if bodyOf(ap)["kind"] != "approval" || wmap(bodyOf(ap)["resolution"])["state"] != "pending" || num(ap["revision"]) != 1 {
		t.Fatalf("pending approval: %v", ap)
	}
	if ids := asList(last["actionablePromptIds"]); len(ids) != 1 || ids[0] != "prompt_r1" || last["working"] != true {
		t.Fatalf("the batch names the prompt the live agent can still be answered on: %v", last)
	}
	e.respondApproval(t, sid, "prompt_r1", 1, "op-1")
	f = w.until(func(f map[string]any) bool {
		it := itemByID(batchItems(f), "prompt_r1")
		return it != nil && wmap(bodyOf(it)["resolution"])["state"] == "resolved"
	})
	watch.see(f[len(f)-1])
	resolved := itemByID(batchItems(f[len(f)-1]), "prompt_r1")
	if num(resolved["revision"]) != 2 || wmap(bodyOf(resolved)["resolution"])["selectedOptionId"] != "allow" {
		t.Fatalf("the answer revises the approval: %v", resolved)
	}

	// The turn ends: the final rows and the completed turn row arrive together, and no `end`.
	e.claude(sid, claudeLine(map[string]any{"type": "assistant", "message": map[string]any{"content": []any{
		map[string]any{"type": "text", "text": "Hello! Done."},
	}}}), claudeResult("Hello! Done.", "res-1"))
	f = w.until(func(f map[string]any) bool {
		return len(turnRows(f)) > 0 && bodyOf(turnRows(f)[0])["state"] == "completed"
	})
	end := f[len(f)-1]
	assertTSFrame(t, end)
	watch.see(end)
	if f := itemByID(batchItems(end), asst); f != nil {
		if firstText(f) != "Hello! Done." || bodyOf(f)["state"] == "running" {
			t.Fatalf("the final reply is whole and finished: %v", f)
		}
	}
	row = turnRows(end)[0]
	if bodyOf(row)["outcome"] != "success" || bodyOf(row)["completedAt"] == nil || bodyOf(row)["startedAt"] == nil {
		t.Fatalf("completed turn row: %v", row)
	}
	// 1s-cli stops at the first completed turn row, so it must come after the rows it closes.
	items := batchItems(end)
	if bodyOf(items[len(items)-1])["kind"] != "turn" {
		t.Fatalf("turn rows come last in a batch: %v", items)
	}
	if lt := wmap(end["latestTurn"]); wmap(lt["turn"])["state"] != "completed" || end["working"] == true {
		t.Fatalf("latestTurn completed and the chat is no longer working: %v", end)
	}
	w.quiet() // a finished turn is not the end of the stream
}

func TestAgentSessionSubscribeTextAppendFoldsPerCapabilityRule(t *testing.T) {
	e, sid := newWireSession(t)
	w := e.subscribeWire(t, tsClientCaps, map[string]any{"sessionId": sid, "capabilities": map[string]any{"textAppend": 1}})
	reader := newTextAppendReader()
	snap := w.next()
	assertTSFrame(t, snap)
	reader.read(t, snap)

	turn := e.send(t, context.Background(), sid, "go")
	asst := "asst_" + strings.TrimPrefix(turn, "turn_")
	e.claude(sid, claudeInit, claudeDelta("Hel"), claudeDelta("lo"), claudeDelta(" wörld 🌍"), claudeDelta("!"))
	wire := []string{}
	want := "Hello wörld 🌍!"
	for reader.texts[asst] != want {
		f := w.next()
		assertTSFrame(t, f)
		if it := itemByID(batchItems(f), asst); it != nil {
			if a := wmap(it["textAppend"]); a != nil {
				wire = append(wire, fmt.Sprintf("%d+%s", num(a["from"]), a["text"]))
				if firstText(it) != "" {
					t.Fatalf("an append row carries no text of its own: %v", it)
				}
			}
		}
		reader.read(t, f)
	}
	// The row opened whole (empty), then only new text went out; `from` counts UTF-16 units.
	if got := strings.Join(wire, "|"); got != "0+Hel|3+lo|5+ wörld 🌍|14+!" {
		t.Fatalf("appends on the wire: %s", got)
	}

	// A reader that never asked for appends gets whole rows.
	plain := e.subscribeWire(t, tsClientCaps, map[string]any{"sessionId": sid})
	plain.next()
	e.claude(sid, claudeDelta("?"))
	f := plain.until(func(f map[string]any) bool { return itemByID(batchItems(f), asst) != nil })
	if it := itemByID(batchItems(f[len(f)-1]), asst); wmap(it["textAppend"]) != nil || firstText(it) != want+"?" {
		t.Fatalf("a plain subscriber gets the whole row: %v", it)
	}

	// The turn ends, so the sender lets go of its base and the next stream of that row is whole.
	e.claude(sid, claudeLine(map[string]any{"type": "assistant", "message": map[string]any{"content": []any{
		map[string]any{"type": "text", "text": want + "?"},
	}}}), claudeResult(want+"?", "res-2"))
	for {
		f := w.next()
		reader.read(t, f)
		if len(turnRows(f)) > 0 && bodyOf(turnRows(f)[0])["state"] == "completed" {
			break
		}
	}
	if reader.texts[asst] != want+"?" {
		t.Fatalf("the reader's text after completion: %q", reader.texts[asst])
	}
}

// textAppendReader is createAgentSessionTextAppendReader from agent-session-text-append.ts, so a
// frame the Go sender gets wrong fails here exactly where Orca's client would give the stream up.
type textAppendReader struct {
	bases  map[string]string
	order  []string
	turnOf map[string]string
	texts  map[string]string
	limit  int
}

func newTextAppendReader() *textAppendReader {
	return &textAppendReader{bases: map[string]string{}, turnOf: map[string]string{}, texts: map[string]string{}, limit: 8}
}

func (r *textAppendReader) drop(id string) {
	delete(r.bases, id)
	delete(r.turnOf, id)
	for i, o := range r.order {
		if o == id {
			r.order = append(r.order[:i], r.order[i+1:]...)
			break
		}
	}
}

func (r *textAppendReader) note(it map[string]any, whole string) {
	id, _ := it["itemId"].(string)
	r.drop(id)
	body := bodyOf(it)
	blocks := asList(body["blocks"])
	if body["kind"] != "message" || (body["role"] != "assistant" && body["role"] != "reasoning") || len(blocks) != 1 || body["completedAt"] != nil {
		return
	}
	r.bases[id] = whole
	r.order = append(r.order, id)
	if s := wmap(it["turnScope"]); s["kind"] == "turn" {
		r.turnOf[id] = s["turnItemId"].(string)
	}
	if len(r.order) > r.limit {
		r.drop(r.order[0])
	}
}

func (r *textAppendReader) read(t *testing.T, f map[string]any) {
	t.Helper()
	switch f["type"] {
	case "snapshot", "reset":
		r.bases, r.order, r.turnOf = map[string]string{}, nil, map[string]string{}
		for _, v := range asList(wmap(f["page"])["items"]) {
			it := wmap(v)
			r.texts[it["itemId"].(string)] = firstText(it)
			r.note(it, firstText(it))
		}
		if lt := wmap(wmap(f["page"])["latestTurn"]); lt == nil || wmap(lt["turn"])["state"] != "running" {
			r.releaseAll()
		}
	case "batch":
		for _, it := range batchItems(f) {
			id := it["itemId"].(string)
			if a := wmap(it["textAppend"]); a != nil {
				base, ok := r.bases[id]
				if !ok || len(utf16Of(base)) != num(a["from"]) || firstText(it) != "" {
					t.Fatalf("an append the reader cannot apply (base %q held=%v): %v", base, ok, it)
				}
				whole := base + a["text"].(string)
				r.texts[id] = whole
				r.note(it, whole)
				continue
			}
			r.texts[id] = firstText(it)
			r.note(it, firstText(it))
		}
		ended := map[string]bool{}
		for _, it := range turnRows(f) {
			if bodyOf(it)["state"] != "running" {
				ended[it["itemId"].(string)] = true
			}
		}
		if len(ended) > 0 {
			for id, turn := range r.turnOf {
				if ended[turn] {
					delete(r.bases, id)
					delete(r.turnOf, id)
				}
			}
		}
	}
}

func (r *textAppendReader) releaseAll() {
	r.bases, r.turnOf, r.order = map[string]string{}, map[string]string{}, nil
}

func utf16Of(s string) []uint16 {
	var out []uint16
	for _, c := range s {
		if c >= 0x10000 {
			c -= 0x10000
			out = append(out, uint16(0xD800+(c>>10)), uint16(0xDC00+(c&0x3FF)))
		} else {
			out = append(out, uint16(c))
		}
	}
	return out
}

func TestAgentSessionSubscribeResumesFromACursor(t *testing.T) {
	e, sid := newWireSession(t)
	first := e.subscribeWire(t, tsClientCaps, map[string]any{"sessionId": sid})
	first.next()
	turn := e.send(t, context.Background(), sid, "one")
	asst := "asst_" + strings.TrimPrefix(turn, "turn_")
	e.claude(sid, claudeInit, claudeDelta("A"))
	var cursor map[string]any
	for _, f := range first.until(func(f map[string]any) bool {
		it := itemByID(batchItems(f), asst)
		return it != nil && firstText(it) == "A"
	}) {
		if f["type"] == "batch" {
			cursor = wmap(wmap(f["batch"])["cursor"])
		}
	}
	// The connection drops; the turn goes on without a subscriber.
	_ = first.client.Close()
	e.claude(sid, claudeDelta("B"), claudeLine(map[string]any{"type": "assistant", "message": map[string]any{"content": []any{
		map[string]any{"type": "tool_use", "id": "toolu_9", "name": "Bash", "input": map[string]any{}},
	}}}))
	time.Sleep(50 * time.Millisecond)

	resumed := e.subscribeWire(t, tsClientCaps, map[string]any{"sessionId": sid, "cursor": cursor})
	f := resumed.next()
	assertTSFrame(t, f)
	if f["type"] != "batch" {
		t.Fatalf("a cursor in this epoch resumes with a batch, not a snapshot: %v", f)
	}
	items := batchItems(f)
	got := map[string]bool{}
	for _, it := range items {
		got[it["itemId"].(string)] = true
	}
	if !got[asst] || !got["toolu_9"] || len(got) < 2 {
		t.Fatalf("catch-up carries every row written after the cursor: %v", items)
	}
	if got["prompt_none"] {
		t.Fatal("unexpected")
	}
	if itemByID(items, asst) == nil || firstText(itemByID(items, asst)) != "AB" {
		t.Fatalf("the caught-up reply is whole: %v", itemByID(items, asst))
	}
	if num(wmap(wmap(f["batch"])["cursor"])["sequence"]) <= num(cursor["sequence"]) {
		t.Fatalf("catch-up moves the cursor on: %v -> %v", cursor, wmap(f["batch"])["cursor"])
	}
	if len(turnRows(f)) != 1 || bodyOf(turnRows(f)[0])["state"] != "running" {
		t.Fatalf("catch-up restates the running turn: %v", f)
	}
	// And the stream is live after it.
	e.claude(sid, claudeDelta("C"))
	live := resumed.until(func(f map[string]any) bool {
		it := itemByID(batchItems(f), asst)
		return it != nil && firstText(it) == "ABC"
	})
	if live[len(live)-1]["type"] != "batch" {
		t.Fatalf("live frame: %v", live)
	}

	// Caught up exactly: an empty batch at the cursor says so.
	head := wmap(wmap(live[len(live)-1]["batch"])["cursor"])
	same := e.subscribeWire(t, tsClientCaps, map[string]any{"sessionId": sid, "cursor": head})
	f = same.next()
	assertTSFrame(t, f)
	if f["type"] != "batch" || len(batchItems(f)) != 0 || num(wmap(wmap(f["batch"])["cursor"])["sequence"]) != num(head["sequence"]) {
		t.Fatalf("a cursor at the head gets an empty batch at it: %v", f)
	}

	// A cursor from another epoch, or from the future, gets a reset with the tail page.
	for reason, c := range map[string]map[string]any{
		"epoch_changed": {"epoch": "ep_other", "sequence": 1},
		"cursor_ahead":  {"epoch": head["epoch"], "sequence": num(head["sequence"]) + 1000},
	} {
		s := e.subscribeWire(t, tsClientCaps, map[string]any{"sessionId": sid, "cursor": c})
		f := s.next()
		assertTSFrame(t, f)
		if f["type"] != "reset" || f["reset"] != reason || len(asList(wmap(f["page"])["items"])) == 0 {
			t.Fatalf("%s: %v", reason, f)
		}
	}
}

func TestAgentSessionResetAndEndKeepTheirTSMeaning(t *testing.T) {
	e, sid := newWireSession(t)
	w := e.subscribeWire(t, tsClientCaps, map[string]any{"sessionId": sid})
	w.next()
	turn := e.send(t, context.Background(), sid, "x")
	e.claude(sid, claudeInit, claudeResult("done", "res-1"))
	w.until(func(f map[string]any) bool {
		return len(turnRows(f)) > 0 && bodyOf(turnRows(f)[0])["state"] == "completed"
	})
	_ = turn

	// A rewind starts a new epoch: the stream restarts from a reset carrying the tail page.
	e.m.mu.Lock()
	rec := e.m.sessions[sid]
	rec.Epoch = "ep_rewound"
	rec.Sequence = 1
	rec.Fence++
	rec.Items = rec.Items[:1]
	e.m.mu.Unlock()
	e.m.broadcastSessionEvent(sid, map[string]any{"type": "reset", "sessionId": sid, "reset": "rewind", "fence": rec.Fence})
	r := w.next()
	assertTSFrame(t, r)
	page := wmap(r["page"])
	if r["type"] != "reset" || r["reset"] != "epoch_changed" || page["epoch"] != "ep_rewound" || len(asList(page["items"])) != 1 {
		t.Fatalf("rewind resets the stream: %v", r)
	}
	// Rows after it carry the new epoch and a cursor that rises from there.
	e.send(t, context.Background(), sid, "again")
	f := w.until(func(f map[string]any) bool { return f["type"] == "batch" })
	if wmap(wmap(f[0]["batch"])["cursor"])["epoch"] != "ep_rewound" {
		t.Fatalf("batches follow the reset's epoch: %v", f[0])
	}

	// `end` is the stream closing: an unsubscribe, or the session going away. A turn's end is not it.
	params, _ := json.Marshal(map[string]any{"sessionId": sid})
	var unsub map[string]any
	if err := w.client.Call(w.ctx, "agentSession.unsubscribe", json.RawMessage(params), &unsub); err != nil {
		t.Fatal(err)
	}
	var sawEnd bool
	for !sawEnd {
		f := w.next()
		if f["type"] == "end" {
			assertTSFrame(t, f)
			sawEnd = true
		}
	}
	e.claude(sid, claudeDelta("after"))
	w.quiet() // unsubscribed: nothing more
}

func TestAgentSessionLegacyFramesStayForTheOwnUI(t *testing.T) {
	e, sid := newWireSession(t)
	w := e.subscribeWire(t, append([]string{"gorca.agent-session.legacy-frames.v1"}, tsClientCaps...), map[string]any{"sessionId": sid})
	snap := w.next()
	if snap["type"] != "snapshot" || snap["items"] == nil || snap["status"] == nil {
		t.Fatalf("legacy snapshot keeps its items and status: %v", snap)
	}
	turn := e.send(t, context.Background(), sid, "hi")
	e.claude(sid, claudeInit, claudeDelta("yo"), claudeResult("yo", "res-1"))
	seen := map[string]bool{}
	for !seen["end"] {
		f := w.next()
		typ, _ := f["type"].(string)
		seen[typ] = true
		if typ == "batch" {
			t.Fatalf("the own UI speaks item/delta/end, not batch: %v", f)
		}
		if typ == "delta" && (f["delta"] != "yo" || f["itemId"] != "asst_"+strings.TrimPrefix(turn, "turn_")) {
			t.Fatalf("legacy delta: %v", f)
		}
	}
	if !seen["item"] || !seen["delta"] {
		t.Fatalf("legacy frames seen: %v", seen)
	}
}

func TestAgentSessionTurnRowsOnlyForTurnItemClients(t *testing.T) {
	e, sid := newWireSession(t)
	w := e.subscribeWire(t, []string{"agent-session.structured.v1"}, map[string]any{"sessionId": sid})
	w.next()
	e.send(t, context.Background(), sid, "hi")
	e.claude(sid, claudeInit, claudeResult("ok", "res-1"))
	frames := 0
	for {
		select {
		case raw := <-w.events:
			var f map[string]any
			_ = json.Unmarshal(raw, &f)
			assertTSFrame(t, f)
			if len(turnRows(f)) != 0 {
				t.Fatalf("a client without agent-session.turn-item.v1 reads no turn rows: %v", f)
			}
			frames++
		case <-time.After(500 * time.Millisecond):
			if frames < 3 {
				t.Fatalf("expected the turn's rows, got %d frames", frames)
			}
			return
		}
	}
}

func TestAgentSessionHistoryNamesTheLatestTurnForOneSCLI(t *testing.T) {
	e, sid := newWireSession(t)
	e.send(t, context.Background(), sid, "Discord request. Question: hi")
	e.claude(sid, claudeInit, claudeLine(map[string]any{"type": "assistant", "message": map[string]any{"content": []any{
		map[string]any{"type": "text", "text": "PUBLIC-x\nhello"},
	}}}), e.approvalLine("q1"))
	page := e.historyTail(t, sid, 60)
	lt := wmap(page["latestTurn"])
	turn := wmap(lt["turn"])
	if lt["itemId"] == "" || turn["state"] != "running" || turn["userItemId"] == "" || num(lt["observedAt"]) == 0 {
		t.Fatalf("latestTurn: %v", lt)
	}
	if ids := asList(page["actionablePromptIds"]); len(ids) != 1 || ids[0] != "prompt_q1" || page["working"] != true {
		t.Fatalf("actionablePromptIds/working: %v", page)
	}
	// 1s-cli's collectTurn walks back to the user row and keeps the reply and prompts whose
	// turnScope names the latest turn's item.
	var kept []string
	items := asList(page["items"])
	foundUser := false
	for i := len(items) - 1; i >= 0; i-- {
		it := wmap(items[i])
		if bodyOf(it)["role"] == "user" {
			foundUser = it["itemId"] == turn["userItemId"]
			break
		}
		if wmap(it["turnScope"])["turnItemId"] != lt["itemId"] {
			continue
		}
		if bodyOf(it)["role"] == "assistant" || bodyOf(it)["kind"] == "approval" {
			kept = append(kept, it["itemId"].(string))
		}
	}
	if !foundUser || len(kept) != 2 {
		t.Fatalf("1s-cli would find the turn's user row=%v and keep %v", foundUser, kept)
	}
	ap := itemByID(func() []map[string]any {
		var l []map[string]any
		for _, v := range items {
			l = append(l, wmap(v))
		}
		return l
	}(), "prompt_q1")
	if num(ap["revision"]) < 1 || wmap(bodyOf(ap)["resolution"])["state"] != "pending" {
		t.Fatalf("pending prompt row: %v", ap)
	}
	// A chat that never ran a turn has no latestTurn, which 1s-cli reads as unavailable.
	e2, sid2 := newWireSession(t)
	if lt := e2.historyTail(t, sid2, 60)["latestTurn"]; lt != nil {
		t.Fatalf("no turn, no latestTurn: %v", lt)
	}
}

func (e *botChatEnv) historyTail(t *testing.T, sid string, limit int) map[string]any {
	t.Helper()
	params, _ := json.Marshal(map[string]any{"sessionId": sid, "direction": "tail", "limit": limit})
	out, rpcErr, handled := e.m.dispatch(context.Background(), nil, localrpc.Request{ID: "h", Method: "agentSession.history", Params: params})
	if !handled || rpcErr != nil {
		t.Fatalf("history: %v %+v", handled, rpcErr)
	}
	b, _ := json.Marshal(out)
	var res map[string]any
	_ = json.Unmarshal(b, &res)
	return wmap(res["page"])
}

// oneSCLIFollow is follow() from 1s-cli internal/gorca/stream.go, over the frames Go sends: it
// skips the snapshot, needs every later result to be a batch, forwards assistant text that starts
// with its marker, and stops at the first completed turn row.
func oneSCLIFollow(t *testing.T, w *wireStream, sid, marker string) []string {
	t.Helper()
	var out []string
	for {
		raw := w.next()
		b, _ := json.Marshal(raw)
		var r struct {
			Type, SessionID string
			Batch           struct {
				Items []struct {
					Body struct {
						Kind, Role, State string
						Blocks            []struct{ Type, Text string }
					}
				}
			}
		}
		if err := json.Unmarshal(b, &r); err != nil {
			t.Fatal(err)
		}
		if r.SessionID != sid {
			t.Fatalf("follow would stop: wrong session %v", raw)
		}
		if r.Type == "snapshot" {
			continue
		}
		if r.Type != "batch" {
			t.Fatalf("follow returns on a %q frame, which would end the live stream early: %v", r.Type, raw)
		}
		for _, item := range r.Batch.Items {
			body := item.Body
			if body.Kind == "turn" && body.State == "completed" {
				return out
			}
			if body.Kind != "message" || body.Role != "assistant" || len(body.Blocks) != 1 || body.Blocks[0].Type != "text" {
				continue
			}
			text, ok := strings.CutPrefix(body.Blocks[0].Text, marker)
			if !ok || text == "" || len(text) > 30000 {
				continue
			}
			out = append(out, text)
		}
	}
}

func TestOneSCLIFollowStreamsATurnFromGOrcaFrames(t *testing.T) {
	e, sid := newWireSession(t)
	// 1s-cli subscribes with only the session id and no capabilities, after sending the prompt.
	e.send(t, context.Background(), sid, "Question: hi")
	w := e.subscribeWire(t, tsClientCaps, map[string]any{"sessionId": sid})
	go func() {
		time.Sleep(100 * time.Millisecond)
		e.claude(sid, claudeInit, claudeDelta("PUBLIC-1\nHel"), claudeDelta("lo"), claudeResult("PUBLIC-1\nHello", "res-1"))
	}()
	got := oneSCLIFollow(t, w, sid, "PUBLIC-1\n")
	if len(got) == 0 || got[len(got)-1] != "Hello" {
		t.Fatalf("1s-cli follow forwards the answer as it grows and stops at completion: %v", got)
	}
}

func TestAgentSessionEndClosesStreamsWhenTheSessionIsDeleted(t *testing.T) {
	e, sid := newWireSession(t)
	w := e.subscribeWire(t, tsClientCaps, map[string]any{"sessionId": sid})
	w.next()
	e.m.closeOrDeleteSession(context.Background(), sid, true)
	f := w.next()
	assertTSFrame(t, f)
	if f["type"] != "end" {
		t.Fatalf("a deleted session ends its streams: %v", f)
	}
	// The own UI's stream is not sent a TS `end` (its `end` means a turn ended).
	e2, sid2 := newWireSession(t)
	legacy := e2.subscribeWire(t, []string{"gorca.agent-session.legacy-frames.v1"}, map[string]any{"sessionId": sid2})
	legacy.next()
	e2.m.closeOrDeleteSession(context.Background(), sid2, true)
	legacy.quiet()
}

func TestAgentSessionUnansweredPromptIsCancelledWhenTheTurnEnds(t *testing.T) {
	e, sid := newWireSession(t)
	w := e.subscribeWire(t, tsClientCaps, map[string]any{"sessionId": sid})
	w.next()
	e.send(t, context.Background(), sid, "x")
	e.claude(sid, claudeInit, e.approvalLine("r7"))
	w.until(func(f map[string]any) bool { return itemByID(batchItems(f), "prompt_r7") != nil })
	e.claude(sid, claudeResult("stopped", "res-7"))
	f := w.until(func(f map[string]any) bool {
		ap := itemByID(batchItems(f), "prompt_r7")
		return ap != nil && wmap(bodyOf(ap)["resolution"])["state"] == "cancelled"
	})
	last := f[len(f)-1]
	assertTSFrame(t, last)
	if num(itemByID(batchItems(last), "prompt_r7")["revision"]) < 2 {
		t.Fatalf("the cancelled prompt is a newer revision than the pending one: %v", itemByID(batchItems(last), "prompt_r7"))
	}
	if ids := asList(last["actionablePromptIds"]); len(ids) != 0 {
		t.Fatalf("an ended agent has no actionable prompts: %v", ids)
	}
}

func TestAgentSessionCatchUpPastTheWindowIsASnapshot(t *testing.T) {
	e, sid := newWireSession(t)
	e.send(t, context.Background(), sid, "x")
	e.claude(sid, claudeInit)
	e.m.mu.Lock()
	rec := e.m.sessions[sid]
	cursor := journalCursor{Epoch: rec.Epoch, Sequence: rec.Sequence}
	for i := 0; i < journalHistoryMaxLimit+5; i++ {
		rec.Items = append(rec.Items, &agentRenderItem{ID: fmt.Sprintf("many_%d", i), TurnID: rec.ActiveTurnID, Kind: "reasoning", Text: "r"})
	}
	e.m.mu.Unlock()
	for i := 0; i < journalHistoryMaxLimit+5; i++ {
		e.m.broadcastSessionEvent(sid, map[string]any{"type": "item", "sessionId": sid, "item": &agentRenderItem{ID: fmt.Sprintf("many_%d", i)}})
	}
	s := e.subscribeWire(t, tsClientCaps, map[string]any{"sessionId": sid, "cursor": cursor})
	f := s.next()
	assertTSFrame(t, f)
	if f["type"] != "snapshot" {
		t.Fatalf("more rows than a page holds: the page is the way back: %v", f["type"])
	}
}
