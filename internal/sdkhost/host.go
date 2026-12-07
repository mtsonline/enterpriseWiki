//go:build linux

package sdkhost

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/mtsonline/enterprisewiki/sdk/plugin"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Spec is what the host needs to run a plugin.
type Spec struct {
	ID      string
	Version string
	// Binary is the absolute path of the plugin's program.
	Binary string
	// ManifestSHA256 is the SHA-256 of the installed manifest; the plugin
	// must report the same.
	ManifestSHA256 []byte
	// Dir is the plugin's own directory (sockets, working directory); it
	// is made with 0700 if it does not exist.
	Dir string
	// HostVersion is told to the plugin in Start (for its logs).
	HostVersion string
	Limits      Limits
	// Backend answers the plugin's calls to the Host service once the
	// host checked them; nil answers them with "unimplemented".
	Backend Backend
	// Sandbox confines the plugin's process (see sandbox.go).
	Sandbox Sandbox
	// Net is what the plugin may reach through the host's proxy (see
	// netproxy.go); nothing when empty.
	Net Net
}

// Limits of one plugin (the values come from the expert settings).
type Limits struct {
	OpenFiles     uint64        // rlimit of open files
	MaxMessage    int           // bytes of one message
	MaxConcurrent int           // calls of the host to the plugin at the same time
	CallTimeout   time.Duration // time of one call
	StartTimeout  time.Duration // from the start of the process to a finished Start
	PingInterval  time.Duration
	PingTimeout   time.Duration
	PingFailures  int           // missed signs of life in a row before a restart
	StopGrace     time.Duration // time for Stop and the end of the process
	MaxCrashes    int           // crashes within CrashWindow before the plugin is switched off
	CrashWindow   time.Duration
	BackoffMin    time.Duration // wait before the first restart; doubles up to BackoffMax
	BackoffMax    time.Duration
	CallTokenTTL  time.Duration // longest life of a call token
}

// DefaultLimits are the defaults of the expert settings.
func DefaultLimits() Limits {
	return Limits{OpenFiles: 1024, MaxMessage: plugin.MaxMessage, MaxConcurrent: 32, CallTimeout: 30 * time.Second,
		StartTimeout: 30 * time.Second, PingInterval: 10 * time.Second, PingTimeout: 5 * time.Second, PingFailures: 3,
		StopGrace: 10 * time.Second, MaxCrashes: 5, CrashWindow: 10 * time.Minute, BackoffMin: time.Second, BackoffMax: 2 * time.Minute,
		CallTokenTTL: 5 * time.Minute}
}

// States of a plugin.
const (
	StateStarting   = "starting"
	StateRunning    = "running"
	StateDegraded   = "degraded"   // running, but reports that a part does not work
	StateRestarting = "restarting" // waiting before the next start
	StateDisabled   = "disabled"   // switched off: crashed too often or refused (Reason)
	StateStopped    = "stopped"
)

// Status is what the administration shows of a plugin.
type Status struct {
	State   string    `json:"state"`
	Reason  string    `json:"reason,omitempty"`
	Message string    `json:"message,omitempty"` // of the last Ping
	Crashes int       `json:"crashes"`
	Since   time.Time `json:"since"`
	PID     int       `json:"pid,omitempty"`
	SDK     string    `json:"sdk,omitempty"`
	// Sandbox is how the plugin is confined: "landlock-<ABI>" or "off".
	Sandbox   string   `json:"sandbox"`
	LastLines []string `json:"last_lines,omitempty"` // of the standard error, for the reason of a crash
}

// errRefused marks a start that must not be repeated (the plugin is not
// the one installed, or it broke the handshake): restarting cannot help.
var errRefused = errors.New("refused")

// Plugin is a running (or supervised) plugin.
type Plugin struct {
	spec Spec
	log  *slog.Logger

	mu      sync.Mutex
	status  Status
	client  pluginv1.PluginClient
	crashes []time.Time
	tokens  map[string]caller // call tokens of running requests (http.go)

	stop     chan struct{}
	stopOnce sync.Once
	done     chan struct{}
}

