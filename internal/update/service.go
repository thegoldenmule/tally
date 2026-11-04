package update

import (
	"context"
	"errors"
	"log/slog"
	"math/rand/v2"
	"os"
	"sync"
	"time"

	"aead.dev/minisign"

	"github.com/thegoldenmule/tally/internal/api/apitypes"
	"github.com/thegoldenmule/tally/internal/app"
	"github.com/thegoldenmule/tally/internal/app/safego"
	"github.com/thegoldenmule/tally/internal/model"
	"github.com/thegoldenmule/tally/internal/runtime"
)

// ErrBusy is returned while an apply or rollback is already running
// (the API maps it to 409).
var ErrBusy = errors.New("update: an update operation is already running")

// ServiceOptions configures a [Service].
type ServiceOptions struct {
	Paths runtime.Paths
	// Version is the running version (main.version).
	Version string
	// Settings returns the current update settings; it is called before
	// every check, so settings changes apply without a restart. Default:
	// model.DefaultSettings(DefaultSource).Update.
	Settings func() model.UpdateSettings
	// Keys are the trusted keys; nil means [TrustedPublicKeys].
	Keys []minisign.PublicKey
	// Healthy is checked once [HealthyAfter] has passed since Start before
	// update-ok is written (nil: always healthy).
	Healthy func(context.Context) error
	// HealthyAfter defaults to [HealthyAfter].
	HealthyAfter time.Duration
	// FirstCheck is the delay before the first periodic check; default a
	// random 1–10 minutes, so a fleet of restarts does not check at once.
	FirstCheck time.Duration
	// OnStatus is called after every status change (the SSE
	// "update.status" event).
	OnStatus func(apitypes.UpdateStatus)
	// Restart is called after a successful Apply or a rollback request,
	// from the API handler's goroutine once the response is ready to send.
	// The daemon wires it to its restart strategy: shut down and exit
	// [ExitRestart] when supervised, or shut down and [Takeover] when not.
	Restart func(ctx context.Context) error
	// Logger defaults to slog.Default().
	Logger *slog.Logger
	// Now is the clock (default time.Now).
	Now func() time.Time
	// SourceOptions are passed to [ParseSource] (UserAgent defaults to
	// "tally/<Version>").
	SourceOptions SourceOptions
}

// Service is the update checker (PLAN.md §12.1) as an app.Service: it checks
// every update.check_interval with ±10 % jitter, marks update-ok after a
// healthy [HealthyAfter], and backs the API's check, apply and rollback
// operations. Checks read release metadata only. At start and with every
// periodic check it deletes bin/tally.prev once [RollbackWindow] has passed
// ([PrunePrevious]).
type Service struct {
	o ServiceOptions

	mu     sync.Mutex
	status apitypes.UpdateStatus
	busy   bool
	cancel context.CancelFunc
	done   chan struct{}
}

var _ app.Service = (*Service)(nil)

