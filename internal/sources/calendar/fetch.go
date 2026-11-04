package calendar

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/runtime/egress"
)

// maxICSBytes bounds one downloaded or read ICS document.
const maxICSBytes = 64 << 20

// Feed is the raw calendar data of one fetch: one or more ICS documents.
type Feed struct {
	Docs [][]byte
	// NotModified is true when the server said so and Docs are the cached
	// documents of the previous fetch (the window may have moved, so they are
	// expanded again either way).
	NotModified bool
}

// Fetcher retrieves a source's calendar data. Implementations keep their own
// validators and caches and must never put a secret in an error.
type Fetcher interface {
	Fetch(ctx context.Context, w Window) (Feed, error)
}

// scrub removes the request URL from net/http errors: for ICS sources the URL
// is a secret and must not reach logs, events or the UI.
//
// It also removes the path from *fs.PathError: for ics_file sources the file
// path is the secret.
func scrub(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		return fmt.Errorf("%s request failed: %w", strings.ToLower(ue.Op), ue.Err)
	}
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return fmt.Errorf("%s failed: %w", pe.Op, pe.Err)
	}
	return err
}

// hostOf returns the host (without port) of a raw URL, or "" if unparsable.
// webcal:// is read as https://.
func hostOf(raw string) string {
	u, err := url.Parse(normalizeURL(raw))
	if err != nil {
		return ""
	}
	return u.Hostname()
}

// normalizeURL maps webcal(s):// to https:// (http for loopback hosts is left to egress).
func normalizeURL(raw string) string {
	raw = strings.TrimSpace(raw)
	low := strings.ToLower(raw)
	switch {
	case strings.HasPrefix(low, "webcals://"):
		return "https://" + raw[len("webcals://"):]
	case strings.HasPrefix(low, "webcal://"):
		return "https://" + raw[len("webcal://"):]
	}
	return raw
}

// Rules returns the egress rules of a source: its own host plus every
// approved host (PLAN.md §10.6). allowPrivate (the user's per-source
// opt-in, CCR K-1) sets egress.AllowRule.AllowPrivate on the source's own
// host rule only: approved redirect hosts and the iCloud wildcard never
// get it.
func Rules(sourceID, host string, approved []string, allowPrivate bool) []egress.AllowRule {
	var rules []egress.AllowRule
	src := "calendar:" + sourceID
	if host != "" {
		rules = append(rules, egress.AllowRule{Source: src, Host: host, AllowPrivate: allowPrivate})
		if strings.HasSuffix(host, ".icloud.com") {
			// Discovery hands out per-account pNN-caldav hosts.
			rules = append(rules, egress.AllowRule{Source: src, Host: "*.icloud.com"})
		}
	}
	for _, h := range approved {
		if h != "" {
			rules = append(rules, egress.AllowRule{Source: src, Host: h})
		}
	}
	return rules
}

// ICSURLFetcher polls an ICS URL with a conditional GET (ETag and
// If-Modified-Since). The URL is a secret: it is never logged or returned in
// errors. The last body is cached in memory so a 304 can still be re-expanded
// as the window moves.
type ICSURLFetcher struct {
	client *http.Client
	url    string

	mu       sync.Mutex
	etag     string
	modified string
	body     []byte
}

// NewICSURLFetcher returns a fetcher for rawURL using client (normally
// egress.New with [Rules]).
func NewICSURLFetcher(client *http.Client, rawURL string) *ICSURLFetcher {
	return &ICSURLFetcher{client: client, url: normalizeURL(rawURL)}
}

// Fetch implements [Fetcher].
func (f *ICSURLFetcher) Fetch(ctx context.Context, _ Window) (Feed, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.url, nil)
	if err != nil {
		return Feed{}, errors.New("calendar: the ICS URL is not valid")
	}
	req.Header.Set("Accept", "text/calendar, */*;q=0.1")
	if f.body != nil {
		if f.etag != "" {
			req.Header.Set("If-None-Match", f.etag)
		}
		if f.modified != "" {
			req.Header.Set("If-Modified-Since", f.modified)
		}
	}
	resp, err := f.client.Do(req)
	if err != nil {
		return Feed{}, scrub(err)
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == http.StatusNotModified && f.body != nil:
		return Feed{Docs: [][]byte{f.body}, NotModified: true}, nil
	case resp.StatusCode != http.StatusOK:
		return Feed{}, fmt.Errorf("calendar: server answered %s", resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxICSBytes+1))
	if err != nil {
		return Feed{}, scrub(err)
	}
	if len(body) > maxICSBytes {
		return Feed{}, errors.New("calendar: the ICS feed is too large")
	}
	f.body, f.etag, f.modified = body, resp.Header.Get("ETag"), resp.Header.Get("Last-Modified")
	return Feed{Docs: [][]byte{body}}, nil
}

// FileFetcher reads a local .ics file.
type FileFetcher struct{ Path string }

// Fetch implements [Fetcher].
func (f FileFetcher) Fetch(_ context.Context, _ Window) (Feed, error) {
	st, err := os.Stat(f.Path)
	if err != nil {
		return Feed{}, scrub(err)
	}
	if st.Size() > maxICSBytes {
		return Feed{}, errors.New("calendar: the ICS file is too large")
	}
	b, err := os.ReadFile(f.Path)
	if err != nil {
		return Feed{}, scrub(err)
	}
	return Feed{Docs: [][]byte{b}}, nil
}

// newFetcher builds the fetcher for src with its resolved secret.
func newFetcher(src Source, secret string, mkClient func([]egress.AllowRule) *http.Client) (Fetcher, string, error) {
	switch src.Kind {
	case model.CalendarICSURL:
		host := hostOf(secret)
		if host == "" {
			return nil, "", errors.New("calendar: the ICS URL is not valid")
		}
		return NewICSURLFetcher(mkClient(Rules(src.ID, host, src.ApprovedHosts, src.AllowPrivate)), secret), host, nil
	case model.CalendarICSFile:
		return FileFetcher{Path: secret}, "", nil
	case model.CalendarCalDAV:
		cfg, err := ParseCalDAVSecret(secret)
		if err != nil {
			return nil, "", err
		}
		host := hostOf(cfg.URL)
		return NewCalDAVFetcher(mkClient(Rules(src.ID, host, src.ApprovedHosts, src.AllowPrivate)), cfg, time.Now), host, nil
	}
	return nil, "", fmt.Errorf("calendar: unknown source kind %q", src.Kind)
}
