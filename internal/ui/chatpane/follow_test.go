package chatpane

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dacsang97/gorca/internal/ui/theme"
)

// stream is a subscription that carries frames and then closes.
func stream(frames ...json.RawMessage) <-chan json.RawMessage {
	ch := make(chan json.RawMessage, len(frames))
	for _, f := range frames {
		ch <- f
	}
	close(ch)
	return ch
}

// open is a subscription that stays open until ctx ends.
func open(ctx context.Context, frames ...json.RawMessage) <-chan json.RawMessage {
	ch := make(chan json.RawMessage, len(frames))
	for _, f := range frames {
		ch <- f
	}
	go func() {
		<-ctx.Done()
		close(ch)
	}()
	return ch
}

// within waits for a value the code under test owes.
func within[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
		panic("unreachable")
	}
}

func TestFollowSubscribesAgainWhenAFrameDoesNotFit(t *testing.T) {
	s := newChat(t, nil)
	stale := batch(t, "another-epoch", true, row("a9", 9, assistantMsg("from a journal this reader never saw", true)))
	streams := [][]json.RawMessage{
		{snapshot(t, true, nil, row("a1", 1, assistantMsg("first", true))), stale},
		{snapshot(t, false, nil, row("b1", 1, assistantMsg("second", false))), json.RawMessage(`{"type":"end"}`)},
	}
	var subscribed, settled int
	var workingBetween bool
	var linkBetween linkState
	left := make(chan int, 4)
	s.Follow(context.Background(), Stream{
		retry: time.Millisecond,
		Subscribe: func(context.Context) (<-chan json.RawMessage, func(context.Context), error) {
			if subscribed == 1 {
				s.sync(false)
				workingBetween, linkBetween = s.f.working, s.f.link
			}
			subscribed++
			n := subscribed
			return stream(streams[n-1]...), func(context.Context) { left <- n }, nil
		},
		Changed: func() {},
		Settled: func() { settled++ },
	})
	if subscribed != 2 {
		t.Fatalf("subscribed %d times, want 2", subscribed)
	}
	// The stream given up and the one the host ended were both left.
	if got := []int{within(t, left, "the first stream to be left"), within(t, left, "the second stream to be left")}; !slices.Contains(got, 1) || !slices.Contains(got, 2) {
		t.Fatalf("streams left = %v, want 1 and 2", got)
	}
	if workingBetween || linkBetween != linkLost {
		t.Fatalf("between streams the pane showed working=%v link=%v, want a lost stream that works on nothing", workingBetween, linkBetween)
	}
	s.sync(false)
	if got := rowIDs(s.tl.rows); !slices.Equal(got, []string{"b1"}) {
		t.Fatalf("rows after the new snapshot = %v, want [b1]", got)
	}
	if s.f.working || !s.f.ended {
		t.Fatalf("after the end frame: working=%v ended=%v", s.f.working, s.f.ended)
	}
	// The chat showed twice, and the second snapshot ended the work the first one reported.
	if settled != 2 {
		t.Fatalf("options were asked for %d times, want 2", settled)
	}
}