// NewService returns a stopped Service.
func NewService(o ServiceOptions) *Service {
	if o.Settings == nil {
		def := model.DefaultSettings(DefaultSource).Update
		o.Settings = func() model.UpdateSettings { return def }
	}
	if o.HealthyAfter <= 0 {
		o.HealthyAfter = HealthyAfter
	}
	if o.FirstCheck <= 0 {
		o.FirstCheck = time.Minute + time.Duration(rand.Int64N(int64(9*time.Minute)))
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.SourceOptions.UserAgent == "" {
		o.SourceOptions.UserAgent = "tally/" + o.Version
	}
	s := &Service{o: o}
	s.status = s.baseStatus(o.Settings())
	return s
}

// Name implements app.Service.
func (s *Service) Name() string { return "update-checker" }

// Start implements app.Service.
func (s *Service) Start(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancel != nil {
		return errors.New("update: service already started")
	}
	ctx, s.cancel = context.WithCancel(context.WithoutCancel(ctx))
	s.done = make(chan struct{})
	go s.loop(ctx, s.done) // its own channel: a later Start replaces s.done
	return nil
}

// Stop implements app.Service.
func (s *Service) Stop(ctx context.Context) error {
	s.mu.Lock()
	cancel, done := s.cancel, s.done
	s.cancel = nil
	s.mu.Unlock()
	if cancel == nil {
		return nil
	}
	cancel()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Service) loop(ctx context.Context, done chan struct{}) {
	defer close(done)
	var wg sync.WaitGroup
	defer wg.Wait()
	wg.Add(1)
	go func() {
		defer wg.Done()
		_ = safego.Do(s.o.Logger, s.Name(), func() {
			marked, err := WatchHealth(ctx, s.o.Paths.UpdateState, s.o.Version, s.o.HealthyAfter, s.o.Healthy)
			switch {
			case err != nil && !errors.Is(err, context.Canceled):
				s.o.Logger.Warn("update: health watch", "err", err)
			case marked:
				s.o.Logger.Info("update: update-ok written", "version", s.o.Version)
			}
		})
	}()

	// Every iteration runs under safego: a panic (an odd release index)
	// is recovered, logged and counted, and the next check runs on time.
	_ = safego.Do(s.o.Logger, s.Name(), s.prune)
	next := time.NewTimer(s.o.FirstCheck)
	defer next.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-next.C:
			interval := model.DefaultSettings(DefaultSource).Update.CheckInterval.Std()
			err := safego.DoErr(s.o.Logger, s.Name(), func() error {
				s.prune()
				_, err := s.Check(ctx)
				interval = s.o.Settings().CheckInterval.Std()
				return err
			})
			if err != nil && !errors.Is(err, ErrDisabled) {
				s.o.Logger.Warn("update: check failed", "err", err)
			}
			next.Reset(jitter(interval))
		}
	}
}

// prune deletes an expired bin/tally.prev ([PrunePrevious]) unless an apply
// or rollback runs, and publishes the status when it did.
func (s *Service) prune() {
	if !s.begin() {
		return
	}
	pruned, err := func() (bool, error) {
		defer s.end() // also when PrunePrevious panics (recovered by the loop)
		return PrunePrevious(s.o.Paths, s.o.Now())
	}()
	switch {
	case err != nil && !errors.Is(err, ErrBusy):
		s.o.Logger.Warn("update: prune previous binary", "err", err)
	case pruned:
		s.o.Logger.Info("update: previous binary deleted; the rollback window has passed", "path", s.o.Paths.BinPrev)
		s.setStatus(func(*apitypes.UpdateStatus) {})
	}
}

// jitter returns d ± 10 % (at least one minute).
func jitter(d time.Duration) time.Duration {
	if d < time.Minute {
		d = 24 * time.Hour
	}
	return d - d/10 + time.Duration(rand.Int64N(int64(d/5)+1))
}

// Status returns the current update status.
func (s *Service) Status() apitypes.UpdateStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.status
	st.CanRollback = s.canRollback()
	return st
}

func (s *Service) setStatus(fn func(*apitypes.UpdateStatus)) apitypes.UpdateStatus {
	s.mu.Lock()
	fn(&s.status)
	s.status.CanRollback = s.canRollback()
	st := s.status
	s.mu.Unlock()
	if s.o.OnStatus != nil {
		s.o.OnStatus(st)
	}
	return st
}

func (s *Service) baseStatus(set model.UpdateSettings) apitypes.UpdateStatus {
	st := apitypes.UpdateStatus{
		State: apitypes.UpdateIdle, Source: set.Source, Channel: string(set.Channel),
		CurrentVersion: s.o.Version, CanRollback: s.canRollback(),
	}
	if set.Source == "" || set.Source == model.UpdateSourceOff {
		st.State = apitypes.UpdateDisabled
	}
	return st
}

// canRollback reports whether [Service.Rollback] would be accepted now:
// bin/tally.prev exists and is fresh (State.PreviousFresh).
func (s *Service) canRollback() bool {
	return s.checkRollback() == nil
}

// checkRollback returns [ErrNoPrevious] without bin/tally.prev and
// [ErrRollbackExpired] once it is no longer offered.
func (s *Service) checkRollback() error {
	if !fileExists(s.o.Paths.BinPrev) {
		return ErrNoPrevious
	}
	st, err := ReadState(s.o.Paths.UpdateState)
	if err != nil {
		return err
	}
	if !st.PreviousFresh(s.o.Now()) {
		return ErrRollbackExpired
	}
	return nil
}

