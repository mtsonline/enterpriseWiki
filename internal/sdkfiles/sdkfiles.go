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
	"io"
	"io/fs"
	"os"
)

// Tar writes the regular files and folders below dir into w as a tar
// stream; links, sockets and devices are left out. No dir: nothing is
// written, found false.
func Tar(dir string, w io.Writer) (found bool, err error) {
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
		if err := root.RemoveAll(e.Name()); err != nil {
			return err
		}
	}
	return nil
}
