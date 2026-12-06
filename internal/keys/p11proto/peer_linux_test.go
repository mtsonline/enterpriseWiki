//go:build linux

package p11proto

import (
	"net"
	"os"
	"path/filepath"
	"testing"
)

// TestCheckSocket: the socket of the helper is used only if it belongs to
// the helper's user and lies in a directory of root or the helper that
// nobody else can write to; the peer user is the one the kernel reports.
func TestCheckSocket(t *testing.T) {
	uid := uint32(os.Getuid()) // #nosec G115 -- a user id
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(dir, "helper.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if err := CheckSocket(sock, uid); err != nil {
		t.Fatalf("the helper's own socket: %v", err)
	}
	if err := CheckSocket(sock, uid+4242); err == nil {
		t.Fatal("a socket of another user is taken")
	}
	if err := os.Chmod(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := CheckSocket(sock, uid); err == nil {
		t.Fatal("a directory others can write to is taken")
	}
	if err := os.Chmod(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	plain := filepath.Join(dir, "file")
	if err := os.WriteFile(plain, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := CheckSocket(plain, uid); err == nil {
		t.Fatal("a file that is no socket is taken")
	}
	go func() {
		c, err := l.Accept()
		if err == nil {
			defer c.Close()
			_ = Write(c, Response{Info: &Info{Token: "t"}})
		}
	}()
	c, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	peer, err := PeerUID(c.(*net.UnixConn))
	if err != nil || peer != uid {
		t.Fatalf("peer user: %d %v", peer, err)
	}
	var res Response
	if err := Read(c, &res); err != nil || res.Info == nil || res.Info.Token != "t" {
		t.Fatalf("frame: %+v %v", res, err)
	}
}