func (s *Service) updater(set model.UpdateSettings) (*Updater, error) {
	src, err := ParseSource(set.Source, s.o.SourceOptions)
	if err != nil {
		return nil, err
	}
	return New(Options{
		Paths: s.o.Paths, CurrentVersion: s.o.Version, Source: src,
		Channel: set.Channel, Keys: s.o.Keys, Now: s.o.Now,
	})
}

// Check checks the update source now (POST /api/system/update/check).
func (s *Service) Check(ctx context.Context) (apitypes.UpdateStatus, error) {
	set := s.o.Settings()
	u, err := s.updater(set)
	if err != nil {
		return s.setStatus(func(st *apitypes.UpdateStatus) {
			*st = s.baseStatus(set)
			if !errors.Is(err, ErrDisabled) {
				st.State, st.Error = apitypes.UpdateFailed, err.Error()
			}
		}), err
	}
	s.setStatus(func(st *apitypes.UpdateStatus) {
		*st = s.baseStatus(set)
		st.State = apitypes.UpdateChecking
	})
	res, err := u.Check(ctx)
	now := res.CheckedAt
	return s.setStatus(func(st *apitypes.UpdateStatus) {
		*st = s.baseStatus(set)
		st.CheckedAt = &now
		switch {
		case err != nil:
			st.State, st.Error = apitypes.UpdateFailed, err.Error()
		case res.Available:
			st.State = apitypes.UpdateAvailable
		default:
			st.State = apitypes.UpdateUpToDate
		}
		if res.Latest != nil {
			st.LatestVersion, st.ReleaseNotes = res.Latest.Version, res.Latest.Notes
		}
	}), err
}

// Apply downloads, verifies and installs the newest release, then calls
// ServiceOptions.Restart (POST /api/system/update/apply). It returns
// [ErrBusy] while another apply or rollback runs.
func (s *Service) Apply(ctx context.Context) (apitypes.UpdateStatus, error) {
	if !s.begin() {
		return s.Status(), ErrBusy
	}
	defer s.end()
	set := s.o.Settings()
	u, err := s.updater(set)
	if err != nil {
		return s.Status(), err
	}
	s.setStatus(func(st *apitypes.UpdateStatus) { st.State, st.Error = apitypes.UpdateDownloading, "" })
	state, err := u.Apply(ctx, ApplyOptions{})
	if err != nil {
		return s.setStatus(func(st *apitypes.UpdateStatus) {
			if errors.Is(err, ErrNoUpdate) {
				st.State = apitypes.UpdateUpToDate
			} else {
				st.State, st.Error = apitypes.UpdateFailed, err.Error()
			}
		}), err
	}
	st := s.setStatus(func(st *apitypes.UpdateStatus) {
		st.State, st.LatestVersion = apitypes.UpdateRestarting, state.To
	})
	return st, s.restart(ctx)
}

// Rollback requests a rollback to bin/tally.prev at the next start and
// calls ServiceOptions.Restart (POST /api/system/update/rollback). The
// rollback is manual: the version rolled back from is not skipped by later
// checks ([RequestRollback]). It is offered only while the previous binary
// is fresh: until [RollbackWindow] after update-ok (State.PreviousFresh).
// It returns [ErrNoPrevious] without a previous binary,
// [ErrRollbackExpired] after the window and [ErrBusy] while another apply
// or rollback runs.
func (s *Service) Rollback(ctx context.Context) (apitypes.UpdateStatus, error) {
	if !s.begin() {
		return s.Status(), ErrBusy
	}
	defer s.end()
	if err := s.checkRollback(); err != nil {
		return s.Status(), err
	}
	if err := RequestRollback(s.o.Paths.UpdateState); err != nil {
		return s.Status(), err
	}
	st := s.setStatus(func(st *apitypes.UpdateStatus) { st.State = apitypes.UpdateRestarting })
	return st, s.restart(ctx)
}

func (s *Service) restart(ctx context.Context) error {
	if s.o.Restart == nil {
		return nil
	}
	return s.o.Restart(ctx)
}

func (s *Service) begin() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.busy {
		return false
	}
	s.busy = true
	return true
}

func (s *Service) end() {
	s.mu.Lock()
	s.busy = false
	s.mu.Unlock()
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
