//go:build linux

package p11proto

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"syscall"
)

// PeerUID returns the user id of the process at the other end of c, as
// the kernel saw it when the connection was made (SO_PEERCRED): it cannot
// be faked by the other side.
func PeerUID(c *net.UnixConn) (uint32, error) {
	raw, err := c.SyscallConn()
	if err != nil {
		return 0, err
	}
	var cred *syscall.Ucred
	var credErr error
	if err := raw.Control(func(fd uintptr) {
		cred, credErr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED) // #nosec G115 -- a file descriptor
	}); err != nil {
		return 0, err
	}
	if credErr != nil {
		return 0, credErr
	}
	return cred.Uid, nil
}

// CheckSocket checks the socket of the helper before the wiki uses it: its
// directory belongs to root or to the user of the helper and nobody else
// can write to it, so no other user can put a socket there; the socket
// belongs to the user of the helper.
func CheckSocket(path string, helperUID uint32) error {
	dir, err := os.Lstat(filepath.Dir(path))
	if err != nil {
		return err
	}
	ds, ok := dir.Sys().(*syscall.Stat_t)
	if !ok || !dir.IsDir() || (ds.Uid != 0 && ds.Uid != helperUID) || dir.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("p11proto: the directory of %s must belong to root or the helper and be writable by nobody else", path)
	}
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	fs, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || fi.Mode()&os.ModeSocket == 0 || fs.Uid != helperUID {
		return fmt.Errorf("p11proto: %s must be a socket of the user %d of the helper", path, helperUID)
	}
	return nil
}
