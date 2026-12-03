package confluence

import (
	"fmt"
	"sort"
	"strings"

	"github.com/mtsonline/enterprisewiki/tools/importhelper/report"
	"github.com/mtsonline/enterprisewiki/tools/importhelper/xmlscan"
)

// ToolName and ToolVersion identify the program in reports.
const (
	ToolName    = "ewiki-import-helper"
	ToolVersion = "0.1.0"
)

// contentInfo is what the analysis remembers about one content object so
// that bodies (separate objects, in any order) can be counted correctly.
type contentInfo struct {
	class   string
	current bool
}

type attachmentInfo struct {
	id, container, original, version string
	current                          bool
}

type classStats struct {
	pkg   string
	count int
	props map[string]*report.Property
}

type analysis struct {
	e       *Export
	cat     map[string]*CatalogMacro
	classes map[string]*classStats
	content map[string]contentInfo
	states  map[[2]string]*report.ContentCount
	att     []attachmentInfo
	ext     map[string]int
	media   map[string]int
	bodies  map[[2]string]*report.BodyCount
	macros  map[string]*macroTotal
	elems   map[string]int
	wiki    int // bodies of pages, posts or comments in the old wiki markup
}

type macroTotal struct {
	use                               *macroUse
	usesCurrent, bodies, bodiesCurent int
}

// Analyze reads the export twice (first all objects, then the bodies, which
// need to know their owners) and returns the report. Nothing is written.
func Analyze(e *Export) (*report.Report, error) {
	cat, err := LoadCatalog()
	if err != nil {
		return nil, err
	}
	a := &analysis{
		e: e, cat: cat.byName(), classes: map[string]*classStats{}, content: map[string]contentInfo{},
		states: map[[2]string]*report.ContentCount{}, ext: map[string]int{}, media: map[string]int{},
		bodies: map[[2]string]*report.BodyCount{}, macros: map[string]*macroTotal{}, elems: map[string]int{},
	}
	ignore := func(xmlscan.Token) error { return nil }
	size, err := e.stream(ignore, a.object)
	if err != nil {
		return nil, err
	}
	if _, err := e.stream(ignore, a.body); err != nil {
		return nil, err
	}
	return a.report(cat, size)
}

// object records class, properties and, for content, state and owner.
func (a *analysis) object(n *Node) error {
	class := identifier(kSchemaName, n.Attr("class"))
	if class == "" {
		class = "(" + identifier(kSchemaName, n.Start.Name) + ")"
	}
	cs := a.classes[class]
	if cs == nil {
		cs = &classStats{pkg: identifier(kSchemaName, n.Attr("package")), props: map[string]*report.Property{}}
		a.classes[class] = cs
	}
	cs.count++
	for _, k := range n.Kids {
		if k.Node != nil {
			a.property(cs, class, k.Node)
		}
	}

	status := n.Prop("contentStatus")
	if status == "" && class != "Page" && class != "BlogPost" && class != "Comment" && class != "Attachment" {
		return nil
	}
	_, orig := n.Ref("originalVersion")
	if orig == "" {
		orig = n.Prop("originalVersionId")
	}
	current := orig == "" && (status == "current" || status == "")
	id := n.ID()
	a.content[id] = contentInfo{class: class, current: current}
	key := [2]string{class, identifier(kToken, status)}
	if status == "" {
		key[1] = "(none)"
	}
	c := a.states[key]
	if c == nil {
		c = &report.ContentCount{Class: key[0], Status: key[1]}
		a.states[key] = c
	}
	if orig == "" {
		c.Current++
	} else {
		c.Historical++
	}
	if class == "Attachment" {
		_, container := n.Ref("containerContent")
		if container == "" {
			_, container = n.Ref("content")
		}
		version := n.Prop("version")
		if version == "" {
			version = n.Prop("attachmentVersion")
		}
		if orig == "" {
			orig = id
		}
		a.att = append(a.att, attachmentInfo{id: id, container: container, original: orig, version: version, current: current})
		title := n.Prop("title")
		if title == "" {
			title = n.Prop("fileName")
		}
		ext := strings.ToLower(extension(title))
		if ext == "" {
			ext = "(none)"
		}
		a.ext[ext]++
		if mt := n.Prop("mediaType") + n.Prop("contentType"); keepShape[kMime].MatchString(mt) {
			a.media[mt]++
		}
	}
	return nil
}

// property records one child element of an object: its name, the shape of
// its value and, for enumerations and plugin keys, the value itself.
func (a *analysis) property(cs *classStats, class string, n *Node) {
	name := identifier(kSchemaName, n.Attr("name"))
	if n.Start.Name != "property" {
		name = n.Start.Name + ":" + name
	}
	p := cs.props[name]
	if p == nil {
		p = &report.Property{Name: name, Kinds: map[string]int{}}
		cs.props[name] = p
	}
	p.Count++
	switch {
	case n.Start.Name == "collection":
		p.Kinds["collection"]++
	case !n.Leaf():
		p.Kinds["ref:"+identifier(kSchemaName, n.Attr("class"))]++
	default:
		v, cdata := n.Value()
		p.Kinds[shapeOf(v, cdata)]++
		k := leafKind(class, n.Start.Name, n.Attr("name"), v, cdata)
		if (k == kToken || k == kPluginKey || k == kMime) && keepShape[k].MatchString(v) {
			if p.Values == nil {
				p.Values = map[string]int{}
			}
			if _, ok := p.Values[v]; ok || len(p.Values) < 200 {
				p.Values[v]++
			}
		}
	}
}

