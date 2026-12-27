// Package wordpress reads an export of a WordPress site (the format WXR,
// an RSS file with the namespace "wp") for the import helper: a report
// without content and the import file for the wiki.
//
// The export is one XML file. It names the files of the media library only
// by their address, so the files themselves must come with it: a zip that
// holds the XML file and the folder "uploads" of the site. The program
// never fetches anything from a network.
//
// The file is hostile input: it is read as a stream with limits, nothing
// in it is resolved or executed, and what is copied into the import file
// goes through the list of what the wiki keeps.
package wordpress

import (
	"archive/zip"
	"errors"
	"fmt"
	"html"
	"io"
	"os"
	"path"
	"strings"

	"github.com/mtsonline/enterprisewiki/tools/importhelper/xmlscan"
)

// Limits protect the host against a hostile or broken file.
type Limits struct {
	MaxXMLBytes  int64 // size of the XML file
	MaxItemBytes int   // size of one token (the content of a post is one)
	MaxEntries   int   // number of files in the zip
	MaxDepth     int   // nesting of elements inside one item
}

// DefaultLimits returns the limits used when the caller sets none.
func DefaultLimits() Limits {
	return Limits{MaxXMLBytes: 64 << 30, MaxItemBytes: 512 << 20, MaxEntries: 5_000_000, MaxDepth: 32}
}

// ErrNotAnExport says that the file is no export of WordPress.
var ErrNotAnExport = errors.New("not a WordPress export: no XML file with a channel of the format WXR found")

// Export is an opened export: the XML file, alone or inside a zip, and
// the files of the media library when the zip holds them.
type Export struct {
	lim     Limits
	file    string               // the XML file on disk, when it is not inside a zip
	zr      *zip.ReadCloser      // the zip, or nil
	xml     *zip.File            // the XML file inside the zip
	uploads map[string]*zip.File // path below the folder uploads -> file
	entries int
	db      *tables // tables of the database beside the export, or nil
}

// uploadsMarkers are the folders that hold the media library.
var uploadsMarkers = []string{"wp-content/uploads/", "uploads/"}

