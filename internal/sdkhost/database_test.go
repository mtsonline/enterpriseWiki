//go:build linux

package sdkhost

import (
	"context"
	"errors"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// fakeDatabase records what the host does with a plugin's database.
type fakeDatabase struct {
	mu       sync.Mutex
	prepared int
	err      error
	tokens   []string
	accepted int
}

func (f *fakeDatabase) Prepare(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.prepared++
	return f.err
}

func (f *fakeDatabase) Serve(lis net.Listener, token string) {
	f.mu.Lock()
	f.tokens = append(f.tokens, token)
	f.mu.Unlock()
	go func() {
		for {
			c, err := lis.Accept()
			if err != nil {
				return
			}
			f.mu.Lock()
			f.accepted++
			f.mu.Unlock()
			_ = c.Close()
		}
	}()
}

// TestDatabaseSocket: the database is prepared before the process starts
// and served on a socket of the run that only the plugin's process may
// use; a refusal switches the plugin off, any other error is tried again.
func TestDatabaseSocket(t *testing.T) {
	bin, sum := helloPlugin(t)
	dir := filepath.Join(t.TempDir(), "example.hello")
	db := &fakeDatabase{}
	p, err := Start(Spec{Sandbox: sandbox(), ID: "example.hello", Version: "1.0.0", Binary: bin, ManifestSHA256: sum, Dir: dir,
		HostVersion: "test", Limits: fast(), Database: db}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Stop()
	waitState(t, p, StateRunning)
	db.mu.Lock()
	prepared, tokens := db.prepared, len(db.tokens)
	db.mu.Unlock()
	if prepared != 1 || tokens != 1 {
		t.Fatalf("prepared %d, served %d", prepared, tokens)
	}
	runs, _ := filepath.Glob(filepath.Join(dir, "run-*"))
	if len(runs) != 1 {
		t.Fatalf("runs %v", runs)
	}
	sock := filepath.Join(runs[0], databaseSocketName)
	fi, err := os.Stat(sock)
	if err != nil || fi.Mode().Perm() != 0o600 || fi.Mode()&os.ModeSocket == 0 {
		t.Fatalf("database socket: %v %v", err, fi)
	}
	// another process (this test) is closed before the database sees it
	c, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := c.Read(make([]byte, 1)); err == nil {
		t.Fatal("another process got an answer on the database socket")
	}
	_ = c.Close()
	db.mu.Lock()
	accepted := db.accepted
	db.mu.Unlock()
	if accepted != 0 {
		t.Fatal("the database served another process")
	}

	// the URL the plugin gets: the run's directory, the token, nothing else
	u, err := url.Parse(DatabaseURL(runs[0], "tok"))
	if err != nil {
		t.Fatal(err)
	}
	if pw, _ := u.User.Password(); pw != "tok" || u.Query().Get("host") != runs[0] || u.Query().Get("sslmode") != "disable" {
		t.Fatalf("url %s", u)
	}
}

func TestDatabaseRefused(t *testing.T) {
	bin, sum := helloPlugin(t)
	refused := &fakeDatabase{err: errors.Join(ErrSpawnRefused, errors.New("broken migration"))}
	p, err := Start(Spec{Sandbox: sandbox(), ID: "example.hello", Version: "1.0.0", Binary: bin, ManifestSHA256: sum,
		Dir: filepath.Join(t.TempDir(), "example.hello"), HostVersion: "test", Limits: fast(), Database: refused}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Stop()
	st := waitState(t, p, StateDisabled)
	refused.mu.Lock()
	n := refused.prepared
	refused.mu.Unlock()
	if st.PID != 0 || n != 1 {
		t.Fatalf("refused database: %+v, prepared %d", st, n)
	}

	// out of reach for a moment: tried again, the process is not started
	away := &fakeDatabase{err: errors.New("connection refused")}
	p2, err := Start(Spec{Sandbox: sandbox(), ID: "example.hello", Version: "1.0.0", Binary: bin, ManifestSHA256: sum,
		Dir: filepath.Join(t.TempDir(), "example.hello"), HostVersion: "test", Limits: fast(), Database: away}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer p2.Stop()
	deadline := time.Now().Add(10 * time.Second)
	for {
		away.mu.Lock()
		n := away.prepared
		away.mu.Unlock()
		if n >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("not tried again: %+v", p2.Status())
		}
		time.Sleep(20 * time.Millisecond)
	}
	if st := p2.Status(); st.PID != 0 {
		t.Fatalf("started without its database: %+v", st)
	}
}