var bodyFormats = map[string]string{"0": "wiki-markup", "1": "raw", "2": "storage"}

// body reads the bodies of content and of templates.
func (a *analysis) body(n *Node) error {
	class := n.Attr("class")
	var text, owner, format string
	current := true
	switch class {
	case "BodyContent":
		text = n.Prop("body")
		ownerClass, ownerID := n.Ref("content")
		owner = identifier(kSchemaName, ownerClass)
		if info, ok := a.content[ownerID]; ok {
			owner, current = info.class, info.current
		}
		format = bodyFormats[n.Prop("bodyType")]
	case "PageTemplate":
		text, owner = n.Prop("content"), "PageTemplate"
		format = bodyFormats[n.Prop("bodyType")]
		if format == "" && looksLikeStorage(text) {
			format = "storage"
		}
	default:
		return nil
	}
	if format == "" {
		format = "(unknown)"
	}
	key := [2]string{owner, format}
	bc := a.bodies[key]
	if bc == nil {
		bc = &report.BodyCount{Owner: owner, Format: format}
		a.bodies[key] = bc
	}
	bc.Count++
	bc.Bytes += int64(len(text))
	if format == "wiki-markup" && !blank(text) && (owner == "Page" || owner == "BlogPost" || owner == "Comment") {
		a.wiki++
	}
	if format != "storage" {
		return nil
	}
	facts := newBodyFacts()
	if _, err := walkBody(text, nil, facts); err != nil {
		return err
	}
	for name, c := range facts.Elements {
		a.elems[name] += c
	}
	for name, u := range facts.Macros {
		t := a.macros[name]
		if t == nil {
			t = &macroTotal{use: newMacroUse()}
			a.macros[name] = t
		}
		t.use.Uses += u.Uses
		t.use.Legacy += u.Legacy
		t.bodies++
		if current {
			t.usesCurrent += u.Uses
			t.bodiesCurent++
		}
		addCounts(t.use.Body, u.Body)
		addCounts(t.use.Schema, u.Schema)
		addCounts(t.use.Parents, u.Parents)
		for pn, shapes := range u.Params {
			if t.use.Params[pn] == nil {
				t.use.Params[pn] = map[string]int{}
			}
			addCounts(t.use.Params[pn], shapes)
		}
	}
	return nil
}

func addCounts(dst, src map[string]int) {
	for k, v := range src {
		dst[k] += v
	}
}

