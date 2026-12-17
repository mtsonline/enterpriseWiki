// Package imaptest is a mailbox for tests: an IMAP server on 127.0.0.1
// (without TLS) with just what the wiki uses (LOGIN, SELECT, UID SEARCH
// UNSEEN, UID FETCH BODY.PEEK[], UID STORE, EXPUNGE, LOGOUT). The tests
// against a real mail server are in internal/mail (EWIKI_TEST_IMAP). Only
// tests import it.
package imaptest

import (
	"bufio"
	"fmt"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// Username and Password sign in to the mailbox.
const (
	Username = "wiki"
	Password = "secret"
)

// Server is the mailbox.
type Server struct {
	ln   net.Listener
	mu   sync.Mutex
	next uint32
	mail map[uint32][]byte
	seen map[uint32]bool
}

// New starts a mailbox, stopped at the end of the test.
func New(t testing.TB) *Server {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &Server{ln: ln, next: 1, mail: map[uint32][]byte{}, seen: map[uint32]bool{}}
	t.Cleanup(func() { _ = ln.Close() })
	// safe: a mailbox for tests only, never part of the running wiki
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			// safe: a mailbox for tests only, never part of the running wiki
			go f.serve(c)
		}
	}()
	return f
}

// Port is the port of the server.
func (f *Server) Port() int { return f.ln.Addr().(*net.TCPAddr).Port }

// Add puts a mail (with LF or CRLF line ends) into the mailbox.
func (f *Server) Add(mail string) uint32 {
	f.mu.Lock()
	defer f.mu.Unlock()
	uid := f.next
	f.next++
	f.mail[uid] = []byte(strings.ReplaceAll(strings.ReplaceAll(mail, "\r\n", "\n"), "\n", "\r\n"))
	return uid
}

// Unread counts the mails not marked read.
func (f *Server) Unread() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for uid := range f.mail {
		if !f.seen[uid] {
			n++
		}
	}
	return n
}

func (f *Server) serve(c net.Conn) {
	defer c.Close()
	r := bufio.NewReader(c)
	fmt.Fprint(c, "* OK fake IMAP ready\r\n")
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		tag, cmd, _ := strings.Cut(strings.TrimRight(line, "\r\n"), " ")
		upper := strings.ToUpper(cmd)
		switch {
		case strings.HasPrefix(upper, "LOGIN "):
			if cmd != fmt.Sprintf("LOGIN %q %q", Username, Password) {
				fmt.Fprintf(c, "%s NO wrong password\r\n", tag)
				continue
			}
		case strings.HasPrefix(upper, "SELECT "):
			fmt.Fprint(c, "* FLAGS (\\Seen \\Deleted)\r\n")
		case upper == "UID SEARCH UNSEEN":
			f.mu.Lock()
			var uids []string
			for uid := uint32(1); uid < f.next; uid++ {
				if _, ok := f.mail[uid]; ok && !f.seen[uid] {
					uids = append(uids, strconv.FormatUint(uint64(uid), 10))
				}
			}
			f.mu.Unlock()
			fmt.Fprintf(c, "* SEARCH %s\r\n", strings.Join(uids, " "))
		case strings.HasPrefix(upper, "UID FETCH "):
			uid, _ := strconv.ParseUint(strings.Fields(cmd)[2], 10, 32)
			f.mu.Lock()
			m, ok := f.mail[uint32(uid)]
			f.mu.Unlock()
			if ok {
				fmt.Fprintf(c, "* 1 FETCH (UID %d BODY[] {%d}\r\n%s)\r\n", uid, len(m), m)
			}
		case strings.HasPrefix(upper, "UID STORE "):
			uid, _ := strconv.ParseUint(strings.Fields(cmd)[2], 10, 32)
			f.mu.Lock()
			f.seen[uint32(uid)] = true
			if strings.Contains(cmd, `\Deleted`) {
				delete(f.mail, uint32(uid))
			}
			f.mu.Unlock()
		case upper == "EXPUNGE":
		case upper == "LOGOUT":
			fmt.Fprintf(c, "* BYE\r\n%s OK bye\r\n", tag)
			return
		default:
			fmt.Fprintf(c, "%s BAD unknown command\r\n", tag)
			continue
		}
		fmt.Fprintf(c, "%s OK done\r\n", tag)
	}
}
