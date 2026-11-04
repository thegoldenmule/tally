package spool

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/thegoldenmule/tally/internal/runtime/safefile"
)

// Reader is the daemon side of the spool (WP B, PLAN.md §7.1): it lists the
// complete records in spool/incoming/, parses them, deletes them after their
// events are committed, and moves malformed ones to spool/quarantine/.
type Reader struct {
	// Incoming is <data>/spool/incoming.
	Incoming string
	// Quarantine is <data>/spool/quarantine.
	Quarantine string
}

// NewReader returns the reader for the spool root <data>/spool.
func NewReader(spoolDir string) Reader {
	return Reader{Incoming: filepath.Join(spoolDir, IncomingDir), Quarantine: filepath.Join(spoolDir, QuarantineDir)}
}

// Ensure creates the incoming and quarantine directories.
func (r Reader) Ensure() error {
	for _, d := range []string{r.Incoming, r.Quarantine} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return fmt.Errorf("spool: %w", err)
		}
	}
	return nil
}

// Pending returns the names of the record files in Incoming ("<id>.json"),
// sorted by name, which is ULID (time) order. Dot files, directories and
// other extensions are ignored. A missing directory yields no names.
func (r Reader) Pending() ([]string, error) {
	ents, err := os.ReadDir(r.Incoming)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("spool: %w", err)
	}
	var names []string
	for _, e := range ents {
		n := e.Name()
		if e.IsDir() || strings.HasPrefix(n, ".") || filepath.Ext(n) != FileExt {
			continue
		}
		names = append(names, n)
	}
	slices.Sort(names)
	return names, nil
}

// Item is one parsed incoming record.
type Item struct {
	// Name is the file name in Incoming.
	Name   string
	Record *Record
}

// ParseError is a record file that could not be read, decoded or validated.
type ParseError struct {
	Name string
	Err  error
}

// Error names the file and the decode or validation failure.
func (e *ParseError) Error() string { return fmt.Sprintf("spool: %s: %v", e.Name, e.Err) }

// Unwrap returns the underlying decode or validation error.
func (e *ParseError) Unwrap() error { return e.Err }

// Read parses the named incoming files. Files that vanished meanwhile are
// left out silently. Files that fail to decode or validate are returned in
// bad for the caller to [Reader.QuarantineFile]; files that could not be
// read (permission denied, a Windows sharing violation while another
// process holds them) are returned in unreadable and must be left in place
// for the next pass. Items are sorted by (received_at, id), which is ULID
// order refined below the millisecond, the order the day fixtures'
// derivation rules use.
//
// Only regular files of at most [MaxRecordFileBytes] are read: a symlink, a
// FIFO, a device or an oversized file is never followed or opened and goes
// to bad (the hook writes nothing of the kind). A record whose parsing
// panics goes to bad too, so it cannot stall every later pass.
func (r Reader) Read(names []string) (items []Item, bad, unreadable []*ParseError) {
	for _, n := range names {
		data, err := safefile.ReadFile(filepath.Join(r.Incoming, n), MaxRecordFileBytes)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if errors.Is(err, safefile.ErrNotRegular) || errors.Is(err, safefile.ErrTooLarge) {
			bad = append(bad, &ParseError{Name: n, Err: err})
			continue
		}
		if err != nil {
			unreadable = append(unreadable, &ParseError{Name: n, Err: err})
			continue
		}
		rec, err := safeParse(data)
		if err != nil {
			bad = append(bad, &ParseError{Name: n, Err: err})
			continue
		}
		items = append(items, Item{Name: n, Record: rec})
	}
	slices.SortStableFunc(items, func(a, b Item) int {
		if c := a.Record.ReceivedAt.Compare(b.Record.ReceivedAt); c != 0 {
			return c
		}
		return cmp.Compare(a.Record.ID, b.Record.ID)
	})
	return items, bad, unreadable
}

// MaxRecordFileBytes caps the size of a record file the reader reads. The
// hook keeps far less than this (stdin is cut at [MaxStdinBytes], and only
// a few payload keys and capped text fields are kept).
const MaxRecordFileBytes = 4 << 20

// parse is the record parser; tests replace it to inject a panic.
var parse = Parse

// safeParse is parse with a panic turned into an error that names only
// the panic value's type (the value could hold record text).
func safeParse(data []byte) (rec *Record, err error) {
	defer func() {
		if p := recover(); p != nil {
			rec, err = nil, fmt.Errorf("spool: parsing the record panicked (%T)", p)
		}
	}()
	return parse(data)
}

// Remove deletes an ingested file. A file that is already gone is not an error.
func (r Reader) Remove(name string) error {
	err := os.Remove(filepath.Join(r.Incoming, name))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("spool: %w", err)
	}
	return nil
}

// QuarantineFile moves a malformed file to Quarantine (keeping its name, or
// adding -2, -3, … when a file of that name is already there) and writes the
// reason next to it as <name>.error.txt. It returns the new path.
func (r Reader) QuarantineFile(name string, reason error) (string, error) {
	if err := os.MkdirAll(r.Quarantine, 0o700); err != nil {
		return "", fmt.Errorf("spool: %w", err)
	}
	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	dst := filepath.Join(r.Quarantine, name)
	for i := 2; ; i++ {
		if _, err := os.Lstat(dst); errors.Is(err, fs.ErrNotExist) {
			break
		}
		dst = filepath.Join(r.Quarantine, fmt.Sprintf("%s-%d%s", base, i, ext))
	}
	if err := os.Rename(filepath.Join(r.Incoming, name), dst); err != nil {
		return "", fmt.Errorf("spool: quarantine %s: %w", name, err)
	}
	if reason != nil {
		_ = os.WriteFile(dst+".error.txt", []byte(reason.Error()+"\n"), 0o600)
	}
	return dst, nil
}

// QuarantineCount returns how many records are in Quarantine (for `doctor`).
func (r Reader) QuarantineCount() (int, error) {
	ents, err := os.ReadDir(r.Quarantine)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("spool: %w", err)
	}
	n := 0
	for _, e := range ents {
		if !e.IsDir() && filepath.Ext(e.Name()) == FileExt {
			n++
		}
	}
	return n, nil
}
