package confluence

import (
	"fmt"
	"sort"
	"strings"

	"github.com/mtsonline/enterprisewiki/tools/importhelper/capabilities"
	"github.com/mtsonline/enterprisewiki/tools/importhelper/report"
	"github.com/mtsonline/enterprisewiki/tools/importhelper/xmlscan"
)

// ToolName and ToolVersion identify the program in reports.
const (
	ToolName    = report.ToolName
	ToolVersion = report.ToolVersion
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

// analysis collects the facts of one export. Both formats (objects in XML,
// tables in CSV) feed the same add… methods.
type analysis struct {
	e       *Export
	cat     map[string]*CatalogMacro
	classes map[string]*classStats
	content map[string]contentInfo
	stable  map[string]string // id of an old version -> id of its latest version
	states  map[[2]string]*report.ContentCount
	att     []attachmentInfo
	store   map[string]string // attachment id -> path of its file given by the export
	ext     map[string]int
	media   map[string]int
	bodies  map[[2]string]*report.BodyCount
	macros  map[string]*macroTotal
	elems   map[string]int
	attrs   map[string]map[string]int
	parents map[string]string // current page -> its parent page
	history map[string]int    // latest version -> number of old versions
	replies int               // comments that answer a comment
	wiki    int               // bodies of pages, posts or comments in the old wiki markup
	// valuesOf and values: see ParamValues
	valuesOf string
	values   map[string]map[string]int
}

type macroTotal struct {
	use                               *macroUse
	usesCurrent, bodies, bodiesCurent int
}

// Analyze reads the export and returns the report. Nothing is written.
func Analyze(e *Export) (*report.Report, error) {
	cat, err := LoadCatalog()
	if err != nil {
		return nil, err
	}
	a := &analysis{
		e: e, cat: cat.byName(), classes: map[string]*classStats{}, content: map[string]contentInfo{},
		stable: map[string]string{}, states: map[[2]string]*report.ContentCount{}, store: map[string]string{},
		ext: map[string]int{}, media: map[string]int{},
		bodies: map[[2]string]*report.BodyCount{}, macros: map[string]*macroTotal{}, elems: map[string]int{},
		attrs: map[string]map[string]int{}, parents: map[string]string{}, history: map[string]int{},
	}
	var size int64
	if e.Format() == "csv" {
		size, err = a.readTables()
	} else {
		size, err = a.readObjects()
	}
	if err != nil {
		return nil, err
	}
	return a.report(cat, size)
}

// ParamValues lists the values the parameters of one macro have in the
// current pages of an export, with their counts (the first 64 bytes of a
// value, at most maxListedValues different values per parameter).
//
// Values are content of the site. The report never holds them; this list
// is for the operator alone, who needs it to write the mapping of the
// site (for example which text of a status has which colour).
func ParamValues(e *Export, macro string) (map[string]map[string]int, error) {
	a := &analysis{
		e: e, cat: map[string]*CatalogMacro{}, classes: map[string]*classStats{}, content: map[string]contentInfo{},
		stable: map[string]string{}, states: map[[2]string]*report.ContentCount{}, store: map[string]string{},
		ext: map[string]int{}, media: map[string]int{},
		bodies: map[[2]string]*report.BodyCount{}, macros: map[string]*macroTotal{}, elems: map[string]int{},
		attrs: map[string]map[string]int{}, parents: map[string]string{}, history: map[string]int{},
		valuesOf: macro, values: map[string]map[string]int{},
	}
	var err error
	if e.Format() == "csv" {
		_, err = a.readTables()
	} else {
		_, err = a.readObjects()
	}
	return a.values, err
}

// readObjects reads entities.xml twice: first all objects, then the bodies,
// which need to know their owners.
func (a *analysis) readObjects() (int64, error) {
	ignore := func(xmlscan.Token) error { return nil }
	size, err := a.e.stream(ignore, a.object)
	if err != nil {
		return size, err
	}
	if _, err = a.e.stream(ignore, a.body); err != nil {
		return size, err
	}
	// the tables of plugins: which exist, how many rows, the shapes of
	// their columns (never a value)
	var cs *classStats
	_, err = a.e.readPluginData(nil,
		func(name string, _ []string) error {
			cs = a.class("table:"+name, "")
			return nil
		},
		func(_ string, columns []string, cells []pluginCell) error {
			cs.count++
			for i, c := range columns {
				shape := "empty"
				if i < len(cells) {
					shape = cells[i].shape()
				}
				a.count(cs, c, shape, kFiller, "")
			}
			return nil
		})
	return size, err
}

func (a *analysis) class(name, pkg string) *classStats {
	cs := a.classes[name]
	if cs == nil {
		cs = &classStats{pkg: pkg, props: map[string]*report.Property{}}
		a.classes[name] = cs
	}
	return cs
}

// addContent records a content object. original is the id of the latest
// version when the object is an old version, else "".
func (a *analysis) addContent(id, class, status, original string) (current bool) {
	current = original == "" && (status == "current" || status == "")
	a.content[id] = contentInfo{class: class, current: current}
	if original != "" {
		a.stable[id] = original
		a.history[original]++
	}
	key := [2]string{class, identifier(kToken, status)}
	if status == "" {
		key[1] = "(none)"
	}
	c := a.states[key]
	if c == nil {
		c = &report.ContentCount{Class: key[0], Status: key[1]}
		a.states[key] = c
	}
	if original == "" {
		c.Current++
	} else {
		c.Historical++
	}
	return current
}

// addParent records the place of a current page in the tree of pages and
// counts the comments that answer another comment.
func (a *analysis) addParent(id, class, parent string, current bool) {
	if !current {
		return
	}
	switch class {
	case "Page":
		a.parents[id] = parent
	case "Comment":
		if parent != "" {
			a.replies++
		}
	}
}

func (a *analysis) addAttachment(at attachmentInfo, title, mediaType string) {
	if at.original == "" {
		at.original = at.id
	}
	a.att = append(a.att, at)
	ext := strings.ToLower(extension(title))
	if ext == "" {
		ext = "(none)"
	}
	a.ext[ext]++
	a.addMedia(mediaType)
}

func (a *analysis) addMedia(mediaType string) {
	if keepShape[kMime].MatchString(mediaType) {
		a.media[mediaType]++
	}
}

// addContentProperty looks at the properties that describe the file of an
// attachment.
func (a *analysis) addContentProperty(contentID, name, value string) {
	switch name {
	case "FILESTORE_ID":
		if contentID != "" && value != "" {
			a.store[contentID] = value
		}
	case "MEDIA_TYPE":
		a.addMedia(value)
	}
}

// object records class, properties and, for content, state and owner.
func (a *analysis) object(n *Node) error {
	class := identifier(kSchemaName, n.Attr("class"))
	if class == "" {
		class = "(" + identifier(kSchemaName, n.Start.Name) + ")"
	}
	cs := a.class(class, identifier(kSchemaName, n.Attr("package")))
	cs.count++
	for _, k := range n.Kids {
		if k.Node != nil {
			a.property(cs, class, k.Node)
		}
	}
	if class == "ContentProperty" {
		_, owner := n.Ref("content")
		a.addContentProperty(owner, n.Prop("name"), n.Prop("stringValue"))
		return nil
	}

	status := n.Prop("contentStatus")
	if status == "" && class != "Page" && class != "BlogPost" && class != "Comment" && class != "Attachment" {
		return nil
	}
	_, orig := n.Ref("originalVersion")
	if orig == "" {
		orig = n.Prop("originalVersionId")
	}
	id := n.ID()
	current := a.addContent(id, class, status, orig)
	_, parent := n.Ref("parent")
	a.addParent(id, class, parent, current)
	if class == "Attachment" {
		_, container := n.Ref("containerContent")
		if container == "" {
			_, container = n.Ref("content")
		}
		version := n.Prop("version")
		if version == "" {
			version = n.Prop("attachmentVersion")
		}
		title := n.Prop("title")
		if title == "" {
			title = n.Prop("fileName")
		}
		a.addAttachment(attachmentInfo{id: id, container: container, original: orig, version: version, current: current},
			title, n.Prop("mediaType")+n.Prop("contentType"))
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
	switch {
	case n.Start.Name == "collection":
		a.count(cs, name, "collection", kFiller, "")
	case !n.Leaf():
		a.count(cs, name, "ref:"+identifier(kSchemaName, n.Attr("class")), kFiller, "")
	default:
		v, cdata := n.Value()
		a.count(cs, name, shapeOf(v, cdata), leafKind(class, n.Start.Name, n.Attr("name"), v, cdata), v)
	}
}

// count adds one value of a property to the statistics. The value itself
// is recorded only for enumerations, media types and plugin keys.
func (a *analysis) count(cs *classStats, name, shape string, k kind, v string) {
	p := cs.props[name]
	if p == nil {
		p = &report.Property{Name: name, Kinds: map[string]int{}}
		cs.props[name] = p
	}
	p.Count++
	p.Kinds[shape]++
	if (k == kToken || k == kPluginKey || k == kMime) && keepShape[k].MatchString(v) {
		if p.Values == nil {
			p.Values = map[string]int{}
		}
		if _, ok := p.Values[v]; ok || len(p.Values) < 200 {
			p.Values[v]++
		}
	}
}

var bodyFormats = map[string]string{"0": "wiki-markup", "1": "raw", "2": "storage"}

// body reads the bodies of content and of templates from entities.xml.
func (a *analysis) body(n *Node) error {
	switch n.Attr("class") {
	case "BodyContent":
		ownerClass, ownerID := n.Ref("content")
		return a.addBody(identifier(kSchemaName, ownerClass), ownerID, n.Prop("bodyType"), n.Prop("body"))
	case "PageTemplate":
		return a.addBody("PageTemplate", "", n.Prop("bodyType"), n.Prop("content"))
	}
	return nil
}

// addBody records one body: its format and, in storage format, the macros
// and elements in it.
func (a *analysis) addBody(owner, ownerID, bodyType, text string) error {
	current := true
	if info, ok := a.content[ownerID]; ok {
		owner, current = info.class, info.current
	}
	format := bodyFormats[bodyType]
	if format == "" && owner == "PageTemplate" && looksLikeStorage(text) {
		format = "storage"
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
	if a.valuesOf != "" && current {
		facts.ValuesOf, facts.Values = a.valuesOf, a.values
	}
	if _, err := walkBody(text, nil, facts); err != nil {
		return err
	}
	for name, c := range facts.Elements {
		a.elems[name] += c
	}
	for name, attrs := range facts.Attrs {
		if a.attrs[name] == nil {
			a.attrs[name] = map[string]int{}
		}
		addCounts(a.attrs[name], attrs)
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
		for q, n := range u.Queries {
			if _, known := t.use.Queries[q]; !known && len(t.use.Queries) >= maxQueryShapes {
				q = moreShapes
			}
			t.use.Queries[q] += n
		}
		for pn, shapes := range u.Params {
			if t.use.Params[pn] == nil {
				t.use.Params[pn] = map[string]int{}
			}
			addCounts(t.use.Params[pn], shapes)
		}
	}
	return nil
}

// Tables of the CSV format: the content types of the table "content" and
// the columns whose values are enumerations or keys of plugins.
var (
	contentTypes = map[string]string{
		"PAGE": "Page", "BLOGPOST": "BlogPost", "COMMENT": "Comment", "ATTACHMENT": "Attachment",
		"CUSTOM": "CustomContentEntityObject", "SPACEDESCRIPTION": "SpaceDescription",
		"GLOBALDESCRIPTION": "GlobalDescription", "DRAFT": "Draft",
	}
	enumColumns = setOf(`contenttype content_status bodytypeid spacetype spacestatus permtype cp_type namespace
		labelabletype drafttype relationname targettype sourcetype`)
	keyColumns = setOf(`pluginkey pluginver modulekey refpluginkey refmodulekey propertyname`)
)

// readTables reads the tables of a CSV export: first the content (bodies
// need their owners), then the properties of content, the bodies, the
// templates and at last every other table for the statistics.
func (a *analysis) readTables() (int64, error) {
	var total int64
	read := func(name string, row func(rec map[string]string) error) error {
		cs := a.class("table:"+name, "")
		n, err := a.e.readTable(name, func(columns []string, rec map[string]string) error {
			cs.count++
			for _, c := range columns {
				k := kFiller
				switch {
				case enumColumns[c]:
					k = kToken
				case keyColumns[c]:
					k = kPluginKey
				}
				a.count(cs, c, shapeOf(rec[c], false), k, rec[c])
			}
			if row == nil {
				return nil
			}
			return row(rec)
		})
		total += n
		return err
	}
	media := map[string]string{}
	steps := []struct {
		name string
		row  func(rec map[string]string) error
	}{
		{"contentproperties", func(rec map[string]string) error {
			if rec["propertyname"] == "MEDIA_TYPE" {
				media[rec["contentid"]] = rec["stringval"]
			} else {
				a.addContentProperty(rec["contentid"], rec["propertyname"], rec["stringval"])
			}
			return nil
		}},
		{"content", func(rec map[string]string) error {
			class := contentTypes[rec["contenttype"]]
			if class == "" {
				class = identifier(kToken, rec["contenttype"])
			}
			id := rec["contentid"]
			current := a.addContent(id, class, rec["content_status"], rec["prevver"])
			a.addParent(id, class, rec["parentid"]+rec["parentcommentid"], current)
			if class == "Attachment" {
				a.addAttachment(attachmentInfo{id: id, container: rec["pageid"], original: rec["prevver"], version: rec["version"], current: current},
					rec["title"], media[id])
			}
			return nil
		}},
		{"bodycontent", func(rec map[string]string) error {
			return a.addBody("", rec["contentid"], rec["bodytypeid"], rec["body"])
		}},
		{"pagetemplates", func(rec map[string]string) error {
			return a.addBody("PageTemplate", "", rec["bodytypeid"], rec["content"])
		}},
	}
	done := map[string]bool{}
	for _, s := range steps {
		done[s.name] = true
		if err := read(s.name, s.row); err != nil {
			return total, err
		}
	}
	names := make([]string, 0, len(a.e.tables))
	for name := range a.e.tables {
		if !done[name] {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		if err := read(name, nil); err != nil {
			return total, err
		}
	}
	return total, nil
}

func addCounts(dst, src map[string]int) {
	for k, v := range src {
		dst[k] += v
	}
}

func (a *analysis) report(cat *Catalog, size int64) (*report.Report, error) {
	mapping, err := LoadMapping()
	if err != nil {
		return nil, err
	}
	targets := mapping.bySource()
	r := &report.Report{
		Tool:   report.Tool{Name: ToolName, Version: ToolVersion, Catalog: cat.Version, Mapping: mapping.Version, Capabilities: capabilities.Version()},
		System: "confluence",
		Export: report.Export{Format: a.e.Format(), Descriptor: map[string]string{}, Entries: len(a.e.zr.File), EntityBytes: size},
		// lists are never null in the JSON form
		Objects: []report.ObjectClass{}, Content: []report.ContentCount{}, Bodies: []report.BodyCount{},
		Macros: []report.Macro{}, Findings: []report.Finding{},
	}
	lines, err := a.e.readDescriptor()
	if err != nil {
		return nil, err
	}
	add := func(level, code, msg string, count int) {
		r.Findings = append(r.Findings, report.Finding{Level: level, Code: code, Message: msg, Count: count})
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
		_, table := tableName(zf.Name)
		switch {
		case zf == a.e.entities, zf == a.e.descriptor, zf == a.e.pluginData, strings.HasSuffix(zf.Name, "/"):
		case table && a.e.Format() == "csv":
		case strings.HasPrefix(zf.Name, "attachments/"):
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

	// The file of an attachment is at attachments/<page>/<attachment>/<version>,
	// where <page> is the latest version of the page and <attachment> the
	// latest version of the attachment (XML) or the version itself (CSV),
	// or at the path a property of the attachment names.
	stable := func(id string) string {
		if s := a.stable[id]; s != "" {
			return s
		}
		return id
	}
	matched := map[string]bool{}
	for _, at := range a.att {
		r.Attachments.Objects++
		if at.current {
			r.Attachments.Current++
		}
		found := false
		candidates := []string{a.store[at.id]}
		for _, page := range []string{stable(at.container), at.container} {
			for _, att := range []string{at.original, at.id} {
				candidates = append(candidates, page+"/"+att+"/"+at.version)
			}
		}
		for _, c := range candidates {
			if name := "attachments/" + c; c != "" && files[name] {
				matched[name], found = true, true
				break
			}
		}
		if found {
			r.Attachments.Matched++
		} else {
			r.Attachments.MissingFiles++
		}
	}
	r.Attachments.OrphanFiles = len(files) - len(matched)
	r.Attachments.Extensions = report.SortedCounts(a.ext)
	r.Attachments.MediaTypes = report.SortedCounts(a.media)

	for class, cs := range a.classes {
		oc := report.ObjectClass{Class: class, Package: cs.pkg, Count: cs.count, Properties: []report.Property{}}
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
	wiki, err := capabilities.Load()
	if err != nil {
		return nil, err
	}
	elementTargets, err := LoadElementMapping()
	if err != nil {
		return nil, err
	}
	r.Elements = []report.Element{}
	for _, c := range report.SortedCounts(a.elems) {
		el := report.Element{Name: c.Name, Count: c.Count, Attributes: a.attrs[c.Name]}
		el.Wiki = elementPlace(c.Name, el.Attributes, elementTargets, &wiki.HTML)
		if el.Wiki.State != StateMapped && el.Wiki.State != StateMacro {
			r.Readiness.ElementsOpen++
		}
		r.Elements = append(r.Elements, el)
	}

	unknown := 0
	for name, t := range a.macros {
		m := report.Macro{
			Name: name, Catalog: "unknown", Parameters: []report.MacroParameter{}, Uses: t.use.Uses, UsesCurrent: t.usesCurrent, Bodies: t.bodies,
			BodiesCurrent: t.bodiesCurent, Legacy: t.use.Legacy, BodyKinds: t.use.Body, Schema: t.use.Schema, Parents: t.use.Parents, Queries: t.use.Queries,
		}
		if siteMacro(name) {
			m.Catalog = "site" // a macro of this site, mapped by the mapping of the site
		}
		known := map[string]bool{}
		if cm := a.cat[name]; cm != nil {
			m.Catalog, m.Title, m.Docs, m.Does = cm.Origin, cm.Title, cat.sourceURL(cm.Source), cm.Does
			m.App, m.AppAssumed = cm.App, false
			if cm.App == "" && cm.LikelyApp != "" {
				m.App, m.AppAssumed = cm.LikelyApp, true
			}
			for _, p := range cm.Params {
				known[p] = true
			}
			for _, p := range cm.ParamsSeen {
				known[p] = true
			}
		}
		if m.Catalog != "builtin" && m.Catalog != "app" {
			unknown++
		}
		for pn, shapes := range t.use.Params {
			total := 0
			for _, c := range shapes {
				total += c
			}
			m.Parameters = append(m.Parameters, report.MacroParameter{Name: pn, Count: total, Kinds: shapes})
			if (m.Catalog == "builtin" || m.Catalog == "app") && !known[pn] {
				m.Undocumented = append(m.Undocumented, pn)
			}
		}
		sort.Slice(m.Parameters, func(i, j int) bool { return m.Parameters[i].Name < m.Parameters[j].Name })
		sort.Strings(m.Undocumented)
		m.Wiki = wikiPlace(targets[name], m.Parameters)
		switch m.Wiki.State {
		case StateMapped:
			r.Readiness.Mapped++
		case StatePartial:
			r.Readiness.Partial++
		case StateDesign:
			r.Readiness.Design++
		default:
			r.Readiness.Missing++
		}
		r.Macros = append(r.Macros, m)
	}
	sort.Slice(r.Macros, func(i, j int) bool {
		if r.Macros[i].Uses != r.Macros[j].Uses {
			return r.Macros[i].Uses > r.Macros[j].Uses
		}
		return r.Macros[i].Name < r.Macros[j].Name
	})

	if err := a.structure(r, wiki); err != nil {
		return nil, err
	}
	r.Readiness.State = "content-covered"
	r.Readiness.Reason = "every macro, element and kind of permission in use has a place in the wiki"
	if r.Readiness.ElementsOpen > 0 {
		r.Readiness.State = "blocked"
		r.Readiness.Reason = "elements in use have no complete place in the wiki"
		add("blocker", "elements-not-covered", "kinds of elements in bodies without a complete place in the wiki (the element is missing, needs a decision, or the wiki does not keep attributes in use); the list of elements names each", r.Readiness.ElementsOpen)
	}
	if r.Readiness.PermissionsOpen > 0 {
		r.Readiness.State = "blocked"
		add("blocker", "permissions-not-covered", "kinds of permissions without a complete place in the wiki; the section structure and permissions names each", r.Readiness.PermissionsOpen)
	}
	if open := r.Readiness.Partial + r.Readiness.Design + r.Readiness.Missing; open > 0 {
		r.Readiness.State = "blocked"
		r.Readiness.Reason = "macros or elements in use have no complete place in the wiki"
		add("blocker", "macros-not-covered", "macros in use without a complete place in the wiki (state partial, design or missing, or with missing parameters); the list of macros names each with what is missing", open)
	}
	if unknown > 0 {
		add("warning", "macros-not-in-catalog", "macros that are not documented in the catalog (catalog \"unknown\" or \"observed\": apps, in-house macros or newer macros); each needs research", unknown)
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
		add("warning", "attachment-files-missing", "attachment objects without a file in the attachments folder", r.Attachments.MissingFiles)
	}
	if r.Attachments.OrphanFiles > 0 {
		add("warning", "attachment-files-unmatched", "files in the attachments folder that no attachment object points to", r.Attachments.OrphanFiles)
	}
	if r.Export.Descriptor["backupAttachments"] == "false" || r.Attachments.Objects > 0 && r.Attachments.Files == 0 {
		add("blocker", "no-attachment-files", "the export contains no files of attachments; export again with attachments", 0)
	}
	if n := len(r.Export.OtherFiles); n > 0 {
		add("info", "other-files", "files besides entities, descriptor, attachments and the tables of plugins; not read", n)
	}
	add("info", "export-type", fmt.Sprintf("format %q, export type %q, source %q", r.Export.Format, r.Export.Descriptor["exportType"], r.Export.Descriptor["source"]), 0)
	return r, nil
}

// wikiPlace says what shows a macro in the wiki, given its mapping (nil =
// none) and the parameters the export uses. A used parameter without a
// place turns "mapped" into "partial".
func wikiPlace(mm *MacroMapping, used []report.MacroParameter) report.MacroWiki {
	if mm == nil {
		return report.MacroWiki{State: StateMissing, Note: "not in the mapping yet: research what the macro does and decide what shows it in the wiki"}
	}
	w := report.MacroWiki{State: mm.State, Target: mm.Target, Note: mm.Note, As: mm.As}
	for _, p := range used {
		// a parameter that never has a value says nothing: nothing is
		// missing for it (the conversion does the same)
		if len(p.Kinds) == 1 && p.Kinds["empty"] > 0 {
			continue
		}
		// a macro that does not become a block has no place for parameters
		// by its nature; its note says what is lost
		if _, ok := mm.Params[p.Name]; !ok && mm.As == "" {
			w.MissingParameters = append(w.MissingParameters, p.Name)
		}
	}
	if w.State == StateMapped && len(w.MissingParameters) > 0 {
		w.State = StatePartial
	}
	return w
}

// elementPlace says what shows an element of a body in the wiki. Elements
// of the storage format are looked up in the mapping of elements; for HTML
// the list of capabilities says whether the wiki keeps the element and
// each of the attributes in use.
func elementPlace(name string, attrs map[string]int, targets map[string]*ElementMapping, html *capabilities.HTML) report.MacroWiki {
	if em := targets[name]; em != nil {
		return report.MacroWiki{State: em.State, Target: em.Target, Note: em.Note}
	}
	if !htmlElements[name] {
		return report.MacroWiki{State: StateMissing, Note: "not in the mapping of elements yet: research what it is and decide what shows it in the wiki"}
	}
	if !html.KeepsElement(name) {
		return report.MacroWiki{State: StateMissing, Note: "the wiki removes this HTML element from the text of a page"}
	}
	w := report.MacroWiki{State: StateMapped}
	for attr := range attrs {
		if attr == "data-highlight-colour" && html.KeepsAttribute(name, "data-ew-bg") {
			continue // the colour of a cell is written in the form of the wiki
		}
		if !html.KeepsAttribute(name, attr) {
			w.MissingParameters = append(w.MissingParameters, attr)
		}
	}
	if len(w.MissingParameters) > 0 {
		sort.Strings(w.MissingParameters)
		w.State = StatePartial
		w.Note = "the wiki removes these attributes from this element"
	}
	return w
}

// structure fills the part of the report about the tree of pages, versions,
// comments, labels, people and permissions. Most numbers come from the
// statistics of classes and tables; the two formats name them differently.
func (a *analysis) structure(r *report.Report, wiki *capabilities.List) error {
	count := func(names ...string) int {
		n := 0
		for _, name := range names {
			if cs := a.classes[name]; cs != nil {
				n += cs.count
			}
		}
		return n
	}
	values := func(pairs ...string) map[string]int {
		out := map[string]int{}
		for i := 0; i+1 < len(pairs); i += 2 {
			if cs := a.classes[pairs[i]]; cs != nil && cs.props[pairs[i+1]] != nil {
				addCounts(out, cs.props[pairs[i+1]].Values)
			}
		}
		return out
	}
	st := &r.Structure
	st.Spaces = count("Space", "table:spaces")
	st.SpacesArchived = values("Space", "spaceStatus", "table:spaces", "spacestatus")["ARCHIVED"]
	st.SpacesPersonal = values("Space", "spaceType", "table:spaces", "spacetype")["personal"]
	st.Labels = count("Label", "table:label")
	st.Labellings = count("Labelling", "table:content_label")
	st.Users = max(count("ConfluenceUserImpl", "table:user_mapping"), count("InternalUser"))
	st.Groups = count("InternalGroup")
	st.Memberships = count("HibernateMembership")
	st.Templates = count("PageTemplate", "table:pagetemplates")
	st.Restrictions = count("ContentPermissionSet", "table:content_perm_set")
	st.CommentReplies = a.replies
	for key, c := range a.states {
		if key[1] != "current" {
			continue
		}
		switch key[0] {
		case "Page":
			st.Pages = c.Current
		case "BlogPost":
			st.BlogPosts = c.Current
		case "Comment":
			st.Comments = c.Current
		}
	}
	for _, n := range a.history {
		st.MaxVersions = max(st.MaxVersions, n+1)
	}
	if st.MaxVersions == 0 && len(a.content) > 0 {
		st.MaxVersions = 1
	}

	// the tree of pages
	children := map[string]int{}
	for id, parent := range a.parents {
		if _, ok := a.parents[parent]; ok && parent != id {
			children[parent]++
		}
	}
	st.PagesWithChildren = len(children)
	for _, n := range children {
		st.MaxChildren = max(st.MaxChildren, n)
	}
	for id := range a.parents {
		depth := 1
		for p := a.parents[id]; p != ""; p = a.parents[p] {
			if _, ok := a.parents[p]; !ok || depth > len(a.parents) { // parent outside the export, or a loop
				break
			}
			depth++
		}
		st.MaxDepth = max(st.MaxDepth, depth)
	}

	// permissions
	mapping, err := LoadPermissionMapping()
	if err != nil {
		return err
	}
	target := map[[2]string]*PermissionMapping{}
	for i := range mapping {
		target[[2]string{mapping[i].Kind, mapping[i].Type}] = &mapping[i]
	}
	st.Permissions = []report.PermissionUse{}
	add := func(kind string, used map[string]int) {
		for _, c := range report.SortedCounts(used) {
			pu := report.PermissionUse{Kind: kind, Type: c.Name, Count: c.Count}
			if pm := target[[2]string{kind, c.Name}]; pm != nil {
				pu.Wiki = report.MacroWiki{State: pm.State, Target: strings.Join(pm.Rights, ", "), Note: pm.Note}
				for _, right := range pm.Rights {
					if !wiki.Permissions.Has(right) {
						pu.Wiki.State = StateMissing
						pu.Wiki.Note = "the wiki no longer has the right " + right
					}
				}
			} else {
				pu.Wiki = report.MacroWiki{State: StateMissing, Note: "not in the mapping of permissions yet"}
			}
			if pu.Wiki.State != StateMapped {
				r.Readiness.PermissionsOpen++
			}
			st.Permissions = append(st.Permissions, pu)
		}
	}
	add("space", values("SpacePermission", "type", "table:spacepermissions", "permtype"))
	add("content", values("ContentPermission", "type", "table:content_perm", "cp_type"))
	return nil
}