func TestFollowSubscribesAgainWhenTheStreamCloses(t *testing.T) {
	s := newChat(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	subscribed := 0
	s.Follow(ctx, Stream{
		retry: time.Millisecond,
		Subscribe: func(context.Context) (<-chan json.RawMessage, func(context.Context), error) {
			subscribed++
			switch subscribed {
			case 1:
				// A reader that fell behind gets its channel closed.
				return stream(snapshot(t, true, nil, row("a1", 1, assistantMsg("first", true)))), nil, nil
			case 2:
				return nil, nil, errors.New("not connected")
			case 3:
				return stream(snapshot(t, true, nil, row("a1", 1, assistantMsg("first and more", true)))), nil, nil
			}
			cancel()
			return nil, nil, ctx.Err()
		},
		Changed: func() {},
	})
	if subscribed != 4 {
		t.Fatalf("subscribed %d times, want 4", subscribed)
	}
	s.sync(false)
	if s.f.link != linkLost || s.f.working {
		t.Fatalf("a chat nobody follows shows link=%v working=%v", s.f.link, s.f.working)
	}
	if got := s.tl.rows[0].Body.MessageText(); got != "first and more" {
		t.Fatalf("row text = %q", got)
	}
}

func TestFollowTellsTheHostOfEveryStreamItLeaves(t *testing.T) {
	s := newChat(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	type leave struct {
		stream int
		room   time.Duration
		err    error
	}
	left := make(chan leave, 4)
	slowHost := make(chan struct{})
	defer close(slowHost)
	second := make(chan struct{})
	subscribed := 0
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.Follow(ctx, Stream{
			retry: time.Millisecond,
			Subscribe: func(subCtx context.Context) (<-chan json.RawMessage, func(context.Context), error) {
				subscribed++
				n := subscribed
				stop := func(stopCtx context.Context) {
					deadline, _ := stopCtx.Deadline()
					left <- leave{n, time.Until(deadline), stopCtx.Err()}
					if n == 1 {
						<-slowHost
					}
				}
				if n == 1 {
					return stream(snapshot(t, true, nil, row("a1", 1, assistantMsg("first", true)))), stop, nil
				}
				close(second)
				return open(subCtx, snapshot(t, true, nil, row("a1", 1, assistantMsg("first", true)))), stop, nil
			},
			Changed: func() {},
		})
	}()

	first := within(t, left, "the closed stream to be left")
	// The host has not answered for the first stream; the next one opens anyway.
	within(t, second, "the next stream, held up by a slow host")
	cancel()
	within(t, done, "Follow to return")
	last := within(t, left, "the stream open at the cancel to be left")
	for _, l := range []leave{first, last} {
		if l.err != nil || l.room <= 0 || l.room > stopTimeout {
			t.Fatalf("stream %d was left under a deadline with %v to go (err %v), want one of its own within %v", l.stream, l.room, l.err, stopTimeout)
		}
	}
	if first.stream != 1 || last.stream != 2 {
		t.Fatalf("streams left = %d then %d, want 1 then 2", first.stream, last.stream)
	}
}

func TestALaterFollowerKeepsTheChatFromTheOneItReplaced(t *testing.T) {
	s := newChat(t, nil)
	signal := func(ch chan struct{}) func() {
		return func() {
			select {
			case ch <- struct{}{}:
			default:
			}
		}
	}

	// A follows on the connection that is about to be replaced.
	old := make(chan json.RawMessage, 4)
	old <- snapshot(t, true, nil, row("a1", 1, assistantMsg("from the old connection", true)))
	ctxA, cancelA := context.WithCancel(context.Background())
	defer cancelA()
	changedA, doneA := make(chan struct{}, 1), make(chan struct{})
	var drawsA, settlesA atomic.Int32
	leftA := make(chan struct{}, 1)
	go func() {
		defer close(doneA)
		s.Follow(ctxA, Stream{
			retry: time.Millisecond,
			Subscribe: func(context.Context) (<-chan json.RawMessage, func(context.Context), error) {
				return old, func(context.Context) { leftA <- struct{}{} }, nil
			},
			Changed: func() { drawsA.Add(1); signal(changedA)() },
			Settled: func() { settlesA.Add(1) },
		})
	}()
	within(t, changedA, "the first follower's snapshot")

	// B takes the chat over on the new connection.
	ctxB, cancelB := context.WithCancel(context.Background())
	changedB, doneB := make(chan struct{}, 1), make(chan struct{})
	go func() {
		defer close(doneB)
		s.Follow(ctxB, Stream{
			retry: time.Millisecond,
			Subscribe: func(subCtx context.Context) (<-chan json.RawMessage, func(context.Context), error) {
				return open(subCtx, snapshot(t, false, nil, row("b1", 1, assistantMsg("from the new connection", false)))), nil, nil
			},
			Changed: signal(changedB),
		})
	}()
	within(t, changedB, "the second follower's snapshot")
	draws, settles := drawsA.Load(), settlesA.Load()

	// A's buffered frames arrive late, and then A is cancelled.
	old <- snapshot(t, true, nil, row("a2", 1, assistantMsg("late", true)))
	old <- batch(t, testEpoch, true, row("a3", 2, assistantMsg("later", true)))
	close(old)
	cancelA()
	within(t, doneA, "the replaced follower to return")
	within(t, leftA, "the replaced follower to leave its stream")

	s.sync(false)
	if s.f.link != linkLive || s.f.working {
		t.Fatalf("after the replaced follower left: link=%v working=%v, want the new follower's live, idle chat", s.f.link, s.f.working)
	}
	if got := rowIDs(s.tl.rows); !slices.Equal(got, []string{"b1"}) {
		t.Fatalf("rows = %v, want the new follower's [b1]", got)
	}
	if drawsA.Load() != draws || settlesA.Load() != settles {
		t.Fatalf("the replaced follower still reported: %d draws and %d settles after it lost the chat", drawsA.Load()-draws, settlesA.Load()-settles)
	}
	cancelB()
	within(t, doneB, "the second follower to return")
}

func TestChatTheHostDoesNotHaveShowsAsEndedWithTheReason(t *testing.T) {
	const refused = `{"type":"end","error":{"code":"not_found","message":"Agent session not found"}}`
	follow := func(s *SessionState) (subscribed, settled int) {
		s.Follow(context.Background(), Stream{
			retry: time.Millisecond,
			Subscribe: func(context.Context) (<-chan json.RawMessage, func(context.Context), error) {
				subscribed++
				return stream(json.RawMessage(refused)), nil, nil
			},
			Changed: func() {},
			Settled: func() { settled++ },
		})
		return subscribed, settled
	}

	s := newChat(t, nil)
	if subscribed, settled := follow(s); subscribed != 1 || settled != 0 {
		t.Fatalf("a refused stream: subscribed %d times and asked for options %d times, want 1 and 0", subscribed, settled)
	}
	cb := &Callbacks{Palette: theme.Dark}
	tester := pane(t, s, cb, 720, 520)
	tester.Frame()
	for _, want := range []string{"This chat is no longer on the host", "Agent session not found. Start a new chat to continue."} {
		if !tester.HasText(want) {
			t.Fatalf("missing chat lacks %q: %v", want, tester.Texts())
		}
	}
	if tester.HasText("Reconnecting to the chat…") || tester.HasText("Loading conversation…") || s.f.canSend {
		t.Fatalf("a missing chat still looks reachable (canSend=%v): %v", s.f.canSend, tester.Texts())
	}

	// A chat that goes away while its rows show keeps them, under the reason.
	shown := newChat(t, snapshot(t, true, nil, row("a1", 1, assistantMsg("still here", true))))
	follow(shown)
	tester = pane(t, shown, cb, 720, 520)
	tester.Frame()
	if !tester.HasText("This chat is no longer on the host. Agent session not found. Start a new chat to continue.") {
		t.Fatalf("ended chat with rows: %v", tester.Texts())
	}
	if shown.f.working || shown.f.canSend {
		t.Fatalf("ended chat: working=%v canSend=%v", shown.f.working, shown.f.canSend)
	}
}

func TestInOrderRunsOneRequestAtATime(t *testing.T) {
	s := newChat(t, nil)
	var mu sync.Mutex
	var log []string
	note := func(event string) {
		mu.Lock()
		log = append(log, event)
		mu.Unlock()
	}
	seen := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(log)
	}
	started, hostAnswers, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	s.InOrder(func() {
		note("set model starts")
		close(started)
		<-hostAnswers
		note("set model returns")
	})
	s.InOrder(func() { note("send") })
	s.InOrder(func() {
		note("stop")
		close(done)
	})
	within(t, started, "the first request")
	// Room for a send that wrongly ran beside the pick to show up.
	time.Sleep(30 * time.Millisecond)
	if got := seen(); !slices.Equal(got, []string{"set model starts"}) {
		t.Fatalf("while the first request waits on the host: %v", got)
	}
	close(hostAnswers)
	within(t, done, "the queued requests")
	if got, want := seen(), []string{"set model starts", "set model returns", "send", "stop"}; !slices.Equal(got, want) {
		t.Fatalf("order = %v, want %v", got, want)
	}

	// A request made after the queue ran dry starts it again.
	again := make(chan struct{})
	s.InOrder(func() { close(again) })
	within(t, again, "a request after the queue emptied")
}
