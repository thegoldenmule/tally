// Package calsvc adapts the calendar package (WP F) to the Sources API's
// sources.Calendars (WP K). The API slice cannot import the calendar
// package itself (calendar → app → api would cycle), so the composition
// root builds a [Service] and hands it to sources.Deps.
//
// Secrets (ICS URLs, file paths, CalDAV credentials) go from the request
// body straight to calendar.Manager, which keeps them in the keyring; they
// never appear in results or errors.
package calsvc

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"tally/internal/api/sources"
	"tally/internal/model"
	"tally/internal/runtime/egress"
	"tally/internal/sources/calendar"
)

// TestTimeout bounds one test fetch, every redirect probe included.
const TestTimeout = 30 * time.Second

// maxRedirectProbes bounds how many unapproved redirect hosts one test
// collects: each refused host is allowed for the next probe, so the whole
// redirect chain is reported at once.
const maxRedirectProbes = 5

// testSourceID names test fetches in egress errors and logs.
const testSourceID = "test"

// Poller is what the service needs from the calendar poller
// (*calendar.Poller implements it).
type Poller interface {
	SyncSource(ctx context.Context, id string) error
	Refresh()
}

// Service implements sources.Calendars over the calendar package.
type Service struct {
	// Manager stores secrets and appends calendar.source_* events. Required.
	Manager *calendar.Manager
	// Repo reads the calendar projection (read pool). Required.
	Repo calendar.Repo
	// Poller syncs sources; nil skips syncs and refreshes.
	Poller Poller
	// NewClient builds the egress client of a test fetch (default
	// egress.New); tests use loopback servers through it.
	NewClient func([]egress.AllowRule) *http.Client
	// Emails returns identity.emails (RSVP matching).
	Emails func() []string
	// Location returns the zone for floating times and all-day dates
	// (default time.Local).
	Location func() *time.Location
	// Now is the clock (default time.Now).
	Now func() time.Time
}

var _ sources.Calendars = (*Service)(nil)

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// List implements sources.Calendars.
func (s *Service) List(ctx context.Context) ([]model.CalendarSource, error) {
	srcs, err := s.Repo.Sources(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]model.CalendarSource, 0, len(srcs))
	for _, src := range srcs {
		v := src.CalendarSource
		if v.ApprovedHosts == nil {
			v.ApprovedHosts = []string{}
		}
		out = append(out, v)
	}
	return out, nil
}

func (s *Service) source(ctx context.Context, id string) (calendar.Source, error) {
	srcs, err := s.Repo.Sources(ctx)
	if err != nil {
		return calendar.Source{}, err
	}
	for _, src := range srcs {
		if src.ID == id {
			return src, nil
		}
	}
	return calendar.Source{}, sources.ErrNotFound
}

