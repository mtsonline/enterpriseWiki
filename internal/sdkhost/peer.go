//go:build linux

package sdkhost

import (
	"errors"
	"net"
	"sync/atomic"
	"syscall"
)

// peerPID returns the process at the other end of a Unix connection, as
// the kernel reports it (SO_PEERCRED): it cannot be forged by the peer.
func peerPID(c *net.UnixConn) (int, error) {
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
	return int(cred.Pid), nil
}

// peerListener accepts only connections of the process pid (set once the
// process is started); others are closed at once.
type peerListener struct {
	net.Listener
	pid atomic.Int32
}

func (l *peerListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		uc, ok := c.(*net.UnixConn)
		if !ok {
			_ = c.Close()
			return nil, errors.New("not a Unix connection")
		}
		got, err := peerPID(uc)
		if want := l.pid.Load(); err != nil || want == 0 || int32(got) != want { // #nosec G115 -- a process id
			_ = c.Close()
			continue
		}
		return c, nil
	}
}
