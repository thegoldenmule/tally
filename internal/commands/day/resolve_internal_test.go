package day

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/thegoldenmule/tally/internal/intervals"
	"github.com/thegoldenmule/tally/internal/model"
)

var t0 = time.Date(2026, 11, 3, 15, 0, 0, 0, time.UTC)

func iv(from, to time.Duration) intervals.Interval { return intervals.New(t0.Add(from), t0.Add(to)) }

// checkShares asserts that shares are n non-empty, ordered, disjoint parts
// that together are exactly free, and returns their lengths.
func checkShares(t *testing.T, free []intervals.Interval, shares [][]intervals.Interval, n int) []time.Duration {
	t.Helper()
	if len(shares) != n {
		t.Fatalf("%d shares, want %d", len(shares), n)
	}
	var all []intervals.Interval
	var lens []time.Duration
	var last time.Time
	for i, s := range shares {
		if intervals.Total(s) == 0 {
			t.Fatalf("share %d is empty: %v", i, shares)
		}
		if i > 0 && s[0].Start.Before(last) {
			t.Fatalf("share %d starts before share %d ends", i, i-1)
		}
		last = s[len(s)-1].End
		all = append(all, s...)
		lens = append(lens, intervals.Total(s))
	}
	if got := intervals.Union(all); !slices.Equal(got, intervals.Union(free)) || intervals.Total(all) != intervals.Total(free) {
		t.Fatalf("shares %v do not partition %v", shares, free)
	}
	return lens
}

// The reviewer's probes (PR #25): every share is non-empty, cuts land on
// whole minutes when that keeps the shares non-empty, and the free time is
// partitioned exactly.
func TestSplitEvenlyProbes(t *testing.T) {
	sec := time.Second
	cases := []struct {
		name string
		free []intervals.Interval
		n    int
		want []time.Duration // share lengths
	}{
		// 3 min starting at :50 s, three ways: cuts 60 s and 120 s in round
		// to the whole minutes 2:00 and 3:00.
		{"3 min at :50 s, 3 ways", []intervals.Interval{iv(50*sec, 230*sec)}, 3, []time.Duration{70 * sec, 60 * sec, 50 * sec}},
		// Five 90 s pieces a minute apart, four ways (112.5 s each).
		{"5 × 90 s, 4 ways", []intervals.Interval{iv(0, 90*sec), iv(150*sec, 240*sec), iv(300*sec, 390*sec), iv(450*sec, 540*sec), iv(600*sec, 690*sec)}, 4, nil},
		// Three 59 s pieces, two ways: the exact middle (88.5 s in) rounds to
		// a whole minute that keeps both halves non-empty.
		{"3 × 59 s, 2 ways", []intervals.Interval{iv(0, 59*sec), iv(60*sec, 119*sec), iv(120*sec, 179*sec)}, 2, nil},
		{"10 min, 3 ways", []intervals.Interval{iv(0, 10*time.Minute)}, 3, []time.Duration{3 * time.Minute, 4 * time.Minute, 3 * time.Minute}},
		// Under a minute, two ways: rounding would empty a share, so the cut is exact.
		{"40 s, 2 ways", []intervals.Interval{iv(10*sec, 50*sec)}, 2, []time.Duration{20 * sec, 20 * sec}},
		{"30 min, 2 ways", []intervals.Interval{iv(0, 30*time.Minute)}, 2, []time.Duration{15 * time.Minute, 15 * time.Minute}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			shares := splitEvenly(tc.free, tc.n)
			lens := checkShares(t, tc.free, shares, tc.n)
			if tc.want != nil && !slices.Equal(lens, tc.want) {
				t.Fatalf("lengths %v, want %v", lens, tc.want)
			}
			total := intervals.Total(tc.free)
			for i, l := range lens {
				// No share is more than a minute off the exact share.
				if d := l - total/time.Duration(tc.n); d > time.Minute || d < -time.Minute {
					t.Fatalf("share %d is %s, exact %s", i, l, total/time.Duration(tc.n))
				}
			}
		})
	}
}

func TestFindCandidateIsByValue(t *testing.T) {
	a := model.ConflictCandidate{Key: model.ProjectKey{ProjectID: "a"}, Seconds: 600}
	b := model.ConflictCandidate{Key: model.ProjectKey{ProjectID: "b", TaskID: "t", Billable: true}, RuleID: "r1", Seconds: 300}
	tie := model.ConflictCandidate{Key: b.Key, RuleID: "r2", Seconds: 300}
	listed := []model.ConflictCandidate{a, b}
	reordered := []model.ConflictCandidate{b, a} // the same conflict after live capture changed the seconds
	for _, cands := range [][]model.ConflictCandidate{listed, reordered} {
		if i := findCandidate(cands, b.Key, ""); cands[i].Key != b.Key {
			t.Fatalf("found %+v, want %+v", cands[i], b)
		}
	}
	if findCandidate(listed, model.ProjectKey{ProjectID: "b"}, "") != -1 { // billable and task are part of the key
		t.Fatal("a partial key matched")
	}
	withTie := []model.ConflictCandidate{a, b, tie}
	if findCandidate(withTie, b.Key, "") != -2 {
		t.Fatal("an ambiguous key matched one candidate")
	}
	if i := findCandidate(withTie, b.Key, "r2"); withTie[i].RuleID != "r2" {
		t.Fatalf("rule r2: %d", i)
	}
}

func TestGiveCandidateSelection(t *testing.T) {
	key := model.ProjectKey{ProjectID: "a"}
	first := model.ConflictCandidate{CandidateID: "first", Key: key, RuleID: "rule", Label: "First"}
	second := model.ConflictCandidate{CandidateID: "second", Key: key, RuleID: "rule", Label: "Second"}
	for _, candidates := range [][]model.ConflictCandidate{{first, second}, {second, first}} {
		for _, want := range candidates {
			i, err := giveCandidate(candidates, Resolution{CandidateID: want.CandidateID})
			if err != nil || candidates[i].Label != want.Label {
				t.Fatalf("select %s: got index %d, error %v", want.CandidateID, i, err)
			}
		}
	}

	// A key plus a rule is still ambiguous when both claims used that rule.
	candidates := []model.ConflictCandidate{first, second}
	var invalidErr *InvalidError
	if _, err := giveCandidate(candidates, Resolution{Key: &key, RuleID: first.RuleID}); !errors.As(err, &invalidErr) || invalidErr.Field != "candidate_id" {
		t.Fatalf("ambiguous legacy selector: %v", err)
	}
	candidates[1].RuleID = "other"
	if i, err := giveCandidate(candidates, Resolution{Key: &key, RuleID: "other"}); i != 1 || err != nil {
		t.Fatalf("unique legacy selector: got index %d, error %v", i, err)
	}
	// A stale ID cannot fall back to the accompanying, otherwise valid key.
	var conflictErr *ConflictError
	if _, err := giveCandidate(candidates, Resolution{CandidateID: "stale", Key: &key, RuleID: "other"}); !errors.As(err, &conflictErr) || conflictErr.Reason != ConflictPartyGone {
		t.Fatalf("stale candidate ID: %v", err)
	}
}
