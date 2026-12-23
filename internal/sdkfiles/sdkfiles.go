// Package sdkfiles reads and empties the directory of an SDK plugin
// safely: everything goes through an os.Root of the directory, which never
// leaves it, because the plugin writes there and could put a link or swap
// a file for one while the walk runs. The wiki uses it for the plugins it
// starts itself; the runner uses it in a helper process as the owner of
// the plugin's files (see pluginrunner/files.go).
package sdkfiles

import (
	"archive/tar"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
)

// Tar writes the regular files and folders below dir into w as a tar
// stream; links, sockets and devices are left out. No dir: nothing is
// written, found false.
func Tar(dir string, w io.Writer) (found bool, err error) {
	return TarSome(dir, w, nil)
}

// TarSome is Tar of the entries directly below dir that pick takes (nil:
// all) and everything below them.
func TarSome(dir string, w io.Writer, pick func(fs.DirEntry) bool) (found bool, err error) {
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer root.Close()
	tw := tar.NewWriter(w)
	err = fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == "." || (!d.Type().IsRegular() && !d.IsDir()) {
			return nil
		}
		if pick != nil && !strings.Contains(p, "/") && !pick(d) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		h, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return err
		}
		h.Name = p
		if err := tw.WriteHeader(h); err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		src, err := root.Open(p)
		if err != nil {
			return err
		}
		defer src.Close()
		// no more than the header says, should the file have grown since
		_, err = io.CopyN(tw, src, h.Size)
		return err
	})
	if cerr := tw.Close(); err == nil {
		err = cerr
	}
	return true, err
}

// Empty removes everything inside dir, which itself stays (it belongs to
// the wiki). No dir: nothing to do. Links are removed, never followed.
func Empty(dir string) error {
	return RemoveSome(dir, nil)
}

// RemoveSome removes the entries directly below dir that pick takes (nil:
// all), with everything below them.
func RemoveSome(dir string, pick func(fs.DirEntry) bool) error {
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return err
	}
	for _, e := range entries {
		if pick != nil && !pick(e) {
			continue
		}
		if err := root.RemoveAll(e.Name()); err != nil {
			return err
		}
	}
	return nil
}

// Extract writes a tar stream of Tar into dir, which must exist: only
// folders and regular files, without set-id bits, never over an existing
// entry, and never outside dir (os.Root).
func Extract(dir string, r io.Reader) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	tr := tar.NewReader(r)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		name := path.Clean(h.Name)
		if !fs.ValidPath(name) || name == "." {
			return fmt.Errorf("%q is no path below the folder", h.Name)
		}
		mode := os.FileMode(h.Mode) & 0o777 // #nosec G115 -- masked to the permission bits
		switch h.Typeflag {
		case tar.TypeDir:
			if err := root.MkdirAll(name, 0o700); err != nil {
				return err
			}
			if err := root.Chmod(name, mode|0o700); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := root.MkdirAll(path.Dir(name), 0o700); err != nil {
				return err
			}
			f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode|0o600)
			if err != nil {
				return err
			}
			if _, err := io.CopyN(f, tr, h.Size); err != nil {
				_ = f.Close()
				return err
			}
			if err := f.Sync(); err != nil {
				_ = f.Close()
				return err
			}
			if err := f.Close(); err != nil {
				return err
			}
			if err := root.Chtimes(name, h.AccessTime, h.ModTime); err != nil {
				return err
			}
		default:
			return fmt.Errorf("%q: only folders and files", h.Name)
		}
	}
}

// MoveAll moves every entry of from into to (both folders of one file
// system); an entry that exists in to already is an error, nothing is
// overwritten. from stays, empty.
func MoveAll(from, to string) error {
	src, err := os.OpenRoot(from)
	if err != nil {
		return err
	}
	defer src.Close()
	entries, err := fs.ReadDir(src.FS(), ".")
	if err != nil {
		return err
	}
	for _, e := range entries {
		target := to + string(os.PathSeparator) + e.Name()
		if _, err := os.Lstat(target); err == nil {
			return fmt.Errorf("%s exists already", target)
		}
		if err := os.Rename(from+string(os.PathSeparator)+e.Name(), target); err != nil {
			return err
		}
	}
	return nil
}
