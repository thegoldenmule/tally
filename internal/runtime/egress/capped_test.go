package egress

import (
	"errors"
	"io"
	"testing"
)

// stutter returns (0, nil) before each chunk, which io.Reader allows.
type stutter struct {
	data []byte
	idle bool
}

func (s *stutter) Read(p []byte) (int, error) {
	if s.idle = !s.idle; s.idle {
		return 0, nil
	}
	if len(s.data) == 0 {
		return 0, io.EOF
	}
	n := copy(p, s.data)
	s.data = s.data[n:]
	return n, nil
}

func (s *stutter) Close() error { return nil }

// TestCappedZeroReads (review of L12): a body that returns (0, nil) at the
// cap cannot slip more bytes through; one of exactly the cap reads whole.
func TestCappedZeroReads(t *testing.T) {
	over := &capped{rc: &stutter{data: make([]byte, 11)}, left: 10}
	b, err := io.ReadAll(over)
	if !errors.Is(err, ErrResponseTooLarge) || len(b) > 10 {
		t.Fatalf("over the cap: %d bytes, %v", len(b), err)
	}
	exact := &capped{rc: &stutter{data: make([]byte, 10)}, left: 10}
	if b, err := io.ReadAll(exact); err != nil || len(b) != 10 {
		t.Fatalf("at the cap: %d bytes, %v", len(b), err)
	}
}
