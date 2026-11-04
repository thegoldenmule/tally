package app

import "fmt"

// ExitCodeError asks the CLI to exit with Code once RunDaemon has shut
// down and released the lock (update.ExitRestart = 75 after an update or a
// rollback under launchd/systemd, which then restart the daemon).
type ExitCodeError struct {
	Code int
	Err  error
}

// Error reports the wrapped error, or just the exit code when there is none.
func (e *ExitCodeError) Error() string {
	if e.Err == nil {
		return fmt.Sprintf("exit %d", e.Code)
	}
	return fmt.Sprintf("exit %d: %v", e.Code, e.Err)
}

// Unwrap returns the cause.
func (e *ExitCodeError) Unwrap() error { return e.Err }
