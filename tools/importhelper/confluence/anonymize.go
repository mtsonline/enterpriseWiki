package confluence

import (
	"archive/zip"
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"html"
	"io"
	"os"
	"regexp"
	"strings"

	"github.com/mtsonline/enterprisewiki/tools/importhelper/xmlscan"
)

// AnonymizeOptions change what the anonymized copy keeps.
type AnonymizeOptions struct {
	// KeepDates keeps dates and times. Without it every date becomes the
	// same day, because the times of changes are data about people.
	KeepDates bool
}

// AnonymizeResult says what the copy contains.
type AnonymizeResult struct {
	Objects        int
	Files          int // files of attachments, written empty
	ValuesReplaced int // distinct original values remembered for the check
	CheckSampled   bool
	// KeptNames are names from the export that stay readable in the copy:
	// macros, parameters and plugin keys. They are structure, but macros
	// written in-house can carry internal names; look at them before the
	// copy leaves the house.
	KeptNames []string
}

// Anonymize writes a copy of the export to out that has the same structure
// (files, objects, properties, references, markup, macros and parameter
// names) and none of the content: texts are filler, titles, keys, users and
// file names are pseudonyms, files are empty. It then reads the copy again
// and fails if a replaced value is found in it. out must not exist.
func Anonymize(e *Export, out string, opt AnonymizeOptions) (*AnonymizeResult, error) {
	p, err := newPseudonymizer(opt.KeepDates)
	if err != nil {
		return nil, err
	}
	// #nosec G304 -- the path is given by the person running the tool
	f, err := os.OpenFile(out, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, fmt.Errorf("create copy: %w", err)
	}
	a := &anonymizer{e: e, p: p, names: map[string]bool{}, res: &AnonymizeResult{}}
	werr := a.write(f)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = leakCheck(out, p, e.lim)
	}
	if werr != nil {
		_ = os.Remove(out) // never leave a copy that failed its check
		return nil, werr
	}
	a.res.ValuesReplaced = p.replacedCount()
	a.res.CheckSampled = p.capped
	for n := range a.names {
		a.res.KeptNames = append(a.res.KeptNames, n)
	}
	return a.res, nil
}

type anonymizer struct {
	e     *Export
	p     *pseudonymizer
	names map[string]bool
	res   *AnonymizeResult
}

func (a *anonymizer) write(f *os.File) error {
	bw := bufio.NewWriterSize(f, 1<<20)
	zw := zip.NewWriter(bw)
	seen := map[string]bool{}
	for _, zf := range a.e.zr.File {
		name := a.entryName(zf)
		if seen[name] { // two originals with the same pseudonym: keep both
			name = fmt.Sprintf("%s.%d", name, len(seen))
		}
		seen[name] = true
		if strings.HasSuffix(zf.Name, "/") {
			if _, err := zw.Create(name); err != nil {
				return err
			}
			continue
		}
		w, err := zw.Create(name)
		if err != nil {
			return err
		}
		switch {
		case zf == a.e.entities:
			err = a.entities(w)
		case zf == a.e.descriptor:
			err = a.descriptor(w)
		case zf == a.e.pluginData:
			err = a.pluginData(w)
		case a.e.entities == nil && a.tableOf(zf) != "":
			err = a.table(a.tableOf(zf), zf, w)
		case tableFile.MatchString(zf.Name):
			err = a.tableHeader(zf, w)
		default:
			// a site backup of the Cloud variant names the files of
			// attachments by an id of its store
			if attachmentFile.MatchString(zf.Name) || a.e.entities == nil && strings.HasPrefix(zf.Name, "attachments/") {
				a.res.Files++
			}
			// every other file is written empty
		}
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		return err
	}
	return bw.Flush()
}

// tableFile is a table of a plugin exported as CSV next to entities.xml.
var tableFile = regexp.MustCompile(`^AO_[A-Z0-9_]{1,80}\.csv$`)

