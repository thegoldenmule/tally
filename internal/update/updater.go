package update

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	goruntime "runtime"
	"time"

	"aead.dev/minisign"
	selfupdate "github.com/creativeprojects/go-selfupdate"

	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/runtime"
)

// Errors of [Updater.Apply].
var (
	// ErrNoUpdate: the source has no release newer than the running version
	// for this platform and channel.
	ErrNoUpdate = errors.New("update: no newer release available")
	// ErrDowngrade: the release is not newer than the running version.
	ErrDowngrade = errors.New("update: refusing to install a version that is not newer than the running one")
	// ErrNotInstalled: <data>/bin/tally does not exist, so there is nothing
	// to replace (run `tally install`).
	ErrNotInstalled = errors.New("update: tally is not installed in the data directory (run `tally install`)")
)

// Options configures an [Updater].
type Options struct {
	// Paths is the data directory layout; Bin is replaced and BinPrev keeps
	// the old binary (go-selfupdate OldSavePath).
	Paths runtime.Paths
	// CurrentVersion is the running version (main.version).
	CurrentVersion string
	// Source is where releases come from ([ParseSource]).
	Source Source
	// Channel is stable (default) or beta; beta also installs pre-releases.
	Channel model.UpdateChannel
	// Keys are the trusted minisign keys; nil means [TrustedPublicKeys].
	Keys []minisign.PublicKey
	// OS and Arch select the asset; default runtime.GOOS/GOARCH.
	OS, Arch string
	// Now is the clock (default time.Now).
	Now func() time.Time
}

// Updater checks for, verifies and applies releases with go-selfupdate.
type Updater struct {
	o   Options
	up  *selfupdate.Updater
	val *Validator
}