// Start begins to supervise the plugin: it is started now and again after
// every crash, until Stop or until it is switched off.
func Start(spec Spec, log *slog.Logger) (*Plugin, error) {
	if spec.ID == "" || !filepath.IsAbs(spec.Binary) || !filepath.IsAbs(spec.Dir) || len(spec.ManifestSHA256) != 32 {
		return nil, errors.New("sdkhost: incomplete specification of the plugin")
	}
	if spec.Limits == (Limits{}) {
		spec.Limits = DefaultLimits()
	}
	sandbox := "off"
	if !spec.Sandbox.Off {
		abi := LandlockABI()
		switch {
		case !filepath.IsAbs(spec.Sandbox.Launcher):
			return nil, errors.New("sdkhost: no launcher for the sandbox")
		case abi < 1:
			// never start a plugin unconfined unless the operator said so
			return nil, errors.New("sdkhost: the kernel offers no Landlock; plugins can only run without a sandbox if config.yaml allows it")
		}
		sandbox = fmt.Sprintf("landlock-%d", abi)
	}
	if log == nil {
		log = slog.Default()
	}
	p := &Plugin{spec: spec, log: log.With("plugin", spec.ID), stop: make(chan struct{}), done: make(chan struct{}),
		status: Status{State: StateStarting, Since: time.Now(), Sandbox: sandbox}}
	go p.supervise()
	return p, nil
}

// Status returns the state of the plugin.
func (p *Plugin) Status() Status {
	p.mu.Lock()
	defer p.mu.Unlock()
	st := p.status
	st.LastLines = slices.Clone(st.LastLines)
	return st
}

// Client returns the client of the plugin's service while it runs (nil
// otherwise). Calls get the limits of the plugin.
func (p *Plugin) Client() pluginv1.PluginClient {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.client
}

// Stop ends the plugin (Stop with a deadline, then the end of the process)
// and the supervision.
func (p *Plugin) Stop() {
	p.stopOnce.Do(func() { close(p.stop) })
	<-p.done
}

func (p *Plugin) set(f func(*Status)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	f(&p.status)
}

func (p *Plugin) stopping() bool {
	select {
	case <-p.stop:
		return true
	default:
		return false
	}
}

// supervise runs the plugin again and again with growing waits.
func (p *Plugin) supervise() {
	defer close(p.done)
	backoff := p.spec.Limits.BackoffMin
	for {
		started := time.Now()
		err := p.runOnce()
		if p.stopping() {
			p.set(func(s *Status) { s.State, s.Since, s.PID = StateStopped, time.Now(), 0 })
			return
		}
		reason := "the process ended"
		if err != nil {
			reason = err.Error()
		}
		if errors.Is(err, errRefused) {
			p.log.Error("plugin refused", "reason", reason)
			p.set(func(s *Status) { s.State, s.Reason, s.Since, s.PID = StateDisabled, reason, time.Now(), 0 })
			return
		}
		now := time.Now()
		p.mu.Lock()
		p.crashes = append(p.crashes, now)
		recent := p.crashes[:0]
		for _, c := range p.crashes {
			if now.Sub(c) <= p.spec.Limits.CrashWindow {
				recent = append(recent, c)
			}
		}
		p.crashes = recent
		p.status.Crashes++
		tooMany := len(recent) >= p.spec.Limits.MaxCrashes
		p.mu.Unlock()
		if tooMany {
			reason = fmt.Sprintf("switched off after %d crashes within %s; last: %s", len(recent), p.spec.Limits.CrashWindow, reason)
			p.log.Error("plugin switched off", "reason", reason)
			p.set(func(s *Status) { s.State, s.Reason, s.Since, s.PID = StateDisabled, reason, time.Now(), 0 })
			return
		}
		// a run that lasted long starts the waits again
		if time.Since(started) > p.spec.Limits.BackoffMax {
			backoff = p.spec.Limits.BackoffMin
		}
		p.log.Warn("plugin crashed, restart", "reason", reason, "wait", backoff)
		p.set(func(s *Status) { s.State, s.Reason, s.Since, s.PID = StateRestarting, reason, time.Now(), 0 })
		select {
		case <-p.stop:
			p.set(func(s *Status) { s.State, s.Since = StateStopped, time.Now() })
			return
		case <-time.After(backoff):
		}
		backoff = min(2*backoff, p.spec.Limits.BackoffMax)
	}
}

// helloResult is what the handshake gives the run.
type helloResult struct {
	session string
	sdk     string
}

