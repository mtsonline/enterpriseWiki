//go:build linux

package pluginrunner

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/safe"
	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
)

// runnerWait is how long the wiki waits for a runner that is not there
// yet (both services start at the same time).
var runnerWait = 2 * time.Minute

// Client is the wiki's side: an sdkhost.Spawner that starts plugins
// through the runner. The runner must be another user than the wiki (its
// socket's other end is checked); that user is the peer the host then
// accepts on its sockets.
type Client struct {
	socket string
	secret []byte
	http   *http.Client
	// Check marks the plugins it starts as plugins of a check (see
	// SpawnRequest.Check).
	Check bool
}

// NewClient talks to the runner at socket with the shared secret.
func NewClient(socket string, secret []byte) (*Client, error) {
	if len(secret) < 32 {
		return nil, errors.New("the shared secret must have at least 32 bytes")
	}
	c := &Client{socket: socket, secret: secret}
	c.http = &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socket)
		},
		MaxIdleConns: 4,
	}}
	return c, nil
}

// send sends one signed request and returns the open answer.
func (c *Client) send(ctx context.Context, method, path string, body []byte) (*http.Response, error) {
	nonce := make([]byte, 24)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	ts := time.Now().Unix()
	n := hex.EncodeToString(nonce)
	req, err := http.NewRequestWithContext(ctx, method, "http://runner"+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set(HeaderAuth, strconv.FormatInt(ts, 10)+":"+n+":"+Sign(c.secret, ts, n, method, path, body))
	return c.http.Do(req)
}

// answerError is the error of an answer that is not a success.
func answerError(res *http.Response) error {
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	err := fmt.Errorf("runner: %s: %s", res.Status, bytes.TrimSpace(raw))
	if res.StatusCode == http.StatusForbidden || res.StatusCode == http.StatusBadRequest {
		// the runner will never do this: not worth trying again
		err = fmt.Errorf("%w: %v", sdkhost.ErrSpawnRefused, err)
	}
	return err
}

// call sends one signed request; out (if not nil) gets the JSON answer.
func (c *Client) call(ctx context.Context, method, path string, body []byte, out any) (int, error) {
	res, err := c.send(ctx, method, path, body)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		return res.StatusCode, answerError(res)
	}
	raw, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if out != nil && res.StatusCode == http.StatusOK {
		if err := json.Unmarshal(raw, out); err != nil {
			return res.StatusCode, fmt.Errorf("runner: %w", err)
		}
	}
	return res.StatusCode, nil
}

// Status asks how the runner confines plugins.
func (c *Client) Status(ctx context.Context) (StatusResponse, error) {
	var st StatusResponse
	_, err := c.call(ctx, http.MethodGet, "/v1/status", nil, &st)
	return st, err
}

// Sandbox is the runner's: Landlock of its kernel (gVisor may differ from
// the wiki's), or off when both the wiki and the runner say so.
func (c *Client) Sandbox(s sdkhost.Sandbox) (string, error) {
	// the runner may start after the wiki: wait for it a while
	ctx, cancel := context.WithTimeout(context.Background(), runnerWait)
	defer cancel()
	var st StatusResponse
	var err error
	for {
		if st, err = c.Status(ctx); err == nil || errors.Is(err, sdkhost.ErrSpawnRefused) || ctx.Err() != nil {
			break
		}
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
		}
	}
	switch {
	case err != nil:
		return "", err
	case st.SandboxOff != s.Off:
		return "", errors.New("runner: its sandbox setting differs from the wiki's (plugins.sandbox)")
	case st.SandboxOff:
		return "off", nil
	case st.LandlockABI < 1:
		return "", errors.New("runner: its kernel offers no Landlock")
	}
	return fmt.Sprintf("landlock-%d", st.LandlockABI), nil
}

// Spawn starts one run of a plugin in the runner.
func (c *Client) Spawn(s sdkhost.SpawnSpec) (sdkhost.Process, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	st, err := c.Status(ctx)
	if err != nil {
		return nil, err
	}
	if st.UID == os.Getuid() && !sameUserForTests {
		return nil, errors.New("runner: it runs as the wiki's user; it must be another")
	}
	if st.SandboxOff != s.Sandbox.Off {
		// the operator decides about the sandbox in both places alike
		return nil, errors.New("runner: its sandbox setting differs from the wiki's (plugins.sandbox)")
	}
	body, _ := json.Marshal(SpawnRequest{ID: s.ID, Program: s.Binary, Dir: s.Dir, Check: c.Check,
		OpenFiles: s.Limits.OpenFiles, MemoryBytes: s.Limits.MemoryBytes, FileBytes: s.Limits.FileBytes, Processes: s.Limits.Processes})
	var res SpawnResponse
	if _, err := c.call(ctx, http.MethodPost, "/v1/spawn", body, &res); err != nil {
		return nil, err
	}
	uid, err := runUID(st, res)
	if err != nil {
		c.endRefused(res.Handle)
		return nil, err
	}
	p := &remoteProcess{c: c, handle: res.Handle, uid: uid, exited: make(chan error, 1), ended: make(chan struct{})}
	// a panic while waiting must still end the run for the wiki
	safe.Go(nil, "plugin runner: waiting", func() {
		if err := safe.Do(nil, "plugin runner: waiting", func() error { p.watch(); return nil }); err != nil {
			close(p.ended)
			p.exited <- err
		}
	})
	return p, nil
}