var (
	digits      = regexp.MustCompile(`^\d{1,20}$`)
	csvHeader   = regexp.MustCompile(`^[A-Za-z0-9_",;\t -]+$`)
	knownFolder = map[string]bool{"attachments": true, "plugin-data": true, "config": true, "data": true, "whiteboards": true}
)

// entryName keeps the names that are structure (the known files, known
// folders, numeric ids) and replaces every other part of a path.
func (a *anonymizer) entryName(zf *zip.File) string {
	if zf == a.e.entities || zf == a.e.descriptor || zf == a.e.pluginData || tableFile.MatchString(zf.Name) || a.e.entities == nil && a.tableOf(zf) != "" {
		return zf.Name
	}
	dir := strings.HasSuffix(zf.Name, "/")
	if dir && strings.HasPrefix(pluginDataName, zf.Name) {
		return zf.Name // a folder on the way to the backup of the plugin tables
	}
	parts := strings.Split(strings.Trim(zf.Name, "/"), "/")
	for i, part := range parts {
		if digits.MatchString(part) || knownFolder[part] {
			continue
		}
		parts[i] = a.p.value(kFile, part)
	}
	name := strings.Join(parts, "/")
	if dir {
		name += "/"
	}
	return name
}

// tableOf returns the name of the table a file of the zip holds ("" if it
// is none).
func (a *anonymizer) tableOf(zf *zip.File) string {
	if name, ok := tableName(zf.Name); ok && a.e.tables[name] == zf {
		return name
	}
	return ""
}

// tableHeader keeps the first line of a table file (the column names).
func (a *anonymizer) tableHeader(zf *zip.File, w io.Writer) error {
	rc, err := zf.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	plain, err := maybeGzip(rc)
	if err != nil {
		return nil // not readable: the file is written empty
	}
	line, _ := bufio.NewReader(io.LimitReader(plain, 8192)).ReadString('\n')
	line = strings.TrimRight(line, "\r\n")
	if len(line) <= 4000 && csvHeader.MatchString(line) {
		_, err = io.WriteString(w, line+"\n")
	}
	return err
}

func (a *anonymizer) descriptor(w io.Writer) error {
	lines, err := a.e.readDescriptor()
	if err != nil {
		return err
	}
	var b strings.Builder
	for _, l := range lines {
		switch {
		case l.Comment:
			b.WriteString("#\n")
		case !descriptorKey.MatchString(l.Key):
			b.WriteString("x=x\n")
		case descriptorStructural(l.Key, l.Value):
			a.p.remember(stateAllowed, l.Value)
			b.WriteString(l.Key + "=" + l.Value + "\n")
		case l.Key == "spaceKey":
			b.WriteString(l.Key + "=" + a.p.value(kSpaceKey, l.Value) + "\n")
		case l.Key == "defaultUsersGroup":
			b.WriteString(l.Key + "=" + a.p.value(kGroup, l.Value) + "\n")
		default:
			b.WriteString(l.Key + "=" + a.p.value(kFiller, l.Value) + "\n")
		}
	}
	_, err = io.WriteString(w, b.String())
	return err
}

func (a *anonymizer) entities(w io.Writer) error {
	bw := bufio.NewWriterSize(w, 1<<20)
	top := func(tok xmlscan.Token) error {
		switch tok.Kind {
		case xmlscan.StartTag:
			_, err := bw.Write(a.startTag(tok))
			return err
		case xmlscan.EndTag:
			_, err := bw.Write(tok.Raw)
			return err
		case xmlscan.Other:
			if bytes.HasPrefix(tok.Raw, []byte("<?xml ")) {
				_, err := bw.WriteString(`<?xml version="1.0" encoding="UTF-8"?>`)
				return err
			}
			return nil
		}
		_, err := bw.WriteString(a.p.value(kFiller, string(tok.Raw)))
		return err
	}
	object := func(n *Node) error {
		a.res.Objects++
		a.node(n, n)
		return writeNode(bw, n)
	}
	if _, err := a.e.stream(top, object); err != nil {
		return err
	}
	return bw.Flush()
}