// runOnce starts the process, does the handshake, starts the plugin and
// watches it until it ends or must be stopped.
func (p *Plugin) runOnce() error {
	lim := p.spec.Limits
	if err := os.MkdirAll(p.spec.Dir, 0o700); err != nil {
		return fmt.Errorf("%w: directory: %v", errRefused, err)
	}
	if err := os.Chmod(p.spec.Dir, 0o700); err != nil { // #nosec G302 -- a directory, only for the plugin
		return fmt.Errorf("%w: directory: %v", errRefused, err)
	}
	hostSock, plugSock := filepath.Join(p.spec.Dir, "host.sock"), filepath.Join(p.spec.Dir, "plugin.sock")
	netSock := filepath.Join(p.spec.Dir, "net.sock")
	for _, s := range []string{hostSock, plugSock, netSock} {
		if err := os.Remove(s); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%w: old socket: %v", errRefused, err)
		}
	}
	secretRaw := make([]byte, 32)
	if _, err := rand.Read(secretRaw); err != nil {
		return err
	}
	secret := hex.EncodeToString(secretRaw)
	// the proxy of this run, with a token of its own
	if _, err := rand.Read(secretRaw); err != nil {
		return err
	}
	netToken := hex.EncodeToString(secretRaw)
	proxy, err := startNetProxy(netSock, p.spec.ID, netToken, p.spec.Net, p.log)
	if err != nil {
		return fmt.Errorf("%w: proxy socket: %v", errRefused, err)
	}
	defer proxy.close()

	// the process, with an environment of its own
	cmd := exec.Command(p.spec.Binary) // #nosec G204 -- the program of an installed plugin
	if !p.spec.Sandbox.Off {
		// the launcher confines itself and then becomes the plugin
		cmd = exec.Command(p.spec.Sandbox.Launcher, SandboxArg, p.spec.Dir, p.spec.Binary) // #nosec G204 -- the wiki's own program
	}
	cmd.Dir = p.spec.Dir
	cmd.Env = []string{"HOME=" + p.spec.Dir, "TMPDIR=" + p.spec.Dir, "PATH=/usr/bin:/bin", "LANG=C.UTF-8"}
	// its own process group, so that ending it ends what it started too; if
	// the host dies, the plugin ends with its closed standard input
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	lines := newTail(20)
	cmd.Stdout = lines
	cmd.Stderr = lines

	// the host's socket, before the process can call it
	old := syscall.Umask(0o177)
	raw, err := net.Listen("unix", hostSock)
	syscall.Umask(old)
	if err != nil {
		return fmt.Errorf("%w: host socket: %v", errRefused, err)
	}
	lis := &peerListener{Listener: raw}
	defer lis.Close()
	sess := &sessionBox{}

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("%w: start: %v", errRefused, err)
	}
	pid := cmd.Process.Pid
	lis.pid.Store(int32(pid)) // #nosec G115 -- a process id
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	kill := func() {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		<-exited
	}
	if lim.OpenFiles > 0 {
		_ = unix.Prlimit(pid, unix.RLIMIT_NOFILE, &unix.Rlimit{Cur: lim.OpenFiles, Max: lim.OpenFiles}, nil)
	}
	p.set(func(s *Status) { s.State, s.Since, s.PID, s.Message = StateStarting, time.Now(), pid, "" })
	defer func() { p.set(func(s *Status) { s.LastLines = lines.lines() }) }()

	hello := make(chan helloResult, 1)
	refuse := make(chan error, 1)
	srv := grpc.NewServer(grpc.MaxRecvMsgSize(lim.MaxMessage), grpc.MaxSendMsgSize(lim.MaxMessage),
		grpc.UnaryInterceptor(p.hostAuth(sess)), grpc.StreamInterceptor(hostStreamAuth(sess)))
	pluginv1.RegisterHostServer(srv, &hostService{p: p, secret: secret, hello: hello, refuse: refuse, session: sess,
		netSocket: netSock, netToken: netToken})
	go func() { _ = srv.Serve(lis) }()
	defer srv.Stop()

	start, _ := json.Marshal(plugin.StartMessage{Version: 1, StartSecret: secret, HostSocket: hostSock, PluginSocket: plugSock})
	if _, err := stdin.Write(append(start, '\n')); err != nil {
		kill()
		return fmt.Errorf("start message: %w", err)
	}
	defer stdin.Close()

	// the handshake
	var h helloResult
	timer := time.NewTimer(lim.StartTimeout)
	defer timer.Stop()
	select {
	case h = <-hello:
	case err := <-refuse:
		kill()
		return err
	case err := <-exited:
		return fmt.Errorf("the process ended before the handshake: %v", err)
	case <-timer.C:
		kill()
		return errors.New("no handshake in time")
	case <-p.stop:
		kill()
		return nil
	}

	// the plugin's socket: only the process we started may be at the other end
	conn, err := p.dial(plugSock, pid, h.session)
	if err != nil {
		kill()
		return err
	}
	defer conn.Close()
	client := pluginv1.NewPluginClient(conn)
	ctx, cancel := context.WithTimeout(context.Background(), lim.StartTimeout)
	_, err = client.Start(ctx, &pluginv1.StartRequest{SettingsJson: "{}", HostVersion: p.spec.HostVersion})
	cancel()
	if err != nil {
		kill()
		return fmt.Errorf("Start: %w", err)
	}
	p.mu.Lock()
	p.client = client
	p.status.State, p.status.Since, p.status.SDK, p.status.Reason = StateRunning, time.Now(), h.sdk, ""
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		p.client = nil
		p.mu.Unlock()
	}()
	p.log.Info("plugin running", "pid", pid, "sdk", h.sdk)

	// signs of life until the end
	ticker := time.NewTicker(lim.PingInterval)
	defer ticker.Stop()
	missed := 0
	for {
		select {
		case err := <-exited:
			return fmt.Errorf("the process ended: %v", err)
		case <-p.stop:
			ctx, cancel := context.WithTimeout(context.Background(), lim.StopGrace)
			_, _ = client.Stop(ctx, &pluginv1.StopRequest{})
			cancel()
			_ = stdin.Close() // the plugin ends when its standard input closes
			select {
			case <-exited:
			case <-time.After(lim.StopGrace):
				kill()
			}
			return nil
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(context.Background(), lim.PingTimeout)
			res, err := client.Ping(ctx, &pluginv1.PingRequest{})
			cancel()
			if err != nil {
				missed++
				if missed >= lim.PingFailures {
					kill()
					return fmt.Errorf("no sign of life %d times in a row: %v", missed, err)
				}
				continue
			}
			missed = 0
			p.set(func(s *Status) {
				s.Message = res.GetMessage()
				if res.GetState() == pluginv1.PingResponse_STATE_DEGRADED {
					s.State = StateDegraded
				} else {
					s.State = StateRunning
				}
			})
		}
	}
}

