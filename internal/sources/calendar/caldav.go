package calendar

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/emersion/go-ical"
	"github.com/emersion/go-webdav"
	"github.com/emersion/go-webdav/caldav"
)

// CalDAVSecret is the secret stored for a CalDAV source (as JSON).
type CalDAVSecret struct {
	// URL is the server or calendar-home URL (https://caldav.fastmail.com,
	// https://caldav.icloud.com, https://cloud.example.com/remote.php/dav).
	URL      string `json:"url"`
	Username string `json:"username"`
	// Password is an app-specific password.
	Password string `json:"password"`
}

// Encode returns the JSON form stored in the [SecretStore].
func (s CalDAVSecret) Encode() string {
	b, _ := json.Marshal(s)
	return string(b)
}

// ParseCalDAVSecret decodes [CalDAVSecret.Encode] output.
func ParseCalDAVSecret(v string) (CalDAVSecret, error) {
	var s CalDAVSecret
	if err := json.Unmarshal([]byte(v), &s); err != nil || s.URL == "" {
		return CalDAVSecret{}, errors.New("calendar: the CalDAV credentials are not valid")
	}
	s.URL = normalizeURL(s.URL)
	return s, nil
}

// calDAVCacheTTL bounds how long unchanged calendars are served from the
// cache: recurring events can enter the moving window without any change on
// the server, so the data is refetched at least this often.
const calDAVCacheTTL = 6 * time.Hour

// CalDAVFetcher queries a CalDAV server: /.well-known/caldav discovery, then
// a time-range query over the window for every VEVENT calendar. It polls each
// calendar's change tag (CS getctag) and skips the query while it is unchanged.
// go-webdav has no sync-collection support, so there is none here either.
type CalDAVFetcher struct {
	http     webdav.HTTPClient
	probe    *http.Client // same transport, never follows redirects
	user     string
	pass     string
	base     *url.URL
	endpoint *url.URL // where discovery succeeded (after redirects)
	now      func() time.Time

	mu    sync.Mutex
	cc    *caldav.Client
	cals  []caldav.Calendar
	cache map[string]calCache
}

type calCache struct {
	ctag string
	docs [][]byte
	at   time.Time
}

// NewCalDAVFetcher returns a fetcher; client is normally egress.New with
// [Rules] (the egress client enforces https and the host allowlist, also for
// every redirect).
func NewCalDAVFetcher(client *http.Client, cfg CalDAVSecret, now func() time.Time) *CalDAVFetcher {
	u, _ := url.Parse(cfg.URL)
	if u == nil {
		u = &url.URL{}
	}
	probe := *client
	probe.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &CalDAVFetcher{
		http:  webdav.HTTPClientWithBasicAuth(client, cfg.Username, cfg.Password),
		probe: &probe, user: cfg.Username, pass: cfg.Password,
		base:  u,
		now:   now,
		cache: map[string]calCache{},
	}
}

// Fetch implements [Fetcher].
func (f *CalDAVFetcher) Fetch(ctx context.Context, w Window) (Feed, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.cc == nil {
		if err := f.discover(ctx); err != nil {
			return Feed{}, err
		}
	}
	var feed Feed
	allCached := true
	for _, cal := range f.cals {
		docs, cached, err := f.fetchCalendar(ctx, cal, w)
		if err != nil {
			f.cc, f.cals, f.endpoint = nil, nil, nil // rediscover next time
			return Feed{}, scrub(err)
		}
		allCached = allCached && cached
		feed.Docs = append(feed.Docs, docs...)
	}
	feed.NotModified = allCached
	return feed, nil
}

func (f *CalDAVFetcher) discover(ctx context.Context) error {
	endpoints := []string{f.base.String()}
	if p := f.base.Path; p == "" || p == "/" {
		// Servers publish their CalDAV root at /.well-known/caldav (RFC 6764).
		if wk, err := f.wellKnown(ctx); err == nil {
			endpoints = []string{wk, f.base.String()}
		}
	} else if wk, err := f.wellKnown(ctx); err == nil {
		endpoints = append(endpoints, wk)
	}
	var errs []error
	for _, ep := range slices.Compact(endpoints) {
		cc, cals, err := f.discoverAt(ctx, ep)
		if err == nil {
			f.cc, f.cals = cc, cals
			f.endpoint, _ = url.Parse(ep)
			return nil
		}
		errs = append(errs, scrub(err))
	}
	return fmt.Errorf("calendar: CalDAV discovery failed: %w", errors.Join(errs...))
}

func (f *CalDAVFetcher) discoverAt(ctx context.Context, endpoint string) (*caldav.Client, []caldav.Calendar, error) {
	cc, err := caldav.NewClient(f.http, endpoint)
	if err != nil {
		return nil, nil, err
	}
	principal, err := cc.FindCurrentUserPrincipal(ctx)
	if err != nil {
		return nil, nil, err
	}
	home, err := cc.FindCalendarHomeSet(ctx, principal)
	if err != nil {
		return nil, nil, err
	}
	all, err := cc.FindCalendars(ctx, home)
	if err != nil {
		return nil, nil, err
	}
	var cals []caldav.Calendar
	for _, c := range all {
		if len(c.SupportedComponentSet) == 0 || slices.Contains(c.SupportedComponentSet, "VEVENT") {
			cals = append(cals, c)
		}
	}
	if len(cals) == 0 {
		return nil, nil, errors.New("no calendars with events found")
	}
	return cc, cals, nil
}

