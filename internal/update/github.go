package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	selfupdate "github.com/creativeprojects/go-selfupdate"

	"github.com/thegoldenmule/tally/internal/runtime/egress"
)

// githubSource reads GitHub Releases through the REST API and downloads
// assets by their browser download URL, all through the egress client.
// (go-selfupdate's own GitHubSource uses http.DefaultClient for downloads,
// which would bypass the allowlist.)
type githubSource struct {
	spec, owner, repo string
	apiBase           string
	rules             []egress.AllowRule
	client            *http.Client
	userAgent         string
	assets            assetTable
}

// newGitHubSource builds the source. extraHosts are additional allowed
// hosts (tests point apiBase at a loopback server).
func newGitHubSource(spec, owner, repo, apiBase string, extraHosts []string, o SourceOptions) *githubSource {
	var rules []egress.AllowRule
	for _, h := range append(append([]string(nil), GitHubHosts...), extraHosts...) {
		rules = append(rules, egress.AllowRule{Source: EgressSource, Host: h})
	}
	return &githubSource{
		spec: spec, owner: owner, repo: repo, apiBase: apiBase,
		rules: rules, client: o.NewClient(rules), userAgent: o.UserAgent,
	}
}

func (s *githubSource) String() string            { return s.spec }
func (s *githubSource) Rules() []egress.AllowRule { return append([]egress.AllowRule(nil), s.rules...) }
func (s *githubSource) Repository() selfupdate.Repository {
	return selfupdate.NewRepositorySlug(s.owner, s.repo)
}

type ghRelease struct {
	ID          int64     `json:"id"`
	TagName     string    `json:"tag_name"`
	Name        string    `json:"name"`
	Body        string    `json:"body"`
	Draft       bool      `json:"draft"`
	Prerelease  bool      `json:"prerelease"`
	PublishedAt time.Time `json:"published_at"`
	HTMLURL     string    `json:"html_url"`
	Assets      []struct {
		ID                 int64  `json:"id"`
		Name               string `json:"name"`
		Size               int    `json:"size"`
		BrowserDownloadURL string `json:"browser_download_url"`
	} `json:"assets"`
}

// ListReleases implements selfupdate.Source with one metadata request:
// GET /repos/{owner}/{repo}/releases?per_page=30 (newest first).
func (s *githubSource) ListReleases(ctx context.Context, _ selfupdate.Repository) ([]selfupdate.SourceRelease, error) {
	u := fmt.Sprintf("%s/repos/%s/%s/releases?per_page=30", s.apiBase, s.owner, s.repo)
	body, err := httpGet(ctx, s.client, u, "application/vnd.github+json", s.userAgent)
	if err != nil {
		var st *HTTPStatusError
		if errors.As(err, &st) && st.Status == http.StatusNotFound {
			return nil, nil // no repo or no releases yet
		}
		return nil, err
	}
	defer body.Close()
	var rels []ghRelease
	if err := json.NewDecoder(io.LimitReader(body, 8<<20)).Decode(&rels); err != nil {
		return nil, fmt.Errorf("update: github releases: %w", err)
	}
	out := make([]selfupdate.SourceRelease, 0, len(rels))
	for _, r := range rels {
		ri := &relInfo{
			id: r.ID, tag: r.TagName, name: r.Name, notes: r.Body, url: r.HTMLURL,
			draft: r.Draft, prerelease: r.Prerelease, publishedAt: r.PublishedAt,
		}
		for _, a := range r.Assets {
			ri.assets = append(ri.assets, &assetInfo{id: a.ID, name: a.Name, size: a.Size, url: a.BrowserDownloadURL})
			s.assets.put(a.ID, a.BrowserDownloadURL)
		}
		out = append(out, ri)
	}
	return out, nil
}

// DownloadReleaseAsset implements selfupdate.Source.
func (s *githubSource) DownloadReleaseAsset(ctx context.Context, _ *selfupdate.Release, assetID int64) (io.ReadCloser, error) {
	u, err := s.assets.get(assetID)
	if err != nil {
		return nil, err
	}
	rc, err := httpGet(ctx, s.client, u, "application/octet-stream", s.userAgent)
	if err != nil {
		return nil, err
	}
	return capped(rc), nil
}
