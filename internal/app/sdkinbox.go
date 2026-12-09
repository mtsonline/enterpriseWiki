package app

// The folder inbox for packages of SDK plugins (plan P5c, part 3; decision
// of the project owner, 08.12.2026): an administrator with access to the
// server puts a package into <storage.path>/sdk-packages/inbox. Every
// minute the wiki hands it in as if it was uploaded; it then waits for an
// instance administrator like any other, and never becomes active by
// itself. A package taken in moves to inbox/taken; one that is refused
// moves to inbox/refused, with a text file next to it that gives the
// reason. Nothing is read twice and nothing is dropped silently.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
)

// sdkInboxSettle is how long a file must stay unchanged before it is read,
// so a package that is still being copied is not taken half.
const sdkInboxSettle = 10 * time.Second

// sdkInboxBatch bounds the packages taken in one run.
const sdkInboxBatch = 20

func (a *App) sdkInboxDir() string { return filepath.Join(a.sdkPackageDir(), "inbox") }

// takeSDKInbox hands in the packages lying in the folder inbox. It returns
// how many it took in and how many it refused.
func (a *App) takeSDKInbox(ctx context.Context) (taken, refused int, err error) {
	dir := a.sdkInboxDir()
	for _, sub := range []string{"", "taken", "refused"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o750); err != nil {
			return 0, 0, err
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, 0, err
	}
	for _, e := range entries {
		if taken+refused >= sdkInboxBatch || ctx.Err() != nil {
			break
		}
		name := e.Name()
		if e.IsDir() || strings.HasPrefix(name, ".") || !strings.HasSuffix(name, ".ewp") {
			continue
		}
		full := filepath.Join(dir, name)
		ok, err := a.takeSDKInboxFile(ctx, full)
		switch {
		case errors.Is(err, errSDKInboxSettling):
			// still being copied: next run
		case err != nil:
			// the wiki could not read it now (database, disk): next run
			a.Log.Warn("SDK packages: a package of the folder inbox was not taken in", "file", name, "err", err)
		case ok:
			taken++
		default:
			refused++
		}
	}
	return taken, refused, nil
}

// takeSDKInboxFile hands in one file. ok: taken in (moved to taken);
// !ok with no error: refused (moved to refused, with the reason).
func (a *App) takeSDKInboxFile(ctx context.Context, full string) (ok bool, err error) {
	// only a regular file that is no link, unchanged for a while
	st, err := os.Lstat(full)
	if err != nil {
		return false, err
	}
	name := filepath.Base(full)
	if !st.Mode().IsRegular() {
		return false, a.refuseSDKInboxFile(full, name, "it is not a regular file (links are not followed)")
	}
	if time.Since(st.ModTime()) < sdkInboxSettle {
		return false, errSDKInboxSettling
	}
	f, err := os.OpenFile(full, os.O_RDONLY|syscall.O_NOFOLLOW, 0) // #nosec G304 -- a file of the wiki's own folder inbox, no link followed
	if err != nil {
		return false, err
	}
	p, err := a.SubmitSDKPackage(ctx, f, "inbox", nil)
	_ = f.Close()
	if err != nil {
		var ae *apperr.Error
		if errors.As(err, &ae) && ae.Status < 500 {
			return false, a.refuseSDKInboxFile(full, name, ae.Error())
		}
		return false, err
	}
	_ = audit.Log(ctx, a.DB, "plugin.sdk.package.submit", "sdk_package", p.ID, nil,
		map[string]any{"plugin": p.PluginID, "version": p.Version, "sha256": p.SHA256, "level": p.Level, "source": "inbox", "file": name})
	if err := os.Rename(full, freeName(filepath.Join(a.sdkInboxDir(), "taken"), name)); err != nil {
		return true, err
	}
	a.Log.Info("SDK packages: a package of the folder inbox waits for a decision", "file", name, "plugin", p.PluginID, "version", p.Version)
	return true, nil
}

// errSDKInboxSettling: the file is still being written; next run.
var errSDKInboxSettling = errors.New("the file is still being written")

// refuseSDKInboxFile moves a refused file to refused and writes the reason
// next to it.
func (a *App) refuseSDKInboxFile(full, name, reason string) error {
	dest := freeName(filepath.Join(a.sdkInboxDir(), "refused"), name)
	if err := os.Rename(full, dest); err != nil {
		return err
	}
	a.Log.Warn("SDK packages: a package of the folder inbox was refused", "file", name, "reason", reason)
	return os.WriteFile(dest+".txt", []byte(fmt.Sprintf("%s refused %s: %s\n", time.Now().UTC().Format(time.RFC3339), name, reason)), 0o640) // #nosec G306 -- for the administrator of the server, in the wiki's group
}

// freeName is a path in dir for name that does not exist yet (the time is
// added when it does).
func freeName(dir, name string) string {
	p := filepath.Join(dir, name)
	if _, err := os.Lstat(p); errors.Is(err, os.ErrNotExist) {
		return p
	}
	return filepath.Join(dir, strings.TrimSuffix(name, ".ewp")+"-"+time.Now().UTC().Format("20060102T150405.000000000")+".ewp")
}
