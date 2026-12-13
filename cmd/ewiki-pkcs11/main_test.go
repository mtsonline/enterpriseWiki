//go:build cgo && linux

package main

import (
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/keys/p11proto"
)

// TestServeRefusesOthers: the helper answers only the user of the wiki; a
// connection of anybody else is closed without a word read or written.
// Labels other than the wiki's are refused (the token holds nothing else
// the helper would touch).
func TestServeRefusesOthers(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "helper.sock")
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	other := uint32(os.Getuid()) + 4242 // #nosec G115 -- a user id
	go func() {
		c, err := l.AcceptUnix()
		if err == nil {
			serve(c, &token{}, other) // an info answer would need no module
		}
	}()
	c, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	_ = p11proto.Write(c, p11proto.Request{Op: p11proto.OpInfo})
	var res p11proto.Response
	// closed (EOF, or reset because the request was never read), no answer
	if err := p11proto.Read(c, &res); err == nil {
		t.Fatalf("a stranger got an answer: %+v", res)
	}
	for _, label := range []string{"", "ewiki-", "other-1-ab", "ewiki-1-AB", "ewiki-1/../x", "ewiki-" + string(make([]byte, 80))} {
		if validLabel(label) {
			t.Fatalf("label %q taken", label)
		}
	}
	if !validLabel("ewiki-12-0a1b2c3d4e5f6a7b") {
		t.Fatal("a label of the wiki refused")
	}
}
