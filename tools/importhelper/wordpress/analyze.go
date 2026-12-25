package wordpress

import (
	"path"
	"regexp"
	"sort"
	"strings"

	"github.com/mtsonline/enterprisewiki/tools/importhelper/capabilities"
	"github.com/mtsonline/enterprisewiki/tools/importhelper/report"
)

var versionForm = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z._-]{0,39}$`)

// nobody resolves nothing: the report only counts.
type nobody struct{}

func (nobody) link(string) string                       { return "" }
func (nobody) file(string) string                       { return "" }
func (nobody) fileByID(string) string                   { return "" }
func (nobody) attached(string) []string                 { return nil }
func (nobody) shared(string) (string, bool)             { return "", false }
func (nobody) tableByNumber(string) (string, bool)      { return "", false }
func (nobody) altOf(string) string                      { return "" }
func (nobody) form(string, string) (string, bool)       { return "", false }
func (nobody) layoutForm(string, string) (string, bool) { return "", false }

// Analyze reads the export and describes its structure: kinds of items,
// blocks and shortcodes with the names of their settings, files, and how
// far the wiki covers them. The report never holds content: no title, no
// text, no name of a person, no address.
func Analyze(e *Export) (*report.Report, error) {
	wiki, err := capabilities.Load()
	if err != nil {
		return nil, err
	}
	mf, blocks, err := LoadMapping()
	if err != nil {
		return nil, err
	}
	cat, err := plugins()
	if err != nil {
		return nil, err
	}
	conv := newConverter(wiki, blocks, nobody{})
	// uses in content that is carried over as current
	current := map[string]int{}
	type key struct{ a, b string }
	bodies := map[key]*report.BodyCount{}
	states := map[key]int{}
	comments, replies, unapproved, pings := 0, 0, 0, 0
	s, size, err := readSite(e, func(it *item, x *Elem) error {
		states[key{it.typ, it.status}]++
		for _, c := range x.All("wp:comment") {
			switch typ := strings.TrimSpace(c.Get("wp:comment_type")); {
			case typ != "" && typ != "comment":
				pings++
			case strings.TrimSpace(c.Get("wp:comment_approved")) != "1":
				unapproved++
			default:
				comments++
				if p := strings.TrimSpace(c.Get("wp:comment_parent")); p != "" && p != "0" {
					replies++
				}
			}
		}
		if !it.carried() {
			return nil
		}
		format := "classic"
		if it.blocks {
			format = "blocks"
		}
		bc := bodies[key{it.typ, format}]
		if bc == nil {
			bc = &report.BodyCount{Owner: it.typ, Format: format}
			bodies[key{it.typ, format}] = bc
		}
		bc.Count++
		bc.Bytes += int64(it.bytes)
		before := map[string]int{}
		for name, u := range conv.uses {
			before[name] = u.count
		}
		conv.postBody(x) // the result is dropped: only the counts stay
		if it.state() == "current" {
			for name, u := range conv.uses {
				current[name] += u.count - before[name]
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	r := &report.Report{
		Tool:   report.Tool{Name: report.ToolName, Version: report.ToolVersion, Catalog: cat.file.Version, Mapping: mf.Version, Capabilities: capabilities.Version()},
		System: "wordpress",
		Export: report.Export{Format: e.Format(), Entries: e.entries, EntityBytes: size, Descriptor: map[string]string{}},
	}
	if v := identifier(s.version); v != "" {
		r.Export.Descriptor["wxr_version"] = v
	}
	if v := identifier(s.language); v != "" {
		r.Export.Descriptor["language"] = v
	}
	// items by type, with the elements they carry
	types := map[string]int{}
	for _, it := range s.items {
		types[it.typ]++
	}
	for _, c := range report.SortedCounts(types) {
		r.Objects = append(r.Objects, report.ObjectClass{Class: "item:" + c.Name, Count: c.Count, Properties: []report.Property{}})
	}
	fields := report.ObjectClass{Class: "fields of items", Count: len(s.items), Properties: []report.Property{}}
	for _, c := range report.SortedCounts(s.children) {
		if metaName.MatchString(c.Name) {
			fields.Properties = append(fields.Properties, report.Property{Name: c.Name, Count: c.Count, Kinds: map[string]int{}})
		}
	}
	// the names of the settings show which plugins left data behind
	meta := report.ObjectClass{Class: "settings of items (postmeta)", Properties: []report.Property{}}
	for _, c := range report.SortedCounts(s.metaKeys) {
		meta.Count += c.Count
		meta.Properties = append(meta.Properties, report.Property{Name: c.Name, Count: c.Count, Kinds: map[string]int{}})
	}
	terms := report.ObjectClass{Class: "terms by taxonomy", Properties: []report.Property{}}
	for _, c := range report.SortedCounts(s.terms) {
		terms.Count += c.Count
		terms.Properties = append(terms.Properties, report.Property{Name: c.Name, Count: c.Count, Kinds: map[string]int{}})
	}
	r.Objects = append(r.Objects, fields, meta, terms)
	for k, n := range states {
		status := identifier(k.b)
		if status == "" {
			status = "(other)"
		}
		r.Content = append(r.Content, report.ContentCount{Class: k.a, Status: status, Current: n})
	}
	sort.Slice(r.Content, func(i, j int) bool {
		return r.Content[i].Class+" "+r.Content[i].Status < r.Content[j].Class+" "+r.Content[j].Status
	})
	for _, bc := range bodies {
		r.Bodies = append(r.Bodies, *bc)
	}
	sort.Slice(r.Bodies, func(i, j int) bool {
		return r.Bodies[i].Owner+r.Bodies[i].Format < r.Bodies[j].Owner+r.Bodies[j].Format
	})

	// blocks and shortcodes
	names := make([]string, 0, len(conv.uses))
	for name := range conv.uses {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		u := conv.uses[name]
		m := report.Macro{Name: name, Catalog: "unknown", Uses: u.count, UsesCurrent: current[name], BodyKinds: map[string]int{}, Parameters: []report.MacroParameter{},
			Wiki: report.MacroWiki{State: "missing", As: AsMissing, Note: "Not in the list of known blocks and shortcodes (a plugin or a theme). Kept as a marked block with its settings and content."}}
		if pl := pluginOf(cat, name); pl != nil {
			m.Catalog = "plugin:" + pl.ID
			m.Wiki.Note = "Belongs to the plugin " + pl.Name + ". Kept as a marked block with its settings and content. " + pl.Wiki
		}
		if mp := blocks[name]; mp != nil {
			m.Catalog, m.Wiki = "known", report.MacroWiki{State: mp.State, Target: mp.Target, As: mp.As, Note: mp.Note}
			if mp.As == AsMacro && wiki.Macro(mp.Target) == nil {
				m.Wiki.State = "missing"
			}
		}
		for _, c := range report.SortedCounts(u.attrs) {
			m.Parameters = append(m.Parameters, report.MacroParameter{Name: c.Name, Count: c.Count, Kinds: map[string]int{}})
		}
		switch m.Wiki.State {
		case "mapped":
			r.Readiness.Mapped++
		case "partial":
			r.Readiness.Partial++
		case "design":
			r.Readiness.Design++
		default:
			r.Readiness.Missing++
		}
		r.Macros = append(r.Macros, m)
	}

	// files of the media library
	ext := map[string]int{}
	for _, it := range s.items {
		if it.typ != "attachment" {
			continue
		}
		r.Attachments.Objects++
		r.Attachments.Current++
		if x := strings.ToLower(path.Ext(fileAddress(it.attachment))); versionForm.MatchString(strings.TrimPrefix(x, ".")) {
			ext[x]++
		}
		if zf := e.upload(it.attachment); zf != nil {
			r.Attachments.Matched++
		} else {
			r.Attachments.MissingFiles++
		}
	}
	r.Attachments.Files = len(e.uploads)
	for _, zf := range e.uploads {
		r.Attachments.FileBytes += int64(zf.UncompressedSize64) // #nosec G115 -- a size, only summed for the report
	}
	r.Attachments.Extensions, r.Attachments.MediaTypes = report.SortedCounts(ext), []report.Count{}

	// structure
	st := &r.Structure
	st.Spaces, st.Users, st.Comments, st.CommentReplies = 1, len(s.authors), comments, replies
	st.Labels = s.terms["post_tag"] + s.terms["category"]
	hasChild := map[string]bool{}
	protected, private, other := 0, 0, map[string]int{}
	pluginItems, draftTypes, restricted, pluginSkipped := 0, 0, 0, 0
	for _, it := range s.items {
		switch it.typ {
		case "page":
			st.Pages++
			if p := s.byID[it.parent]; p != nil && p.typ == "page" {
				hasChild[p.id] = true
			}
		case "post":
			st.BlogPosts++
		case "attachment", "nav_menu_item", "wp_block":
		default:
			switch {
			case it.pluginType && it.state() != "":
				pluginItems++
				if it.draftType && it.status == "publish" {
					draftTypes++
				}
			case cat.types[it.typ] == nil:
				other[it.typ]++
			default:
				pluginSkipped++
			}
		}
		if it.restricted != "" {
			restricted++
		}
		st.Labellings += len(it.terms)
		if it.protected {
			protected++
		}
		if it.status == "private" {
			private++
		}
	}
	st.PagesWithChildren = len(hasChild)
	st.MaxVersions = 1
	st.Permissions = []report.PermissionUse{}
	r.Elements = []report.Element{}

	find := func(level, code, msg string, n int) {
		if n > 0 {
			r.Findings = append(r.Findings, report.Finding{Level: level, Code: code, Message: msg, Count: n})
		}
	}
	find("warning", "media-missing", "files of the media library that are not in the export; put the folder uploads of the site into a zip together with the XML file", r.Attachments.MissingFiles)
	find("info", "protected", "posts behind a password; they arrive as drafts and the password is not carried over", protected)
	find("info", "private", "private posts; they arrive as drafts", private)
	find("info", "comments-unapproved", "comments that were not approved; not carried over", unapproved)
	find("info", "pingbacks", "pingbacks and trackbacks; not carried over", pings)
	find("info", "menu-entries", "entries of menus; carried over as links of the navigation, without the structure of the menus", types["nav_menu_item"])
	fieldValues := 0
	for _, it := range s.items {
		if it.carried() {
			fieldValues += len(it.fields)
		}
	}
	find("info", "custom-fields", "values of custom fields; they arrive as hidden properties and the import asks before readers see them", fieldValues)
	find("info", "plugin-types", "items of types of plugins that are content for readers; they arrive as pages in a category per type", pluginItems)
	find("info", "plugin-items-skipped", "items of plugins that are not content for readers (settings, forms, orders, logs); listed as skipped in the import file with the reason", pluginSkipped)
	find("warning", "plugin-types-as-drafts", "items of types of plugins that are not meant for everybody or need a function the wiki lacks; they arrive as drafts", draftTypes)
	find("warning", "restricted-by-plugin", "posts a plugin shows to some people only; they arrive as drafts and the rule is not carried over", restricted)
	restrictedUses := 0
	for name, u := range conv.uses {
		if m := blocks[name]; m != nil && m.As == AsRestricted {
			restrictedUses += u.count
		}
	}
	find("warning", "restricted-content", "content inside shortcodes that show it to some people only; it is kept in a marked block only editors see", restrictedUses)
	r.Plugins = foundPlugins(cat, s, conv.uses)
	hidden, layout := 0, 0
	for _, pl := range r.Plugins {
		if pl.Group == "access" && pl.State == "missing" {
			hidden++
		}
		if pl.Group == "builder" && (pl.State == "design" || pl.State == "missing") {
			layout += pl.Evidence["settings"]
		}
	}
	find("warning", "access-rules-not-in-export", "SECURITY: a plugin that shows content to some people only left traces, but its rules are not in the export. Which pages were protected cannot be seen; at the import a person must decide who may read", hidden)
	if db := e.db; db != nil {
		unknown := 0
		for _, pl := range r.Plugins {
			if pl.State == "unknown" {
				unknown++
			}
		}
		if db.activeUnread {
			find("warning", "active-plugins-unreadable", "the list of active plugins in the tables of the database could not be read; the plugins are told by their traces only", 1)
		}
		find("warning", "active-plugins-unknown", "plugins active on the old site that the catalogue of this program does not know; the list of plugins names each", unknown)
		limited := 0
		for _, it := range s.items {
			if it.restricted == "publishpress-permissions" && it.carried() {
				limited++
			}
		}
		find("warning", "limited-by-rules-of-the-database", "posts the rules of the plugin for permissions limit (read from the tables of the database); they arrive as drafts, so that nobody sees more than on the old site, and the rights must be set after the import", limited)
		find("warning", "rules-not-worked-out", "SECURITY: rules of the plugin for permissions that cannot be worked out per post (a group limited to a list, a rule for a post or term the tables do not name); at the import a person must decide who may read", db.unresolved)
		for _, kind := range sortedKeys(db.ruleKinds) {
			find("info", "rule:"+kind, "rules of the plugin for permissions of this kind (operation, kind, by post or by term)", db.ruleKinds[kind])
		}
	}
	find("warning", "builder-layout-not-read", "settings of a page builder that keeps its layout outside the content; the copy in the content field is carried over (it can be empty)", layout)
	find("info", "shared-blocks", "blocks shared by several posts; the content is copied into every post that uses one", types["wp_block"])
	for _, c := range report.SortedCounts(other) {
		find("warning", "item-type:"+c.Name, "items of a type without a counterpart yet (a plugin or the theme); listed as skipped in the import file", c.Count)
	}
	r.Findings = append(r.Findings, report.Finding{Level: "info", Code: "versions", Message: "the export holds only the current content of every post; older versions are not in it"})
	r.Readiness.State = "content-covered"
	r.Readiness.Reason = "every block and shortcode in use has a place in the wiki or is kept as a marked block"
	if r.Readiness.Partial+r.Readiness.Design+r.Readiness.Missing > 0 {
		r.Readiness.State = "blocked"
		r.Readiness.Reason = "blocks or shortcodes without a complete counterpart in the wiki are in use; with gaps allowed the content is kept and what is missing is marked"
	}
	return r, nil
}

// pluginOf returns the plugin a block ("wp:vendor/name") or a shortcode
// ("[name]") belongs to, or nil.
func pluginOf(cat *catalogue, use string) *Plugin {
	if name, ok := strings.CutPrefix(use, "wp:"); ok {
		return cat.block(name)
	}
	if strings.HasPrefix(use, "elementor:") {
		return cat.byID["elementor"]
	}
	return cat.shortcode(strings.Trim(use, "[]"))
}

// foundPlugins lists the plugins of the catalogue whose traces the export
// shows, with the number of traces by kind. Only names of the catalogue
// are compared; nothing of the content is read for it.
func foundPlugins(cat *catalogue, s *site, uses map[string]*use) []report.Plugin {
	found := map[*Plugin]map[string]int{}
	add := func(p *Plugin, kind string, n int) {
		if p == nil || n == 0 {
			return
		}
		if found[p] == nil {
			found[p] = map[string]int{}
		}
		found[p][kind] += n
	}
	for name, u := range uses {
		kind := "shortcodes"
		if strings.HasPrefix(name, "wp:") {
			kind = "blocks"
		} else if strings.HasPrefix(name, "elementor:") {
			kind = "widgets"
		}
		add(pluginOf(cat, name), kind, u.count)
	}
	for _, it := range s.items {
		add(cat.types[it.typ], "items", 1)
	}
	for key, n := range s.metaKeys {
		add(cat.meta(key), "settings", n)
	}
	for tax, n := range s.terms {
		add(cat.taxonomy(tax), "terms", n)
	}
	// the list of active plugins of the old site, when the tables of its
	// database were given: exact, where traces are only a guess
	known := map[string]bool{}
	for _, slug := range s.active {
		if p := cat.byID[slug]; p != nil {
			add(p, "active", 1)
			known[slug] = true
		}
	}
	out := []report.Plugin{}
	for i := range cat.file.Plugins {
		p := &cat.file.Plugins[i]
		if ev := found[p]; ev != nil {
			out = append(out, report.Plugin{ID: p.ID, Name: p.Name, Group: p.Group, Evidence: ev, Export: p.Export, State: p.State, Wiki: p.Wiki})
		}
	}
	for _, slug := range s.active {
		if !known[slug] {
			// the name of a plugin is no content of the site
			out = append(out, report.Plugin{ID: slug, Name: slug, Group: "unknown", Evidence: map[string]int{"active": 1}, Export: "unknown",
				State: "unknown", Wiki: "Active on the old site and not in the catalogue of this program: what it does and what of it is in the export needs research."})
		}
	}
	return out
}
