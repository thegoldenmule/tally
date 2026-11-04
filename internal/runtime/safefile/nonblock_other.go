//go:build !unix

package safefile

// nonblock is 0 where the OS has no O_NONBLOCK; [open] refuses anything but
// a regular file before opening it.
const nonblock = 0
