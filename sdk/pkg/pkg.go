// Package pkg reads and writes the package of an SDK plugin (.ewp): an
// uncompressed tar archive with a fixed layout (decision of the project
// owner, 08.12.2026: nothing to decompress that could explode). The first
// entry is MANIFEST.sha256, the SHA-256 of every other file; a signed
// package has MANIFEST.sig second (sign.go); then comes plugin.yaml. The reader is strict: only regular files and directories,
// only the paths of the layout, within limits, and every file exactly as
// MANIFEST.sha256 says, nothing more and nothing less.
//
// Layout:
//
//	MANIFEST.sha256            "<hex>  <path>" per file, sorted by path
//	MANIFEST.sig               the signature (optional, not in MANIFEST.sha256)
//	plugin.yaml                the manifest
//	bin/linux-amd64/<id>       the program (at least one architecture)
//	bin/linux-arm64/<id>
//	migrations/NNNN_name.sql   the plugin's database (optional)
//	locales/<language>.json    texts (optional)
//	ui/<name>.js               scripts of views that draw themselves (optional)
//	docs/de|en/<name>.md       documentation (optional)
//	sbom.cdx.json              the software bill of materials (CycloneDX)
//	LICENSES/<name>            the licence texts
package pkg

import (
	"archive/tar"
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
)

// File names of the layout.
const (
	ManifestSums = "MANIFEST.sha256"
	ManifestYAML = "plugin.yaml"
	SBOM         = "sbom.cdx.json"
)

// Limits of a package; the wiki takes them from its expert settings.
type Limits struct {
	Files     int   // files in the package
	FileBytes int64 // size of one file
	Bytes     int64 // size of all files together
}

// DefaultLimits are the limits of the SDK's tools.
func DefaultLimits() Limits {
	return Limits{Files: 1000, FileBytes: 128 << 20, Bytes: 256 << 20}
}

// maxSmall is the size of the files the reader keeps in memory (the sums
// and the manifest).
const maxSmall = 1 << 20

var (
	reBin       = regexp.MustCompile(`^bin/linux-(amd64|arm64)/([a-z][a-z0-9-]*(\.[a-z][a-z0-9-]*)+)$`)
	reMigration = regexp.MustCompile(`^migrations/[0-9]{4}_[a-z0-9_]{1,60}\.sql$`)
	reLocale    = regexp.MustCompile(`^locales/[a-z]{2,3}(-[A-Za-z0-9]{1,8})?\.json$`)
	reUI        = regexp.MustCompile(`^ui/[a-z0-9][a-z0-9-]{0,40}\.js$`)
	reUIImage   = regexp.MustCompile(`^ui/images/[a-z0-9][a-z0-9-]{0,40}\.(png|jpg|webp)$`)
	reDoc       = regexp.MustCompile(`^docs/(de|en)/[a-z0-9][a-z0-9-]{0,60}\.md$`)
	reLicense   = regexp.MustCompile(`^LICENSES/[A-Za-z0-9][A-Za-z0-9._-]{0,80}$`)
	reDir       = regexp.MustCompile(`^(bin|bin/linux-(amd64|arm64)|migrations|locales|ui|ui/images|docs|docs/(de|en)|LICENSES)/?$`)
	reSumLine   = regexp.MustCompile(`^([0-9a-f]{64})  (\S+)$`)
)

// allowed reports whether path is a file of the layout.
func allowed(path string) bool {
	switch path {
	case ManifestYAML, SBOM:
		return true
	}
	return reBin.MatchString(path) || reMigration.MatchString(path) || reLocale.MatchString(path) ||
		reUI.MatchString(path) || reUIImage.MatchString(path) || reDoc.MatchString(path) || reLicense.MatchString(path)
}

// Program reports the architecture and plugin id of a program's path.
func Program(path string) (arch, id string, ok bool) {
	m := reBin.FindStringSubmatch(path)
	if m == nil {
		return "", "", false
	}
	return m[1], m[2], true
}

// Package is what the reader found: the sums, the manifest and the files.
type Package struct {
	// Manifest is plugin.yaml.
	Manifest []byte
	// Sums are the SHA-256 of each file but MANIFEST.sha256, by path.
	Sums map[string]string
	// SumsFile is MANIFEST.sha256 as read (what a signature covers).
	SumsFile []byte
	// SigFile is MANIFEST.sig as read; nil for an unsigned package.
	SigFile []byte
	// Sizes are the sizes of the files, by path.
	Sizes map[string]int64
}

