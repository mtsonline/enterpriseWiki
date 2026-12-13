package pkg

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"sort"
	"strings"
	"time"
)

// PackDir writes the package of the plugin laid out in dir (as in the
// package comment) to w: MANIFEST.sha256 first, then plugin.yaml, then the
// other files sorted by path. The archive is the same for the same files
// (no times, owners or modes but executable or not), so a build can be
// checked by building it again. A file outside the layout is refused
// rather than left out, so nothing is missing unnoticed.
func PackDir(dir string, w io.Writer) error {
	root := os.DirFS(dir)
	var paths []string
	err := fs.WalkDir(root, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			if p != "." && !reDir.MatchString(p) {
				return fmt.Errorf("directory %q is not part of the layout", p)
			}
			return nil
		case !d.Type().IsRegular():
			return fmt.Errorf("%q is not a regular file", p)
		case !allowed(p):
			return fmt.Errorf("%q is not part of the layout", p)
		}
		paths = append(paths, p)
		return nil
	})
	if err != nil {
		return err
	}
	sort.Strings(paths)
	var sums strings.Builder
	for _, p := range paths {
		sum, err := fileSum(root, p)
		if err != nil {
			return err
		}
		sums.WriteString(SumsLine(sum, p))
	}
	tw := tar.NewWriter(w)
	if err := writeEntry(tw, ManifestSums, false, int64(sums.Len()), strings.NewReader(sums.String())); err != nil {
		return err
	}
	// plugin.yaml second, then the rest in order
	order := append([]string{ManifestYAML}, removed(paths, ManifestYAML)...)
	for _, p := range order {
		if err := copyEntry(tw, root, p); err != nil {
			return err
		}
	}
	return tw.Close()
}

func removed(list []string, item string) []string {
	out := make([]string, 0, len(list))
	for _, x := range list {
		if x != item {
			out = append(out, x)
		}
	}
	return out
}

func fileSum(root fs.FS, p string) (string, error) {
	f, err := root.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func copyEntry(tw *tar.Writer, root fs.FS, p string) error {
	f, err := root.Open(p)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	_, _, program := Program(p)
	return writeEntry(tw, p, program, st.Size(), f)
}

// writeEntry writes one file with a fixed header: no time, no owner.
func writeEntry(tw *tar.Writer, name string, executable bool, size int64, r io.Reader) error {
	mode := int64(0o644)
	if executable {
		mode = 0o755
	}
	if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: path.Clean(name), Mode: mode, Size: size,
		ModTime: time.Unix(0, 0), Format: tar.FormatPAX}); err != nil {
		return err
	}
	_, err := io.Copy(tw, io.LimitReader(r, size))
	return err
}

// replaceSignature copies the package from r to w with sig as MANIFEST.sig
// right after MANIFEST.sha256, leaving out a former MANIFEST.sig. Every
// other entry is copied as it is.
func replaceSignature(r io.Reader, w io.Writer, sig []byte) error {
	tr := tar.NewReader(r)
	tw := tar.NewWriter(w)
	for i := 0; ; i++ {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if h.Name == ManifestSig {
			continue
		}
		if err := tw.WriteHeader(h); err != nil {
			return err
		}
		if _, err := io.Copy(tw, tr); err != nil { // #nosec G110 -- a package already read with its limits
			return err
		}
		if i == 0 {
			if err := writeEntry(tw, ManifestSig, false, int64(len(sig)), bytes.NewReader(sig)); err != nil {
				return err
			}
		}
	}
	return tw.Close()
}
