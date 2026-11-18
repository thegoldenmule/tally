// Package safefile reads small files that a user, a repository or another
// process controls without trusting what kind of file they are. A FIFO
// blocks open or read forever, a device such as /dev/zero never ends and a
// symlink can point at either, so every read here refuses anything but a
// regular file (symlinks included) before reading it, opens without
// blocking, checks the opened file again and caps how much it reads.
//
// It depends on the standard library only: the hook's fast path uses it.
package safefile

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// ErrNotRegular is returned for a path that is a symlink, a directory, a
// FIFO, a device or a socket.
var ErrNotRegular = errors.New("safefile: not a regular file")

// ErrTooLarge is returned by [ReadFile] for a file longer than its limit.
var ErrTooLarge = errors.New("safefile: file too large")

// open returns the regular file at path, opened for reading. It refuses
// anything [os.Lstat] does not report as regular, opens with O_NONBLOCK
// where the OS has it (so a FIFO swapped in after the Lstat cannot block)
// and checks the opened file once more.
func open(path string) (*os.File, error) {
	return openRegular(path, os.Lstat, os.OpenFile)
}

func openRegular(path string, lstat func(string) (os.FileInfo, error), openFile func(string, int, os.FileMode) (*os.File, error)) (*os.File, error) {
	fi, err := lstat(path)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s", ErrNotRegular, path)
	}
	f, err := openFile(path, os.O_RDONLY|nonblock, 0)
	if err != nil {
		return nil, err
	}
	if opened, err := f.Stat(); err != nil || !opened.Mode().IsRegular() || !os.SameFile(fi, opened) {
		_ = f.Close()
		if err == nil {
			err = fmt.Errorf("%w: %s", ErrNotRegular, path)
		}
		return nil, err
	}
	return f, nil
}

// ReadFile returns the whole content of the regular file at path, or
// [ErrTooLarge] when it is longer than max bytes. It never follows a
// symlink and never opens a FIFO or a device ([ErrNotRegular]).
func ReadFile(path string, max int64) ([]byte, error) {
	f, err := open(path)
	return readFile(f, err, path, max)
}

// ReadRootFile is ReadFile relative to an already opened directory.
func ReadRootFile(root *os.Root, name string, max int64) ([]byte, error) {
	f, err := openRegular(name, root.Lstat, root.OpenFile)
	return readFile(f, err, name, max)
}

func readFile(f *os.File, err error, path string, max int64) ([]byte, error) {
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > max {
		return nil, fmt.Errorf("%w: %s is over %d bytes", ErrTooLarge, path, max)
	}
	return b, nil
}

// IsUNC reports whether p is a UNC network path (\\server\share or
// //server/share, either slash, on any OS). Reading one can block on the
// network or hand the user's credentials to the server (NTLM), so local
// readers refuse to follow one.
func IsUNC(p string) bool {
	return len(p) >= 2 && (p[0] == '\\' || p[0] == '/') && (p[1] == '\\' || p[1] == '/')
}

// LocalAbs reports whether p is absolute on the running OS and not a UNC
// path: a directory tally may read files in or run git in.
func LocalAbs(p string) bool {
	return filepath.IsAbs(p) && !IsUNC(p)
}

// ReadHead returns at most the first max bytes of the regular file at path
// and whether the file was longer (the content was cut). Like [ReadFile]
// it refuses symlinks, FIFOs and devices.
func ReadHead(path string, max int64) (b []byte, truncated bool, err error) {
	f, err := open(path)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	b, err = io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return nil, false, err
	}
	if int64(len(b)) > max {
		return b[:max], true, nil
	}
	return b, false, nil
}
