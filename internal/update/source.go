package update

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"time"

	selfupdate "github.com/creativeprojects/go-selfupdate"

	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/runtime/egress"
)

// DefaultSource is the update source baked in at build time (PLAN.md §12.5):
// -ldflags "-X github.com/thegoldenmule/tally/internal/update.DefaultSource=github://<owner>/<repo>".
// Dev builds, snapshots and builds made before the repo owner is set keep
// "off", so nothing contacts the network until there is a real release. It
// is the default of the update.source setting
// (model.DefaultSettings(update.DefaultSource)).
var DefaultSource = model.UpdateSourceOff

// EgressSource is the Source name of the update source's egress rules.
const EgressSource = "update"

// GitHubHosts are the hosts a github:// source talks to (PLAN.md §10.6):
// the REST API for release metadata, github.com for the browser download
// URL of each asset, and the CDN it redirects to. Verified 2026-11-03: a
// release asset download (github.com/<o>/<r>/releases/download/...) and an
// API asset download both answer 302 to release-assets.githubusercontent.com;
// objects.githubusercontent.com is the CDN host GitHub used before 2025 and
// is kept for older redirects.
var GitHubHosts = []string{
	"api.github.com",
	"github.com",
	"release-assets.githubusercontent.com",
	"objects.githubusercontent.com",
}

// ErrDisabled is returned when update.source is "off".
var ErrDisabled = errors.New("update: updates are disabled (update.source is off)")

// Source is a place releases come from: a go-selfupdate source plus the
// egress rules it needs. Build one with [ParseSource].
type Source interface {
	selfupdate.Source
	// String returns the update.source value the source was parsed from.
	String() string
	// Rules are the egress allow rules of the source (empty for file://).
	Rules() []egress.AllowRule
	// Repository is the go-selfupdate repository argument for this source.
	Repository() selfupdate.Repository
}

// SourceOptions configures [ParseSource].
type SourceOptions struct {
	// UserAgent is sent with every request; default "tally".
	// The daemon passes "tally/<version>" (PLAN.md §10.6).
	UserAgent string
	// NewClient builds the HTTP client from the source's rules; default
	// egress.New. Tests may wrap it, never bypass it.
	NewClient func([]egress.AllowRule) *http.Client
}

func (o SourceOptions) withDefaults() SourceOptions {
	if o.UserAgent == "" {
		o.UserAgent = "tally"
	}
	if o.NewClient == nil {
		o.NewClient = egress.New
	}
	return o
}

// ParseSource parses an update.source value: github://owner/repo,
// https://host/path/ (see [Index] for the layout), file:///abs/dir (same
// layout; releases.json optional) or "off" ([ErrDisabled]).
func ParseSource(spec string, o SourceOptions) (Source, error) {
	o = o.withDefaults()
	if spec == "" || spec == model.UpdateSourceOff {
		return nil, ErrDisabled
	}
	u, err := url.Parse(spec)
	if err != nil {
		return nil, fmt.Errorf("update: source %q: %w", spec, err)
	}
	switch u.Scheme {
	case "github":
		parts := strings.Split(strings.Trim(u.Host+u.Path, "/"), "/")
		if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
			return nil, fmt.Errorf("update: source %q: want github://owner/repo", spec)
		}
		return newGitHubSource(spec, parts[0], parts[1], "https://api.github.com", nil, o), nil
	case "https":
		if u.Host == "" {
			return nil, fmt.Errorf("update: source %q: missing host", spec)
		}
		return newHTTPSource(spec, u, nil, o), nil
	case "file":
		p, err := fileURLPath(u)
		if err != nil {
			return nil, fmt.Errorf("update: source %q: %w", spec, err)
		}
		return newFileSource(spec, p), nil
	default:
		return nil, fmt.Errorf("update: source %q: scheme must be github, https or file (or the value off)", spec)
	}
}

