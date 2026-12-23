// Package confluence reads XML exports of Confluence (space export and site
// backup of Server and Data Center; the same format was written by the
// Cloud product). It analyses them for the import into the wiki and can
// write an anonymized copy with the same structure.
//
// What is known about the format comes from public sources, listed in
// docs/en/developer/import-helper.md. An export is a zip file with
// entities.xml (a dump of objects), exportDescriptor.properties and a
// folder with the files of attachments. All of it is hostile input: the
// package never unpacks files to disk, never resolves XML entities and
// limits everything that can grow.
package confluence

import (
	"archive/zip"
	"bufio"
	"errors"
	"fmt"
	"html"
	"io"
	"path"
	"regexp"
	"strings"

	"github.com/mtsonline/enterprisewiki/tools/importhelper/sqldump"
	"github.com/mtsonline/enterprisewiki/tools/importhelper/xmlscan"
)

// Limits bound what one export may cost. The defaults are generous; an
// export that exceeds them is refused with a clear error.
type Limits struct {
	MaxXMLBytes    int64 // uncompressed size of entities.xml
	MaxObjectBytes int   // size of one object (a page body is one object)
	MaxEntries     int   // number of files in the zip
	MaxDepth       int   // nesting of elements inside one object
}

// DefaultLimits returns the limits used when the caller sets none.
func DefaultLimits() Limits {
	return Limits{MaxXMLBytes: 64 << 30, MaxObjectBytes: 512 << 20, MaxEntries: 5_000_000, MaxDepth: 64}
}

// Export is an opened export package. It is either an XML export
// (entities is set) or an export as tables (tables is set).
type Export struct {
	zr          *zip.ReadCloser
	lim         Limits
	entities    *zip.File
	descriptor  *zip.File
	tables      map[string]*zip.File // table name -> file, see tables.go
	pluginData  *zip.File            // backup of the plugin tables of an XML export, see plugintables.go
	extraTables string               // folder with further plugin tables as CSV, see plugintables_extra.go
	extraSeen   []PluginTable        // what the last reading of that folder took
	sqlDump     string               // dump of the database as SQL text, see sqlsource.go
	sqlSeen     []sqldump.Table      // its tables after the last reading
}

// Format returns "xml" or "csv".
func (e *Export) Format() string {
	if e.entities != nil {
		return "xml"
	}
	return "csv"
}

// ErrNotAnExport is returned when the zip has neither entities.xml nor a
// table of content.
var ErrNotAnExport = errors.New("neither entities.xml nor a content table found: not an export this program knows")

// Open opens an export package. The file is only read.
func Open(file string, lim Limits) (*Export, error) {
	zr, err := zip.OpenReader(file)
	if err != nil {
		return nil, fmt.Errorf("open export: %w", err)
	}
	e := &Export{zr: zr, lim: lim}
	if len(zr.File) > lim.MaxEntries {
		_ = zr.Close()
		return nil, fmt.Errorf("export has %d files, limit is %d", len(zr.File), lim.MaxEntries)
	}
	e.tables = map[string]*zip.File{}
	for _, f := range zr.File {
		// Some exports name the file " entities.xml" (leading space).
		switch strings.TrimSpace(f.Name) {
		case "entities.xml":
			e.entities = f
		case "exportDescriptor.properties", "exportDescriptor.properties.gz":
			e.descriptor = f
		case pluginDataName:
			e.pluginData = f
		}
		if name, ok := tableName(f.Name); ok {
			e.tables[name] = f
		}
	}
	if e.entities == nil && e.tables["content"] == nil {
		_ = zr.Close()
		return nil, ErrNotAnExport
	}
	return e, nil
}

// Close closes the package.
func (e *Export) Close() error { return e.zr.Close() }

// descriptorLine is one line of exportDescriptor.properties.
type descriptorLine struct {
	Key, Value string
	Comment    bool // comment or empty line (Key holds the raw line)
}

// readDescriptor reads the properties file (at most 1 MiB).
func (e *Export) readDescriptor() ([]descriptorLine, error) {
	if e.descriptor == nil {
		return nil, nil
	}
	rc, err := e.descriptor.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	plain, err := maybeGzip(rc)
	if err != nil {
		return nil, err
	}
	var out []descriptorLine
	sc := bufio.NewScanner(io.LimitReader(plain, 1<<20))
	for sc.Scan() {
		line := sc.Text()
		t := strings.TrimSpace(line)
		if t == "" || strings.HasPrefix(t, "#") || strings.HasPrefix(t, "!") {
			out = append(out, descriptorLine{Key: line, Comment: true})
			continue
		}
		k, v, _ := strings.Cut(line, "=")
		out = append(out, descriptorLine{Key: strings.TrimSpace(k), Value: strings.TrimSpace(v)})
	}
	return out, sc.Err()
}

// descriptorKeep are the keys whose values describe the export and not its
// content. Keys starting with "ao.data." name plugins and their versions.
var descriptorKeep = map[string]bool{
	"buildNumber": true, "createdByBuildNumber": true, "createdByVersionNumber": true,
	"versionNumber": true, "exportType": true, "exportFormat": true, "source": true,
	"backupAttachments": true, "inlineTasksFileIncluded": true,
}

