// Package plugintest provides an in-memory claudeplugin.Manager for tests of
// code that installs, repairs or reports on the Claude plugin (WP D's install
// round trip, API handlers) without a claude CLI.
package plugintest

import (
	"context"
	"slices"
	"sync"

	"github.com/thegoldenmule/tally/internal/claudeplugin"
)

// Fake is an in-memory [claudeplugin.Manager]. It models the three version
// signals: Render sets the rendered version, Install/Repair make the plugin
// installed and enabled at that version, Uninstall clears it.
type Fake struct {
	// Version is the daemon version the fake renders (default "0.0.0-test").
	Version string
	// Path is the reported marketplace path.
	Path string
	// CLIFound controls whether Install/Repair succeed (default true).
	CLIFound bool
	// Err, when set, is returned by every mutating method.
	Err error

	mu        sync.Mutex
	calls     []string
	rendered  string
	installed bool
	retention int
}

var _ claudeplugin.Manager = (*Fake)(nil)

// NewFake returns a fake with a found CLI and nothing rendered or installed.
func NewFake() *Fake {
	return &Fake{Version: "0.0.0-test", Path: "/tmp/tally/claude-marketplace", CLIFound: true}
}

// Calls returns the method names called so far, in order.
func (f *Fake) Calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// Retention returns the last value passed to SetTranscriptRetention (0 if none).
func (f *Fake) Retention() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.retention
}

func (f *Fake) record(name string) error {
	f.calls = append(f.calls, name)
	return f.Err
}

// Render implements [claudeplugin.Manager].
func (f *Fake) Render(context.Context) (claudeplugin.RenderResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.record("Render"); err != nil {
		return claudeplugin.RenderResult{}, err
	}
	changed := f.rendered != f.Version
	f.rendered = f.Version
	return claudeplugin.RenderResult{Version: f.Version, Path: f.Path, Changed: changed}, nil
}

// Install implements [claudeplugin.Manager].
func (f *Fake) Install(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.record("Install"); err != nil {
		return err
	}
	if !f.CLIFound {
		return claudeplugin.ErrCLINotFound
	}
	if f.rendered == "" {
		f.rendered = f.Version
	}
	f.installed = true
	return nil
}

// Uninstall implements [claudeplugin.Manager].
func (f *Fake) Uninstall(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.record("Uninstall"); err != nil {
		return err
	}
	f.installed = false
	return nil
}

// Repair implements [claudeplugin.Manager].
func (f *Fake) Repair(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.record("Repair"); err != nil {
		return err
	}
	if !f.CLIFound {
		return claudeplugin.ErrCLINotFound
	}
	f.rendered = f.Version
	f.installed = true
	return nil
}

// SetTranscriptRetention implements [claudeplugin.Manager].
func (f *Fake) SetTranscriptRetention(_ context.Context, days int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.record("SetTranscriptRetention"); err != nil {
		return err
	}
	f.retention = days
	return nil
}

// Status implements [claudeplugin.Manager]. Health is ok when installed at
// the rendered version, degraded when installed at another version, broken
// otherwise.
func (f *Fake) Status(context.Context) (claudeplugin.Status, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "Status")
	s := claudeplugin.Status{
		ClaudeCLI:             claudeplugin.CLIInfo{Found: f.CLIFound},
		MarketplaceRegistered: f.installed,
		RenderedVersion:       f.rendered,
		DaemonVersion:         f.Version,
		StaleSessions:         []claudeplugin.StaleSession{},
		PolicyBlockers:        []claudeplugin.PolicyBlocker{},
		Plugin:                claudeplugin.PluginInfo{Errors: []string{}, ErrorDetails: []claudeplugin.PluginErrorDetail{}},
		Transcripts:           claudeplugin.TranscriptInfo{CleanupPeriodDays: 30},
		Advice:                []string{},
	}
	if f.retention > 0 {
		s.Transcripts.CleanupPeriodDays = f.retention
	}
	if f.CLIFound {
		s.ClaudeCLI.Path, s.ClaudeCLI.Version = "/usr/local/bin/claude", "2.1.317"
	}
	switch {
	case f.installed && f.rendered == f.Version:
		s.Plugin = claudeplugin.PluginInfo{Installed: true, Enabled: true, Scope: "user", Version: f.rendered,
			FolderVersion: f.rendered, ReadFromFolder: f.Path + "/plugins/tally", Errors: []string{}, ErrorDetails: []claudeplugin.PluginErrorDetail{}}
		s.Health = claudeplugin.HealthOK
	case f.installed:
		s.Plugin.Installed, s.Plugin.Enabled, s.Plugin.FolderVersion = true, true, f.rendered
		s.Health = claudeplugin.HealthDegraded
		s.Advice = append(s.Advice, "Repair the plugin to load the current version.")
	default:
		s.Health = claudeplugin.HealthBroken
		s.Advice = append(s.Advice, "Install the Claude plugin.")
	}
	return s, nil
}
