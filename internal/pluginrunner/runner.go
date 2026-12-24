//go:build linux

// Package pluginrunner is the runner of SDK plugins: a service of its own
// (another Linux user than the wiki, no network) that starts the plugins'
// processes in their sandbox, ends them and reports their end. The wiki
// keeps everything that concerns rights and data (the host service, the
// start secret, the proxy, restarts); the runner only runs processes.
//
// The wiki talks to the runner over a Unix socket in a directory both
// share (Client, an sdkhost.Spawner). The runner trusts nobody blindly:
//
//   - the other end of every connection must be the wiki's user
//     (SO_PEERCRED), and every request carries an HMAC with the secret
//     both know (a file, never an argument), fresh and never repeated;
//   - it starts only programs below its programs directory, in a directory
//     below its data directory named after the plugin, with limits within
//     the ranges of the expert settings;
//   - each plugin runs through the sandbox launcher (Landlock, seccomp,
//     resource limits), as in the wiki.
package pluginrunner

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/safe"
	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
)

// Config of the runner (flags of "ewiki plugin-runner").
type Config struct {
	// Socket is where the runner listens (made 0660, for the shared group).
	Socket string
	// Secret is the shared secret (from a file of at least 32 bytes).
	Secret []byte
	// Programs is the only directory the plugins' programs may come from.
	Programs string
	// Data is the directory below which each plugin gets its own
	// (<Data>/<plugin-id>); the wiki sees it at the same path.
	Data string
	// WikiUID is the only user that may talk to the runner.
	WikiUID int
	// Launcher is the program that confines a plugin (the runner's own).
	Launcher string
	// SandboxOff runs plugins unconfined (only where the operator allows
	// it, like plugins.sandbox: off in the wiki).
	SandboxOff bool
	// PluginUIDs, if set, starts every plugin as a user of its own from
	// this range (see uids.go); UIDState is where the runner keeps which
	// plugin has which user id.
	PluginUIDs *UIDRange
	UIDState   string
}

// Limits a request may ask for (the ranges of the expert settings).
const (
	maxMemory    = 64 << 30
	maxFile      = 1 << 40
	maxOpenFiles = 65536
	maxProcesses = 1 << 20
	maxStdin     = 64 << 10
	// requests older or newer than this are refused (clock of one host)
	maxSkew = 30 * time.Second
)

// sameUserForTests lets the tests run wiki and runner as one user.
var sameUserForTests bool

