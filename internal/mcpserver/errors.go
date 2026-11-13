package mcpserver

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/thegoldenmule/tally/internal/runtime/client"
)

// toolErr is a tool failure whose text is exactly what the model sees: the
// SDK turns a handler error into an isError result with err.Error() as its
// only content.
type toolErr struct {
	msg   string
	cause error
}

func (e *toolErr) Error() string { return e.msg }
func (e *toolErr) Unwrap() error { return e.cause }

// errorf returns a tool error with a fixed text (input problems, resolution
// failures).
func errorf(msg string) error { return &toolErr{msg: msg} }

// hintLocked is added to a 423 (the day is approved, PLAN.md §5.2).
const hintLocked = "the day is approved; ask the user before reopening it (set_day_status)"

// toolError maps an error from a handler to the tool error the model sees
// (docs/MCP-PLAN.md §5.1 "Errors"):
//   - a daemon problem (*client.StatusError): its detail and each
//     errors[].message on their own lines, verbatim, so the model reads the
//     API's refusal exactly as the UI shows it; a 423 adds [hintLocked];
//     a 5xx passes on only its detail, prefixed "tally's daemon failed: ";
//   - a daemon that is down and could not be started: the daemonDown text;
//   - anything already a tool error: unchanged.
func toolError(err error) error {
	if err == nil {
		return nil
	}
	var te *toolErr
	if errors.As(err, &te) {
		return te
	}
	var se *client.StatusError
	if errors.As(err, &se) {
		return &toolErr{msg: problemText(se), cause: err}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return &toolErr{msg: "tally's daemon did not answer in time: " + err.Error(), cause: err}
	}
	return &toolErr{msg: err.Error(), cause: err}
}

// problemText is the verbatim text of a problem document. For a 5xx only
// the detail is passed on: huma puts internal err.Error() strings (paths,
// SQL) into errors[].message there.
func problemText(se *client.StatusError) string {
	if se.Status >= 500 {
		return "tally's daemon failed: " + se.Detail
	}
	lines := []string{se.Detail}
	for _, m := range se.Messages {
		if m != "" && m != se.Detail {
			lines = append(lines, m)
		}
	}
	text := strings.Join(lines, "\n")
	if se.Status == http.StatusLocked {
		text += "\n" + hintLocked
	}
	return text
}

// statusOf returns the HTTP status of a daemon problem in err, or 0.
func statusOf(err error) int {
	var se *client.StatusError
	if errors.As(err, &se) {
		return se.Status
	}
	return 0
}
