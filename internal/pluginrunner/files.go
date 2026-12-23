//go:build linux

package pluginrunner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/mtsonline/enterprisewiki/internal/sdkfiles"
)

// The files of a plugin belong to the user it runs as: the runner's, or
// the plugin's own (--uid-range). A plugin may make them readable only for
// that user (mode 0600, usual in Go), so the wiki, another user, could not
// back them up or delete them. The runner does both for the wiki (agreed
// with the project owner on 23.12.2026): a helper process as the owner of the
// files streams them as tar to the wiki, which writes the backup itself
// with its own rights, or empties the directory. The runner never gets
// rights on the wiki's files for this.

// FilesArg is the first argument with which the runner starts its own
// program as that helper (FilesMain).
const FilesArg = "__ewiki-plugin-files"

// FilesResultTrailer ends the tar stream: "ok", or why it is incomplete
// (the wiki then throws the backup away).
const FilesResultTrailer = "X-Ewiki-Files-Result"

// FilesMain is the helper: "tar DIR" writes the files below DIR to the
// standard output, "empty DIR" removes them. It runs as the owner of the
// files and has no other rights (no_new_privs).
func FilesMain(args []string) int {
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if len(args) != 2 || !filepath.IsAbs(args[1]) {
		fmt.Fprintln(os.Stderr, "usage: tar|empty DIR")
		return 2
	}
	var err error
	switch args[0] {
	case "tar":
		_, err = sdkfiles.Tar(args[1], os.Stdout)
	case "empty":
		err = sdkfiles.Empty(args[1])
	default:
		err = errors.New("unknown operation")
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

// filesHelper is the helper for op on the directory of plugin id, as the
// owner of its files.
func (s *Server) filesHelper(ctx context.Context, op, id string) (*exec.Cmd, error) {
	user, err := s.pluginUser(id)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, s.cfg.Launcher, FilesArg, op, filepath.Join(s.cfg.Data, id)) // #nosec G204 -- the runner's own program, a checked plugin id
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C.UTF-8"}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if user != nil {
		cmd.SysProcAttr.Credential = &syscall.Credential{Uid: uint32(user.UID), Gid: uint32(user.GID), Groups: []uint32{}} // #nosec G115 -- a user id of the range (below 2^31)
	}
	return cmd, nil
}

// checkFiles: a valid plugin id whose plugin does not run now (its files
// would change during the backup or vanish under it).
func (s *Server) checkFiles(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := r.PathValue("id")
	if !pluginID.MatchString(id) || strings.HasPrefix(id, "core.") {
		http.Error(w, fmt.Sprintf("plugin id %q", id), http.StatusForbidden)
		return "", false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, pr := range s.procs {
		select {
		case <-pr.done:
		default:
			if pr.id == id {
				http.Error(w, "the plugin runs; end it first", http.StatusConflict)
				return "", false
			}
		}
	}
	return id, true
}

// files streams the plugin's files as tar; 404: it has no directory.
func (s *Server) files(w http.ResponseWriter, r *http.Request) {
	id, ok := s.checkFiles(w, r)
	if !ok {
		return
	}
	if _, err := os.Lstat(filepath.Join(s.cfg.Data, id)); errors.Is(err, os.ErrNotExist) {
		http.Error(w, "no files", http.StatusNotFound)
		return
	}
	cmd, err := s.filesHelper(r.Context(), "tar", id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	var stderr bytes.Buffer
	cmd.Stderr = &limitedBuffer{b: &stderr, n: 4096}
	out, err := cmd.StdoutPipe()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if err := cmd.Start(); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Trailer", FilesResultTrailer)
	w.Header().Set("Content-Type", "application/x-tar")
	_, copyErr := io.Copy(w, out)
	waitErr := cmd.Wait()
	result := "ok"
	switch {
	case copyErr != nil:
		result = "sending: " + copyErr.Error()
	case waitErr != nil:
		result = strings.TrimSpace(waitErr.Error() + ": " + stderr.String())
	}
	if result != "ok" {
		s.log.Error("plugin runner: backup of a plugin's files failed", "plugin", id, "err", result)
	}
	w.Header().Set(FilesResultTrailer, strings.ReplaceAll(result, "\n", " "))
}

// emptyFiles removes the plugin's files (after the wiki's backup).
func (s *Server) emptyFiles(w http.ResponseWriter, r *http.Request) {
	id, ok := s.checkFiles(w, r)
	if !ok {
		return
	}
	cmd, err := s.filesHelper(r.Context(), "empty", id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		http.Error(w, strings.TrimSpace(err.Error()+": "+string(limit(out, 4096))), http.StatusInternalServerError)
		return
	}
	s.log.Info("plugin runner: files of a plugin deleted", "plugin", id)
	writeJSON(w, struct{}{})
}

func limit(b []byte, n int) []byte {
	if len(b) > n {
		return b[:n]
	}
	return b
}

// limitedBuffer keeps the first n bytes written to it.
type limitedBuffer struct {
	b *bytes.Buffer
	n int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if room := l.n - l.b.Len(); room > 0 {
		l.b.Write(limit(p, room))
	}
	return len(p), nil
}

// Files writes the files of plugin id as tar into w (the wiki's backup).
// found false: the plugin has no directory. An incomplete stream is an
// error: the wiki then throws the backup away.
func (c *Client) Files(ctx context.Context, id string, w io.Writer) (found bool, err error) {
	res, err := c.send(ctx, http.MethodGet, "/v1/files/"+id, nil)
	if err != nil {
		return false, err
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode == http.StatusNotFound:
		return false, nil
	case res.StatusCode != http.StatusOK:
		return false, answerError(res)
	}
	if _, err := io.Copy(w, res.Body); err != nil {
		return true, fmt.Errorf("runner: files of %s: %w", id, err)
	}
	if r := res.Trailer.Get(FilesResultTrailer); r != "ok" {
		return true, fmt.Errorf("runner: files of %s are incomplete: %s", id, r)
	}
	return true, nil
}

// EmptyFiles deletes the files of plugin id (after the backup).
func (c *Client) EmptyFiles(ctx context.Context, id string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	_, err := c.call(ctx, http.MethodPost, "/v1/files/"+id+"/empty", nil, nil)
	return err
}
