//go:build !darwin && !linux

package autostart

import "fmt"

// On Windows (and other systems) kardianos/service is not linked at all: it
// would use the Service Control Manager, which needs admin rights
// (PLAN.md §10.3), and its package init would run in every `tally hook`.

func newLaunchd(Env) Manager { return unsupported(KindLaunchd) }

func newSystemd(Env) Manager { return unsupported(KindSystemd) }

type unsupportedManager struct{ kind Kind }

func unsupported(k Kind) Manager { return unsupportedManager{kind: k} }

func (u unsupportedManager) err() error {
	return fmt.Errorf("autostart: %s is not available on this OS", u.kind)
}

func (u unsupportedManager) Kind() Kind                     { return u.kind }
func (u unsupportedManager) Location() string               { return "" }
func (u unsupportedManager) Supervised() bool               { return false }
func (u unsupportedManager) Install(Spec) ([]string, error) { return nil, u.err() }
func (u unsupportedManager) Uninstall() error               { return nil }
func (u unsupportedManager) Installed() (bool, error)       { return false, nil }
func (u unsupportedManager) Start() error                   { return u.err() }
