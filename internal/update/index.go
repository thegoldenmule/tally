package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	selfupdate "github.com/creativeprojects/go-selfupdate"

	"github.com/thegoldenmule/tally/internal/runtime/egress"
)

// IndexFile is the release index of https:// and file:// sources.
const IndexFile = "releases.json"

// Index is the release index of a static update mirror. The layout of an
// https://host/path/ or file:///abs/dir source is GoReleaser's blob/upload
// layout, one directory per tag holding that release's dist files, plus
// this index at the root:
//
//	<base>/releases.json
//	<base>/v1.2.0/checksums.txt
//	<base>/v1.2.0/checksums.txt.minisig
//	<base>/v1.2.0/tally_1.2.0_darwin_arm64.tar.gz
//	…
//
// An https source requires releases.json (write it with [WriteIndex]); a
// file source reads it when present and otherwise scans the directories
// ([ScanDir]).
type Index struct {
	Releases []IndexRelease `json:"releases"`
}

// IndexRelease is one release of an [Index].
type IndexRelease struct {
	// Tag is the directory name and the release tag, e.g. "v1.2.0".
	Tag string `json:"tag"`
	// Name is the release title (default: Tag).
	Name string `json:"name,omitempty"`
	// Prerelease releases are installed only on the beta channel.
	Prerelease  bool      `json:"prerelease,omitempty"`
	PublishedAt time.Time `json:"published_at,omitzero"`
	Notes       string    `json:"notes,omitempty"`
	// Assets are the file names in the tag directory.
	Assets []string `json:"assets"`
}

// ScanDir builds an index from dir: every subdirectory that holds a
// checksums.txt is a release whose tag is the directory name. A tag with a
// semver pre-release part (v1.2.0-beta.1) is a pre-release. PublishedAt is
// the modification time of checksums.txt.
func ScanDir(dir string) (Index, error) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return Index{}, fmt.Errorf("update: scan %s: %w", dir, err)
	}
	var idx Index
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		rd := filepath.Join(dir, e.Name())
		st, err := os.Stat(filepath.Join(rd, ChecksumsFile))
		if err != nil {
			continue
		}
		files, err := os.ReadDir(rd)
		if err != nil {
			return Index{}, err
		}
		r := IndexRelease{Tag: e.Name(), PublishedAt: st.ModTime().UTC()}
		if v, ok := parseVersion(e.Name()); ok && len(v.pre) > 0 {
			r.Prerelease = true
		}
		for _, f := range files {
			if f.Type().IsRegular() {
				r.Assets = append(r.Assets, f.Name())
			}
		}
		slices.Sort(r.Assets)
		idx.Releases = append(idx.Releases, r)
	}
	return idx, nil
}

// WriteIndex scans dir with [ScanDir] and writes dir/releases.json.
func WriteIndex(dir string) error {
	idx, err := ScanDir(dir)
	if err != nil {
		return err
	}
	b, err := json.MarshalIndent(idx, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(dir, IndexFile), append(b, '\n'), 0o644)
}

func decodeIndex(r io.Reader) (Index, error) {
	var idx Index
	if err := json.NewDecoder(io.LimitReader(r, 8<<20)).Decode(&idx); err != nil {
		return Index{}, fmt.Errorf("update: %s: %w", IndexFile, err)
	}
	for _, rel := range idx.Releases {
		if !safeName(rel.Tag) {
			return Index{}, fmt.Errorf("update: %s: bad tag %q", IndexFile, rel.Tag)
		}
		for _, a := range rel.Assets {
			if !safeName(a) {
				return Index{}, fmt.Errorf("update: %s: bad asset name %q", IndexFile, a)
			}
		}
	}
	return idx, nil
}

