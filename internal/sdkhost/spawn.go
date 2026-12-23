//go:build linux

package sdkhost

import (
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/mtsonline/enterprisewiki/internal/safe"
)

// LocalSpawner starts plugins as child processes of the wiki.
type LocalSpawner struct{}

// Sandbox: Landlock of this kernel; never unconfined unless the operator
// said so (plugins.sandbox: off).
func (LocalSpawner) Sandbox(s Sandbox) (string, error) {
	if s.Off {
		return "off", nil
	}
	abi := LandlockABI()
	switch {
	case !filepath.IsAbs(s.Launcher):
		return "", errors.New("no launcher for the sandbox")
	case abi < 1:
		return "", errors.New("the kernel offers no Landlock; plugins can only run without a sandbox if config.yaml allows it")
	}
	return fmt.Sprintf("landlock-%d", abi), nil
}

// Spawn starts the launcher, which confines itself (Landlock, seccomp,
// resource limits) and becomes the plugin; with the sandbox off, the
// program itself, with the limits set right after the start.
func (LocalSpawner) Spawn(s SpawnSpec) (Process, error) {
	lim := s.Limits
	cmd := exec.Command(s.Binary) // #nosec G204 -- the program of an installed plugin
	if !s.Sandbox.Off {
		cmd = exec.Command(s.Sandbox.Launcher, SandboxArg, s.Dir, s.Binary, // #nosec G204 -- the wiki's own program
			strconv.FormatUint(lim.OpenFiles, 10), strconv.FormatUint(lim.MemoryBytes, 10), strconv.FormatUint(lim.FileBytes, 10),
			strconv.FormatUint(lim.Processes, 10))
	}
	cmd.Dir = s.Dir
	cmd.Env = pluginEnv(s.Dir, lim)
	// its own process group, so that ending it ends what it started too; if
	// the host dies, the plugin ends with its closed standard input
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if u := s.User; u != nil {
		if u.UID <= 0 || u.GID <= 0 {
			return nil, fmt.Errorf("%w: user %d:%d", ErrSpawnRefused, u.UID, u.GID)
		}
		// a user of its own, without any further group; the capabilities
		// of the runner end with the change of user (and no_new_privs of
		// the launcher keeps them away)
		cmd.SysProcAttr.Credential = &syscall.Credential{Uid: uint32(u.UID), Gid: uint32(u.GID), Groups: []uint32{}} // #nosec G115 -- checked above, at most 2^31-2 (ParseUIDRange)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrSpawnRefused, err)
	}
	lines := newTail(20)
	cmd.Stdout = lines
	cmd.Stderr = lines
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("%w: start: %v", ErrSpawnRefused, err)
	}
	p := &localProcess{stdin: stdin, lines: lines, pid: cmd.Process.Pid, exited: make(chan error, 1), ended: make(chan struct{})}
	safe.Go(nil, "plugin process: waiting", func() {
		err := cmd.Wait()
		close(p.ended)
		p.exited <- err
	})
	if s.Sandbox.Off {
		// without the launcher the limits come a moment after the start;
		// a limit that cannot be set ends the plugin (the priority needs
		// the launcher: it holds per thread)
		for _, rl := range resourceLimits(lim) {
			if err := unix.Prlimit(p.pid, rl.resource, &rl.limit, nil); err != nil {
				p.Kill()
				return nil, fmt.Errorf("%w: resource limit: %v", ErrSpawnRefused, err)
			}
		}
	}
	return p, nil
}

// pluginEnv is the whole environment of a plugin: nothing of the wiki's.
func pluginEnv(dir string, lim Limits) []string {
	env := []string{"HOME=" + dir, "TMPDIR=" + dir, "PATH=/usr/bin:/bin", "LANG=C.UTF-8"}
	if lim.MemoryBytes > 0 {
		// a Go plugin's garbage collector keeps it below its memory limit
		env = append(env, "GOMEMLIMIT="+strconv.FormatUint(lim.MemoryBytes/10*9, 10))
	}
	return env
}

type localProcess struct {
	stdin  io.WriteCloser
	lines  *tail
	pid    int
	exited chan error    // gets the end once, for the host
	ended  chan struct{} // closed when the process was reaped
	mu     sync.Mutex    // Kill may come from several goroutines
}

func (p *localProcess) Stdin() io.WriteCloser { return p.stdin }
func (p *localProcess) Exited() <-chan error  { return p.exited }
func (p *localProcess) Peer() Peer            { return Peer{PID: p.pid, UID: -1} }
func (p *localProcess) LastLines() []string   { return p.lines.lines() }

// Kill ends the process group and waits until the process was reaped. A
// process that ended already is not signalled again: its id may belong
// to another process by now.
func (p *localProcess) Kill() {
	p.mu.Lock()
	defer p.mu.Unlock()
	select {
	case <-p.ended:
		return
	default:
	}
	_ = syscall.Kill(-p.pid, syscall.SIGKILL)
	<-p.ended
}
