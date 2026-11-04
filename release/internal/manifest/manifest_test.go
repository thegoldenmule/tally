package manifest

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"text/template"

	"github.com/thegoldenmule/tally/internal/update"
)

// valid returns a well-formed checksums.txt for version (tests only).
func valid(version string) string {
	var b strings.Builder
	for i, t := range Targets {
		fmt.Fprintf(&b, "%064x  %s\n", i+1, ArchiveName(version, t.OS, t.Arch))
	}
	return b.String()
}

func TestCheck(t *testing.T) {
	sums, err := Check([]byte(valid("1.2.0")), "v1.2.0")
	if err != nil {
		t.Fatal(err)
	}
	if len(sums) != len(Targets) || sums["tally_1.2.0_windows_arm64.zip"] == "" {
		t.Fatalf("%v", sums)
	}
	if _, err := Check([]byte(valid("0.0.1-snapshot+abc1234")), "0.0.1-snapshot+abc1234"); err != nil {
		t.Fatal(err)
	}

	ok := valid("1.2.0")
	extra := fmt.Sprintf("%064x  %s\n", 9, "tally_1.2.0_plan9_amd64.tar.gz")
	for name, tc := range map[string]struct{ sums, version, want string }{
		"other version":   {ok, "1.2.1", "not a tally 1.2.1 archive"},
		"extra asset":     {ok + extra, "1.2.0", "not a tally 1.2.0 archive"},
		"missing archive": {strings.SplitAfterN(ok, "\n", 2)[1], "1.2.0", "does not list tally_1.2.0_darwin_amd64.tar.gz"},
		"duplicate":       {ok + strings.SplitAfterN(ok, "\n", 2)[0], "1.2.0", "twice"},
		"upper-case hex":  {strings.Replace(ok, strings.Repeat("0", 63)+"1", strings.Repeat("A", 64), 1), "1.2.0", "is not"},
		"bad hex":         {strings.Replace(ok, strings.Repeat("0", 63)+"1", strings.Repeat("g", 64), 1), "1.2.0", "invalid byte"},
		"short sum":       {"abc  tally_1.2.0_linux_amd64.tar.gz\n", "1.2.0", "is not"},
		"one space":       {strings.Replace(ok, "  ", " ", 1), "1.2.0", "is not"},
		"empty file":      {"", "1.2.0", "is not"},
		"blank line":      {ok + "\n", "1.2.0", "is not"},
		"crlf":            {strings.ReplaceAll(ok, "\n", "\r\n"), "1.2.0", "is not"},
		"no version":      {ok, "", "bad release version"},
		"spaced version":  {ok, "1.2.0 beta", "bad release version"},
		"path version":    {ok, "../1.2.0", "bad release version"},
	} {
		if _, err := Check([]byte(tc.sums), tc.version); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want %q", name, err, tc.want)
		}
	}
}

func TestArchiveNameMatchesUpdater(t *testing.T) {
	for _, v := range []string{"1.2.0", "v1.2.0", "1.3.0-beta.1"} {
		for _, tg := range Targets {
			if got, want := ArchiveName(v, tg.OS, tg.Arch), update.ArchiveName(v, tg.OS, tg.Arch); got != want {
				t.Errorf("%s: %q, updater wants %q", v, got, want)
			}
		}
	}
}

// The baked-in update source comes only from TALLY_DEFAULT_UPDATE_SOURCE:
// "off" when it is unset or empty and for every snapshot, never derived from
// the repo coordinates. The ldflag template is executed with GoReleaser's
// envOrDefault semantics.
func TestDefaultSourceLdflag(t *testing.T) {
	cfg, err := os.ReadFile(filepath.Join("..", "..", "..", ".goreleaser.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`-X github.com/thegoldenmule/tally/internal/update\.DefaultSource=(.*)`).FindSubmatch(cfg)
	if m == nil {
		t.Fatal("no DefaultSource ldflag in .goreleaser.yaml")
	}
	if strings.Contains(string(m[1]), "REPO_OWNER") || strings.Contains(string(m[1]), "REPO_NAME") {
		t.Fatalf("DefaultSource must not follow the repo coordinates: %s", m[1])
	}
	render := func(env map[string]string, snapshot bool) string {
		tpl, err := template.New("ldflag").Funcs(template.FuncMap{
			"envOrDefault": func(k, def string) string {
				if v, ok := env[k]; ok && v != "" {
					return v
				}
				return def
			},
		}).Parse(string(m[1]))
		if err != nil {
			t.Fatal(err)
		}
		var b strings.Builder
		if err := tpl.Execute(&b, map[string]any{"IsSnapshot": snapshot}); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	repo := map[string]string{"REPO_OWNER": "someone", "REPO_NAME": "tally"}
	for name, tc := range map[string]struct {
		env      map[string]string
		snapshot bool
		want     string
	}{
		"release, no variable":    {repo, false, "off"},
		"release, empty variable": {map[string]string{"REPO_OWNER": "someone", "TALLY_DEFAULT_UPDATE_SOURCE": ""}, false, "off"},
		"release, variable off":   {map[string]string{"TALLY_DEFAULT_UPDATE_SOURCE": "off"}, false, "off"},
		"release, opted in":       {map[string]string{"TALLY_DEFAULT_UPDATE_SOURCE": "github://someone/tally-releases"}, false, "github://someone/tally-releases"},
		"snapshot, opted in":      {map[string]string{"TALLY_DEFAULT_UPDATE_SOURCE": "github://someone/tally"}, true, "off"},
		"snapshot, no variable":   {nil, true, "off"},
	} {
		if got := render(tc.env, tc.snapshot); got != tc.want {
			t.Errorf("%s: DefaultSource=%q, want %q", name, got, tc.want)
		}
	}
}

// The release targets are the goos x goarch of .goreleaser.yaml.
func TestTargetsMatchGoreleaser(t *testing.T) {
	cfg, err := os.ReadFile(filepath.Join("..", "..", "..", ".goreleaser.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	list := func(key string) []string {
		m := regexp.MustCompile(`(?m)^    ` + key + `:\n((?:      - \S+\n)+)`).FindSubmatch(cfg)
		if m == nil {
			t.Fatalf("no %s list in .goreleaser.yaml", key)
		}
		var out []string
		for _, l := range strings.Split(strings.TrimSpace(string(m[1])), "\n") {
			out = append(out, strings.TrimPrefix(strings.TrimSpace(l), "- "))
		}
		return out
	}
	var want []Target
	for _, os := range list("goos") {
		for _, arch := range list("goarch") {
			want = append(want, Target{os, arch})
		}
	}
	key := func(t Target) string { return t.OS + "/" + t.Arch }
	got := slices.Clone(Targets)
	slices.SortFunc(got, func(a, b Target) int { return strings.Compare(key(a), key(b)) })
	slices.SortFunc(want, func(a, b Target) int { return strings.Compare(key(a), key(b)) })
	if !slices.Equal(got, want) {
		t.Fatalf("manifest.Targets %v, .goreleaser.yaml builds %v", got, want)
	}
}
