package update

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"
	"testing"

	selfupdate "github.com/creativeprojects/go-selfupdate"

	"github.com/thegoldenmule/tally/internal/runtime/egress"
	"github.com/thegoldenmule/tally/internal/update/updatetest"
)

func TestParseSource(t *testing.T) {
	for _, off := range []string{"", "off"} {
		if _, err := ParseSource(off, SourceOptions{}); !errors.Is(err, ErrDisabled) {
			t.Fatalf("%q: %v", off, err)
		}
	}
	gh, err := ParseSource("github://thegoldenmule/tally", SourceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var hosts []string
	for _, r := range gh.Rules() {
		if r.Source != EgressSource {
			t.Fatalf("rule source %q", r.Source)
		}
		hosts = append(hosts, r.Host)
	}
	if !slices.Equal(hosts, GitHubHosts) {
		t.Fatalf("github rules %v", hosts)
	}
	if o, r, _ := gh.Repository().GetSlug(); o != "thegoldenmule" || r != "tally" {
		t.Fatal(o, r)
	}

	h, err := ParseSource("https://updates.example.com/tally/", SourceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if r := h.Rules(); len(r) != 1 || r[0].Host != "updates.example.com" {
		t.Fatalf("https rules %v", r)
	}

	dir := t.TempDir()
	f, err := ParseSource(FileURL(dir), SourceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := f.(*fileSource).dir; got != dir {
		t.Fatalf("file dir %q, want %q", got, dir)
	}
	if len(f.Rules()) != 0 {
		t.Fatal("file sources need no egress")
	}

	for _, bad := range []string{"github://onlyowner", "github://a/b/c", "http://example.com/", "https:///nohost", "ftp://x/y", "file://host/dir", "file:relative"} {
		if _, err := ParseSource(bad, SourceOptions{}); err == nil {
			t.Errorf("%q: want error", bad)
		}
	}
}

// The GitHub source's client allows exactly the GitHub hosts: everything
// else is refused by egress before any connection is made.
func TestGitHubSourceEgress(t *testing.T) {
	src, err := ParseSource("github://o/r", SourceOptions{})
	if err != nil {
		t.Fatal(err)
	}
	gs := src.(*githubSource)
	for _, u := range []string{"https://example.com/x", "http://api.github.com/repos", "https://evil.githubusercontent.com/x"} {
		_, err := gs.client.Get(u)
		var be *egress.BlockedError
		if !errors.As(err, &be) || be.Source != EgressSource {
			t.Errorf("%s: want BlockedError for %q, got %v", u, EgressSource, err)
		}
	}
	for _, h := range GitHubHosts {
		if !slices.ContainsFunc(gs.rules, func(r egress.AllowRule) bool { return r.Matches(h) }) {
			t.Errorf("%s not allowed", h)
		}
	}
}

// fakeGitHub serves the releases API and asset downloads that redirect to a
// "CDN" path, like github.com does.
func fakeGitHub(t *testing.T, dir string, rels []ghRelease) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	var base string
	mux.HandleFunc("GET /repos/o/r/releases", func(w http.ResponseWriter, r *http.Request) {
		if ua := r.Header.Get("User-Agent"); ua != "tally/9.9.9" {
			t.Errorf("User-Agent %q", ua)
		}
		out := slices.Clone(rels)
		for i := range out {
			for j := range out[i].Assets {
				out[i].Assets[j].BrowserDownloadURL = base + "/o/r/releases/download/" + out[i].TagName + "/" + out[i].Assets[j].Name
			}
		}
		_ = json.NewEncoder(w).Encode(out)
	})
	mux.HandleFunc("GET /o/r/releases/download/{tag}/{name}", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/cdn/"+r.PathValue("tag")+"/"+r.PathValue("name")+"?sig=secret", http.StatusFound)
	})
	mux.Handle("GET /cdn/", http.StripPrefix("/cdn/", http.FileServer(http.Dir(dir))))
	srv := httptest.NewServer(mux)
	base = srv.URL
	t.Cleanup(srv.Close)
	return srv
}

func ghReleaseOf(t *testing.T, dir, tag string, id int64, pre bool) ghRelease {
	t.Helper()
	r := ghRelease{ID: id, TagName: tag, Name: tag, Body: "notes " + tag, Prerelease: pre}
	ents, err := os.ReadDir(filepath.Join(dir, tag))
	if err != nil {
		t.Fatal(err)
	}
	for i, e := range ents {
		r.Assets = append(r.Assets, struct {
			ID                 int64  `json:"id"`
			Name               string `json:"name"`
			Size               int    `json:"size"`
			BrowserDownloadURL string `json:"browser_download_url"`
		}{ID: id*100 + int64(i), Name: e.Name()})
	}
	return r
}

func TestGitHubSourceCheckAndApply(t *testing.T) {
	k := updatetest.NewKey(t)
	dir := t.TempDir()
	updatetest.Write(t, dir, updatetest.Release{Tag: "v1.1.0", Binary: []byte("new binary"), Key: &k})
	updatetest.Write(t, dir, updatetest.Release{Tag: "v1.2.0-beta.1", Binary: []byte("beta binary"), Key: &k})
	srv := fakeGitHub(t, dir, []ghRelease{ghReleaseOf(t, dir, "v1.2.0-beta.1", 2, true), ghReleaseOf(t, dir, "v1.1.0", 1, false)})

	u, _ := url.Parse(srv.URL)
	src := newGitHubSource("github://o/r", "o", "r", srv.URL, []string{u.Hostname()}, SourceOptions{UserAgent: "tally/9.9.9"}.withDefaults())
	p := newPaths(t)
	writeFile(t, p.Bin, []byte("old binary"))
	up, err := New(Options{Paths: p, CurrentVersion: "1.0.0", Source: src, Keys: keys(k)})
	if err != nil {
		t.Fatal(err)
	}
	res, err := up.Check(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !res.Available || res.Latest.Version != "1.1.0" || res.Latest.Notes != "notes v1.1.0" {
		t.Fatalf("stable check: %+v %+v", res, res.Latest)
	}
	if _, err := up.Apply(context.Background(), ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	if got := string(readFile(t, p.Bin)); got != "new binary" {
		t.Fatalf("bin = %q", got)
	}
	if got := string(readFile(t, p.BinPrev)); got != "old binary" {
		t.Fatalf("prev = %q", got)
	}

	beta, err := New(Options{Paths: p, CurrentVersion: "1.1.0", Source: src, Keys: keys(k), Channel: "beta"})
	if err != nil {
		t.Fatal(err)
	}
	if res, err := beta.Check(context.Background()); err != nil || !res.Available || res.Latest.Version != "1.2.0-beta.1" {
		t.Fatalf("beta check: %+v %v", res, err)
	}
}

func TestGitHubSourceNoReleases(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	src := newGitHubSource("github://o/r", "o", "r", srv.URL, []string{u.Hostname()}, SourceOptions{}.withDefaults())
	rels, err := src.ListReleases(context.Background(), src.Repository())
	if err != nil || len(rels) != 0 {
		t.Fatal(rels, err)
	}
}

func TestHTTPSource(t *testing.T) {
	k := updatetest.NewKey(t)
	dir := t.TempDir()
	updatetest.Write(t, dir, updatetest.Release{Tag: "v1.1.0", Binary: []byte("new"), Key: &k})
	updatetest.Write(t, dir, updatetest.Release{Tag: "v1.0.5", Binary: []byte("older"), Key: &k})
	if err := WriteIndex(dir); err != nil {
		t.Fatal(err)
	}
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		http.FileServer(http.Dir(dir)).ServeHTTP(w, r)
	}))
	defer srv.Close()
	base, _ := url.Parse(srv.URL + "/")
	src := newHTTPSource(base.String(), base, nil, SourceOptions{}.withDefaults())

	p := newPaths(t)
	writeFile(t, p.Bin, []byte("old"))
	up, err := New(Options{Paths: p, CurrentVersion: "1.0.0", Source: src, Keys: keys(k)})
	if err != nil {
		t.Fatal(err)
	}
	res, err := up.Check(context.Background())
	if err != nil || !res.Available || res.Latest.Version != "1.1.0" {
		t.Fatalf("%+v %v", res, err)
	}
	if !slices.Equal(paths, []string{"/" + IndexFile}) {
		t.Fatalf("a check must read only the index, got %v", paths)
	}
	if _, err := up.Apply(context.Background(), ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	if string(readFile(t, p.Bin)) != "new" {
		t.Fatal("not applied")
	}
}

func TestIndexRejectsTraversal(t *testing.T) {
	for _, bad := range []string{
		`{"releases":[{"tag":"../x","assets":["a"]}]}`,
		`{"releases":[{"tag":"v1.0.0","assets":["../../etc/passwd"]}]}`,
		`{"releases":[{"tag":"v1.0.0","assets":["a\\b"]}]}`,
	} {
		if _, err := decodeIndex(strings.NewReader(bad)); err == nil {
			t.Errorf("%s: want error", bad)
		}
	}
}

func TestFileSourceScanAndIndex(t *testing.T) {
	dir := t.TempDir()
	updatetest.Write(t, dir, updatetest.Release{Tag: "v1.0.0", Binary: []byte("a")})
	updatetest.Write(t, dir, updatetest.Release{Tag: "v1.1.0-rc.1", Binary: []byte("b")})
	if err := os.MkdirAll(filepath.Join(dir, "not-a-release"), 0o755); err != nil {
		t.Fatal(err)
	}
	idx, err := ScanDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(idx.Releases) != 2 || idx.Releases[0].Prerelease || !idx.Releases[1].Prerelease {
		t.Fatalf("%+v", idx)
	}
	src := newFileSource("file", dir)
	rels, err := src.ListReleases(context.Background(), nil)
	if err != nil || len(rels) != 2 {
		t.Fatal(rels, err)
	}
	a := rels[0].GetAssets()[0]
	rc, err := src.DownloadReleaseAsset(context.Background(), &selfupdate.Release{}, a.GetID())
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(rc)
	rc.Close()
	if string(b) != string(readFile(t, filepath.Join(dir, "v1.0.0", a.GetName()))) {
		t.Fatal("wrong asset")
	}
	if _, err := src.DownloadReleaseAsset(context.Background(), nil, 999); !errors.Is(err, selfupdate.ErrAssetNotFound) {
		t.Fatal(err)
	}
}

func TestFileURL(t *testing.T) {
	dir := t.TempDir()
	u, err := url.Parse(FileURL(dir))
	if err != nil {
		t.Fatal(err)
	}
	got, err := fileURLPath(u)
	if err != nil || got != dir {
		t.Fatalf("%q %v (url %s)", got, err, FileURL(dir))
	}
	if goruntime.GOOS == "windows" {
		u, _ := url.Parse("file:///C:/Users/x/rel")
		if p, err := fileURLPath(u); err != nil || p != `C:\Users\x\rel` {
			t.Fatal(p, err)
		}
	}
}

func TestVersionFromArchiveName(t *testing.T) {
	for name, want := range map[string]string{
		"tally_1.2.0_darwin_arm64.tar.gz":                  "1.2.0",
		"tally_0.0.1-snapshot+ac90229_windows_amd64.zip":   "0.0.1-snapshot+ac90229",
		updatetest.ArchiveName("v2.0.0", "linux", "arm64"): "2.0.0",
	} {
		if got, err := versionFromArchiveName(name); err != nil || got != want {
			t.Errorf("%s: %q %v", name, got, err)
		}
	}
	for _, bad := range []string{"tally.tar.gz", "other_1.0.0_linux_amd64.tar.gz", "tally_x_linux_amd64.tar.gz"} {
		if _, err := versionFromArchiveName(bad); err == nil {
			t.Errorf("%s: want error", bad)
		}
	}
}
