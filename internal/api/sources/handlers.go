package sources

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/thegoldenmule/tally/internal/api/apitypes"
	"github.com/thegoldenmule/tally/internal/events"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/projections/repos"
	"github.com/thegoldenmule/tally/internal/store/db"
)

func (h *handlers) now() time.Time {
	if h.d.Now != nil {
		return h.d.Now()
	}
	return time.Now()
}

// NormalizeHosts lower-cases, trims and de-duplicates host names, and
// rejects anything that is not a bare host name or a *.suffix pattern.
func NormalizeHosts(in []string) ([]string, error) {
	out := []string{}
	for _, h := range in {
		h = strings.ToLower(strings.TrimSpace(h))
		if h == "" {
			continue
		}
		bare, wildcard := strings.CutPrefix(h, "*.")
		if bare == "" || strings.ContainsAny(bare, "/:@?#*[] \\") || strings.Contains(bare, "..") ||
			strings.HasPrefix(bare, ".") || strings.HasSuffix(bare, ".") {
			return nil, Invalid(fmt.Sprintf("approved_hosts: %q is not a host name", h))
		}
		if wildcard && publicSuffixLike(bare) {
			return nil, Invalid(fmt.Sprintf("approved_hosts: %q is too broad; a wildcard needs a registered domain (*.example.com)", h))
		}
		if !slices.Contains(out, h) {
			out = append(out, h)
		}
	}
	return out, nil
}

// secondLevel are common second-level labels under country-code TLDs that
// act as public suffixes (co.uk, com.au, ne.jp, …).
var secondLevel = map[string]bool{
	"co": true, "com": true, "net": true, "org": true, "gov": true, "edu": true, "ac": true,
	"ne": true, "or": true, "go": true, "gob": true, "nic": true, "mil": true,
}

// publicSuffixLike reports whether a wildcard remainder is a TLD or a
// public suffix: fewer than two labels (*.com), or a common second-level
// label under a two-letter TLD (*.co.uk). Without a public-suffix list this
// errs on the side of refusing.
func publicSuffixLike(rest string) bool {
	labels := strings.Split(rest, ".")
	if len(labels) < 2 {
		return true
	}
	return len(labels) == 2 && len(labels[1]) == 2 && secondLevel[labels[0]]
}

// apiErr maps adapter errors onto problem responses.
func apiErr(err error, what string) error {
	var inv *InvalidError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &inv):
		return huma.Error422UnprocessableEntity(inv.Msg)
	case errors.Is(err, ErrNotFound):
		return huma.Error404NotFound(what + " not found")
	}
	return err
}

func (h *handlers) calendar(ctx context.Context, id string) (model.CalendarSource, error) {
	srcs, err := h.d.Calendars.List(ctx)
	if err != nil {
		return model.CalendarSource{}, err
	}
	for _, s := range srcs {
		if s.ID == id {
			return s, nil
		}
	}
	return model.CalendarSource{}, huma.Error404NotFound("calendar source " + id + " not found")
}

func (h *handlers) listCalendars(ctx context.Context, _ *struct{}) (*CalendarsOutput, error) {
	if h.d.Calendars == nil {
		return nil, apitypes.NotImplemented("listCalendars")
	}
	srcs, err := h.d.Calendars.List(ctx)
	if err != nil {
		return nil, err
	}
	if srcs == nil {
		srcs = []model.CalendarSource{}
	}
	return &CalendarsOutput{Body: srcs}, nil
}

func (h *handlers) addCalendar(ctx context.Context, in *CalendarSourceInput) (*CalendarOutput, error) {
	if h.d.Calendars == nil {
		return nil, apitypes.NotImplemented("addCalendar")
	}
	b := in.Body
	var err error
	if b.ApprovedHosts, err = NormalizeHosts(b.ApprovedHosts); err != nil {
		return nil, apiErr(err, "")
	}
	b.DisplayName = strings.TrimSpace(b.DisplayName)
	if b.DisplayName == "" {
		return nil, huma.Error422UnprocessableEntity("display_name: must not be empty")
	}
	id, err := h.d.Calendars.Add(ctx, b)
	if err != nil {
		return nil, apiErr(err, "")
	}
	s, err := h.calendar(ctx, id)
	if err != nil {
		return nil, err
	}
	return &CalendarOutput{Body: s}, nil
}

func (h *handlers) testCalendar(ctx context.Context, in *CalendarSourceInput) (*CalendarTestOutput, error) {
	if h.d.Calendars == nil {
		return nil, apitypes.NotImplemented("testCalendar")
	}
	b := in.Body
	var err error
	if b.ApprovedHosts, err = NormalizeHosts(b.ApprovedHosts); err != nil {
		return nil, apiErr(err, "")
	}
	res, err := h.d.Calendars.Test(ctx, b)
	if err != nil {
		return nil, apiErr(err, "")
	}
	if res.HostsNeedingApproval == nil {
		res.HostsNeedingApproval = []string{}
	}
	return &CalendarTestOutput{Body: res}, nil
}

