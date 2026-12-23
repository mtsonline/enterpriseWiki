//go:build linux

package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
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
	sandbox := fs.String("sandbox", "landlock", "landlock (the default) or off, as plugins.sandbox of the wiki")
	uidRange := fs.String("uid-range", "", "start every plugin as a user of its own from this range, e.g. 200000-265535 (needs CAP_SETUID and CAP_SETGID); empty: as the runner's user")
	runAs := fs.String("user", "", "UID:GID the runner turns into at once when started as root, keeping only CAP_SETUID and CAP_SETGID (for containers, with --uid-range)")
	uidState := fs.String("uid-state", "", "with --uid-range: the file where the runner keeps each plugin's user id (absolute path)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	// first of all, before anything is opened: the runner's own user
	switch {
	case *runAs != "":
		uid, gid, err := pluginrunner.ParseUser(*runAs)
		if err != nil {
			return fmt.Errorf("--user: %w", err)
		}
		if err := pluginrunner.DropTo(uid, gid); err != nil {
			return fmt.Errorf("--user: %w", err)
		}
	case os.Getuid() == 0:
		return errors.New("the runner never runs as root; start it as its own user, or as root with --user UID:GID")
	}
	if *sandbox != "landlock" && *sandbox != "off" {
		return errors.New("--sandbox: landlock or off")
	}
	var uids *pluginrunner.UIDRange
	if *uidRange != "" {
		r, err := pluginrunner.ParseUIDRange(*uidRange)
		if err != nil {
			return fmt.Errorf("--uid-range: %w", err)
		}
		uids = &r
	} else if *uidState != "" {
		return errors.New("--uid-state needs --uid-range")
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
		WikiUID: *wikiUID, Launcher: self, SandboxOff: *sandbox == "off",
		PluginUIDs: uids, UIDState: *uidState}, e.log)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	return srv.Serve(ctx)
}
