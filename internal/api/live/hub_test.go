package live

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"github.com/thegoldenmule/tally/internal/api/apitypes"
	"github.com/thegoldenmule/tally/internal/model"
)

func day(s string) apitypes.DayChangedEvent {
	d, _ := model.ParseLocalDate(s)
	return apitypes.DayChangedEvent{Date: d}
}

func TestHubPublishAndReplay(t *testing.T) {
	h := NewHub(3)
	if err := h.Publish(1, "not an event"); err == nil {
		t.Fatal("non-event type accepted")
	}
	for i := int64(1); i <= 5; i++ {
		if err := h.Publish(i, day("2026-11-0"+string(rune('0'+i)))); err != nil {
			t.Fatal(err)
		}
	}
	_ = h.Publish(0, apitypes.ToastEvent{Level: "info", Message: "ephemeral"})

	replay, _, cancel := h.Subscribe(3)
	defer cancel()
	if len(replay) != 2 || replay[0].Seq != 4 || replay[1].Seq != 5 {
		t.Fatalf("replay %+v", replay)
	}
	if r, _, c := h.Subscribe(0); len(r) != 0 {
		t.Fatalf("fresh connection replayed %+v", r)
	} else {
		c()
	}
	// Only the last 3 stored-event messages are kept; the toast is not.
	if r, _, c := h.Subscribe(1); len(r) != 3 || r[0].Seq != 3 {
		t.Fatalf("ring %+v", r)
	} else {
		c()
	}
}

// The store reports concurrent commits in any order: an older seq is still
// delivered (with the newest id, so ids never go backwards) and replayed to
// a client resuming from that id.
func TestHubOutOfOrderSeqs(t *testing.T) {
	h := NewHub(0)
	_, ch, cancel := h.Subscribe(0)
	defer cancel()
	if err := h.Publish(5, day("2026-11-05")); err != nil {
		t.Fatal(err)
	}
	if err := h.Publish(4, day("2026-11-04")); err != nil {
		t.Fatal("older seq rejected:", err)
	}
	for _, want := range []string{"2026-11-05", "2026-11-04"} {
		e := <-ch
		if e.Seq != 5 || e.Data.(apitypes.DayChangedEvent).Date.String() != want {
			t.Fatalf("got %+v, want %s with id 5", e, want)
		}
	}
	_ = h.Publish(6, day("2026-11-06"))
	// A client that saw id 5 may have missed the late seq-4 message.
	replay, _, c := h.Subscribe(5)
	c()
	if len(replay) != 2 || replay[0].Data.(apitypes.DayChangedEvent).Date.String() != "2026-11-04" || replay[1].Seq != 6 {
		t.Fatalf("replay from 5: %+v", replay)
	}
	// A client that saw id 6 was connected when the late message went out.
	if replay, _, c := h.Subscribe(6); len(replay) != 0 {
		t.Fatalf("replay from 6: %+v", replay)
	} else {
		c()
	}
}

func TestHubDropsSlowSubscriber(t *testing.T) {
	h := NewHub(0)
	_, ch, cancel := h.Subscribe(0)
	defer cancel()
	for i := 0; i < subscriberBuffer+1; i++ {
		_ = h.Publish(int64(i+1), apitypes.LiveChangedEvent{At: time.Unix(int64(i), 0)})
	}
	n := 0
	for range ch {
		n++
	}
	if n != subscriberBuffer || h.Subscribers() != 0 {
		t.Fatalf("got %d messages, %d subscribers", n, h.Subscribers())
	}
	cancel() // safe after the hub dropped it
}

func TestStreamOverHTTP(t *testing.T) {
	hub := NewHub(0)
	mux := http.NewServeMux()
	api := humago.New(mux, huma.DefaultConfig("t", "1"))
	Register(api, Deps{Hub: hub})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	_ = hub.Publish(7, day("2026-11-02"))
	_ = hub.Publish(8, day("2026-11-03"))

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/api/stream", nil)
	req.Header.Set("Last-Event-ID", "7")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content type %q", ct)
	}
	r := bufio.NewReader(resp.Body)
	readEvent := func() string {
		var lines []string
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				t.Fatalf("read: %v (so far %q)", err, lines)
			}
			line = strings.TrimRight(line, "\n")
			if line == "" {
				if len(lines) > 0 && !strings.HasPrefix(lines[0], ":") {
					return strings.Join(lines, "\n")
				}
				lines = nil
				continue
			}
			lines = append(lines, line)
		}
	}
	if got := readEvent(); got != "id: 8\nevent: day.changed\ndata: {\"date\":\"2026-11-03\"}" {
		t.Fatalf("replayed event %q", got)
	}
	// A live event published after connecting.
	if err := hub.WaitSubscribers(ctx, 1); err != nil {
		t.Fatal(err)
	}
	_ = hub.Publish(0, apitypes.ToastEvent{Level: "info", Message: "hi"})
	if got := readEvent(); !strings.HasPrefix(got, "id: 8\nevent: toast\n") || !strings.Contains(got, `"message":"hi"`) {
		t.Fatalf("live event %q", got)
	}
	cancel()
	wctx, wcancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer wcancel()
	if err := hub.WaitSubscribers(wctx, 0); err != nil {
		t.Fatal("subscriber not removed after disconnect:", err)
	}
}

func TestWaitSubscribersTimesOut(t *testing.T) {
	h := NewHub(0)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if err := h.WaitSubscribers(ctx, 1); err == nil {
		t.Fatal("no subscriber, no timeout")
	}
}