// safeName rejects names that could leave the tag directory.
func safeName(s string) bool {
	return s != "" && s != "." && s != ".." && !strings.ContainsAny(s, `/\`) && !strings.Contains(s, "..")
}

// releases converts an index to go-selfupdate releases; loc maps (tag,
// asset) to the asset's location, which is recorded in t.
func (idx Index) releases(t *assetTable, loc func(tag, name string) string) []selfupdate.SourceRelease {
	out := make([]selfupdate.SourceRelease, 0, len(idx.Releases))
	var nextID int64
	for i, r := range idx.Releases {
		ri := &relInfo{
			id: int64(i + 1), tag: r.Tag, name: r.Name, notes: r.Notes,
			prerelease: r.Prerelease, publishedAt: r.PublishedAt,
		}
		if ri.name == "" {
			ri.name = r.Tag
		}
		for _, a := range r.Assets {
			nextID++
			l := loc(r.Tag, a)
			ri.assets = append(ri.assets, &assetInfo{id: nextID, name: a, url: l})
			t.put(nextID, l)
		}
		out = append(out, ri)
	}
	return out
}

// --- https:// ---

type httpSource struct {
	spec      string
	base      *url.URL
	rules     []egress.AllowRule
	client    *http.Client
	userAgent string
	assets    assetTable
}

// newHTTPSource builds a source for base. extraHosts are additional
// allowed hosts.
func newHTTPSource(spec string, base *url.URL, extraHosts []string, o SourceOptions) *httpSource {
	rules := []egress.AllowRule{{Source: EgressSource, Host: base.Hostname()}}
	for _, h := range extraHosts {
		rules = append(rules, egress.AllowRule{Source: EgressSource, Host: h})
	}
	return &httpSource{spec: spec, base: base, rules: rules, client: o.NewClient(rules), userAgent: o.UserAgent}
}

func (s *httpSource) String() string            { return s.spec }
func (s *httpSource) Rules() []egress.AllowRule { return append([]egress.AllowRule(nil), s.rules...) }
func (s *httpSource) Repository() selfupdate.Repository {
	return selfupdate.NewRepositorySlug("tally", "tally")
}

// ListReleases implements selfupdate.Source with one request for releases.json.
func (s *httpSource) ListReleases(ctx context.Context, _ selfupdate.Repository) ([]selfupdate.SourceRelease, error) {
	body, err := httpGet(ctx, s.client, s.base.JoinPath(IndexFile).String(), "application/json", s.userAgent)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	idx, err := decodeIndex(body)
	if err != nil {
		return nil, err
	}
	return idx.releases(&s.assets, func(tag, name string) string { return s.base.JoinPath(tag, name).String() }), nil
}

// DownloadReleaseAsset implements selfupdate.Source.
func (s *httpSource) DownloadReleaseAsset(ctx context.Context, _ *selfupdate.Release, assetID int64) (io.ReadCloser, error) {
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

// --- file:// ---

type fileSource struct {
	spec   string
	dir    string
	assets assetTable
}

func newFileSource(spec, dir string) *fileSource { return &fileSource{spec: spec, dir: dir} }

func (s *fileSource) String() string            { return s.spec }
func (s *fileSource) Rules() []egress.AllowRule { return nil }
func (s *fileSource) Repository() selfupdate.Repository {
	return selfupdate.NewRepositorySlug("tally", "tally")
}

// ListReleases implements selfupdate.Source: releases.json when present,
// else a directory scan.
func (s *fileSource) ListReleases(ctx context.Context, _ selfupdate.Repository) ([]selfupdate.SourceRelease, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var idx Index
	f, err := os.Open(filepath.Join(s.dir, IndexFile))
	switch {
	case err == nil:
		idx, err = decodeIndex(f)
		f.Close()
		if err != nil {
			return nil, err
		}
	case errors.Is(err, fs.ErrNotExist):
		if idx, err = ScanDir(s.dir); err != nil {
			return nil, err
		}
	default:
		return nil, err
	}
	return idx.releases(&s.assets, func(tag, name string) string { return filepath.Join(s.dir, tag, name) }), nil
}

// DownloadReleaseAsset implements selfupdate.Source.
func (s *fileSource) DownloadReleaseAsset(ctx context.Context, _ *selfupdate.Release, assetID int64) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p, err := s.assets.get(assetID)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	return capped(f), nil
}

// --- a single local archive (tally update --from-file) ---

// archiveSource serves one local archive and the checksums.txt and
// checksums.txt.minisig next to it, as a release whose version is parsed
// from the archive name (tally_<version>_<os>_<arch>.<ext>).
type archiveSource struct {
	fileSource
	name    string // archive file name
	version string // semver from the name
}

func newArchiveSource(archive string) (*archiveSource, error) {
	abs, err := filepath.Abs(archive)
	if err != nil {
		return nil, err
	}
	name := filepath.Base(abs)
	ver, err := versionFromArchiveName(name)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(abs); err != nil {
		return nil, fmt.Errorf("update: %w", err)
	}
	return &archiveSource{fileSource: fileSource{spec: FileURL(abs), dir: filepath.Dir(abs)}, name: name, version: ver}, nil
}

// ListReleases implements selfupdate.Source.
func (s *archiveSource) ListReleases(ctx context.Context, _ selfupdate.Repository) ([]selfupdate.SourceRelease, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	assets := []string{s.name}
	for _, f := range []string{ChecksumsFile, SignatureFile} {
		if _, err := os.Stat(filepath.Join(s.dir, f)); err == nil {
			assets = append(assets, f)
		}
	}
	idx := Index{Releases: []IndexRelease{{Tag: "v" + s.version, Assets: assets}}}
	return idx.releases(&s.assets, func(_, n string) string { return filepath.Join(s.dir, n) }), nil
}

// versionFromArchiveName extracts the version from a GoReleaser archive
// name such as tally_1.2.0_darwin_arm64.tar.gz.
func versionFromArchiveName(name string) (string, error) {
	parts := strings.Split(name, "_")
	if len(parts) < 4 || parts[0] != "tally" {
		return "", fmt.Errorf("update: %q is not a tally release archive (want tally_<version>_<os>_<arch>.tar.gz or .zip)", name)
	}
	if _, ok := parseVersion(parts[1]); !ok {
		return "", fmt.Errorf("update: %q: %q is not a semantic version", name, parts[1])
	}
	return strings.TrimPrefix(parts[1], "v"), nil
}
