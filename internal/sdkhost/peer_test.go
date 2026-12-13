//go:build linux

package sdkhost

import (
	"syscall"
	"testing"
)

// TestPeerMatches: a known PID must match exactly; without one, the user
// must; with neither, nobody is accepted.
func TestPeerMatches(t *testing.T) {
	cred := &syscall.Ucred{Pid: 42, Uid: 1000}
	for _, c := range []struct {
		peer Peer
		want bool
	}{
		{Peer{PID: 42, UID: -1}, true},
		{Peer{PID: 43, UID: -1}, false},
		{Peer{PID: 43, UID: 1000}, false}, // the PID decides when it is known
		{Peer{UID: 1000}, true},
		{Peer{UID: 1001}, false},
		{Peer{UID: -1}, false},
		{Peer{PID: -5, UID: -1}, false},
	} {
		if got := c.peer.matches(cred); got != c.want {
			t.Errorf("%+v: %v", c.peer, got)
		}
	}
}
