//go:build linux

package sdkhost

import (
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"syscall"

	"golang.org/x/sys/unix"
)

// LocalSpawner starts plugins as child processes of the wiki.
type LocalSpawner struct{}

// Spawn starts the launcher, which confines itself (Landlock, seccomp,
// resource limits) and becomes the plugin; with the sandbox off, the
// program itself, with the limits set right after the start.
func (LocalSpawner) Spawn(s SpawnSpec) (Process, error) {
	lim := s.Limits
	cmd := exec.Command(s.Binary) // #nosec G204 -- the program of an installed plugin
	if !s.Sandbox.Off {
		cmd = exec.Command(s.Sandbox.Launcher, SandboxArg, s.Dir, s.Binary, // #nosec G204 -- the wiki's own program
			strconv.FormatUint(lim.OpenFiles, 10), strconv.FormatUint(lim.MemoryBytes, 10), strconv.FormatUint(lim.FileBytes, 10))
	}
	cmd.Dir = s.Dir
	cmd.Env = pluginEnv(s.Dir, lim)
	// its own process group, so that ending it ends what it started too; if
	// the host dies, the plugin ends with its closed standard input
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	lines := newTail(20)
	cmd.Stdout = lines
	cmd.Stderr = lines
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start: %w", err)
	}
	p := &localProcess{stdin: stdin, lines: lines, pid: cmd.Process.Pid, exited: make(chan error, 1)}
	go func() { p.exited <- cmd.Wait() }()
	if s.Sandbox.Off {
		// without the launcher the limits come a moment after the start;
		// a limit that cannot be set ends the plugin
		for _, rl := range resourceLimits(lim.OpenFiles, lim.MemoryBytes, lim.FileBytes) {
			if err := unix.Prlimit(p.pid, rl.resource, &rl.limit, nil); err != nil {
				p.Kill()
				return nil, fmt.Errorf("resource limit: %w", err)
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
	exited chan error
	ended  error
	done   bool
}

func (p *localProcess) Stdin() io.WriteCloser { return p.stdin }
func (p *localProcess) Exited() <-chan error  { return p.exited }
func (p *localProcess) Peer() Peer            { return Peer{PID: p.pid, UID: -1} }
func (p *localProcess) LastLines() []string   { return p.lines.lines() }

// Kill ends the process group and waits for the end; the end is then
// delivered again on Exited, so that a waiter does not hang.
func (p *localProcess) Kill() {
	if p.done {
		return
	}
	_ = syscall.Kill(-p.pid, syscall.SIGKILL)
	p.ended = <-p.exited
	p.done = true
	p.exited <- p.ended
}