// New returns an Updater.
func New(o Options) (*Updater, error) {
	if o.Source == nil {
		return nil, ErrDisabled
	}
	if o.Keys == nil {
		ks, err := TrustedPublicKeys()
		if err != nil {
			return nil, err
		}
		o.Keys = ks
	}
	if len(o.Keys) == 0 {
		return nil, ErrNoTrustedKeys
	}
	if o.Channel == "" {
		o.Channel = model.ChannelStable
	}
	if o.OS == "" {
		o.OS = goruntime.GOOS
	}
	if o.Arch == "" {
		o.Arch = goruntime.GOARCH
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	beta := o.Channel == model.ChannelBeta
	val := &Validator{Keys: o.Keys}
	up, err := selfupdate.NewUpdater(selfupdate.Config{
		Source:      channelSource{o.Source},
		Validator:   val,
		Filters:     []string{assetFilter(o.OS, o.Arch, beta)},
		OS:          o.OS,
		Arch:        o.Arch,
		Prerelease:  beta,
		OldSavePath: o.Paths.BinPrev,
	})
	if err != nil {
		return nil, err
	}
	return &Updater{o: o, up: up, val: val}, nil
}

// assetFilter matches only archives named tally_<version>_<os>_<arch> with
// a .tar.gz or .zip extension; on the stable channel the version must not
// have a semver pre-release part. (go-selfupdate lower-cases names first.)
func assetFilter(goos, goarch string, beta bool) string {
	pre := ""
	if beta {
		pre = `(-[0-9a-z.-]+)?`
	}
	return `^tally_[0-9]+\.[0-9]+\.[0-9]+` + pre + `(\+[0-9a-z.-]+)?_` +
		regexp.QuoteMeta(goos) + `_` + regexp.QuoteMeta(goarch) + `\.(tar\.gz|zip)$`
}

// channelSource marks every release whose tag has a semver pre-release part
// (v1.2.0-beta.1) as a pre-release, whatever the source says, so the stable
// channel never installs one (go-selfupdate skips pre-releases unless
// Prerelease is set).
type channelSource struct{ Source }

func (c channelSource) ListReleases(ctx context.Context, repo selfupdate.Repository) ([]selfupdate.SourceRelease, error) {
	rels, err := c.Source.ListReleases(ctx, repo)
	for i, r := range rels {
		if v, ok := parseVersion(semverPart(r.GetTagName())); ok && len(v.pre) > 0 && !r.GetPrerelease() {
			rels[i] = preRelease{r}
		}
	}
	return rels, err
}

type preRelease struct{ selfupdate.SourceRelease }

func (preRelease) GetPrerelease() bool { return true }

// semverPart drops anything before the first digit of a tag ("v1.2.0" ->
// "1.2.0"), as go-selfupdate does.
func semverPart(tag string) string {
	for i, r := range tag {
		if r >= '0' && r <= '9' {
			return tag[i:]
		}
	}
	return tag
}

// Release describes the newest release found by a check.
type Release struct {
	Version     string    `json:"version"`
	Name        string    `json:"name,omitempty"`
	Notes       string    `json:"notes,omitempty"`
	URL         string    `json:"url,omitempty"`
	PublishedAt time.Time `json:"published_at,omitzero"`
	Prerelease  bool      `json:"prerelease,omitempty"`
	// AssetName is the archive for this platform.
	AssetName string `json:"asset"`

	rel *selfupdate.Release
}

// CheckResult is the outcome of [Updater.Check].
type CheckResult struct {
	Current string `json:"current"`
	// Latest is nil when the source has no release for this platform and
	// channel.
	Latest *Release `json:"latest"`
	// Available: Latest is newer than Current and not a rolled-back
	// version.
	Available bool `json:"available"`
	// Skipped: Latest was rolled back before (State.SkipVersions), so it is
	// not offered again.
	Skipped   bool      `json:"skipped,omitempty"`
	CheckedAt time.Time `json:"checked_at"`
}

// Check reads release metadata only (PLAN.md §12.1): it lists releases and
// picks the newest one with a correctly named archive for this platform and
// channel. A newest release that is not signed fails the check with
// [ErrUnsigned]; one whose archive does not carry its tag's version fails
// with [ErrWrongAsset].
func (u *Updater) Check(ctx context.Context) (CheckResult, error) {
	res := CheckResult{Current: u.o.CurrentVersion, CheckedAt: u.o.Now().UTC()}
	rel, found, err := u.up.DetectLatest(ctx, u.o.Source.Repository())
	if err != nil {
		return res, mapDetectErr(err)
	}
	if !found {
		return res, nil
	}
	res.Latest = &Release{
		Version: rel.Version(), Name: rel.Name, Notes: rel.ReleaseNotes, URL: rel.URL,
		PublishedAt: rel.PublishedAt, Prerelease: rel.Prerelease, AssetName: rel.AssetName, rel: rel,
	}
	if want := ArchiveName(rel.Version(), u.o.OS, u.o.Arch); rel.AssetName != want {
		return res, fmt.Errorf("%w: release %s has %q, want %q", ErrWrongAsset, rel.Version(), rel.AssetName, want)
	}
	st, err := ReadState(u.o.Paths.UpdateState)
	if err != nil {
		return res, err
	}
	newer := isNewer(rel.Version(), u.o.CurrentVersion)
	res.Skipped = newer && st.Skipped(rel.Version())
	res.Available = newer && !res.Skipped
	return res, nil
}

// ApplyOptions tunes [Updater.Apply].
type ApplyOptions struct {
	// IgnoreSkip installs a rolled-back version anyway (only for the
	// explicit `tally update --from-file`).
	IgnoreSkip bool
}

// Apply downloads, verifies and installs the newest release (PLAN.md §12.3
// steps 1-2). It holds update.lock throughout and refuses with [ErrBusy]
// while a switch is pending (no update-ok yet), staged, or being rolled
// back. Order:
//
//  1. Check; the release must be newer than the running version
//     ([ErrDowngrade]) and not a rolled-back one.
//  2. Preflight: the signature over checksums.txt, its trusted comment
//     "tally <version>" and the archive name, before the archive is
//     downloaded.
//  3. update-state.json is written as staged, with the database schema
//     version (FromSchema).
//  4. go-selfupdate downloads the archive, validates the whole chain again
//     ([Validator], bound to the version) and replaces Paths.Bin by rename,
//     keeping the old binary as Paths.BinPrev.
//  5. The new binary and bin/ (which records both renames) are fsynced, so
//     a power loss cannot leave an empty or missing bin/tally behind a
//     state that says it was installed. If that fails, Apply returns the
//     error and the state stays staged; [Startup] resolves it.
//  6. The state becomes {from, to, attempts: 0, started_at}.
//
// The caller then restarts the daemon ([ExitRestart] or [Takeover]).
func (u *Updater) Apply(ctx context.Context, ao ApplyOptions) (State, error) {
	unlock, err := lockUpdate(u.o.Paths)
	if err != nil {
		return State{}, err
	}
	defer unlock()
	prev, err := ReadState(u.o.Paths.UpdateState)
	if err != nil {
		return State{}, err
	}
	switch {
	case prev.Pending():
		return State{}, fmt.Errorf("%w: the switch to %s waits for update-ok (restart the daemon first)", ErrBusy, prev.To)
	case prev.Staged:
		return State{}, fmt.Errorf("%w: an interrupted update to %s is staged (restart the daemon first)", ErrBusy, prev.To)
	case prev.RollbackRequested, prev.RollbackInProgress():
		return State{}, fmt.Errorf("%w: a rollback is pending (restart the daemon first)", ErrBusy)
	}
	res, err := u.Check(ctx)
	if err != nil {
		return State{}, err
	}
	switch {
	case res.Latest == nil:
		return State{}, ErrNoUpdate
	case !isNewer(res.Latest.Version, u.o.CurrentVersion):
		return State{}, fmt.Errorf("%w (running %s, release %s)", ErrDowngrade, u.o.CurrentVersion, res.Latest.Version)
	case res.Skipped && !ao.IgnoreSkip:
		return State{}, fmt.Errorf("%w: %s was rolled back; install it explicitly with --from-file", ErrNoUpdate, res.Latest.Version)
	}
	rel := res.Latest.rel
	u.val.Expect(rel.Version(), u.o.OS, u.o.Arch)
	if err := u.preflight(ctx, rel); err != nil {
		return State{}, err
	}
	if st, err := os.Lstat(u.o.Paths.Bin); err != nil || !st.Mode().IsRegular() {
		return State{}, fmt.Errorf("%w: %s", ErrNotInstalled, u.o.Paths.Bin)
	}
	schema, err := dbSchemaVersion(ctx, u.o.Paths.DB)
	if err != nil {
		return State{}, err
	}
	st := State{
		From: u.o.CurrentVersion, To: rel.Version(), StartedAt: u.o.Now().UTC(),
		FromSchema: schema, Staged: true, SkipVersions: prev.SkipVersions,
	}
	hadState := exists(u.o.Paths.UpdateState)
	if err := WriteState(u.o.Paths.UpdateState, st); err != nil {
		return State{}, err
	}
	if err := u.up.UpdateTo(ctx, rel, u.o.Paths.Bin); err != nil {
		// Nothing was renamed: put the previous state back.
		werr := WriteState(u.o.Paths.UpdateState, prev)
		if !hadState {
			werr = os.Remove(u.o.Paths.UpdateState)
		}
		if werr != nil {
			err = errors.Join(err, werr)
		}
		return State{}, fmt.Errorf("update: install %s: %w", rel.Version(), mapDetectErr(err))
	}
	if err := syncInstalled(u.o.Paths.Bin); err != nil {
		return State{}, fmt.Errorf("update: install %s: %w", rel.Version(), err)
	}
	st.Staged = false
	return st, WriteState(u.o.Paths.UpdateState, st)
}

// syncInstalled flushes the binary that was renamed into place at bin and
// its directory to disk. Windows cannot fsync a directory (and NTFS
// journals the rename), so there only the file is flushed.
func syncInstalled(bin string) error {
	if err := syncPath(bin, goruntime.GOOS == "windows"); err != nil {
		return fmt.Errorf("sync %s: %w", bin, err)
	}
	if goruntime.GOOS == "windows" {
		return nil
	}
	if err := syncPath(filepath.Dir(bin), false); err != nil {
		return fmt.Errorf("sync %s: %w", filepath.Dir(bin), err)
	}
	return nil
}

// syncPath fsyncs p. Windows flushes only handles opened for writing.
func syncPath(p string, write bool) error {
	flag := os.O_RDONLY
	if write {
		flag = os.O_RDWR
	}
	f, err := os.OpenFile(p, flag, 0)
	if err != nil {
		return err
	}
	err = f.Sync()
	return errors.Join(err, f.Close())
}

// preflight verifies the signature over checksums.txt, its version-bound
// trusted comment and the archive name before the archive is downloaded.
// rel.ValidationChain is [checksums.txt, checksums.txt.minisig].
func (u *Updater) preflight(ctx context.Context, rel *selfupdate.Release) error {
	var sums, sig []byte
	for _, v := range rel.ValidationChain {
		var dst *[]byte
		switch v.ValidationAssetName {
		case ChecksumsFile:
			dst = &sums
		case SignatureFile:
			dst = &sig
		default:
			continue
		}
		rc, err := u.o.Source.DownloadReleaseAsset(ctx, rel, v.ValidationAssetID)
		if err != nil {
			return fmt.Errorf("update: download %s: %w", v.ValidationAssetName, err)
		}
		*dst, err = io.ReadAll(rc)
		rc.Close()
		if err != nil {
			return fmt.Errorf("update: download %s: %w", v.ValidationAssetName, err)
		}
	}
	if sums == nil || sig == nil {
		return ErrUnsigned
	}
	if want := ArchiveName(rel.Version(), u.o.OS, u.o.Arch); rel.AssetName != want {
		return fmt.Errorf("%w: %q, want %q", ErrWrongAsset, rel.AssetName, want)
	}
	return VerifyReleaseSignature(u.o.Keys, rel.Version(), sums, sig)
}

// ApplyFile installs a local release archive (`tally update --from-file`,
// PLAN.md §12.3 step 7). checksums.txt and checksums.txt.minisig must sit
// next to the archive; verification is the same as for downloads. The
// version comes from the archive name (tally_<version>_<os>_<arch>.<ext>)
// and must be newer than the running one; the signed trusted comment must
// name the same version. o.Source and o.Channel are ignored (an explicit
// file may be a pre-release).
func ApplyFile(ctx context.Context, o Options, archive string) (State, error) {
	src, err := newArchiveSource(archive)
	if err != nil {
		return State{}, err
	}
	o.Source, o.Channel = src, model.ChannelBeta
	u, err := New(o)
	if err != nil {
		return State{}, err
	}
	st, err := u.Apply(ctx, ApplyOptions{IgnoreSkip: true})
	if errors.Is(err, ErrNoUpdate) {
		return st, fmt.Errorf("update: %s is not a release for %s/%s: %w", filepath.Base(archive), u.o.OS, u.o.Arch, err)
	}
	return st, err
}

func mapDetectErr(err error) error {
	if errors.Is(err, selfupdate.ErrValidationAssetNotFound) && !errors.Is(err, ErrVerification) {
		return fmt.Errorf("%w (%v)", ErrUnsigned, err)
	}
	return err
}

// isNewer reports whether candidate > current. A current version that is not
// semver (a dev build such as "dev" or a commit hash) accepts any release.
func isNewer(candidate, current string) bool {
	c, ok := parseVersion(candidate)
	if !ok {
		return false
	}
	cur, ok := parseVersion(current)
	if !ok {
		return true
	}
	return c.compare(cur) > 0
}
