// Command runnerdrop checks pluginrunner.DropTo for its test
// (TestDropTo): started as root, it becomes UID:GID with only CAP_SETUID
// and CAP_SETGID, can still start a process as another user, and can no
// longer read a file only root may read.
package main

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"

	"github.com/mtsonline/enterprisewiki/internal/pluginrunner"
)

func main() {
	if len(os.Args) != 3 {
		fail("usage: runnerdrop UID:GID ROOT-ONLY-FILE")
	}
	uid, gid, err := pluginrunner.ParseUser(os.Args[1])
	if err != nil {
		fail(err.Error())
	}
	if err := pluginrunner.DropTo(uid, gid); err != nil {
		fail(err.Error())
	}
	if _, err := os.ReadFile(os.Args[2]); err == nil { // #nosec G703 -- a test program: the file its test names
		fail("still reads a file only root may read")
	}
	cmd := exec.Command("/usr/bin/id", "-u")
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uint32(uid + 1), Gid: uint32(uid + 1), Groups: []uint32{}}} // #nosec G115 -- a test's user id
	out, err := cmd.Output()
	if err != nil {
		fail("cannot start a process as another user: " + err.Error())
	}
	fmt.Printf("ok %s", out)
}

func fail(msg string) {
	fmt.Fprintln(os.Stderr, msg)
	os.Exit(1)
}