// HostOf returns the lower-case host of an http(s) or webcal(s) URL, or "".
func HostOf(raw string) string {
	raw = strings.TrimSpace(raw)
	low := strings.ToLower(raw)
	for _, p := range []string{"webcals://", "webcal://"} {
		if strings.HasPrefix(low, p) {
			raw = "https://" + raw[len(p):]
		}
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

// Secret validates a request body and returns the source's secret and host:
// the URL (ics_url), the file path (ics_file, no host) or the encoded
// CalDAV credentials.
func Secret(b sources.CalendarSourceBody) (secret, host string, err error) {
	switch b.Kind {
	case model.CalendarICSURL:
		if host = HostOf(b.URL); host == "" {
			return "", "", sources.Invalid("url: enter an https:// or webcal:// address")
		}
		return strings.TrimSpace(b.URL), host, nil
	case model.CalendarICSFile:
		if strings.TrimSpace(b.Path) == "" {
			return "", "", sources.Invalid("path: enter the .ics file's path")
		}
		return strings.TrimSpace(b.Path), "", nil
	case model.CalendarCalDAV:
		if host = HostOf(b.URL); host == "" {
			return "", "", sources.Invalid("url: enter the CalDAV server's https:// address")
		}
		if b.Username == "" || b.Password == "" {
			return "", "", sources.Invalid("username and password are required (an app-specific password for iCloud)")
		}
		return calendar.CalDAVSecret{URL: strings.TrimSpace(b.URL), Username: b.Username, Password: b.Password}.Encode(), host, nil
	}
	return "", "", sources.Invalid("kind: unknown source kind")
}

// Add implements sources.Calendars.
func (s *Service) Add(ctx context.Context, b sources.CalendarSourceBody) (string, error) {
	secret, _, err := Secret(b)
	if err != nil {
		return "", err
	}
	id, err := s.Manager.Add(ctx, calendar.SourceSpec{Kind: b.Kind, DisplayName: b.DisplayName, Secret: secret,
		ApprovedHosts: b.ApprovedHosts})
	if err != nil {
		return "", err
	}
	s.refresh()
	return id, nil
}

// Update implements sources.Calendars. The secret is kept.
func (s *Service) Update(ctx context.Context, id, displayName string, approvedHosts []string) error {
	cur, err := s.source(ctx, id)
	if err != nil {
		return err
	}
	if err := s.Manager.Update(ctx, cur, calendar.SourceSpec{Kind: cur.Kind, DisplayName: displayName, ApprovedHosts: approvedHosts}); err != nil {
		return err
	}
	s.refresh()
	return nil
}

// Remove implements sources.Calendars.
func (s *Service) Remove(ctx context.Context, id string) error {
	cur, err := s.source(ctx, id)
	if err != nil {
		return err
	}
	if err := s.Manager.Remove(ctx, cur); err != nil && !errors.Is(err, calendar.ErrSecretNotFound) {
		return err
	}
	s.refresh()
	return nil
}

// Sync implements sources.Calendars: the outcome is in the source's
// last_sync_at/last_error.
func (s *Service) Sync(ctx context.Context, id string) error {
	if _, err := s.source(ctx, id); err != nil {
		return err
	}
	if s.Poller != nil {
		_ = s.Poller.SyncSource(ctx, id)
	}
	return nil
}

func (s *Service) refresh() {
	if s.Poller != nil {
		s.Poller.Refresh()
	}
}

// Test implements sources.Calendars: it fetches the source through the
// egress client with exactly the rules it would have once saved (its own
// host plus b.ApprovedHosts) and expands the window. A redirect to another
// host is refused by egress; that host is reported in
// HostsNeedingApproval, and probing continues past it so a whole redirect
// chain is reported at once.
func (s *Service) Test(ctx context.Context, b sources.CalendarSourceBody) (sources.CalendarTestResult, error) {
	res := sources.CalendarTestResult{HostsNeedingApproval: []string{}}
	secret, host, err := Secret(b)
	if err != nil {
		return res, err
	}
	ctx, cancel := context.WithTimeout(ctx, TestTimeout)
	defer cancel()
	newClient := s.NewClient
	if newClient == nil {
		newClient = egress.New
	}
	allowed := slices.Clone(b.ApprovedHosts)
	w := calendar.WindowAt(s.now())
	var feed calendar.Feed
	for range maxRedirectProbes + 1 {
		client := newClient(calendar.Rules(testSourceID, host, allowed))
		var f calendar.Fetcher
		switch b.Kind {
		case model.CalendarICSURL:
			f = calendar.NewICSURLFetcher(client, secret)
		case model.CalendarICSFile:
			f = calendar.FileFetcher{Path: secret}
		case model.CalendarCalDAV:
			c, perr := calendar.ParseCalDAVSecret(secret)
			if perr != nil {
				return res, sources.Invalid(perr.Error())
			}
			f = calendar.NewCalDAVFetcher(client, c, s.now)
		}
		feed, err = f.Fetch(ctx, w)
		var be *egress.BlockedError
		if err == nil || !errors.As(err, &be) || be.Reason != egress.ReasonHostNotAllowed {
			break
		}
		blocked := strings.ToLower(be.Host)
		if blocked == "" || blocked == host || slices.Contains(allowed, blocked) {
			break
		}
		res.HostsNeedingApproval = append(res.HostsNeedingApproval, blocked)
		allowed = append(allowed, blocked)
	}
	if len(res.HostsNeedingApproval) > 0 {
		res.Error = "the server redirects to " + strings.Join(res.HostsNeedingApproval, ", ") +
			"; approve the host to allow it for this source"
		return res, nil
	}
	if err != nil {
		res.Error = err.Error()
		return res, nil
	}
	opt := calendar.ExpandOptions{SourceID: testSourceID, Window: w, Location: time.Local}
	if s.Emails != nil {
		opt.Emails = s.Emails()
	}
	if s.Location != nil {
		opt.Location = s.Location()
	}
	keys := map[string]bool{}
	for _, doc := range feed.Docs {
		r, err := calendar.Expand(doc, opt)
		if err != nil {
			res.Error = err.Error()
			return res, nil
		}
		for _, o := range r.Occurrences {
			keys[o.OccurrenceKey] = true
		}
	}
	res.OK, res.Occurrences = true, len(keys)
	return res, nil
}