func (a *analysis) report(cat *Catalog, size int64) (*report.Report, error) {
	r := &report.Report{
		Tool:   report.Tool{Name: ToolName, Version: ToolVersion, Catalog: cat.Version},
		System: "confluence",
		Readiness: report.Readiness{
			State:  "not-evaluated",
			Reason: "this version lists what the export contains; the comparison with what the wiki covers and the import file follow with the converter",
		},
		Export: report.Export{Format: "xml", Descriptor: map[string]string{}, Entries: len(a.e.zr.File), EntityBytes: size},
	}
	lines, err := a.e.readDescriptor()
	if err != nil {
		return nil, err
	}
	for _, l := range lines {
		if !l.Comment && descriptorStructural(l.Key, l.Value) {
			r.Export.Descriptor[l.Key] = l.Value
		}
	}

	// files of the package
	files := map[string]bool{}
	other := map[string]int{}
	for _, zf := range a.e.zr.File {
		switch {
		case zf == a.e.entities, zf == a.e.descriptor, strings.HasSuffix(zf.Name, "/"):
		case attachmentFile.MatchString(zf.Name):
			files[zf.Name] = true
			r.Attachments.Files++
			r.Attachments.FileBytes += int64(zf.UncompressedSize64) // #nosec G115 -- size of a file in a zip
		case tableFile.MatchString(zf.Name):
			other[zf.Name]++
		default:
			top, _, _ := strings.Cut(zf.Name, "/")
			if !knownFolder[top] {
				top = "(other)"
			}
			other[top+"/…"]++
		}
	}
	r.Export.OtherFiles = report.SortedCounts(other)

	// attachments: the file of an attachment is expected at
	// attachments/<content>/<id of the latest version>/<version>
	matched := map[string]bool{}
	for _, at := range a.att {
		r.Attachments.Objects++
		if at.current {
			r.Attachments.Current++
		}
		name := "attachments/" + at.container + "/" + at.original + "/" + at.version
		if files[name] {
			matched[name] = true
			r.Attachments.Matched++
		} else {
			r.Attachments.MissingFiles++
		}
	}
	r.Attachments.OrphanFiles = len(files) - len(matched)
	r.Attachments.Extensions = report.SortedCounts(a.ext)
	r.Attachments.MediaTypes = report.SortedCounts(a.media)

	for class, cs := range a.classes {
		oc := report.ObjectClass{Class: class, Package: cs.pkg, Count: cs.count}
		for _, p := range cs.props {
			oc.Properties = append(oc.Properties, *p)
		}
		sort.Slice(oc.Properties, func(i, j int) bool { return oc.Properties[i].Name < oc.Properties[j].Name })
		r.Objects = append(r.Objects, oc)
	}
	sort.Slice(r.Objects, func(i, j int) bool {
		if r.Objects[i].Count != r.Objects[j].Count {
			return r.Objects[i].Count > r.Objects[j].Count
		}
		return r.Objects[i].Class < r.Objects[j].Class
	})
	for _, c := range a.states {
		r.Content = append(r.Content, *c)
	}
	sort.Slice(r.Content, func(i, j int) bool {
		return r.Content[i].Class+"\x00"+r.Content[i].Status < r.Content[j].Class+"\x00"+r.Content[j].Status
	})
	for _, b := range a.bodies {
		r.Bodies = append(r.Bodies, *b)
	}
	sort.Slice(r.Bodies, func(i, j int) bool {
		return r.Bodies[i].Owner+"\x00"+r.Bodies[i].Format < r.Bodies[j].Owner+"\x00"+r.Bodies[j].Format
	})
	r.Elements = report.SortedCounts(a.elems)

	unknown := 0
	for name, t := range a.macros {
		m := report.Macro{
			Name: name, Catalog: "unknown", Uses: t.use.Uses, UsesCurrent: t.usesCurrent, Bodies: t.bodies,
			BodiesCurrent: t.bodiesCurent, Legacy: t.use.Legacy, BodyKinds: t.use.Body, Schema: t.use.Schema, Parents: t.use.Parents,
		}
		known := map[string]bool{}
		if cm := a.cat[name]; cm != nil {
			m.Catalog, m.Title, m.Docs = cm.Origin, cm.Title, cat.sourceURL(cm.Source)
			for _, p := range cm.Params {
				known[p] = true
			}
		} else {
			unknown++
		}
		for pn, shapes := range t.use.Params {
			total := 0
			for _, c := range shapes {
				total += c
			}
			m.Parameters = append(m.Parameters, report.MacroParameter{Name: pn, Count: total, Kinds: shapes})
			if m.Catalog != "unknown" && !known[pn] {
				m.Undocumented = append(m.Undocumented, pn)
			}
		}
		sort.Slice(m.Parameters, func(i, j int) bool { return m.Parameters[i].Name < m.Parameters[j].Name })
		sort.Strings(m.Undocumented)
		r.Macros = append(r.Macros, m)
	}
	sort.Slice(r.Macros, func(i, j int) bool {
		if r.Macros[i].Uses != r.Macros[j].Uses {
			return r.Macros[i].Uses > r.Macros[j].Uses
		}
		return r.Macros[i].Name < r.Macros[j].Name
	})

	add := func(level, code, msg string, count int) {
		r.Findings = append(r.Findings, report.Finding{Level: level, Code: code, Message: msg, Count: count})
	}
	if unknown > 0 {
		add("warning", "macros-not-in-catalog", "macros that the catalog of documented macros does not list (apps, in-house macros or newer macros); each needs research", unknown)
	}
	if a.wiki > 0 {
		add("warning", "wiki-markup-bodies", "bodies of pages, posts or comments in the old wiki markup; they need their own conversion", a.wiki)
	}
	if c := a.elems[unknownElement]; c > 0 {
		add("warning", "unknown-elements", "elements in bodies that are neither HTML nor part of the storage format (names not shown)", c)
	}
	if t := a.macros[invalidName]; t != nil {
		add("warning", "invalid-macro-names", "macros whose name is not an identifier (names not shown)", t.use.Uses)
	}
	if r.Attachments.MissingFiles > 0 {
		add("warning", "attachment-files-missing", "attachment objects without a file at attachments/<content>/<id of latest version>/<version> (the rule is an assumption from public descriptions of the format)", r.Attachments.MissingFiles)
	}
	if r.Attachments.OrphanFiles > 0 {
		add("warning", "attachment-files-unmatched", "files in the attachments folder that no attachment object points to", r.Attachments.OrphanFiles)
	}
	if r.Export.Descriptor["backupAttachments"] == "false" || r.Attachments.Objects > 0 && r.Attachments.Files == 0 {
		add("blocker", "no-attachment-files", "the export contains no files of attachments; export again with attachments", 0)
	}
	if n := len(r.Export.OtherFiles); n > 0 {
		add("info", "other-files", "files besides entities, descriptor and attachments (for example tables of plugins); not read yet", n)
	}
	add("info", "export-type", fmt.Sprintf("export type %q, source %q", r.Export.Descriptor["exportType"], r.Export.Descriptor["source"]), 0)
	return r, nil
}