var (
	descriptorKey   = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,200}$`)
	descriptorValue = regexp.MustCompile(`^[A-Za-z0-9_.,:;+ -]*$`)
)

// descriptorStructural reports whether the value of a key may be shown.
func descriptorStructural(key, value string) bool {
	if len(value) > 2000 || !descriptorKey.MatchString(key) || !descriptorValue.MatchString(value) {
		return false
	}
	return descriptorKeep[key] || strings.HasPrefix(key, "ao.data.")
}

// Node is an element of entities.xml with everything inside it.
type Node struct {
	Start xmlscan.Token
	Kids  []Item
	End   []byte // raw end tag; nil for <a/> and for input that ends early
}

// Item is a child of a node: an element or any other token.
type Item struct {
	Node *Node
	Tok  xmlscan.Token
}

// Attr returns the unescaped value of an attribute of the start tag.
func (n *Node) Attr(name string) string {
	v, _ := n.Start.Attr(name)
	return html.UnescapeString(v)
}

// Leaf reports whether the node has no child elements.
func (n *Node) Leaf() bool {
	for _, k := range n.Kids {
		if k.Node != nil {
			return false
		}
	}
	return true
}

// Value returns the text of a leaf and whether it was in a CDATA section.
// Character data outside CDATA is unescaped.
func (n *Node) Value() (v string, cdata bool) {
	var b strings.Builder
	for _, k := range n.Kids {
		switch k.Tok.Kind {
		case xmlscan.CDATA:
			cdata = true
			b.Write(k.Tok.Data)
		case xmlscan.Text:
			b.WriteString(html.UnescapeString(string(k.Tok.Raw)))
		}
	}
	if cdata {
		return b.String(), true
	}
	return strings.TrimSpace(b.String()), false
}

// Child returns the first child element with this tag and name attribute.
func (n *Node) Child(tag, name string) *Node {
	for _, k := range n.Kids {
		if k.Node != nil && k.Node.Start.Name == tag && k.Node.Attr("name") == name {
			return k.Node
		}
	}
	return nil
}

// Prop returns the value of the property with this name ("" if absent).
func (n *Node) Prop(name string) string {
	if c := n.Child("property", name); c != nil && c.Leaf() {
		v, _ := c.Value()
		return v
	}
	return ""
}

// Ref returns class and id of a property that refers to another object.
func (n *Node) Ref(name string) (class, id string) {
	c := n.Child("property", name)
	if c == nil {
		return "", ""
	}
	for _, k := range c.Kids {
		if k.Node != nil && k.Node.Start.Name == "id" {
			id, _ = k.Node.Value()
			return c.Attr("class"), strings.TrimSpace(id)
		}
	}
	return c.Attr("class"), ""
}

// ID returns the value of the id element of an object.
func (n *Node) ID() string {
	for _, k := range n.Kids {
		if k.Node != nil && k.Node.Start.Name == "id" {
			v, _ := k.Node.Value()
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// countingReader fails when more than max bytes were read.
type countingReader struct {
	r   io.Reader
	n   int64
	max int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	if c.n > c.max {
		return n, fmt.Errorf("entities.xml is larger than the limit of %d bytes", c.max)
	}
	return n, err
}

// stream reads entities.xml once. Every element directly below the root is
// passed to object, every other token (declaration, root tags, white space)
// to top. Objects come in no reliable order.
func (e *Export) stream(top func(xmlscan.Token) error, object func(*Node) error) (int64, error) {
	rc, err := e.entities.Open()
	if err != nil {
		return 0, err
	}
	defer rc.Close()
	cr := &countingReader{r: rc, max: e.lim.MaxXMLBytes}
	sc := xmlscan.New(cr, e.lim.MaxObjectBytes)
	root := false
	for {
		tok, err := sc.Next()
		if errors.Is(err, io.EOF) {
			return cr.n, nil
		}
		if err != nil {
			return cr.n, err
		}
		if tok.Kind == xmlscan.StartTag && root {
			n := &Node{Start: tok}
			if !tok.SelfClosing {
				budget := e.lim.MaxObjectBytes
				if err := e.readNode(sc, n, 1, &budget); err != nil {
					return cr.n, err
				}
			}
			if err := object(n); err != nil {
				return cr.n, err
			}
			continue
		}
		if tok.Kind == xmlscan.StartTag {
			root = true
		}
		if err := top(tok); err != nil {
			return cr.n, err
		}
	}
}

func (e *Export) readNode(sc *xmlscan.Scanner, n *Node, depth int, budget *int) error {
	if depth > e.lim.MaxDepth {
		return fmt.Errorf("elements nested deeper than %d", e.lim.MaxDepth)
	}
	for {
		tok, err := sc.Next()
		if errors.Is(err, io.EOF) {
			return nil // input ends inside the object; keep what is there
		}
		if err != nil {
			return err
		}
		if *budget -= len(tok.Raw); *budget < 0 {
			return fmt.Errorf("one object is larger than the limit of %d bytes", e.lim.MaxObjectBytes)
		}
		switch tok.Kind {
		case xmlscan.EndTag:
			n.End = tok.Raw
			return nil
		case xmlscan.StartTag:
			c := &Node{Start: tok}
			if !tok.SelfClosing {
				if err := e.readNode(sc, c, depth+1, budget); err != nil {
					return err
				}
			}
			n.Kids = append(n.Kids, Item{Node: c})
		default:
			n.Kids = append(n.Kids, Item{Tok: tok})
		}
	}
}

// attachmentFile parses "attachments/<content>/<attachment>/<version>".
var attachmentFile = regexp.MustCompile(`^attachments/(\d+)/(\d+)/(\d+)$`)

// extension returns a short, harmless file extension or "".
func extension(name string) string {
	ext := strings.TrimPrefix(path.Ext(name), ".")
	if ext == "" || len(ext) > 8 || !alnum.MatchString(ext) {
		return ""
	}
	return ext
}

var alnum = regexp.MustCompile(`^[A-Za-z0-9]+$`)
