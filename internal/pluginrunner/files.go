//go:build linux

package pluginrunner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/mtsonline/enterprisewiki/internal/sdkfiles"
	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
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
// files and has no other rights (no_new_privs). The hand-over (handOver)
// adds "tar-old DIR UID" and "drop-old DIR UID" (the entries not owned by
// UID, as their old owner), "receive DIR" and "place DIR" (as the new one).
func FilesMain(args []string) int {
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if len(args) < 2 || !filepath.IsAbs(args[1]) {
		fmt.Fprintln(os.Stderr, "usage: tar|empty|receive|place DIR, tar-old|drop-old DIR UID")
		return 2
	}
	dir := args[1]
	var err error
	switch {
	case args[0] == "tar" && len(args) == 2:
		_, err = sdkfiles.Tar(dir, os.Stdout)
	case args[0] == "empty" && len(args) == 2:
		err = sdkfiles.Empty(dir)
	case (args[0] == "tar-old" || args[0] == "drop-old") && len(args) == 3:
		uid, perr := strconv.Atoi(args[2])
		if perr != nil || uid <= 0 {
			err = errors.New("no user id")
		} else if args[0] == "tar-old" {
			_, err = sdkfiles.TarSome(dir, os.Stdout, oldEntry(uid))
		} else {
			err = sdkfiles.RemoveSome(dir, oldEntry(uid))
		}
	case args[0] == "receive" && len(args) == 2:
		err = receive(dir, os.Stdin)
	case args[0] == "place" && len(args) == 2:
		err = place(dir)
	default:
		err = errors.New("unknown operation")
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

// The hand-over (decision of the project owner, 23.12.2026): when a
// plugin gets a user of its own, the files it wrote before still belong to
// the runner's user. Without CAP_CHOWN, the runner moves them over in
// steps a new start resumes, so nothing is lost on a crash:
//
//  1. receive: a helper as the plugin's user writes a tar of the old files
//     (tar-old, a helper as the runner's user) into .handover-new and
//     renames it to .handover once it is complete;
//  2. drop-old: the runner's user deletes its old files, which are all in
//     .handover now;
//  3. place: the plugin's user moves the files of .handover into its
//     directory and removes .handover.
const (
	handoverNew = ".handover-new"
	handover    = ".handover"
)

// oldEntry picks the entries of the plugin's directory owned by another
// user than uid: neither the runs of the wiki nor the hand-over's folders.
func oldEntry(uid int) func(fs.DirEntry) bool {
	return func(e fs.DirEntry) bool {
		name := e.Name()
		if strings.HasPrefix(name, "run-") || name == handover || name == handoverNew {
			return false
		}
		info, err := e.Info()
		if err != nil {
			return false
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		return ok && int(st.Uid) != uid
	}
}

// receive writes the tar on r into dir/.handover-new and makes it
// dir/.handover when complete; an unfinished one before is thrown away.
func receive(dir string, r io.Reader) error {
	tmp := filepath.Join(dir, handoverNew)
	if err := os.RemoveAll(tmp); err != nil {
		return err
	}
	if err := os.Mkdir(tmp, 0o700); err != nil {
		return err
	}
	if err := sdkfiles.Extract(tmp, r); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, handover))
}

// place moves the files of dir/.handover into dir.
func place(dir string) error {
	from := filepath.Join(dir, handover)
	if _, err := os.Lstat(from); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err := sdkfiles.MoveAll(from, dir); err != nil {
		return err
	}
	return os.Remove(from)
}

// handOver gives the plugin's own user the files its directory still
// holds of the runner's user, before the plugin starts.
func (s *Server) handOver(ctx context.Context, id string, user *sdkhost.ProcessUser) error {
	s.handMu.Lock()
	defer s.handMu.Unlock()
	dir := filepath.Join(s.cfg.Data, id)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("hand-over of the files of %s: %w", id, err)
	}
	pick, done := oldEntry(user.UID), false
	old := false
	for _, e := range entries {
		if e.Name() == handover {
			done = true
		}
		old = old || pick(e)
	}
	if !old && !done {
		return nil
	}
	uid := strconv.Itoa(user.UID)
	if !done {
		// 1. the old owner reads, the new one writes
		reader := s.helper(ctx, nil, "tar-old", dir, uid)
		writer := s.helper(ctx, user, "receive", dir)
		// a pipe only the two helpers hold: if one ends, the other sees it
		pr, pw, err := os.Pipe()
		if err != nil {
			return err
		}
		reader.Stdout, writer.Stdin = pw, pr
		var rErr, wErr bytes.Buffer
		reader.Stderr, writer.Stderr = &limitedBuffer{b: &rErr, n: 4096}, &limitedBuffer{b: &wErr, n: 4096}
		werr := writer.Start()
		var rerr error
		if werr == nil {
			rerr = reader.Start()
		}
		_ = pr.Close()
		_ = pw.Close()
		switch {
		case werr != nil:
			return werr
		case rerr != nil:
			_ = writer.Wait() // its input is closed: it ends
			return rerr
		}
		re, we := reader.Wait(), writer.Wait()
		if re != nil || we != nil {
			return fmt.Errorf("hand-over of the files of %s: reading: %v %s; writing: %v %s", id, re, rErr.String(), we, wErr.String())
		}
	}
	// 2. the old files are all in .handover: the old owner deletes them
	if out, err := s.helper(ctx, nil, "drop-old", dir, uid).CombinedOutput(); err != nil {
		return fmt.Errorf("hand-over of the files of %s: deleting the old ones: %v %s", id, err, limit(out, 4096))
	}
	// 3. the new owner puts them in place
	if out, err := s.helper(ctx, user, "place", dir).CombinedOutput(); err != nil {
		return fmt.Errorf("hand-over of the files of %s: placing: %v %s", id, err, limit(out, 4096))
	}
	s.log.Info("plugin runner: files handed over to the plugin's own user", "plugin", id, "uid", user.UID)
	return nil
}

