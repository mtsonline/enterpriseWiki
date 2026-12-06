//go:build cgo && linux

// Command ewiki-pkcs11 is the helper program that keeps the keys of the
// wiki in an HSM (key store driver "pkcs11", internal/keys/pkcs11.go).
//
// It alone loads the PKCS#11 module of the vendor, so the wiki stays a
// static program without cgo and a crash in the module never takes the
// wiki with it. It runs as a user of its own (decision of the project
// owner, 06.12.2026) and serves one Unix socket with the small protocol of
// internal/keys/p11proto: what the token can do, make a key, sign. It
// knows no command to export or delete a key; the keys it makes are
// sensitive and cannot be extracted.
//
// Who may talk to it: only the user of the wiki (-wiki-uid), as the kernel
// reports it for each connection (peer credentials); anybody else is
// refused before a word is read. The wiki checks the same of the helper.
//
//	ewiki-pkcs11 -module /usr/lib/softhsm/libsofthsm2.so -token ewiki \
//	  -pin-file /etc/ewiki-pkcs11/pin -socket /run/ewiki-pkcs11/helper.sock -wiki-uid 1000
//
// The PIN is read from a file that only the helper's user may read, never
// from the command line; the file is refused if others can read it.
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/keys/p11proto"
)

const (
	connTimeout = 15 * time.Second
	maxParallel = 16
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "ewiki-pkcs11:", err)
		os.Exit(1)
	}
}

func run() error {
	module := flag.String("module", "", "path of the PKCS#11 module of the HSM")
	label := flag.String("token", "", "label of the token")
	pinFile := flag.String("pin-file", "", "file with the PIN of the token (readable only by this user)")
	socket := flag.String("socket", "", "path of the Unix socket")
	wikiUID := flag.Int("wiki-uid", -1, "user id of the wiki, the only one served")
	flag.Parse()
	if *module == "" || *label == "" || *pinFile == "" || *socket == "" || *wikiUID < 0 {
		flag.Usage()
		return errors.New("-module, -token, -pin-file, -socket and -wiki-uid are needed")
	}
	if os.Getuid() == 0 {
		return errors.New("runs as a user of its own, never as root")
	}
	if *wikiUID == os.Getuid() {
		return errors.New("the wiki and the helper must be different users")
	}
	pin, err := readPIN(*pinFile)
	if err != nil {
		return err
	}
	tok, err := openToken(*module, *label, pin)
	clear(pin)
	if err != nil {
		return err
	}
	l, err := listen(*socket)
	if err != nil {
		return err
	}
	defer os.Remove(*socket)
	go func() {
		stop := make(chan os.Signal, 1)
		signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
		<-stop
		_ = l.Close()
	}()
	slog.Info("ewiki-pkcs11 ready", "token", *label, "cryptoki", tok.info.Cryptoki, "ml_dsa", tok.info.MLDSA, "ml_dsa_context", tok.info.MLDSAContext, "eddsa", tok.info.EdDSA)
	sem := make(chan struct{}, maxParallel)
	for {
		c, err := l.AcceptUnix()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		sem <- struct{}{}
		go func() {
			defer func() { <-sem }()
			serve(c, tok, uint32(*wikiUID)) // #nosec G115 -- checked not negative above
		}()
	}
}

// readPIN reads the PIN; the file must not be readable by group or others.
func readPIN(path string) ([]byte, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("%s may be readable only by its owner", path)
	}
	raw, err := os.ReadFile(path) // #nosec G304 -- the path is given by the operator
	if err != nil {
		return nil, err
	}
	return bytes.TrimSpace(raw), nil
}

// listen opens the socket. A stale socket of an earlier run is replaced;
// any other file there is left alone.
func listen(path string) (*net.UnixListener, error) {
	if fi, err := os.Lstat(path); err == nil {
		if fi.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("%s exists and is no socket", path)
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	}
	dir, err := os.Stat(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	if dir.Mode().Perm()&0o022 != 0 {
		return nil, fmt.Errorf("the directory of %s may be writable only by its owner", path)
	}
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	// who may talk is decided by the peer check; the mode only lets the
	// wiki's user connect at all
	if err := os.Chmod(path, 0o666); err != nil { // #nosec G302 -- access is checked per connection (peer credentials)
		_ = l.Close()
		return nil, err
	}
	return l, nil
}

// serve answers one request on c, after checking who is at the other end.
func serve(c *net.UnixConn, tok *token, wikiUID uint32) {
	defer c.Close()
	peer, err := p11proto.PeerUID(c)
	if err != nil || peer != wikiUID {
		slog.Warn("connection refused", "peer_uid", peer, "error", err)
		return
	}
	_ = c.SetDeadline(time.Now().Add(connTimeout))
	var req p11proto.Request
	if err := p11proto.Read(c, &req); err != nil {
		return
	}
	res := answer(tok, req)
	_ = p11proto.Write(c, res)
}

func answer(tok *token, req p11proto.Request) p11proto.Response {
	switch req.Op {
	case p11proto.OpInfo:
		info := tok.info
		return p11proto.Response{Info: &info}
	case p11proto.OpGenerate:
		if !validLabel(req.Label) {
			return p11proto.Response{Error: "bad label"}
		}
		ed, ml, err := tok.generate(req.Label)
		if err != nil {
			return p11proto.Response{Error: err.Error()}
		}
		return p11proto.Response{Ed25519: ed, MLDSA: ml}
	case p11proto.OpSign:
		if !validLabel(req.Label) {
			return p11proto.Response{Error: "bad label"}
		}
		sig, err := tok.sign(req.Label, req.Part, req.Data, req.Context)
		if err != nil {
			return p11proto.Response{Error: err.Error()}
		}
		return p11proto.Response{Signature: sig}
	}
	return p11proto.Response{Error: "unknown operation"}
}

// validLabel: labels the wiki makes ("ewiki-<id>-<hex>"), nothing else.
func validLabel(s string) bool {
	if len(s) < 7 || len(s) > 64 || s[:6] != "ewiki-" {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
			return false
		}
	}
	return true
}