// startTag rewrites the attributes of an element of entities.xml: class,
// package and name are names of the schema; a date is a date.
func (a *anonymizer) startTag(tok xmlscan.Token) []byte {
	attrs := make([]xmlscan.Attr, 0, len(tok.Attrs))
	for _, at := range tok.Attrs {
		k := kFiller
		switch at.Name {
		case "class", "package", "name":
			k = kSchemaName
		case "datetime":
			k = kDate
		}
		attrs = append(attrs, xmlscan.Attr{Name: at.Name, Value: xmlscan.Escape(a.p.value(k, html.UnescapeString(at.Value)))})
	}
	return xmlscan.StartTagBytes(tok.Name, attrs, tok.SelfClosing)
}

// node rewrites one element of an object in place.
func (a *anonymizer) node(obj, n *Node) {
	n.Start.Raw = a.startTag(n.Start)
	if n.Leaf() {
		v, cdata := n.Value()
		if blank(v) && !cdata {
			return
		}
		n.Kids = []Item{{Tok: valueToken(a.leaf(obj, n, v, cdata), cdata)}}
		return
	}
	for i, k := range n.Kids {
		switch {
		case k.Node != nil:
			a.node(obj, k.Node)
		case k.Tok.Kind == xmlscan.Other:
			n.Kids[i].Tok.Raw = nil
		default: // text between elements is white space; anything else goes
			v := string(k.Tok.Raw)
			if k.Tok.Kind == xmlscan.CDATA {
				v = string(k.Tok.Data)
			}
			n.Kids[i].Tok = valueToken(a.p.value(kFiller, v), k.Tok.Kind == xmlscan.CDATA)
		}
	}
}

// valueToken builds the token of a value. Inside CDATA, "]]>" is written
// as "]] >", the way the exporting system does it.
func valueToken(v string, cdata bool) xmlscan.Token {
	if cdata {
		return xmlscan.Token{Kind: xmlscan.CDATA, Raw: []byte("<![CDATA[" + strings.ReplaceAll(v, "]]>", "]] >") + "]]>")}
	}
	return xmlscan.Token{Kind: xmlscan.Text, Raw: []byte(xmlscan.Escape(v))}
}

// leaf decides the new value of a leaf element of an object.
func (a *anonymizer) leaf(obj, n *Node, v string, cdata bool) string {
	class, tag, name := obj.Attr("class"), n.Start.Name, n.Attr("name")
	if tag == "property" && isBody(class, name) {
		if storageBody(obj, class, v) {
			facts := newBodyFacts()
			out, err := walkBody(v, a.p, facts)
			if err == nil {
				for m, u := range facts.Macros {
					a.names["macro "+m] = true
					for pn := range u.Params {
						a.names["parameter "+m+"/"+pn] = true
					}
				}
				if out != v {
					a.p.remember(stateReplaced, v)
				}
				return out
			}
		}
		return a.p.value(kFiller, v)
	}
	k := leafKind(class, tag, name, v, cdata)
	if class == "Label" && name == "name" && favouriteLabel(v, obj.Prop("namespace")) {
		k = kToken
	}
	out := a.p.value(k, v)
	if k == kPluginKey && out == v { // #nosec G409 -- compares the replacement with the value it replaces to see whether it was replaced; no secret is checked
		a.names["plugin "+v] = true
	}
	return out
}

// isBody reports whether a property holds the body of content.
func isBody(class, name string) bool {
	return name == "body" || class == "PageTemplate" && name == "content"
}

// storageBody reports whether the body of an object is in storage format
// (body type 2; templates and objects without a type by their look).
func storageBody(obj *Node, class, v string) bool {
	switch obj.Prop("bodyType") {
	case "2":
		return true
	case "":
		return looksLikeStorage(v)
	}
	return class == "PageTemplate" && looksLikeStorage(v)
}