// helper is the runner's own program as FilesMain, as user (nil: the
// runner's user).
func (s *Server) helper(ctx context.Context, user *sdkhost.ProcessUser, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, s.cfg.Launcher, append([]string{FilesArg}, args...)...) // #nosec G204 G702 -- the runner's own program; a plugin id checked against pluginID, an operation of this file
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C.UTF-8"}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if user != nil {
		cmd.SysProcAttr.Credential = &syscall.Credential{Uid: uint32(user.UID), Gid: uint32(user.GID), Groups: []uint32{}} // #nosec G115 -- a user id of the range (below 2^31)
	}
	return cmd
}

// The check of a plugin before its installation (internal/sdkverify) runs
// it in a directory of its own, below <data>/.verify/<token>/<plugin-id>,
// so it never touches the data of a version that runs. The plugin has the
// same user there as in its own directory.

// verifyToken names the directory of one check.
var verifyToken = regexp.MustCompile(`^[0-9a-f]{32}$`)

// runDirectory checks that dir is the plugin's own directory or one of a
// check of it (verify).
func (s *Server) runDirectory(id, dir string) (verify, ok bool) {
	dir = filepath.Clean(dir)
	if dir == filepath.Join(s.cfg.Data, id) {
		return false, true
	}
	parent, base := filepath.Split(dir)
	tok := filepath.Base(parent)
	if base == id && verifyToken.MatchString(tok) && filepath.Clean(parent) == filepath.Join(s.cfg.Data, ".verify", tok) {
		return true, true
	}
	return false, false
}

// emptyVerify removes what a plugin wrote in the directory of a check, as
// the plugin's user; the wiki then removes the directories it made.
func (s *Server) emptyVerify(w http.ResponseWriter, r *http.Request) {
	tok, id := r.PathValue("token"), r.PathValue("id")
	if !verifyToken.MatchString(tok) || !pluginID.MatchString(id) || strings.HasPrefix(id, "core.") {
		http.Error(w, "token or plugin id", http.StatusForbidden)
		return
	}
	user, err := s.pluginUser(id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	cmd := s.helper(r.Context(), user, "empty", filepath.Join(s.cfg.Data, ".verify", tok, id))
	if out, err := cmd.CombinedOutput(); err != nil {
		http.Error(w, strings.TrimSpace(err.Error()+": "+string(limit(out, 4096))), http.StatusInternalServerError)
		return
	}
	writeJSON(w, struct{}{})
}

// EmptyVerify removes what plugin id wrote during the check token.
func (c *Client) EmptyVerify(ctx context.Context, token, id string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	_, err := c.call(ctx, http.MethodPost, "/v1/verify/"+token+"/"+id+"/empty", nil, nil)
	return err
}

// filesHelper is the helper for op on the directory of plugin id, as the
// owner of its files.
func (s *Server) filesHelper(ctx context.Context, op, id string) (*exec.Cmd, error) {
	user, err := s.pluginUser(id)
	if err != nil {
		return nil, err
	}
	return s.helper(ctx, user, op, filepath.Join(s.cfg.Data, id)), nil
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
	if _, err := os.Lstat(filepath.Join(s.cfg.Data, id)); errors.Is(err, os.ErrNotExist) { // #nosec G703 -- a plugin id checked against pluginID (checkFiles), below the data directory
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