// Programs are the package's programs: plugin id by architecture.
func (p *Package) Programs() map[string]string {
	out := map[string]string{}
	for path := range p.Sums {
		if arch, id, ok := Program(path); ok {
			out[arch] = id
		}
	}
	return out
}

// CheckID checks that every program carries the plugin's id (from its
// manifest).
func (p *Package) CheckID(id string) error {
	for arch, got := range p.Programs() {
		if got != id {
			return invalid("the program for %s is named %s, not after the plugin %s", arch, got, id)
		}
	}
	return nil
}

// CheckMigrations refuses migrations in a package whose manifest does not
// ask for a database of its own (database: true): the wiki runs a
// plugin's migrations only in that database, so they would never run.
func (p *Package) CheckMigrations(database bool) error {
	if database {
		return nil
	}
	for path := range p.Sums {
		if reMigration.MatchString(path) {
			return invalid("the package has migrations (%s) but its manifest does not ask for a database of its own (database: true); they would never run", path)
		}
	}
	return nil
}

// CheckLanguages checks the texts of a package against the files its
// manifest names (languages): each named file is in the package, and the
// package holds no texts its manifest does not name (they would never be
// used).
func (p *Package) CheckLanguages(files []string) error {
	return p.checkNamed(files, reLocale, "texts", "languages")
}

// CheckUIScripts checks the scripts of views (ui/<name>.js) against the
// assets its manifest names (ui, way 2) in the same way.
func (p *Package) CheckUIScripts(files []string) error {
	return p.checkNamed(files, reUI, "script", "ui")
}

// CheckUIImages checks the pictures of canvases (ui/images/<name>.png,
// .jpg or .webp) against the manifest: each one it names is in the
// package, and the package holds no other.
func (p *Package) CheckUIImages(files []string) error {
	return p.checkNamed(files, reUIImage, "picture", "ui: images")
}

// checkNamed checks that each file the manifest names (in its field) is
// in the package, and that the package holds no file of the kind (re)
// the manifest does not name.
func (p *Package) checkNamed(files []string, re *regexp.Regexp, kind, field string) error {
	named := map[string]bool{}
	for _, f := range files {
		named[f] = true
		if _, ok := p.Sums[f]; !ok {
			return invalid("the manifest names the %s %s, which the package does not hold", kind, f)
		}
	}
	for path := range p.Sums {
		if re.MatchString(path) && !named[path] {
			return invalid("the package holds the %s %s, which its manifest does not name (%s)", kind, path, field)
		}
	}
	return nil
}

// Paths are the files of the package but MANIFEST.sha256, sorted.
func (p *Package) Paths() []string {
	out := make([]string, 0, len(p.Sums))
	for path := range p.Sums {
		out = append(out, path)
	}
	sort.Strings(out)
	return out
}

// Sink receives each file after plugin.yaml while it is read (nil: the
// content is discarded). A file counts only when Read returns no error:
// its sum is checked after the sink read it to its end.
type Sink func(path string, size int64, executable bool, r io.Reader) error

// ErrInvalid is wrapped by every error about the content of a package.
var ErrInvalid = errors.New("invalid plugin package")

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}

