//go:build linux

package pluginrunner

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// A container gives a process that runs as an ordinary user no
// capabilities (Docker sets no ambient capabilities). For users of their
// own per plugin (decision of the project owner, 23.12.2026), the runner
// therefore starts as root in its container with only CAP_SETUID and
// CAP_SETGID, and DropTo makes it its own user at once, before it opens
// anything, keeping just these two. Under systemd this is not needed:
// AmbientCapabilities gives them to the runner's user directly.

// capsForPlugins are the only capabilities the runner keeps: to start a
// plugin as its own user and group.
const capsForPlugins = 1<<unix.CAP_SETUID | 1<<unix.CAP_SETGID

// ParseUser reads "UID:GID" (numbers; the runner's image knows no names).
func ParseUser(s string) (uid, gid int, err error) {
	a, b, ok := strings.Cut(s, ":")
	uid, err1 := strconv.Atoi(a)
	gid, err2 := strconv.Atoi(b)
	if !ok || err1 != nil || err2 != nil || uid <= 0 || gid <= 0 {
		return 0, 0, errors.New("the runner's user is UID:GID, two numbers above 0, for example 10003:10001")
	}
	return uid, gid, nil
}

// DropTo turns the runner, started as root, into uid:gid without other
// groups, keeping only CAP_SETUID and CAP_SETGID, on every thread of the
// process. Afterwards it checks what the kernel reports. Needs a program
// built without cgo (AllThreadsSyscall), as the shipped one is.
func DropTo(uid, gid int) error {
	if os.Getuid() != 0 {
		return errors.New("--user needs the runner to start as root (only with CAP_SETUID and CAP_SETGID)")
	}
	// keep the permitted capabilities across the change of user
	if err := allThreads(unix.SYS_PRCTL, unix.PR_SET_KEEPCAPS, 1, 0); err != nil {
		return fmt.Errorf("keeping capabilities: %w", err)
	}
	// Go changes groups and users on every thread
	if err := syscall.Setgroups([]int{}); err != nil {
		return fmt.Errorf("groups: %w", err)
	}
	if err := syscall.Setgid(gid); err != nil {
		return fmt.Errorf("group: %w", err)
	}
	if err := syscall.Setuid(uid); err != nil {
		return fmt.Errorf("user: %w", err)
	}
	hdr := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
	var data [2]unix.CapUserData
	data[0].Effective, data[0].Permitted = capsForPlugins, capsForPlugins
	if err := allThreads(unix.SYS_CAPSET, uintptr(unsafe.Pointer(&hdr)), uintptr(unsafe.Pointer(&data[0])), 0); err != nil { // #nosec G103 -- the kernel's interface for capabilities
		return fmt.Errorf("capabilities: %w", err)
	}
	if err := allThreads(unix.SYS_PRCTL, unix.PR_SET_KEEPCAPS, 0, 0); err != nil {
		return fmt.Errorf("keeping capabilities: %w", err)
	}
	return checkDropped(uid, gid)
}

func allThreads(trap, a1, a2, a3 uintptr) error {
	if _, _, e := syscall.AllThreadsSyscall(trap, a1, a2, a3); e != 0 {
		return e
	}
	return nil
}

// checkDropped reads what the kernel reports of this process: the users,
// groups and capabilities must be exactly what DropTo set.
func checkDropped(uid, gid int) error {
	f, err := os.Open("/proc/self/status")
	if err != nil {
		return err
	}
	defer f.Close()
	want := map[string]string{
		"Uid:":    fmt.Sprintf("%d\t%d\t%d\t%d", uid, uid, uid, uid),
		"Gid:":    fmt.Sprintf("%d\t%d\t%d\t%d", gid, gid, gid, gid),
		"Groups:": "",
		"CapEff:": fmt.Sprintf("%016x", capsForPlugins),
		"CapPrm:": fmt.Sprintf("%016x", capsForPlugins),
		"CapInh:": fmt.Sprintf("%016x", 0),
		"CapAmb:": fmt.Sprintf("%016x", 0),
	}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		key, val, _ := strings.Cut(sc.Text(), "\t")
		key = strings.TrimSpace(key)
		if w, ok := want[key]; ok {
			if strings.TrimSpace(val) != w {
				return fmt.Errorf("after the change of user the kernel reports %s %q, not %q", key, val, w)
			}
			delete(want, key)
		}
	}
	if len(want) > 0 {
		return fmt.Errorf("the kernel did not report %v", want)
	}
	return sc.Err()
}
