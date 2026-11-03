//go:build !windows

package runtime

import "syscall"

func pgrp() int { return syscall.Getpgrp() }