// Properties by what they hold. Everything not listed is filler.
var (
	enumProps    = setOf(`contentStatus spaceType spaceStatus type allUsersSubject relationName targetType sourceType namespace`)
	titleProps   = setOf(`title destinationPageTitle`)
	lowTitle     = setOf(`lowerTitle lowerDestinationPageTitle`)
	spaceProps   = setOf(`spaceKey destinationSpaceKey spacekey`)
	lowSpace     = setOf(`lowerKey lowerSpaceKey lowerDestinationSpaceKey`)
	userProps    = setOf(`userName username creatorName lastModifierName lowerUserName lowerUsername`)
	groupProps   = setOf(`groupName group lowerGroupName`)
	emailProps   = setOf(`email emailAddress lowerEmailAddress`)
	personProps  = setOf(`firstName lastName displayName fullName`)
	lowPerson    = setOf(`lowerFirstName lowerLastName lowerDisplayName lowerFullName`)
	mimeProps    = setOf(`contentType mediaType stringValue`)
	pluginProps  = setOf(`pluginModuleKey pluginVersion moduleKey moduleCompleteKey`)
	keyNameClass = setOf(`ContentProperty InternalUserAttribute`)
	userClasses  = setOf(`ConfluenceUserImpl InternalUser`)
)

// leafKind says what the value of a leaf of an object is: first by its
// notation (numbers, booleans and dates are written without CDATA, strings
// and enumerations inside), then by the name of the property.
func leafKind(class, tag, name, v string, cdata bool) kind {
	if tag == "id" {
		if keepShape[kInt].MatchString(v) {
			return kInt
		}
		return kUserKey
	}
	if !cdata {
		switch {
		case keepShape[kBool].MatchString(v):
			return kBool
		case keepShape[kInt].MatchString(v):
			return kInt
		case keepShape[kNumber].MatchString(v):
			return kNumber
		case dateShape.MatchString(v):
			return kDate
		}
	}
	attachment := class == "Attachment"
	switch {
	case titleProps[name] && attachment, name == "fileName":
		return kFile
	case lowTitle[name] && attachment:
		return kLowerFile
	case titleProps[name]:
		return kTitle
	case lowTitle[name]:
		return kLowerTitle
	case name == "key" && class == "Space", spaceProps[name]:
		return kSpaceKey
	case lowSpace[name]:
		return kLowerSpaceKey
	case userProps[name]:
		return kUser
	case groupProps[name]:
		return kGroup
	case emailProps[name]:
		return kEmail
	case personProps[name]:
		return kName
	case lowPerson[name]:
		return kLowerName
	case enumProps[name]:
		return kToken
	case mimeProps[name]:
		return kMime
	case pluginProps[name]:
		return kPluginKey
	case name == "name" || name == "lowerName":
		switch {
		case userClasses[class]:
			return kUser
		case class == "InternalGroup":
			return kGroup
		case class == "Label":
			return kLabel
		case class == "Space" && name == "name":
			return kTitle
		case keyNameClass[class]:
			return kToken
		case name == "lowerName":
			return kLowerName
		}
		return kName
	}
	return kFiller
}

func writeNode(w *bufio.Writer, n *Node) error {
	if _, err := w.Write(n.Start.Raw); err != nil {
		return err
	}
	for _, k := range n.Kids {
		if k.Node != nil {
			if err := writeNode(w, k.Node); err != nil {
				return err
			}
			continue
		}
		if _, err := w.Write(k.Tok.Raw); err != nil {
			return err
		}
	}
	_, err := w.Write(n.End)
	return err
}

// ErrLeak is returned when the final check finds an original value.
var ErrLeak = errors.New("check failed: a replaced value is still in the copy")