var pluginID = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$`)

// Server is a running runner.
type Server struct {
	cfg   Config
	log   *slog.Logger
	mu    sync.Mutex
	procs map[string]*proc
	seen  map[string]time.Time // nonces of the last maxSkew*2
	uids  *uidMap              // nil: plugins run as the runner's user
	// handMu: one hand-over of files at a time (files.go)
	handMu sync.Mutex
}

type proc struct {
	p    sdkhost.Process
	id   string
	done chan struct{}
	err  error
	// asked is when the wiki last waited for the run; a run nobody waits
	// for (the wiki is gone) is ended, as a plugin of the wiki ends with it
	asked time.Time
}

// orphanAfter: a run the wiki has not waited for this long is ended.
const orphanAfter = 3 * time.Minute

// SpawnRequest asks the runner to start one run of a plugin.
type SpawnRequest struct {
	ID      string `json:"id"`
	Program string `json:"program"`
	Dir     string `json:"dir"`
	// Check: a plugin of the check with its examples, in the check's
	// directory (<data>/.verify/<token>/<id>); only then is that directory
	// accepted, and only then is the hand-over of the plugin's files left out.
	Check       bool   `json:"check,omitempty"`
	OpenFiles   uint64 `json:"open_files"`
	MemoryBytes uint64 `json:"memory_bytes"`
	FileBytes   uint64 `json:"file_bytes"`
	Processes   uint64 `json:"processes"`
}

// SpawnResponse names the run.
type SpawnResponse struct {
	Handle string `json:"handle"`
	PID    int    `json:"pid"` // as the runner sees it (the wiki may not see it)
	// UID is the user the plugin runs as: the wiki accepts only this
	// user at the run's sockets.
	UID int `json:"uid"`
}

// UserRequest asks for the user id of a plugin (with --uid-range).
type UserRequest struct {
	ID string `json:"id"`
}

// UserResponse is the user id of a plugin; 0: plugins run as the
// runner's own user (no --uid-range).
type UserResponse struct {
	UID int `json:"uid"`
}

// WaitResponse is the end of a run.
type WaitResponse struct {
	Error     string   `json:"error"`
	LastLines []string `json:"last_lines"`
}

// StatusResponse says how the runner confines plugins.
type StatusResponse struct {
	Version     int    `json:"version"`
	LandlockABI int    `json:"landlock_abi"`
	Seccomp     bool   `json:"seccomp"`
	SandboxOff  bool   `json:"sandbox_off"`
	UID         int    `json:"uid"`
	Hostname    string `json:"hostname,omitempty"`
	// PluginUIDs is the range of the plugins' own users ("200000-265535"),
	// empty when they run as the runner's user.
	PluginUIDs string `json:"plugin_uids,omitempty"`
}

// New checks the configuration.
func New(cfg Config, log *slog.Logger) (*Server, error) {
	switch {
	case len(cfg.Secret) < 32:
		return nil, errors.New("the shared secret must have at least 32 bytes")
	case !filepath.IsAbs(cfg.Socket) || !filepath.IsAbs(cfg.Programs) || !filepath.IsAbs(cfg.Data):
		return nil, errors.New("socket, programs and data must be absolute paths")
	case cfg.WikiUID < 0:
		return nil, errors.New("the wiki's user id is missing")
	case cfg.WikiUID == os.Getuid() && !sameUserForTests:
		return nil, errors.New("the runner must run as another user than the wiki")
	case !cfg.SandboxOff && !filepath.IsAbs(cfg.Launcher):
		return nil, errors.New("no sandbox launcher")
	case !cfg.SandboxOff && sdkhost.LandlockABI() < 1:
		return nil, errors.New("the kernel offers no Landlock; plugins can only run without a sandbox with --sandbox off")
	}
	if log == nil {
		log = slog.Default()
	}
	s := &Server{cfg: cfg, log: log, procs: map[string]*proc{}, seen: map[string]time.Time{}}
	if r := cfg.PluginUIDs; r != nil {
		switch {
		case r.Contains(cfg.WikiUID) || r.Contains(os.Getuid()):
			return nil, errors.New("the range of the plugins' user ids holds the user of the wiki or of the runner")
		case !filepath.IsAbs(cfg.UIDState):
			return nil, errors.New("with a range of user ids the runner needs an absolute path for its state file (--uid-state)")
		}
		// a plugin's own user is in no shared group: it must pass through
		// the directories above its own (only x for others, no listing)
		for _, d := range []string{cfg.Programs, cfg.Data, filepath.Dir(cfg.Launcher)} {
			if st, err := os.Stat(d); err == nil && st.Mode().Perm()&0o001 == 0 {
				return nil, fmt.Errorf("with users of their own, plugins must pass through %s: give others the right to enter it (for example mode 2751), not to list it", d)
			}
		}
		m, err := loadUIDs(cfg.UIDState, *r)
		if err != nil {
			return nil, err
		}
		s.uids = m
	}
	return s, nil
}

// Serve listens until ctx ends; then every plugin is ended.
func (s *Server) Serve(ctx context.Context) error {
	_ = os.Remove(s.cfg.Socket)
	lis, err := listenPrivate(s.cfg.Socket, 0o660) // the wiki's group reaches the runner
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/status", s.status)
	mux.HandleFunc("POST /v1/spawn", s.spawn)
	mux.HandleFunc("POST /v1/user", s.user)
	mux.HandleFunc("GET /v1/files/{id}", s.files)
	mux.HandleFunc("POST /v1/files/{id}/empty", s.emptyFiles)
	mux.HandleFunc("POST /v1/verify/{token}/{id}/empty", s.emptyVerify)
	mux.HandleFunc("POST /v1/stdin/{handle}", s.stdin)
	mux.HandleFunc("POST /v1/close/{handle}", s.closeStdin)
	mux.HandleFunc("POST /v1/kill/{handle}", s.kill)
	mux.HandleFunc("GET /v1/wait/{handle}", s.wait)
	srv := &http.Server{
		Handler:           s.auth(mux),
		ReadHeaderTimeout: 10 * time.Second,
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			return context.WithValue(ctx, connKey{}, c)
		},
	}
	safe.Go(s.log, "plugin runner: end", func() {
		<-ctx.Done()
		_ = srv.Close()
		s.endAll()
	})
	safe.Go(s.log, "plugin runner: orphans", func() { s.endOrphans(ctx) })
	s.log.Info("plugin runner listening", "socket", s.cfg.Socket, "programs", s.cfg.Programs, "data", s.cfg.Data)
	err = srv.Serve(lis)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

type connKey struct{}

// auth lets through only the wiki's user with a fresh, unrepeated HMAC.
func (s *Server) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, _ := r.Context().Value(connKey{}).(net.Conn)
		uid, err := peerUID(c)
		if err != nil || uid != s.cfg.WikiUID {
			s.log.Warn("plugin runner: refused a process of another user", "uid", uid, "err", err)
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, maxStdin+1))
		if err != nil || len(body) > maxStdin {
			http.Error(w, "request too large", http.StatusRequestEntityTooLarge)
			return
		}
		if err := s.checkMAC(r, body); err != nil {
			s.log.Warn("plugin runner: refused a request", "err", err)
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		r.Body = io.NopCloser(strings.NewReader(string(body)))
		next.ServeHTTP(w, r)
	})
}

// HeaderAuth carries "<unix seconds>:<nonce>:<hex mac>".
const HeaderAuth = "X-Ewiki-Runner-Auth"

// Sign is the MAC of a request: over time, nonce, method, path and body.
func Sign(secret []byte, ts int64, nonce, method, path string, body []byte) string {
	sum := sha256.Sum256(body)
	m := hmac.New(sha256.New, secret)
	fmt.Fprintf(m, "%d\n%s\n%s\n%s\n%x", ts, nonce, method, path, sum)
	return hex.EncodeToString(m.Sum(nil))
}

func (s *Server) checkMAC(r *http.Request, body []byte) error {
	parts := strings.Split(r.Header.Get(HeaderAuth), ":")
	if len(parts) != 3 || len(parts[1]) < 32 {
		return errors.New("no authentication")
	}
	ts, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return errors.New("bad time")
	}
	if d := time.Since(time.Unix(ts, 0)); d > maxSkew || d < -maxSkew {
		return errors.New("stale request")
	}
	want := Sign(s.cfg.Secret, ts, parts[1], r.Method, r.URL.Path, body)
	if !hmac.Equal([]byte(want), []byte(parts[2])) {
		return errors.New("wrong signature")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for n, t := range s.seen {
		if now.Sub(t) > 2*maxSkew {
			delete(s.seen, n)
		}
	}
	if _, dup := s.seen[parts[1]]; dup {
		return errors.New("repeated request")
	}
	s.seen[parts[1]] = now
	return nil
}

func (s *Server) status(w http.ResponseWriter, _ *http.Request) {
	host, _ := os.Hostname()
	st := StatusResponse{Version: 1, LandlockABI: sdkhost.LandlockABI(), Seccomp: !s.cfg.SandboxOff,
		SandboxOff: s.cfg.SandboxOff, UID: os.Getuid(), Hostname: host}
	if r := s.cfg.PluginUIDs; r != nil {
		st.PluginUIDs = fmt.Sprintf("%d-%d", r.First, r.Last)
	}
	writeJSON(w, st)
}

// pluginUser is the user a plugin runs as: its own from the range, or
// nil for the runner's user.
func (s *Server) pluginUser(id string) (*sdkhost.ProcessUser, error) {
	if s.uids == nil {
		return nil, nil
	}
	uid, err := s.uids.uidOf(id)
	if err != nil {
		return nil, err
	}
	return &sdkhost.ProcessUser{UID: uid, GID: uid}, nil
}

// user tells the wiki the user id of a plugin before its start, so that
// the wiki can open the plugin's directory and sockets to exactly that
// user.
func (s *Server) user(w http.ResponseWriter, r *http.Request) {
	var req UserRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if !pluginID.MatchString(req.ID) || strings.HasPrefix(req.ID, "core.") {
		http.Error(w, fmt.Sprintf("plugin id %q", req.ID), http.StatusForbidden)
		return
	}
	u, err := s.pluginUser(req.ID)
	if err != nil {
		s.log.Error("plugin runner: no user id for a plugin", "plugin", req.ID, "err", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	res := UserResponse{}
	if u != nil {
		res.UID = u.UID
	}
	writeJSON(w, res)
}

// checkSpawn: only what the runner's configuration allows.
func (s *Server) checkSpawn(req SpawnRequest) error {
	if !pluginID.MatchString(req.ID) || strings.HasPrefix(req.ID, "core.") {
		return fmt.Errorf("plugin id %q", req.ID)
	}
	prog, err := within(s.cfg.Programs, req.Program)
	if err != nil {
		return fmt.Errorf("program: %w", err)
	}
	if st, err := os.Stat(prog); err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0o111 == 0 {
		return errors.New("program: not an executable file")
	} else if s.uids != nil && st.Mode().Perm()&0o001 == 0 {
		return errors.New("program: a plugin with a user of its own can only start a program everybody may run (mode 0755)")
	}
	if check, ok := s.runDirectory(req.ID, req.Dir); !ok || check != req.Check {
		return errors.New("directory: not the plugin's own below the data directory, or a check's directory without the check's mark")
	}
	if req.MemoryBytes == 0 || req.MemoryBytes > maxMemory || req.FileBytes == 0 || req.FileBytes > maxFile ||
		req.OpenFiles == 0 || req.OpenFiles > maxOpenFiles || req.Processes == 0 || req.Processes > maxProcesses {
		return errors.New("limits outside their ranges")
	}
	return nil
}

// within resolves p (symlinks too) and requires it below base.
func within(base, p string) (string, error) {
	if !filepath.IsAbs(p) {
		return "", errors.New("not an absolute path")
	}
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", err
	}
	realBase, err := filepath.EvalSymlinks(base)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(realBase, real)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return "", errors.New("outside the allowed directory")
	}
	return real, nil
}

func (s *Server) spawn(w http.ResponseWriter, r *http.Request) {
	var req SpawnRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if err := s.checkSpawn(req); err != nil {
		s.log.Warn("plugin runner: refused to start a plugin", "plugin", req.ID, "err", err)
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	prog, _ := within(s.cfg.Programs, req.Program)
	lim := sdkhost.DefaultLimits()
	lim.OpenFiles, lim.MemoryBytes, lim.FileBytes, lim.Processes = req.OpenFiles, req.MemoryBytes, req.FileBytes, req.Processes
	user, err := s.pluginUser(req.ID)
	if err != nil {
		s.log.Error("plugin runner: no user id for a plugin", "plugin", req.ID, "err", err)
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if user != nil && !req.Check {
		// files of the runner's user from before (files.go); until they are
		// handed over, the plugin does not start
		if err := s.handOver(r.Context(), req.ID, user); err != nil {
			s.log.Error("plugin runner: hand-over of files failed; the plugin waits", "plugin", req.ID, "err", err)
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	p, err := sdkhost.LocalSpawner{}.Spawn(sdkhost.SpawnSpec{ID: req.ID, Binary: prog, Dir: req.Dir,
		Sandbox: sdkhost.Sandbox{Launcher: s.cfg.Launcher, Off: s.cfg.SandboxOff}, Limits: lim, User: user})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		p.Kill()
		http.Error(w, "no randomness", http.StatusInternalServerError)
		return
	}
	handle := hex.EncodeToString(raw)
	pr := &proc{p: p, id: req.ID, done: make(chan struct{}), asked: time.Now()}
	safe.Go(s.log, "plugin runner: waiting", func() {
		pr.err = <-p.Exited()
		close(pr.done)
	})
	s.mu.Lock()
	s.procs[handle] = pr
	s.mu.Unlock()
	uid := os.Getuid()
	if user != nil {
		uid = user.UID
	}
	s.log.Info("plugin started", "plugin", req.ID, "pid", p.Peer().PID, "uid", uid)
	writeJSON(w, SpawnResponse{Handle: handle, PID: p.Peer().PID, UID: uid})
}

func (s *Server) find(w http.ResponseWriter, r *http.Request) *proc {
	s.mu.Lock()
	pr := s.procs[r.PathValue("handle")]
	if pr != nil {
		pr.asked = time.Now()
	}
	s.mu.Unlock()
	if pr == nil {
		http.Error(w, "unknown run", http.StatusNotFound)
	}
	return pr
}

func (s *Server) stdin(w http.ResponseWriter, r *http.Request) {
	pr := s.find(w, r)
	if pr == nil {
		return
	}
	body, _ := io.ReadAll(r.Body)
	if _, err := pr.p.Stdin().Write(body); err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) closeStdin(w http.ResponseWriter, r *http.Request) {
	if pr := s.find(w, r); pr != nil {
		_ = pr.p.Stdin().Close()
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) kill(w http.ResponseWriter, r *http.Request) {
	if pr := s.find(w, r); pr != nil {
		pr.p.Kill()
		w.WriteHeader(http.StatusNoContent)
	}
}

// wait answers when the run ended (the wiki asks again after a timeout).
func (s *Server) wait(w http.ResponseWriter, r *http.Request) {
	pr := s.find(w, r)
	if pr == nil {
		return
	}
	select {
	case <-pr.done:
	case <-r.Context().Done():
		return
	case <-time.After(time.Minute):
		w.WriteHeader(http.StatusAccepted) // still running
		return
	}
	s.mu.Lock()
	delete(s.procs, r.PathValue("handle"))
	s.mu.Unlock()
	res := WaitResponse{LastLines: pr.p.LastLines()}
	if pr.err != nil {
		res.Error = pr.err.Error()
	}
	writeJSON(w, res)
}

// endOrphans ends the runs the wiki no longer waits for.
func (s *Server) endOrphans(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		s.mu.Lock()
		var stale []*proc
		for h, pr := range s.procs {
			if time.Since(pr.asked) > orphanAfter {
				stale = append(stale, pr)
				delete(s.procs, h)
			}
		}
		s.mu.Unlock()
		for _, pr := range stale {
			s.log.Warn("plugin ended: the wiki no longer waits for it", "plugin", pr.id)
			pr.p.Kill()
		}
	}
}

// endAll ends every plugin (the runner stops).
func (s *Server) endAll() {
	s.mu.Lock()
	procs := s.procs
	s.procs = map[string]*proc{}
	s.mu.Unlock()
	for _, pr := range procs {
		pr.p.Kill()
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// peerUID is the user at the other end of a Unix connection.
func peerUID(c net.Conn) (int, error) {
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return -1, errors.New("not a Unix connection")
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return -1, err
	}
	var cred *syscall.Ucred
	var credErr error
	if err := raw.Control(func(fd uintptr) {
		cred, credErr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED) // #nosec G115 -- a file descriptor
	}); err != nil {
		return -1, err
	}
	if credErr != nil {
		return -1, credErr
	}
	return int(cred.Uid), nil
}

// listenPrivate listens on a Unix socket at path with mode, never
// reachable with another mode: it is made in a new directory only the
// runner's user may enter, given its mode there and then moved to path.
// The process-wide umask is not touched (it would also change files other
// goroutines create at that moment).
func listenPrivate(path string, mode os.FileMode) (net.Listener, error) {
	dir, err := os.MkdirTemp(filepath.Dir(path), ".l")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	tmp := filepath.Join(dir, "s")
	if len(tmp) >= 108 {
		return nil, fmt.Errorf("socket %s: the path is too long (at most %d characters)", path, 107-(len(tmp)-len(path)))
	}
	lis, err := net.Listen("unix", tmp)
	if err != nil {
		return nil, err
	}
	// the name changes below; the runner removes a stale socket at its next start
	lis.(*net.UnixListener).SetUnlinkOnClose(false)
	if err := os.Chmod(tmp, mode); err != nil { // #nosec G302 -- the mode the caller asks for
		_ = lis.Close()
		return nil, err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = lis.Close()
		return nil, err
	}
	return lis, nil
}
