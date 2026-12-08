//go:build linux

package cli

import (
	"context"
	"errors"
	"flag"
	"os"
	"os/signal"
	"syscall"

	"github.com/mtsonline/enterprisewiki/internal/pluginrunner"
)

// pluginRunner runs the runner of SDK plugins until it gets SIGTERM or
// SIGINT; then it ends every plugin. It touches no service of the wiki
// (no configuration, no database): it only starts processes.
func (e *env) pluginRunner(args []string) error {
	fs := flag.NewFlagSet("plugin-runner", flag.ContinueOnError)
	fs.SetOutput(e.stderr)
	socket := fs.String("socket", "", "the runner's Unix socket (absolute path)")
	secretFile := fs.String("secret-file", "", "file with the secret shared with the wiki (at least 32 bytes)")
	programs := fs.String("programs", "", "the only directory the plugins' programs may come from")
	data := fs.String("data", "", "directory of the plugins' own directories, the same path as the wiki's plugins.runner.data")
	wikiUID := fs.Int("wiki-uid", -1, "the Linux user id of the wiki, the only one that may talk to the runner")
	sandbox := fs.String("sandbox", "landlock", "landlock (the default), gvisor (the runner runs under gVisor) or off (as plugins.sandbox: off of the wiki)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *sandbox != "landlock" && *sandbox != "gvisor" && *sandbox != "off" {
		return errors.New("--sandbox: landlock, gvisor or off")
	}
	secret, err := os.ReadFile(*secretFile) // #nosec G304 -- a path the operator gives
	if err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	srv, err := pluginrunner.New(pluginrunner.Config{Socket: *socket, Secret: secret, Programs: *programs, Data: *data,
		WikiUID: *wikiUID, Launcher: self, SandboxOff: *sandbox == "off", GVisor: *sandbox == "gvisor"}, e.log)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	return srv.Serve(ctx)
}