// leakCheck reads the finished copy without any knowledge of the rules: it
// looks at every text, every attribute value, every name of a file and
// every line of the descriptor, also inside bodies, and fails when one of
// them is a value the anonymizer replaced somewhere (and kept nowhere).
// This catches a rule or a code path that lets content through unchanged.
func leakCheck(file string, p *pseudonymizer, lim Limits) error {
	e, err := Open(file, lim)
	if err != nil {
		return err
	}
	defer e.Close()
	leaked := p.leaked
	var checkText func(v string, depth int) error
	checkText = func(v string, depth int) error {
		if leaked(v) || leaked(html.UnescapeString(v)) {
			return ErrLeak
		}
		if depth > 0 || !strings.Contains(v, "<") {
			return nil
		}
		sc := xmlscan.NewString(v) // a body: look at its parts as well
		sc.SpacedCDATAEnd = true
		for {
			tok, err := sc.Next()
			if err != nil {
				return nil
			}
			part := string(tok.Raw)
			if tok.Kind == xmlscan.CDATA {
				part = string(tok.Data)
			}
			if err := checkText(part, depth+1); err != nil {
				return err
			}
			for _, at := range tok.Attrs {
				if err := checkText(at.Value, depth+1); err != nil {
					return err
				}
			}
		}
	}
	checkTok := func(tok xmlscan.Token) error {
		for _, at := range tok.Attrs {
			if err := checkText(at.Value, 1); err != nil {
				return err
			}
		}
		switch tok.Kind {
		case xmlscan.CDATA:
			return checkText(string(tok.Data), 0)
		case xmlscan.Text, xmlscan.Other:
			return checkText(string(tok.Raw), 0)
		}
		return nil
	}
	var checkNode func(n *Node) error
	checkNode = func(n *Node) error {
		if err := checkTok(n.Start); err != nil {
			return err
		}
		for _, k := range n.Kids {
			if k.Node != nil {
				if err := checkNode(k.Node); err != nil {
					return err
				}
			} else if err := checkTok(k.Tok); err != nil {
				return err
			}
		}
		return nil
	}
	if e.entities != nil {
		if _, err := e.stream(checkTok, checkNode); err != nil {
			return err
		}
	} else if err := e.checkTables(func(v string) error { return checkText(v, 0) }); err != nil {
		return err
	}
	// the backup of the plugin tables: every value and every attribute
	if _, err := e.readPluginData(checkTok, nil, func(_ string, _ []string, cells []pluginCell) error {
		for _, c := range cells {
			if err := checkText(c.Value, 0); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	lines, err := e.readDescriptor()
	if err != nil {
		return err
	}
	for _, l := range lines {
		if leaked(l.Key) || leaked(l.Value) {
			return ErrLeak
		}
	}
	for _, zf := range e.zr.File {
		for _, part := range strings.Split(zf.Name, "/") {
			if leaked(part) {
				return ErrLeak
			}
		}
		// only the files the anonymizer rewrites may have content
		name, isTable := tableName(zf.Name)
		rewritten := zf == e.entities || zf == e.descriptor || zf == e.pluginData || tableFile.MatchString(zf.Name) || e.entities == nil && isTable && e.tables[name] == zf
		if !rewritten && zf.UncompressedSize64 != 0 {
			return fmt.Errorf("%w: a file that must be empty has content", ErrLeak)
		}
		// of the table of a plugin next to entities.xml only the column
		// names are kept
		if e.entities != nil && tableFile.MatchString(zf.Name) {
			rc, err := zf.Open()
			if err != nil {
				return err
			}
			data, err := io.ReadAll(io.LimitReader(rc, 8192))
			_ = rc.Close()
			if err != nil {
				return err
			}
			if line := strings.TrimRight(string(data), "\r\n"); strings.ContainsAny(line, "\r\n") || !csvHeader.MatchString(line) && line != "" {
				return fmt.Errorf("%w: the table of a plugin has more than its column names", ErrLeak)
			}
		}
	}
	return nil
}

// favouriteLabel reports whether a label is the personal label the system
// itself sets to mark a favourite. Its name is not content.
func favouriteLabel(name, namespace string) bool {
	return namespace == "my" && (name == "favourite" || name == "favorite")
}
