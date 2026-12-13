// Package toolrun runs external tools that read untrusted files (the
// poppler tools reading uploaded PDFs) within limits, so that a crafted
// file cannot exhaust the server: hard resource limits of the kernel for
// the tool's process (address space, CPU time, size of files it writes,
// no core dumps), a time limit, and a limit for its output. A Go program
// cannot run code between fork and exec, so the wiki starts its own
// program as a launcher (Arg) that sets the limits and replaces itself
// with the tool; cmd/ewiki enables that with Enable. Without it (in tests
// of other packages) the tool runs with the time and output limits only.
package toolrun

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"sync/atomic"
	"time"
)

// Arg is the first argument that makes the wiki's program the launcher.
const Arg = "__ewiki-tool-limits"

// Limits of one run of a tool.
type Limits struct {
	Memory     uint64        // address space in bytes
	CPUSeconds uint64        // processor time
	FileBytes  uint64        // size of each file the tool writes
	Output     int64         // bytes of standard output kept
	Timeout    time.Duration // wall time
}

// launcher is the wiki's own program once Enable ran.
var launcher atomic.Pointer[string]

// Enable makes the tools run through the wiki's own program, with the
// kernel's limits (cmd/ewiki calls it at the start).
func Enable() {
	if p, err := os.Executable(); err == nil {
		launcher.Store(&p)
	}
}

// ErrTooMuch: the tool wrote more than Limits.Output; it was stopped.
var ErrTooMuch = errors.New("the tool wrote more output than allowed")

// command builds the command of bin with args under lim.
func command(ctx context.Context, lim Limits, bin string, args ...string) *exec.Cmd {
	if l := launcher.Load(); l != nil {
		full := append([]string{Arg, strconv.FormatUint(lim.Memory, 10), strconv.FormatUint(lim.CPUSeconds, 10),
			strconv.FormatUint(lim.FileBytes, 10), bin}, args...)
		return exec.CommandContext(ctx, *l, full...) // #nosec G204 -- the wiki's own program as the launcher of a fixed tool
	}
	return exec.CommandContext(ctx, bin, args...) // #nosec G204 -- a fixed tool; the callers pass generated paths and numbers
}

// Output runs bin and returns its standard output. Output beyond
// lim.Output stops the tool: with truncate the output up to the limit is
// returned (enough for a search index), else ErrTooMuch.
func Output(ctx context.Context, lim Limits, truncate bool, bin string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, lim.Timeout)
	defer cancel()
	cmd := command(ctx, lim, bin, args...)
	out := &capped{max: lim.Output, stop: cancel}
	cmd.Stdout = out
	err := cmd.Run()
	if out.over {
		if truncate {
			return out.buf.Bytes(), nil
		}
		return nil, ErrTooMuch
	}
	if err != nil {
		return nil, err
	}
	return out.buf.Bytes(), nil
}

// Run runs bin without keeping its output (it writes files).
func Run(ctx context.Context, lim Limits, bin string, args ...string) error {
	ctx, cancel := context.WithTimeout(ctx, lim.Timeout)
	defer cancel()
	cmd := command(ctx, lim, bin, args...)
	cmd.Stdout = io.Discard
	return cmd.Run()
}

// capped keeps at most max bytes and stops the tool when it writes more.
type capped struct {
	buf  bytes.Buffer
	max  int64
	over bool
	stop context.CancelFunc
}

func (c *capped) Write(p []byte) (int, error) {
	if room := c.max - int64(c.buf.Len()); int64(len(p)) > room {
		if room > 0 {
			c.buf.Write(p[:room])
		}
		c.over = true
		c.stop()
		return 0, ErrTooMuch
	}
	return c.buf.Write(p)
}

// Main is the launcher: it sets the limits for itself and replaces itself
// with the tool. args: memory, CPU seconds, file bytes, the tool and its
// arguments. It returns only on an error.
func Main(args []string) int {
	if err := launch(args); err != nil {
		fmt.Fprintln(os.Stderr, "tool limits:", err)
	}
	return 3
}