// Open opens an export: an XML file or a zip with one XML file and,
// optionally, the folder "uploads".
func Open(file string, lim Limits) (*Export, error) {
	e := &Export{lim: lim, uploads: map[string]*zip.File{}}
	zr, err := zip.OpenReader(file)
	if err != nil {
		// not a zip: the XML file itself
		e.file, e.entries = file, 1
		if !e.looksLikeWXR() {
			return nil, ErrNotAnExport
		}
		return e, nil
	}
	e.zr, e.entries = zr, len(zr.File)
	if len(zr.File) > lim.MaxEntries {
		_ = zr.Close()
		return nil, fmt.Errorf("export has %d files, limit is %d", len(zr.File), lim.MaxEntries)
	}
	for _, f := range zr.File {
		if strings.HasSuffix(f.Name, "/") {
			continue
		}
		name := path.Clean("/" + strings.ReplaceAll(f.Name, `\`, "/"))[1:]
		stored := false
		for _, marker := range uploadsMarkers {
			if i := strings.Index("/"+name, "/"+marker); i >= 0 {
				e.uploads[strings.ToLower(name[i+len(marker):])] = f
				stored = true
				break
			}
		}
		if !stored && strings.HasSuffix(strings.ToLower(name), ".xml") && !strings.Contains(name, "/") && e.xml == nil {
			e.xml = f
		}
	}
	if e.xml == nil || !e.looksLikeWXR() {
		_ = zr.Close()
		return nil, ErrNotAnExport
	}
	return e, nil
}

// Close closes the export.
func (e *Export) Close() error {
	if e.zr != nil {
		return e.zr.Close()
	}
	return nil
}

// Format names the format of the export.
func (e *Export) Format() string { return "wxr" }

func (e *Export) open() (io.ReadCloser, error) {
	if e.xml != nil {
		return e.xml.Open()
	}
	// #nosec G304 -- the path is given by the person running the tool
	return os.Open(e.file)
}

// looksLikeWXR reads the start of the file: an RSS channel that names
// the version of the format.
func (e *Export) looksLikeWXR() bool {
	rc, err := e.open()
	if err != nil {
		return false
	}
	defer rc.Close()
	head := make([]byte, 64<<10)
	n, _ := io.ReadFull(rc, head)
	s := string(head[:n])
	return strings.Contains(s, "<rss") && strings.Contains(s, "<channel") && strings.Contains(s, "wp:wxr_version")
}

// Elem is one element of the file with what is inside it. Text is the
// text directly inside, unescaped.
type Elem struct {
	Name  string
	Attrs map[string]string
	Text  string
	Kids  []*Elem
}

// Child returns the first child with the name, or nil.
func (x *Elem) Child(name string) *Elem {
	if x == nil {
		return nil
	}
	for _, k := range x.Kids {
		if k.Name == name {
			return k
		}
	}
	return nil
}

// Get returns the text of the first child with the name.
func (x *Elem) Get(name string) string {
	if k := x.Child(name); k != nil {
		return k.Text
	}
	return ""
}

// All returns the children with the name.
func (x *Elem) All(name string) []*Elem {
	var out []*Elem
	for _, k := range x.Kids {
		if k.Name == name {
			out = append(out, k)
		}
	}
	return out
}

type countingReader struct {
	r   io.Reader
	n   int64
	max int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	if c.n > c.max {
		return n, fmt.Errorf("the XML file is larger than the limit of %d bytes", c.max)
	}
	return n, err
}

// Read reads the file once and calls each for every element directly
// inside the channel (title, wp:author, wp:category, item …). It returns
// the number of bytes read.
func (e *Export) Read(each func(*Elem) error) (int64, error) {
	rc, err := e.open()
	if err != nil {
		return 0, err
	}
	defer rc.Close()
	cr := &countingReader{r: rc, max: e.lim.MaxXMLBytes}
	sc := xmlscan.New(cr, e.lim.MaxItemBytes)
	var stack []*Elem // the element being read and its open ancestors
	inChannel := false
	for {
		tok, err := sc.Next()
		if errors.Is(err, io.EOF) {
			return cr.n, nil
		}
		if err != nil {
			return cr.n, fmt.Errorf("export: %w", err)
		}
		switch tok.Kind {
		case xmlscan.StartTag:
			if !inChannel {
				inChannel = tok.Name == "channel"
				continue
			}
			if len(stack) >= e.lim.MaxDepth {
				return cr.n, fmt.Errorf("export: elements are nested deeper than %d", e.lim.MaxDepth)
			}
			x := &Elem{Name: tok.Name}
			for _, a := range tok.Attrs {
				if x.Attrs == nil {
					x.Attrs = map[string]string{}
				}
				x.Attrs[a.Name] = html.UnescapeString(a.Value)
			}
			if len(stack) > 0 {
				parent := stack[len(stack)-1]
				parent.Kids = append(parent.Kids, x)
			}
			if !tok.SelfClosing {
				stack = append(stack, x)
			} else if len(stack) == 0 {
				if err := each(x); err != nil {
					return cr.n, err
				}
			}
		case xmlscan.EndTag:
			if len(stack) == 0 {
				if tok.Name == "channel" {
					inChannel = false
				}
				continue
			}
			x := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if len(stack) == 0 {
				if err := each(x); err != nil {
					return cr.n, err
				}
			}
		case xmlscan.Text:
			if len(stack) > 0 {
				// white space between the children of an element is no text
				if x := stack[len(stack)-1]; len(x.Kids) == 0 || strings.TrimSpace(string(tok.Raw)) != "" {
					x.Text += html.UnescapeString(string(tok.Raw))
				}
			}
		case xmlscan.CDATA:
			if len(stack) > 0 {
				stack[len(stack)-1].Text += string(tok.Data)
			}
		}
	}
}

// upload finds the file of the media library for an address of the
// export: the path below the folder uploads, compared from its end.
func (e *Export) upload(address string) *zip.File {
	if len(e.uploads) == 0 {
		return nil
	}
	p := address
	if i := strings.Index(p, "://"); i >= 0 {
		p = p[i+3:]
		if j := strings.Index(p, "/"); j >= 0 {
			p = p[j+1:]
		} else {
			return nil
		}
	}
	if i := strings.IndexAny(p, "?#"); i >= 0 {
		p = p[:i]
	}
	p = strings.ToLower(strings.TrimLeft(p, "/"))
	// the address names folders above uploads (wp-content/uploads/…,
	// sites of a network): try the tails of the path. The name of the
	// file alone is not enough when the address names folders: the same
	// name in another folder is another file.
	for first := true; ; first = false {
		if strings.Contains(p, "/") || first {
			if f := e.uploads[p]; f != nil {
				return f
			}
		}
		i := strings.Index(p, "/")
		if i < 0 {
			return nil
		}
		p = p[i+1:]
	}
}
