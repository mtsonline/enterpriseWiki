//go:build linux

package sdkhost

import (
	"errors"
	"fmt"
	"net"
	"sync/atomic"
	"syscall"
)

// peerCred returns the process at the other end of a Unix connection,
// as the kernel reports it (SO_PEERCRED): it cannot be forged by the peer.
func peerCred(c *net.UnixConn) (*syscall.Ucred, error) {
	raw, err := c.SyscallConn()
	if err != nil {
		return nil, err
	}
	var cred *syscall.Ucred
	var credErr error
	if err := raw.Control(func(fd uintptr) {
		cred, credErr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED) // #nosec G115 -- a file descriptor
	}); err != nil {
		return nil, err
	}
	return cred, credErr
}

// matches reports whether the credentials are those of peer: the PID if
// known, else the user; with neither, nothing matches.
func (peer Peer) matches(cred *syscall.Ucred) bool {
	switch {
	case peer.PID > 0:
		return int(cred.Pid) == peer.PID
	case peer.UID >= 0:
		return int(cred.Uid) == peer.UID
	}
	return false
}

// checkPeer refuses a connection whose other end is not peer.
func checkPeer(c net.Conn, peer Peer) error {
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return errors.New("not a Unix connection")
	}
	cred, err := peerCred(uc)
	if err != nil {
		return err
	}
	if !peer.matches(cred) {
		return fmt.Errorf("the other end is process %d of user %d, not the plugin", cred.Pid, cred.Uid)
	}
	return nil
}

// peerListener accepts only connections of the plugin's process (set once
// the process is started); others are closed at once.
type peerListener struct {
	net.Listener
	peer atomic.Pointer[Peer]
}

func (l *peerListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if _, ok := c.(*net.UnixConn); !ok {
			_ = c.Close()
			return nil, errors.New("not a Unix connection")
		}
		peer := l.peer.Load()
		if peer == nil || checkPeer(c, *peer) != nil {
			_ = c.Close()
			continue
		}
		return c, nil
	}
}
