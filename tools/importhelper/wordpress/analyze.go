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

func (nobody) link(string) string           { return "" }
func (nobody) file(string) string           { return "" }
func (nobody) fileByID(string) string       { return "" }
func (nobody) attached(string) []string     { return nil }
func (nobody) shared(string) (string, bool) { return "", false }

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
		if it.typ != "page" && it.typ != "post" {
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
		conv.convert(x.Get("content:encoded")) // the result is dropped: only the counts stay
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
		Tool:   report.Tool{Name: report.ToolName, Version: report.ToolVersion, Catalog: mf.Version, Mapping: mf.Version, Capabilities: capabilities.Version()},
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
			other[it.typ]++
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