// dial connects to the plugin's socket and checks that the process at the
// other end is pid; every call carries the session and the limits.
func (p *Plugin) dial(sock string, pid int, session string) (*grpc.ClientConn, error) {
	lim := p.spec.Limits
	sem := make(chan struct{}, lim.MaxConcurrent)
	limit := func(ctx context.Context) (context.Context, context.CancelFunc, error) {
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			return nil, nil, status.Error(codes.ResourceExhausted, "too many calls to the plugin at the same time")
		}
		ctx = metadata.AppendToOutgoingContext(ctx, plugin.SessionHeader, session)
		if _, ok := ctx.Deadline(); !ok {
			c, cancel := context.WithTimeout(ctx, lim.CallTimeout)
			return c, cancel, nil
		}
		return ctx, func() {}, nil
	}
	return grpc.NewClient("passthrough:///plugin",
		grpc.WithTransportCredentials(insecure.NewCredentials()), // a Unix socket of the plugin's directory, peer checked below
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			var d net.Dialer
			c, err := d.DialContext(ctx, "unix", sock)
			if err != nil {
				return nil, err
			}
			if got, err := peerPID(c.(*net.UnixConn)); err != nil || got != pid {
				_ = c.Close()
				return nil, fmt.Errorf("the plugin's socket belongs to another process (%d, not %d)", got, pid)
			}
			return c, nil
		}),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(lim.MaxMessage), grpc.MaxCallSendMsgSize(lim.MaxMessage)),
		grpc.WithUnaryInterceptor(func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
			ctx, cancel, err := limit(ctx)
			if err != nil {
				return err
			}
			defer func() { cancel(); <-sem }()
			return invoker(ctx, method, req, reply, cc, opts...)
		}),
		grpc.WithStreamInterceptor(func(ctx context.Context, desc *grpc.StreamDesc, cc *grpc.ClientConn, method string, streamer grpc.Streamer, opts ...grpc.CallOption) (grpc.ClientStream, error) {
			ctx, cancel, err := limit(ctx)
			if err != nil {
				return nil, err
			}
			s, err := streamer(ctx, desc, cc, method, opts...)
			if err != nil {
				cancel()
				<-sem
				return nil, err
			}
			go func() { <-s.Context().Done(); cancel(); <-sem }()
			return s, nil
		}))
}

// hostAuth: every call but Hello carries the session of the handshake.
func (p *Plugin) hostAuth(session *sessionBox) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, h grpc.UnaryHandler) (any, error) {
		if info.FullMethod == pluginv1.Host_Hello_FullMethodName {
			return h(ctx, req)
		}
		want := session.get()
		md, _ := metadata.FromIncomingContext(ctx)
		got := md.Get(plugin.SessionHeader)
		if want == "" || len(got) != 1 || subtle.ConstantTimeCompare([]byte(got[0]), []byte(want)) != 1 {
			return nil, status.Error(codes.Unauthenticated, "no valid session")
		}
		return h(ctx, req)
	}
}

