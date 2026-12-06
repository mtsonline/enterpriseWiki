//go:build !linux

package p11proto

import (
	"errors"
	"net"
)

var errLinux = errors.New("p11proto: the helper of PKCS#11 runs only on Linux (peer credentials of the socket)")

// PeerUID is available only on Linux.
func PeerUID(*net.UnixConn) (uint32, error) { return 0, errLinux }

// CheckSocket is available only on Linux.
func CheckSocket(string, uint32) error { return errLinux }