// fileURLPath converts file:///abs/dir (and file:///C:/dir on Windows) to a
// local path.
func fileURLPath(u *url.URL) (string, error) {
	if u.Host != "" && u.Host != "localhost" {
		return "", fmt.Errorf("file URL must not name a host")
	}
	p := u.Path
	if p == "" {
		return "", fmt.Errorf("missing path")
	}
	// file:///C:/dir has Path "/C:/dir".
	if len(p) >= 3 && p[0] == '/' && p[2] == ':' {
		p = p[1:]
	}
	p = filepath.FromSlash(p)
	if !filepath.IsAbs(p) {
		return "", fmt.Errorf("path %q is not absolute", p)
	}
	return p, nil
}

// FileURL returns the file:// update.source value for the absolute
// directory dir.
func FileURL(dir string) string {
	p := filepath.ToSlash(dir)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p // Windows drive path
	}
	return (&url.URL{Scheme: "file", Path: p}).String()
}

// --- release and asset values shared by all sources ---

type relInfo struct {
	id          int64
	tag         string
	name        string
	notes       string
	url         string
	draft       bool
	prerelease  bool
	publishedAt time.Time
	assets      []selfupdate.SourceAsset
}

func (r *relInfo) GetID() int64                        { return r.id }
func (r *relInfo) GetTagName() string                  { return r.tag }
func (r *relInfo) GetDraft() bool                      { return r.draft }
func (r *relInfo) GetPrerelease() bool                 { return r.prerelease }
func (r *relInfo) GetPublishedAt() time.Time           { return r.publishedAt }
func (r *relInfo) GetReleaseNotes() string             { return r.notes }
func (r *relInfo) GetName() string                     { return r.name }
func (r *relInfo) GetURL() string                      { return r.url }
func (r *relInfo) GetAssets() []selfupdate.SourceAsset { return r.assets }

type assetInfo struct {
	id   int64
	name string
	size int
	url  string
}

func (a *assetInfo) GetID() int64                  { return a.id }
func (a *assetInfo) GetName() string               { return a.name }
func (a *assetInfo) GetSize() int                  { return a.size }
func (a *assetInfo) GetBrowserDownloadURL() string { return a.url }

// assetTable remembers where each listed asset id lives, so
// DownloadReleaseAsset can serve the archive and the validation chain.
type assetTable struct {
	mu   sync.Mutex
	locs map[int64]string
}

func (t *assetTable) put(id int64, loc string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.locs == nil {
		t.locs = map[int64]string{}
	}
	t.locs[id] = loc
}

func (t *assetTable) get(id int64) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	loc, ok := t.locs[id]
	if !ok {
		return "", fmt.Errorf("update: asset %d: %w", id, selfupdate.ErrAssetNotFound)
	}
	return loc, nil
}

// httpGet fetches u with c and returns the body of a 200 response.
func httpGet(ctx context.Context, c *http.Client, u, accept, userAgent string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, http.NoBody)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	res, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
		res.Body.Close()
		return nil, &HTTPStatusError{URL: redactURL(u), Status: res.StatusCode}
	}
	return res.Body, nil
}

// HTTPStatusError is a non-200 answer from an update source.
type HTTPStatusError struct {
	URL    string
	Status int
}

// Error names the URL and the status code.
func (e *HTTPStatusError) Error() string {
	return fmt.Sprintf("update: GET %s: HTTP %d", e.URL, e.Status)
}

// redactURL drops the query string (signed CDN URLs carry tokens).
func redactURL(u string) string {
	if i := strings.IndexByte(u, '?'); i >= 0 {
		return u[:i]
	}
	return u
}

// limitedReadCloser caps downloads so a hostile source cannot exhaust memory
// (go-selfupdate reads assets into memory).
type limitedReadCloser struct {
	io.Reader
	io.Closer
}

// MaxAssetSize is the largest asset any source will download (256 MiB).
const MaxAssetSize = 256 << 20

func capped(rc io.ReadCloser) io.ReadCloser {
	return limitedReadCloser{Reader: io.LimitReader(rc, MaxAssetSize), Closer: rc}
}