// hostStreamAuth: every stream carries the session of the handshake (the
// Host service has none yet; the areas that follow have).
func hostStreamAuth(session *sessionBox) grpc.StreamServerInterceptor {
	return func(srv any, ss grpc.ServerStream, _ *grpc.StreamServerInfo, h grpc.StreamHandler) error {
		want := session.get()
		md, _ := metadata.FromIncomingContext(ss.Context())
		got := md.Get(plugin.SessionHeader)
		if want == "" || len(got) != 1 || subtle.ConstantTimeCompare([]byte(got[0]), []byte(want)) != 1 {
			return status.Error(codes.Unauthenticated, "no valid session")
		}
		return h(srv, ss)
	}
}

// hostService is the Host service of one run of the plugin.
type hostService struct {
	pluginv1.UnimplementedHostServer
	p       *Plugin
	secret  string
	session *sessionBox
	hello   chan<- helloResult
	refuse  chan<- error
	// the proxy of the run, told to the plugin in the handshake
	netSocket, netToken string
	once                sync.Mutex
	used                bool
}

// Hello checks the handshake: once, with the start secret, for exactly
// the plugin that is installed.
func (s *hostService) Hello(_ context.Context, req *pluginv1.HelloRequest) (*pluginv1.HelloResponse, error) {
	s.once.Lock()
	defer s.once.Unlock()
	if s.used {
		return nil, status.Error(codes.FailedPrecondition, "the handshake was done")
	}
	s.used = true
	fail := func(reason string) (*pluginv1.HelloResponse, error) {
		s.refuse <- fmt.Errorf("%w: %s", errRefused, reason)
		return nil, status.Error(codes.PermissionDenied, reason)
	}
	spec := s.p.spec
	switch {
	case subtle.ConstantTimeCompare([]byte(req.GetStartSecret()), []byte(s.secret)) != 1:
		return fail("wrong start secret")
	case !slices.Contains(req.GetProtocols(), plugin.Protocol):
		return fail(fmt.Sprintf("the plugin speaks %v, the host %s", req.GetProtocols(), plugin.Protocol))
	case req.GetTransport() != plugin.Transport:
		return fail(fmt.Sprintf("transport %q, the host speaks %s", req.GetTransport(), plugin.Transport))
	case req.GetPluginId() != spec.ID:
		return fail(fmt.Sprintf("the program is the plugin %q, not %q", req.GetPluginId(), spec.ID))
	case req.GetPluginVersion() != spec.Version:
		return fail(fmt.Sprintf("the program is version %q, installed is %q", req.GetPluginVersion(), spec.Version))
	case !bytes.Equal(req.GetManifestSha256(), spec.ManifestSHA256):
		return fail("the program was built with another manifest than the installed one")
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return nil, status.Error(codes.Internal, "no session")
	}
	session := hex.EncodeToString(raw)
	s.session.set(session)
	s.hello <- helloResult{session: session, sdk: req.GetSdkVersion()}
	return &pluginv1.HelloResponse{Protocol: plugin.Protocol, Session: session, NetProxy: s.netSocket, NetProxyToken: s.netToken}, nil
}

// sessionBox holds the session of a run.
type sessionBox struct {
	mu sync.Mutex
	v  string
}

func (b *sessionBox) set(v string) {
	b.mu.Lock()
	b.v = v
	b.mu.Unlock()
}

func (b *sessionBox) get() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.v
}

// tail keeps the last lines a process wrote (for the reason of a crash).
type tail struct {
	mu  sync.Mutex
	max int
	buf []string
	cur bytes.Buffer
}

func newTail(n int) *tail { return &tail{max: n} }

func (t *tail) Write(b []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.cur.Write(b)
	for {
		line, err := t.cur.ReadString('\n')
		if err != nil {
			t.cur.Reset()
			t.cur.WriteString(line)
			break
		}
		if len(line) > 500 {
			line = line[:500]
		}
		t.buf = append(t.buf, line[:len(line)-min(1, len(line))])
		if len(t.buf) > t.max {
			t.buf = t.buf[len(t.buf)-t.max:]
		}
	}
	if t.cur.Len() > 4096 {
		t.cur.Reset()
	}
	return len(b), nil
}

func (t *tail) lines() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return slices.Clone(t.buf)
}

var _ io.Writer = (*tail)(nil)