// runUID is the only user the wiki accepts at the sockets of a run:
// without own users the runner's, with them the plugin's own from the
// runner's range (which never holds root). Never the wiki's own user.
func runUID(st StatusResponse, res SpawnResponse) (int, error) {
	uid := res.UID
	if st.PluginUIDs == "" {
		if uid == 0 {
			uid = st.UID // a runner that does not name the user yet
		}
		if uid != st.UID {
			return 0, fmt.Errorf("runner: the plugin runs as user %d, not as the runner's user %d", uid, st.UID)
		}
	} else {
		r, err := ParseUIDRange(st.PluginUIDs)
		if err != nil || !r.Contains(uid) {
			return 0, fmt.Errorf("runner: the plugin's user %d is not in the runner's range %s", uid, st.PluginUIDs)
		}
	}
	if uid < 0 || (uid == os.Getuid() && !sameUserForTests) {
		return 0, fmt.Errorf("runner: the plugin may not run as user %d", uid)
	}
	return uid, nil
}

// endRefused ends a run the wiki will not talk to.
func (c *Client) endRefused(handle string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, _ = c.call(ctx, http.MethodPost, "/v1/kill/"+handle, nil, nil)
}

// PluginUser is the user id a plugin will run as, before its start: the
// wiki opens the plugin's directory and sockets to exactly this user. Nil:
// the runner starts plugins as its own user (the shared group decides).
func (c *Client) PluginUser(id string) (*sdkhost.ProcessUser, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	st, err := c.Status(ctx)
	if err != nil || st.PluginUIDs == "" {
		return nil, err
	}
	body, _ := json.Marshal(UserRequest{ID: id})
	var res UserResponse
	if _, err := c.call(ctx, http.MethodPost, "/v1/user", body, &res); err != nil {
		return nil, err
	}
	if _, err := runUID(st, SpawnResponse{UID: res.UID}); err != nil {
		return nil, err
	}
	return &sdkhost.ProcessUser{UID: res.UID, GID: res.UID, Keeper: st.UID}, nil
}

type remoteProcess struct {
	c      *Client
	handle string
	uid    int
	exited chan error
	ended  chan struct{}
	mu     sync.Mutex
	lines  []string
}

// watch waits for the end of the run (the runner answers at the latest
// after a minute; then it asks again).
func (p *remoteProcess) watch() {
	for {
		var res WaitResponse
		code, err := p.c.call(context.Background(), http.MethodGet, "/v1/wait/"+p.handle, nil, &res)
		switch {
		case err == nil && code == http.StatusAccepted:
			continue
		case err == nil:
			p.mu.Lock()
			p.lines = res.LastLines
			p.mu.Unlock()
			var end error
			if res.Error != "" {
				end = errors.New(res.Error)
			}
			close(p.ended)
			p.exited <- end
			return
		case code == http.StatusNotFound:
			// the runner does not know the run (it restarted): it ended
			close(p.ended)
			p.exited <- errors.New("runner: the run is gone")
			return
		}
		time.Sleep(time.Second) // the runner is not reachable now
	}
}

func (p *remoteProcess) Stdin() io.WriteCloser { return remoteStdin{p} }
func (p *remoteProcess) Exited() <-chan error  { return p.exited }

// Peer: the wiki cannot see the runner's processes; the plugin is any
// process of its user (the runner's, or the plugin's own), told apart by
// the start secret.
func (p *remoteProcess) Peer() sdkhost.Peer { return sdkhost.Peer{UID: p.uid} }

func (p *remoteProcess) LastLines() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lines
}

// Kill asks the runner to end the run and waits for its end.
func (p *remoteProcess) Kill() {
	select {
	case <-p.ended:
		return
	default:
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	_, _ = p.c.call(ctx, http.MethodPost, "/v1/kill/"+p.handle, nil, nil)
	cancel()
	select {
	case <-p.ended:
	case <-time.After(time.Minute):
	}
}

type remoteStdin struct{ p *remoteProcess }

func (w remoteStdin) Write(b []byte) (int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := w.p.c.call(ctx, http.MethodPost, "/v1/stdin/"+w.p.handle, b, nil); err != nil {
		return 0, err
	}
	return len(b), nil
}

func (w remoteStdin) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, err := w.p.c.call(ctx, http.MethodPost, "/v1/close/"+w.p.handle, nil, nil)
	return err
}
