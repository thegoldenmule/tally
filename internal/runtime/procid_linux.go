//go:build linux

package runtime

import (
	"errors"
	"os"
	"strconv"
	"strings"
)

// ProcessIdentity returns an opaque token that is the same for the life of
// process pid and different for a later process that reuses the pid: its
// start time in clock ticks since boot (/proc/<pid>/stat field 22), plus the
// boot id so a reboot cannot repeat it.
func ProcessIdentity(pid int) (string, error) {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return "", err
	}
	s := string(b)
	i := strings.LastIndexByte(s, ')') // comm may contain spaces and parens
	if i < 0 {
		return "", errors.New("runtime: malformed /proc stat")
	}
	f := strings.Fields(s[i+1:])
	// f[0] is field 3 (state); starttime is field 22.
	if len(f) < 20 {
		return "", errors.New("runtime: short /proc stat")
	}
	boot, _ := os.ReadFile("/proc/sys/kernel/random/boot_id")
	return "linux:" + strings.TrimSpace(string(boot)) + ":" + f[19], nil
}