// Read reads a package from r within lim and hands every file after
// plugin.yaml to sink. Anything not exactly as described in the package
// comment is refused.
func Read(r io.Reader, lim Limits, sink Sink) (*Package, error) {
	tr := tar.NewReader(r)
	p := &Package{Sizes: map[string]int64{}}
	seen := map[string]bool{}
	var total int64
	files := 0
	for i := 0; ; i++ {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%w: not a tar archive: %w", ErrInvalid, err)
		}
		name := h.Name
		switch h.Typeflag {
		case tar.TypeDir:
			if !reDir.MatchString(name) {
				return nil, invalid("directory %q is not part of the layout", name)
			}
			continue
		case tar.TypeReg:
		default:
			return nil, invalid("%q is neither a file nor a directory", name)
		}
		if seen[name] {
			return nil, invalid("%q appears twice", name)
		}
		seen[name] = true
		if files++; files > lim.Files {
			return nil, invalid("more than %d files", lim.Files)
		}
		if h.Size < 0 || h.Size > lim.FileBytes {
			return nil, invalid("%q is larger than %d bytes", name, lim.FileBytes)
		}
		if total += h.Size; total > lim.Bytes {
			return nil, invalid("the files are larger than %d bytes together", lim.Bytes)
		}
		switch {
		case i == 0:
			if name != ManifestSums {
				return nil, invalid("the first file must be %s", ManifestSums)
			}
			if h.Size > maxSmall {
				return nil, invalid("%s is too large", ManifestSums)
			}
			// the header's size is checked above; the limit holds whatever it says
			b, err := io.ReadAll(io.LimitReader(tr, maxSmall))
			if err != nil {
				return nil, fmt.Errorf("%w: %s: %w", ErrInvalid, ManifestSums, err)
			}
			if p.Sums, err = parseSums(b); err != nil {
				return nil, err
			}
			p.SumsFile = b
			continue
		case name == ManifestSums:
			return nil, invalid("%s must be the first file", ManifestSums)
		case name == ManifestSig:
			if i != 1 {
				return nil, invalid("%s must be the second file", ManifestSig)
			}
			if h.Size > maxSig {
				return nil, invalid("%s is too large", ManifestSig)
			}
			if p.SigFile, err = io.ReadAll(io.LimitReader(tr, maxSig)); err != nil {
				return nil, fmt.Errorf("%w: %s: %w", ErrInvalid, ManifestSig, err)
			}
			continue
		case !allowed(name):
			return nil, invalid("%q is not part of the layout", name)
		case p.Manifest == nil && name != ManifestYAML:
			return nil, invalid("%s must come right after %s (and %s)", ManifestYAML, ManifestSums, ManifestSig)
		}
		want, listed := p.Sums[name]
		if !listed {
			return nil, invalid("%q is not in %s", name, ManifestSums)
		}
		hash := sha256.New()
		body := io.TeeReader(io.LimitReader(tr, h.Size), hash)
		if name == ManifestYAML {
			if h.Size > maxSmall {
				return nil, invalid("%s is too large", ManifestYAML)
			}
			if p.Manifest, err = io.ReadAll(body); err != nil {
				return nil, fmt.Errorf("%w: %s: %w", ErrInvalid, name, err)
			}
		} else if sink != nil {
			if err := sink(name, h.Size, h.FileInfo().Mode()&0o111 != 0, body); err != nil {
				return nil, err
			}
		}
		// what the sink left unread still counts
		if _, err := io.Copy(io.Discard, body); err != nil {
			return nil, fmt.Errorf("%w: %s: %w", ErrInvalid, name, err)
		}
		if got := hex.EncodeToString(hash.Sum(nil)); got != want {
			return nil, invalid("%q does not match its sum in %s", name, ManifestSums)
		}
		p.Sizes[name] = h.Size
	}
	if p.Sums == nil {
		return nil, invalid("no %s", ManifestSums)
	}
	for path := range p.Sums {
		if !seen[path] {
			return nil, invalid("%q is in %s but not in the package", path, ManifestSums)
		}
	}
	if p.Manifest == nil {
		return nil, invalid("no %s", ManifestYAML)
	}
	hasProgram := false
	for path := range p.Sums {
		if _, _, ok := Program(path); ok {
			hasProgram = true
		}
	}
	if !hasProgram {
		return nil, invalid("no program (bin/linux-amd64/<id> or bin/linux-arm64/<id>)")
	}
	return p, nil
}

// parseSums reads MANIFEST.sha256: one line per file, sorted by path,
// every path of the layout, MANIFEST.sha256 itself not listed.
func parseSums(b []byte) (map[string]string, error) {
	sums := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(b))
	last := ""
	for sc.Scan() {
		m := reSumLine.FindStringSubmatch(sc.Text())
		if m == nil {
			return nil, invalid("a line of %s is not \"<sha256>  <path>\"", ManifestSums)
		}
		path := m[2]
		switch {
		case !allowed(path):
			return nil, invalid("%s lists %q, which is not part of the layout", ManifestSums, path)
		case path <= last:
			return nil, invalid("%s is not sorted by path or lists %q twice", ManifestSums, path)
		}
		last = path
		sums[path] = m[1]
	}
	if err := sc.Err(); err != nil {
		return nil, invalid("%s: %v", ManifestSums, err)
	}
	if !bytes.HasSuffix(b, []byte("\n")) || len(sums) == 0 {
		return nil, invalid("%s must list the files, one per line", ManifestSums)
	}
	return sums, nil
}

// SumsLine is one line of MANIFEST.sha256.
func SumsLine(sum, path string) string { return sum + "  " + path + "\n" }
