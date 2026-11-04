package export

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// seconds is an entry's duration exactly as stored: whole seconds without a
// fraction, otherwise the exact decimal. Nothing is rounded to a grid or to
// minutes here (the day grid already governs entry bounds).
func seconds(e ApprovedEntry) string {
	return strconv.FormatFloat(e.End.Sub(e.Start).Seconds(), 'f', -1, 64)
}

// refsString renders external refs as sorted "name=id" pairs joined by ";".
func refsString(m map[string]string) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = k + "=" + m[k]
	}
	return strings.Join(parts, ";")
}

func location(o Options) *time.Location {
	if o.Location != nil {
		return o.Location
	}
	return time.UTC
}

// writeNew writes data to a new file in dir named
// tally-<from>_<to>-<now>.<ext> (a numeric suffix keeps names unique when two
// exports share a second) and returns its absolute path.
func writeNew(o Options, ext string, data []byte) (string, error) {
	if o.Dir == "" {
		return "", errors.New("export: no output directory")
	}
	if err := os.MkdirAll(o.Dir, 0o700); err != nil {
		return "", fmt.Errorf("export: %w", err)
	}
	now := o.Now
	if now.IsZero() {
		now = time.Now()
	}
	base := fmt.Sprintf("tally-%s_%s-%s", o.From, o.To, now.UTC().Format("20060102T150405Z"))
	for n := 1; n < 1000; n++ {
		name := base + "." + ext
		if n > 1 {
			name = fmt.Sprintf("%s-%d.%s", base, n, ext)
		}
		path := filepath.Join(o.Dir, name)
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("export: %w", err)
		}
		if _, err := f.Write(data); err != nil {
			_ = f.Close()
			_ = os.Remove(path)
			return "", fmt.Errorf("export: %w", err)
		}
		if err := f.Close(); err != nil {
			_ = os.Remove(path)
			return "", fmt.Errorf("export: %w", err)
		}
		abs, err := filepath.Abs(path)
		if err != nil {
			return path, nil
		}
		return abs, nil
	}
	return "", errors.New("export: could not find a free file name")
}

func ids(entries []ApprovedEntry) []string {
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.ID
	}
	return out
}
