//go:build darwin

package runtime

import (
	"errors"
	"strconv"

	"golang.org/x/sys/unix"
)

// ProcessIdentity returns an opaque token that is the same for the life of
// process pid and different for a later process that reuses the pid: its
// start time from sysctl kern.proc.pid (kinfo_proc.p_starttime).
func ProcessIdentity(pid int) (string, error) {
	kp, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return "", err
	}
	if kp.Proc.P_pid != int32(pid) {
		return "", errors.New("runtime: no such process")
	}
	t := kp.Proc.P_starttime
	if t.Sec == 0 && t.Usec == 0 {
		return "", errors.New("runtime: no start time")
	}
	return "darwin:" + strconv.FormatInt(int64(t.Sec), 10) + "." + strconv.FormatInt(int64(t.Usec), 10), nil
}