// wellKnown asks /.well-known/caldav and returns the redirect target. The
// redirect is not followed here: the next request goes through the egress
// client, which applies the host allowlist (iCloud needs *.icloud.com).
func (f *CalDAVFetcher) wellKnown(ctx context.Context) (string, error) {
	u := *f.base
	u.Path, u.RawQuery = "/.well-known/caldav", ""
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "", err
	}
	req.SetBasicAuth(f.user, f.pass) // only ever sent to the configured host: the probe does not follow redirects
	resp, err := f.probe.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		loc, err := resp.Location()
		if err != nil {
			return "", err
		}
		return loc.String(), nil
	}
	return "", fmt.Errorf("no CalDAV redirect (%s)", resp.Status)
}

var ctagRe = regexp.MustCompile(`(?is)<[^>]*getctag[^>]*>\s*([^<]*?)\s*</`)

const ctagBody = `<?xml version="1.0" encoding="utf-8"?>
<d:propfind xmlns:d="DAV:" xmlns:cs="http://calendarserver.org/ns/"><d:prop><cs:getctag/></d:prop></d:propfind>`

// ctag returns the calendar's change tag, or "" if the server has none.
func (f *CalDAVFetcher) ctag(ctx context.Context, path string) string {
	u := *f.base
	if f.endpoint != nil {
		u = *f.endpoint // the discovered endpoint, which may be on another host
	}
	ref, err := url.Parse(path)
	if err != nil {
		return ""
	}
	target := u.ResolveReference(ref)
	req, err := http.NewRequestWithContext(ctx, "PROPFIND", target.String(), strings.NewReader(ctagBody))
	if err != nil {
		return ""
	}
	req.Header.Set("Depth", "0")
	req.Header.Set("Content-Type", "application/xml; charset=utf-8")
	resp, err := f.http.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusMultiStatus {
		return ""
	}
	if m := ctagRe.FindSubmatch(body); m != nil {
		return string(m[1])
	}
	return ""
}

func (f *CalDAVFetcher) fetchCalendar(ctx context.Context, cal caldav.Calendar, w Window) ([][]byte, bool, error) {
	now := f.now()
	tag := f.ctag(ctx, cal.Path)
	if c, ok := f.cache[cal.Path]; ok && tag != "" && tag == c.ctag && now.Sub(c.at) < calDAVCacheTTL {
		return c.docs, true, nil
	}
	q := &caldav.CalendarQuery{
		CompRequest: caldav.CalendarCompRequest{
			Name: "VCALENDAR", AllProps: true,
			Comps: []caldav.CalendarCompRequest{
				{Name: "VEVENT", AllProps: true, AllComps: true},
				{Name: "VTIMEZONE", AllProps: true, AllComps: true},
			},
		},
		CompFilter: caldav.CompFilter{Name: "VCALENDAR", Comps: []caldav.CompFilter{{Name: "VEVENT", Start: w.From, End: w.To}}},
	}
	objs, err := f.cc.QueryCalendar(ctx, cal.Path, q)
	if err != nil {
		return nil, false, err
	}
	var docs [][]byte
	for _, o := range objs {
		if o.Data == nil {
			continue
		}
		docs = append(docs, serializeComponent(o.Data.Component))
	}
	f.cache[cal.Path] = calCache{ctag: tag, docs: docs, at: now}
	return docs, false, nil
}

// serializeComponent writes a decoded component back to iCalendar text. The
// go-ical encoder insists on RFC-required properties (DTSTAMP, ...); servers
// and the expansion code are more lenient, so serialization is done here.
func serializeComponent(c *ical.Component) []byte {
	var b strings.Builder
	var write func(c *ical.Component)
	write = func(c *ical.Component) {
		b.WriteString("BEGIN:" + c.Name + "\r\n")
		names := make([]string, 0, len(c.Props))
		for n := range c.Props {
			names = append(names, n)
		}
		slices.Sort(names)
		for _, n := range names {
			for _, p := range c.Props[n] {
				b.WriteString(p.Name)
				pn := make([]string, 0, len(p.Params))
				for k := range p.Params {
					pn = append(pn, k)
				}
				slices.Sort(pn)
				for _, k := range pn {
					vals := make([]string, len(p.Params[k]))
					for i, v := range p.Params[k] {
						if strings.ContainsAny(v, ":;,") {
							v = `"` + v + `"`
						}
						vals[i] = v
					}
					b.WriteString(";" + k + "=" + strings.Join(vals, ","))
				}
				b.WriteString(":" + strings.NewReplacer("\r", "", "\n", `\n`).Replace(p.Value) + "\r\n")
			}
		}
		for _, ch := range c.Children {
			write(ch)
		}
		b.WriteString("END:" + c.Name + "\r\n")
	}
	write(c)
	return []byte(b.String())
}