func (h *handlers) syncCalendar(ctx context.Context, in *IDInput) (*CalendarOutput, error) {
	if h.d.Calendars == nil {
		return nil, apitypes.NotImplemented("syncCalendar")
	}
	if _, err := h.calendar(ctx, in.ID); err != nil {
		return nil, err
	}
	if err := h.d.Calendars.Sync(ctx, in.ID); err != nil {
		return nil, apiErr(err, "calendar source "+in.ID)
	}
	s, err := h.calendar(ctx, in.ID)
	if err != nil {
		return nil, err
	}
	return &CalendarOutput{Body: s}, nil
}

func (h *handlers) patchCalendar(ctx context.Context, in *CalendarPatchInput) (*CalendarOutput, error) {
	if h.d.Calendars == nil {
		return nil, apitypes.NotImplemented("patchCalendar")
	}
	cur, err := h.calendar(ctx, in.ID)
	if err != nil {
		return nil, err
	}
	name, hosts := cur.DisplayName, slices.Clone(cur.ApprovedHosts)
	if in.Body.DisplayName != nil {
		if name = strings.TrimSpace(*in.Body.DisplayName); name == "" {
			return nil, huma.Error422UnprocessableEntity("display_name: must not be empty")
		}
	}
	if in.Body.ApprovedHosts != nil {
		if hosts, err = NormalizeHosts(*in.Body.ApprovedHosts); err != nil {
			return nil, apiErr(err, "")
		}
	}
	allowPrivate := cur.AllowPrivate
	if in.Body.AllowPrivate != nil {
		allowPrivate = *in.Body.AllowPrivate
	}
	if err := h.d.Calendars.Update(ctx, in.ID, name, hosts, allowPrivate); err != nil {
		return nil, apiErr(err, "calendar source "+in.ID)
	}
	s, err := h.calendar(ctx, in.ID)
	if err != nil {
		return nil, err
	}
	return &CalendarOutput{Body: s}, nil
}

func (h *handlers) removeCalendar(ctx context.Context, in *IDInput) (*struct{}, error) {
	if h.d.Calendars == nil {
		return nil, apitypes.NotImplemented("removeCalendar")
	}
	if err := h.d.Calendars.Remove(ctx, in.ID); err != nil {
		return nil, apiErr(err, "calendar source "+in.ID)
	}
	return nil, nil
}

func (h *handlers) listRepos(ctx context.Context, _ *struct{}) (*ReposOutput, error) {
	if h.d.Read == nil {
		return nil, apitypes.NotImplemented("listRepos")
	}
	links, err := db.New(h.d.Read).CurrentWorktreeLinks(ctx)
	if err != nil {
		return nil, err
	}
	rs, err := repos.List(ctx, h.d.Read)
	if err != nil {
		return nil, err
	}
	parents := make(map[string]db.CurrentWorktreeLinksRow, len(links))
	for _, l := range links {
		parents[l.WorktreeRepoID] = l
	}
	list := make([]ListedRepo, 0, len(rs))
	for _, r := range rs {
		list = append(list, ListedRepo{Repo: r, MainRepoID: parents[r.ID].MainRepoID, MainRoot: parents[r.ID].MainRoot})
	}
	return &ReposOutput{Body: list}, nil
}

func (h *handlers) repo(ctx context.Context, id string) (model.Repo, error) {
	rs, err := repos.List(ctx, h.d.Read)
	if err != nil {
		return model.Repo{}, err
	}
	for _, r := range rs {
		if r.ID == id {
			return r, nil
		}
	}
	return model.Repo{}, huma.Error404NotFound("repo " + id + " not found")
}

func (h *handlers) patchRepo(ctx context.Context, in *RepoPatchInput) (*RepoOutput, error) {
	if h.d.Read == nil || h.d.Appender == nil {
		return nil, apitypes.NotImplemented("patchRepo")
	}
	r, err := h.repo(ctx, in.ID)
	if err != nil {
		return nil, err
	}
	if in.Body.Ignored != nil && *in.Body.Ignored != r.Ignored {
		d, err := events.NewDraft(events.RepoStream(r.ID), events.RepoUpdatedV1{Ignored: *in.Body.Ignored},
			events.Meta{OccurredAt: h.now().UTC(), Source: events.SourceUser, Actor: events.ActorFrom(ctx)})
		if err != nil {
			return nil, err
		}
		if _, err := h.d.Appender.Append(ctx, []events.Draft{d}); err != nil {
			return nil, err
		}
		if r, err = h.repo(ctx, in.ID); err != nil {
			return nil, err
		}
	}
	return &RepoOutput{Body: r}, nil
}
