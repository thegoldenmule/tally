package mcpserver

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"testing"
)

// TestIsDecode pins the error classes do() relies on: only a 2xx body that
// failed to decode counts as "applied"; a dropped connection (a transport
// error wrapping io.ErrUnexpectedEOF) and a marshal failure do not.
func TestIsDecode(t *testing.T) {
	var se *json.SyntaxError
	if err := json.Unmarshal([]byte("{x"), &struct{}{}); !errors.As(err, &se) {
		t.Fatalf("want a SyntaxError, got %v", err)
	}
	for _, c := range []struct {
		name      string
		err       error
		decode    bool
		transport bool
	}{
		{"syntax", fmt.Errorf("decode: %w", se), true, false},
		{"type", &json.UnmarshalTypeError{Value: "string"}, true, false},
		{"truncated body", fmt.Errorf("decode: %w", io.ErrUnexpectedEOF), true, false},
		{"dropped connection", &url.Error{Op: "Post", URL: "http://127.0.0.1/api/entries", Err: io.ErrUnexpectedEOF}, false, true},
		{"marshal", &json.MarshalerError{Err: io.ErrUnexpectedEOF}, false, false},
	} {
		if got := isDecode(c.err); got != c.decode {
			t.Errorf("%s: isDecode = %v, want %v", c.name, got, c.decode)
		}
		if got := isTransport(c.err); got != c.transport {
			t.Errorf("%s: isTransport = %v, want %v", c.name, got, c.transport)
		}
	}
}
