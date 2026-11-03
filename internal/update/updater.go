package update

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	goruntime "runtime"
	"time"

	"aead.dev/minisign"
	selfupdate "github.com/creativeprojects/go-selfupdate"

	"tally/internal/model"
	"tally/internal/runtime"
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
	o  Options
	up *selfupdate.Updater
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
	up, err := selfupdate.NewUpdater(selfupdate.Config{
		Source:      o.Source,
		Validator:   &Validator{Keys: o.Keys},
		OS:          o.OS,
		Arch:        o.Arch,
		Prerelease:  o.Channel == model.ChannelBeta,
		OldSavePath: o.Paths.BinPrev,
	})
	if err != nil {
		return nil, err
	}
	return &Updater{o: o, up: up}, nil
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
	// Available: Latest is newer than Current and not the rolled-back
	// version.
	Available bool `json:"available"`
	// Skipped: Latest is the version that was rolled back
	// (State.SkipVersion), so it is not offered again.
	Skipped   bool      `json:"skipped,omitempty"`
	CheckedAt time.Time `json:"checked_at"`
}

// Check reads release metadata only (PLAN.md §12.1): it lists releases and
// picks the newest one with an asset for this platform. A newest release
// that is not signed fails the check with [ErrUnsigned].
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
	st, err := ReadState(u.o.Paths.UpdateState)
	if err != nil {
		return res, err
	}
	newer := isNewer(rel.Version(), u.o.CurrentVersion)
	res.Skipped = newer && st.SkipVersion != "" && sameVersion(st.SkipVersion, rel.Version())
	res.Available = newer && !res.Skipped
	return res, nil
}

// ApplyOptions tunes [Updater.Apply].
type ApplyOptions struct {
	// IgnoreSkip installs the rolled-back version anyway (explicit user
	// action such as `tally update --from-file`).
	IgnoreSkip bool
}

// Apply downloads, verifies and installs the newest release (PLAN.md §12.3
// steps 1–2): the minisign signature over checksums.txt is checked first
// (before the archive is downloaded), then go-selfupdate downloads the
// archive, validates the whole chain again with [Validator] and replaces
// Paths.Bin by rename, keeping the old binary as Paths.BinPrev. Finally it
// writes update-state.json {from, to, attempts: 0, started_at}. The caller
// then restarts the daemon ([ExitRestart] or [Takeover]).
func (u *Updater) Apply(ctx context.Context, ao ApplyOptions) (State, error) {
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
	if err := u.preflight(ctx, rel); err != nil {
		return State{}, err
	}
	if st, err := os.Lstat(u.o.Paths.Bin); err != nil || !st.Mode().IsRegular() {
		return State{}, fmt.Errorf("%w: %s", ErrNotInstalled, u.o.Paths.Bin)
	}
	if err := u.up.UpdateTo(ctx, rel, u.o.Paths.Bin); err != nil {
		return State{}, fmt.Errorf("update: install %s: %w", rel.Version(), mapDetectErr(err))
	}
	st := State{From: u.o.CurrentVersion, To: rel.Version(), StartedAt: u.o.Now().UTC()}
	if err := WriteState(u.o.Paths.UpdateState, st); err != nil {
		return st, err
	}
	return st, nil
}

// preflight verifies the signature over checksums.txt before the archive is
// downloaded. rel.ValidationChain is [checksums.txt, checksums.txt.minisig].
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
	return VerifySignature(u.o.Keys, sums, sig)
}

// ApplyFile installs a local release archive (`tally update --from-file`,
// PLAN.md §12.3 step 7). checksums.txt and checksums.txt.minisig must sit
// next to the archive; verification is the same as for downloads. The
// version comes from the archive name (tally_<version>_<os>_<arch>.<ext>)
// and must be newer than the running one. o.Source is ignored.
func ApplyFile(ctx context.Context, o Options, archive string) (State, error) {
	src, err := newArchiveSource(archive)
	if err != nil {
		return State{}, err
	}
	o.Source = src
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
