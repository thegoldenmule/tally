package live

import (
	"context"
	"fmt"
	"reflect"
	"strconv"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2/sse"
)

// Event is one message on the SSE stream. Data must be a value of one of the
// [StreamEvents] types; its type selects the SSE event name.
type Event struct {
	// Seq is the event-store seq the message derives from, sent as the SSE
	// id (so a reconnect's Last-Event-ID resumes after it). Messages that do
	// not derive from a stored event (toasts, live.changed) carry the latest
	// seq published so far and are not replayed.
	Seq  int64
	Data any
	// late marks a stored-event message published after a newer seq (its
	// Seq is that newer seq): a client that saw that id may have missed it.
	late bool
}

// Hub fans SSE messages out to every connected /api/stream client and keeps
// the last few stored-event messages for Last-Event-ID replay.
//
// A client too slow to drain its buffer is disconnected; the browser's
// EventSource reconnects with Last-Event-ID and gets the missed messages
// from the replay buffer (or, past the buffer, refetches as it does on any
// reconnect).
type Hub struct {
	mu        sync.Mutex
	subs      map[*subscriber]struct{}
	ring      []Event
	ringSize  int
	last      int64
	heartbeat time.Duration
	// changed is closed (and replaced) whenever the subscriber set changes.
	changed chan struct{}
}

func (h *Hub) notifyLocked() {
	close(h.changed)
	h.changed = make(chan struct{})
}

// WaitSubscribers blocks until exactly n subscribers are connected or ctx
// ends (tests and diagnostics; no polling).
func (h *Hub) WaitSubscribers(ctx context.Context, n int) error {
	for {
		h.mu.Lock()
		count, changed := len(h.subs), h.changed
		h.mu.Unlock()
		if count == n {
			return nil
		}
		select {
		case <-changed:
		case <-ctx.Done():
			return fmt.Errorf("live: %d subscribers, want %d: %w", count, n, ctx.Err())
		}
	}
}

type subscriber struct {
	ch chan Event
}

// Defaults for [NewHub].
const (
	DefaultReplay    = 256
	DefaultHeartbeat = 25 * time.Second
	subscriberBuffer = 64
)

// NewHub returns a hub that keeps replay stored-event messages for
// Last-Event-ID resumption (DefaultReplay when replay <= 0).
func NewHub(replay int) *Hub {
	if replay <= 0 {
		replay = DefaultReplay
	}
	return &Hub{subs: map[*subscriber]struct{}{}, ringSize: replay, heartbeat: DefaultHeartbeat, changed: make(chan struct{})}
}

var streamTypes = func() map[reflect.Type]bool {
	m := map[reflect.Type]bool{}
	for _, v := range StreamEvents {
		m[reflect.TypeOf(v)] = true
	}
	return m
}()

// Publish sends data to every subscriber. seq > 0 marks a message derived
// from stored event seq (kept for replay); seq == 0 is an ephemeral
// message. Data must be a [StreamEvents] type.
//
// Seqs may arrive out of order: the store reports concurrent commits in
// whatever order their writers finish (store.Options.OnAppend). A message
// older than the newest seq published is still sent live, never dropped;
// its SSE id stays the newest seq, so ids never go backwards. Last-Event-ID
// replay is best-effort: several messages share an id (one batch, or a late
// one), and a late message is replayed to a client resuming from exactly
// its id, which may then see it twice (every stream message is
// idempotent). Clients do not depend on replay: the UI refetches what it
// shows on every reconnect.
func (h *Hub) Publish(seq int64, data any) error {
	if !streamTypes[reflect.TypeOf(data)] {
		return fmt.Errorf("live: %T is not a stream event type", data)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	late := seq > 0 && seq < h.last
	if seq > h.last {
		h.last = seq
	}
	ev := Event{Seq: h.last, Data: data, late: late}
	if seq > 0 {
		h.ring = append(h.ring, ev)
		if len(h.ring) > h.ringSize {
			h.ring = h.ring[len(h.ring)-h.ringSize:]
		}
	}
	for s := range h.subs {
		select {
		case s.ch <- ev:
		default:
			// Too slow: drop it; it reconnects with Last-Event-ID.
			delete(h.subs, s)
			close(s.ch)
			h.notifyLocked()
		}
	}
	return nil
}

// Subscribe registers a subscriber. With lastSeq > 0 the buffered messages
// with Seq > lastSeq are returned for replay, plus the late messages (see
// [Hub.Publish]) stamped with lastSeq itself. The channel is closed when the
// hub drops the subscriber; call cancel when done.
func (h *Hub) Subscribe(lastSeq int64) (replay []Event, ch <-chan Event, cancel func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if lastSeq > 0 {
		for _, e := range h.ring {
			if e.Seq > lastSeq || (e.late && e.Seq == lastSeq) {
				replay = append(replay, e)
			}
		}
	}
	s := &subscriber{ch: make(chan Event, subscriberBuffer)}
	h.subs[s] = struct{}{}
	h.notifyLocked()
	return replay, s.ch, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if _, ok := h.subs[s]; ok {
			delete(h.subs, s)
			close(s.ch)
			h.notifyLocked()
		}
	}
}

// Subscribers returns the number of connected subscribers.
func (h *Hub) Subscribers() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.subs)
}

func message(e Event) sse.Message {
	m := sse.Message{Data: e.Data}
	if e.Seq > 0 {
		m.IDString = strconv.FormatInt(e.Seq, 10)
	}
	return m
}

// Serve streams to one client until ctx ends or the hub drops it.
// lastEventID is the request's Last-Event-ID header (a seq; anything else
// means "no replay").
func (h *Hub) Serve(ctx context.Context, lastEventID string, send sse.Sender) {
	last, _ := strconv.ParseInt(lastEventID, 10, 64)
	replay, ch, cancel := h.Subscribe(last)
	defer cancel()
	for _, e := range replay {
		if send(message(e)) != nil {
			return
		}
	}
	// An initial comment flushes the response headers so the client's
	// EventSource opens at once.
	if send(sse.Message{Comment: "connected"}) != nil {
		return
	}
	tick := time.NewTicker(h.heartbeat)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case e, ok := <-ch:
			if !ok {
				return
			}
			if send(message(e)) != nil {
				return
			}
		case <-tick.C:
			if send(sse.Message{Comment: "ping"}) != nil {
				return
			}
		}
	}
}
