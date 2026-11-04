package projector_test

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"reflect"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/projections/projtest"
	"github.com/thegoldenmule/tally/internal/sources/git/projector"
)

var t0 = time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC)

func commitDraft(t *testing.T, repo, sha, subject string, at time.Time, files []string) events.Draft {
	t.Helper()
	c := model.Commit{RepoID: repo, SHA: sha, AuthorTime: at, CommitterTime: at.Add(time.Minute), Subject: subject, FilesChanged: files, AuthorEmail: "me@x.com"}
	d, err := events.NewDraft(events.RepoStream(repo), events.GitCommitSeenV1{Commit: c}, events.Meta{Source: events.SourceGit, OccurredAt: at})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestListAndLatest(t *testing.T) {
	h := projtest.New(t, projector.New())
	h.Append(
		commitDraft(t, "r1", "a", "first", t0, []string{"x.go"}),
		commitDraft(t, "r1", "b", "second", t0.Add(time.Hour), nil),
		commitDraft(t, "r2", "c", "other repo", t0.Add(30*time.Minute), []string{"y.go"}),
		commitDraft(t, "r1", "a", "first (amended subject)", t0, []string{"x.go", "z.go"}), // seen again
	)
	ctx := context.Background()
	cs, err := projector.List(ctx, h.DB, t0, t0.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 2 || cs[0].SHA != "a" || cs[0].Subject != "first (amended subject)" || !reflect.DeepEqual(cs[0].FilesChanged, []string{"x.go", "z.go"}) ||
		cs[1].SHA != "c" || cs[1].RepoID != "r2" || !cs[0].AuthorTime.Equal(t0) || !cs[0].CommitterTime.Equal(t0.Add(time.Minute)) {
		t.Fatalf("commits %+v", cs)
	}
	lt, err := projector.LatestCommitterTime(ctx, h.DB, "r1")
	if err != nil || !lt.Equal(t0.Add(time.Hour+time.Minute)) {
		t.Fatalf("latest %v %v", lt, err)
	}
	if lt, err := projector.LatestCommitterTime(ctx, h.DB, "none"); err != nil || !lt.IsZero() {
		t.Fatalf("latest of an unknown repo %v %v", lt, err)
	}
}

func TestSkipsBadEvents(t *testing.T) {
	h := projtest.New(t, projector.New())
	bad := commitDraft(t, "r1", "a", "x", t0, nil)
	bad.Data = json.RawMessage(`{"sha": 3}`)
	noSHA := commitDraft(t, "r1", "", "x", t0, nil)
	wrongStream := commitDraft(t, "r1", "b", "x", t0, nil)
	wrongStream.Stream = "session:s"
	h.Append(bad, noSHA, wrongStream)
	if rows := h.Dump("commits"); len(rows) != 0 {
		t.Fatalf("rows %v", rows)
	}
	n := 0
	for _, c := range h.Skipped {
		n += c
	}
	if n != 3 {
		t.Fatalf("skipped %v", h.Skipped)
	}
}

// Replay equals incremental (PLAN.md §16): random commits over a few repos
// and shas, re-seen with other subjects, in random order.
func TestReplayEqualsIncremental(t *testing.T) {
	for seed := range 20 {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			r := rand.New(rand.NewPCG(uint64(seed), 3))
			h := projtest.New(t, projector.New())
			for range 60 {
				repo := fmt.Sprint("r", r.IntN(3))
				sha := fmt.Sprint("s", r.IntN(10))
				at := t0.Add(time.Duration(r.IntN(600)) * time.Minute)
				files := []string{fmt.Sprint("f", r.IntN(4), ".go")}
				h.Append(commitDraft(t, repo, sha, fmt.Sprint("subject ", r.IntN(5)), at, files))
			}
			incremental := h.Dump("commits")
			h.Rebuild()
			if rebuilt := h.Dump("commits"); !reflect.DeepEqual(incremental, rebuilt) {
				t.Fatalf("rebuild differs:\n%v\n%v", incremental, rebuilt)
			}
		})
	}
}
