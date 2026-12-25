package wordpress

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"os"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/importfile"
	"github.com/mtsonline/enterprisewiki/tools/importhelper/capabilities"
	"github.com/mtsonline/enterprisewiki/tools/importhelper/htmltidy"
	"github.com/mtsonline/enterprisewiki/tools/importhelper/report"
)

// BuildResult describes the import file that was written.
type BuildResult struct {
	Manifest *importfile.Manifest
	SHA256   string // of the whole file; to be given to the import
	Bytes    int64
}

// ErrBlocked is returned when the report says that the wiki does not cover
// the export and gaps were not allowed.
var ErrBlocked = errors.New("the wiki does not cover everything in this export; see the report, or allow gaps to write the file with what is missing marked in it")

// maxUploadBytes limits one file of the media library.
const maxUploadBytes = 16 << 30

const (
	rootRef  = "c-site"
	blogRef  = "c-blog"
	mediaRef = "e-media"
)

func shortHash(s string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(s)))
	return hex.EncodeToString(sum[:8])
}

type builder struct {
	e     *Export
	s     *site
	conv  *converter
	users map[string]string // login -> ref
	byUID map[string]string // number of an account -> ref

	isElement map[string]bool   // item -> it becomes an element
	category  map[string]string // page with child pages -> its category
	paths     map[string]string // address of an element -> ref
	files     map[string]string // address of a file of the media library -> ref
	hasFile   map[string]bool   // attachment -> its file is in the export
	questions map[string]bool
	// events: an event stored as one item of several of a series; the
	// places of an events plugin by their number there
	oneOfMany map[string]bool
	// current is the post whose content is being converted; fileUser the
	// first post that uses a file; public the posts everybody sees
	current  string
	fileUser map[string]string
	public   map[string]bool
	untitled int // posts without a title, which got one
	// tables of the table plugin a page shows by number: content and options
	tableRaw  map[string][2]string
	locations map[string]*item
	skipped   []importfile.Line
	blocks    map[string]string // number of a shared block -> its content
	types     map[string]bool   // types of items of plugins that become elements
	forms     map[string]*form  // item of a form plugin -> the form
	formUsed  map[string]bool   // number or title of a form a current page shows
	pageForms map[string]*form  // "post-widget" -> form built inside a page
	cat       *catalogue
}

// typeRef is the category for the items of one type of a plugin.
func typeRef(typ string) string { return "c-type-" + typ }

func (b *builder) userRef(login string) string {
	if login == "" {
		return ""
	}
	if ref := b.users[strings.ToLower(login)]; ref != "" {
		return ref
	}
	ref := "u-" + shortHash(login)
	b.users[strings.ToLower(login)] = ref
	b.s.authors = append(b.s.authors, author{login: login})
	return ref
}

// link, file and fileByID make the builder the resolver of the content.
func (b *builder) link(href string) string {
	key, q, ok := b.s.addressKey(href)
	if !ok {
		return ""
	}
	for _, name := range []string{"p", "page_id"} {
		if id := q.Get(name); itemID.MatchString(id) && b.isElement[id] {
			return importfile.RefPrefix + "ref/e-" + id
		}
	}
	if ref := b.paths[key]; ref != "" && key != "" {
		return importfile.RefPrefix + "ref/" + ref
	}
	return ""
}

func (b *builder) file(src string) string {
	u := strings.TrimSpace(src)
	if u == "" || len(u) > 2000 {
		return ""
	}
	// the media library may be served from another name than the site
	p := strings.ToLower(u)
	if i := strings.IndexAny(p, "?#"); i >= 0 {
		p = p[:i]
	}
	if i := strings.Index(p, "://"); i >= 0 {
		p = p[i+3:]
	}
	if ref := b.files[p]; ref != "" {
		b.noteUse(ref)
		return importfile.RefPrefix + "file/" + ref
	}
	ext := path.Ext(p)
	if ref := b.files[sizeSuffix.ReplaceAllString(strings.TrimSuffix(p, ext), "")+ext]; ref != "" {
		b.noteUse(ref)
		return importfile.RefPrefix + "file/" + ref
	}
	return ""
}

// noteUse remembers the first post whose content uses a file; a post that
// everybody sees wins over a draft. A file of the media library that
// belongs to no post is attached to the post that uses it.
func (b *builder) noteUse(ref string) {
	if b.current == "" {
		return
	}
	if cur, ok := b.fileUser[ref]; !ok || (!b.public[cur] && b.public[b.current]) {
		b.fileUser[ref] = b.current
	}
}

// pictures are the endings of files a gallery shows.
var pictures = map[string]bool{".jpg": true, ".jpeg": true, ".png": true, ".gif": true, ".webp": true, ".avif": true, ".svg": true}

func (b *builder) attached(post string) []string {
	var out []string
	for _, it := range b.s.items {
		if it.typ == "attachment" && it.parent == post && post != "" && b.hasFile[it.id] && pictures[path.Ext(fileAddress(it.attachment))] {
			out = append(out, importfile.RefPrefix+"file/f-"+it.id)
		}
	}
	return out
}

// tableByNumber returns the table of the table plugin with this number as
// HTML of the source. The numbers are known only from the tables of the
// database.
func (b *builder) tableByNumber(number string) (string, bool) {
	if b.e.db == nil {
		return "", false
	}
	raw, ok := b.tableRaw[b.e.db.tableItem[strings.TrimSpace(number)]]
	if !ok {
		return "", false
	}
	return b.table(raw[0], raw[1]), true
}

func (b *builder) shared(id string) (string, bool) {
	content, ok := b.blocks[id]
	return content, ok
}

// maxSharedBytes limits the shared blocks kept in memory.
const maxSharedBytes = 64 << 20

func (b *builder) fileByID(id string) string {
	if b.hasFile[id] {
		b.noteUse("f-" + id)
		return importfile.RefPrefix + "file/f-" + id
	}
	return ""
}

// altOf returns the alternative text of a file of the media library.
func (b *builder) altOf(ref string) string {
	id := strings.TrimPrefix(ref, importfile.RefPrefix+"file/f-")
	if it := b.s.byID[id]; id != ref && it != nil && it.typ == "attachment" {
		return clip(strings.TrimSpace(it.meta["_wp_attachment_image_alt"]), 300)
	}
	return ""
}

// fileAddress is the key of an address of a file: host and path.
func fileAddress(address string) string {
	p := strings.ToLower(strings.TrimSpace(address))
	if i := strings.IndexAny(p, "?#"); i >= 0 {
		p = p[:i]
	}
	if i := strings.Index(p, "://"); i >= 0 {
		p = p[i+3:]
	}
	return p
}

// formUse finds the number of a form a page shows: in a shortcode or in
// the comment of a block.
var formUse = regexp.MustCompile(`\[(?:contact-form-7|wpforms)\s[^\]]{0,300}?\bid="?([0-9a-f]{1,40})|wp:(?:contact-form-7/contact-form-selector|wpforms/form-selector)\s[^>]{0,300}?"(?:id|formId|hash)":"?([0-9a-f]{1,40})`)

const formsRef = "c-forms"

// form implements resolver: the form a page names by its number (or by
// the first characters of its second number) or, failing that, its title.
func (b *builder) form(id, title string) (string, bool) {
	if f := b.forms[id]; f != nil {
		return "e-" + id, f.complete
	}
	for _, key := range sortedKeys(b.forms) {
		if hash := b.formItem(key).meta["_hash"]; len(id) >= 7 && strings.HasPrefix(hash, id) {
			return "e-" + key, b.forms[key].complete
		}
	}
	for _, key := range sortedKeys(b.forms) {
		if title != "" && id == "" && b.forms[key].title == title {
			return "e-" + key, b.forms[key].complete
		}
	}
	return "", false
}

// formKind names what a form was in the source.
func (b *builder) formKind(key string) string {
	if b.forms[key].page != "" {
		return "form widget"
	}
	return b.s.byID[key].typ
}

// formItem returns the item a form comes from: the form itself, or the
// page it was built in.
func (b *builder) formItem(key string) *item {
	if page := b.forms[key].page; page != "" {
		return b.s.byID[page]
	}
	return b.s.byID[key]
}

// layoutForm implements resolver: the form element a form built inside a
// page became.
func (b *builder) layoutForm(page, widget string) (string, bool) {
	if f := b.forms[page+"-"+widget]; f != nil {
		return "e-" + page + "-" + widget, f.complete
	}
	return "", false
}

// formState: a form a current page shows is current. A form no page
// shows was reachable by nobody; it arrives as a draft.
func (b *builder) formState(it *item) string {
	if it.carried() {
		// a form built inside a page is as visible as its page
		if s := it.state(); s != "" {
			return s
		}
		return "draft"
	}
	hash := it.meta["_hash"]
	for id := range b.formUsed {
		if id == it.id || (len(id) >= 7 && strings.HasPrefix(hash, id)) {
			return "current"
		}
	}
	return "draft"
}

// plan decides what every item becomes, before anything is written.
func (b *builder) plan() {
	s := b.s
	for _, it := range s.items {
		switch {
		case it.typ == templateFormType && it.status == "publish" && it.meta["_form"] != "":
			b.forms[it.id] = templateForm(it.title, it.meta["_form"], it.meta["_mail"])
		case it.typ == listFormType && it.status == "publish" && it.form != "":
			if f := listForm(it.title, it.form); f != nil {
				b.forms[it.id] = f
			}
		}
	}
	for key, f := range b.pageForms {
		b.forms[key] = f
	}
	for id, f := range b.forms {
		if len(f.fields) == 0 {
			delete(b.forms, id) // nothing of it has a place in the wiki
		} else if f.mailTo != "" {
			b.questions["form_mail"] = true
		}
	}
	for _, it := range s.items {
		switch {
		case it.carried() && it.state() != "":
			b.isElement[it.id] = true
			if strings.TrimSpace(it.title) == "" {
				// the old site shows such a post as "(no title)"; the wiki
				// takes no element without a title
				it.title = "(no title)"
				b.untitled++
			}
			if it.pluginType {
				b.types[it.typ] = true
			}
			if key, _, ok := s.addressKey(it.link); ok && key != "" {
				b.paths[key] = "e-" + it.id
			}
			if it.protected || it.status == "private" || it.restricted != "" || (it.draftType && it.status == "publish") {
				b.questions["protected"] = true
			}
		case it.typ == "attachment":
			if it.attachment != "" && b.e.upload(it.attachment) != nil {
				b.hasFile[it.id] = true
				b.files[fileAddress(it.attachment)] = "f-" + it.id
			}
		}
	}
	// a page with child pages becomes a category with the page as its start
	for _, it := range s.items {
		if it.typ == "page" && b.isElement[it.id] && b.isElement[it.parent] && s.byID[it.parent].typ == "page" {
			b.category[it.parent] = "c-" + it.parent
		}
	}
}

// categoryOf returns the category an element lives in.
func (b *builder) categoryOf(it *item) string {
	if it.typ == "post" {
		return blogRef
	}
	if it.pluginType {
		return typeRef(it.typ)
	}
	if b.category[it.id] != "" {
		return b.category[it.id]
	}
	// a parent that is its own ancestor would never end
	seen := map[string]bool{}
	for p := it.parent; p != "" && !seen[p]; p = b.s.byID[p].parent {
		seen[p] = true
		if b.s.byID[p] == nil {
			break
		}
		if b.category[p] != "" {
			return b.category[p]
		}
	}
	return rootRef
}

// Build writes the import file to out (must not exist).
func Build(e *Export, out string, allowGaps bool) (*BuildResult, error) {
	rep, err := Analyze(e)
	if err != nil {
		return nil, err
	}
	if rep.Readiness.State == "blocked" && !allowGaps {
		return nil, ErrBlocked
	}
	wiki, err := capabilities.Load()
	if err != nil {
		return nil, err
	}
	mf, blocks, err := LoadMapping()
	if err != nil {
		return nil, err
	}
	// the blocks several posts share are kept: a post that uses one gets
	// its content
	shared, sharedBytes := map[string]string{}, 0
	tableRaw := map[string][2]string{}
	formUsed, pageForms := map[string]bool{}, map[string]*form{}
	s, _, err := readSite(e, func(it *item, x *Elem) error {
		if it.carried() && it.state() != "" {
			for widget, f := range layoutForms(x) {
				f.page = it.id
				pageForms[it.id+"-"+widget] = f
			}
		}
		if it.carried() && it.state() == "current" {
			for _, m := range formUse.FindAllStringSubmatch(x.Get("content:encoded"), -1) {
				formUsed[m[1]+m[2]] = true
			}
		}
		if it.typ == "tablepress_table" && it.status == "publish" && e.db != nil {
			// a table a page shows by its number: kept to be written into
			// that page (the numbers are only in the tables of the database)
			if body := x.Get("content:encoded"); sharedBytes+len(body) <= maxSharedBytes {
				tableRaw[it.id] = [2]string{body, it.meta["_tablepress_table_options"]}
				sharedBytes += len(body)
			}
		}
		if it.typ == "wp_block" && it.status == "publish" {
			if body := x.Get("content:encoded"); sharedBytes+len(body) <= maxSharedBytes {
				shared[it.id] = body
				sharedBytes += len(body)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	b := &builder{e: e, s: s, blocks: shared, users: map[string]string{}, byUID: map[string]string{}, isElement: map[string]bool{}, category: map[string]string{},
		paths: map[string]string{}, files: map[string]string{}, hasFile: map[string]bool{}, questions: map[string]bool{}, types: map[string]bool{}, forms: map[string]*form{}, formUsed: formUsed, pageForms: pageForms}
	if b.cat, err = plugins(); err != nil {
		return nil, err
	}
	b.tableRaw = tableRaw
	b.fileUser, b.public = map[string]string{}, map[string]bool{}
	b.conv = newConverter(wiki, blocks, b)
	for _, a := range s.authors {
		ref := "u-" + shortHash(a.login)
		b.users[strings.ToLower(a.login)] = ref
		if a.id != "" {
			b.byUID[a.id] = ref
		}
	}
	for _, it := range s.items {
		b.userRef(it.creator)
	}
	b.plan()
	if b.untitled > 0 {
		b.conv.losses["post without a title (arrives with the title “(no title)”, as the old site shows it)"] += b.untitled
	}
	// Security: where rules on who may read are not in the export, or
	// content was shown to some people only, a person must decide
	for _, f := range rep.Findings {
		if f.Code == "access-rules-not-in-export" || f.Code == "restricted-content" {
			b.questions["protected"] = true
		}
	}

	w, err := importfile.Create(out)
	if err != nil {
		return nil, err
	}
	if err := b.write(w); err != nil {
		w.Abort()
		return nil, err
	}
	m := &importfile.Manifest{
		CreatedAt: time.Now().UTC().Format(time.RFC3339),
		Tool:      importfile.Tool{Name: report.ToolName, Version: report.ToolVersion},
		Source:    map[string]string{"system": "wordpress", "format": e.Format(), "timezone": "UTC", "wxr_version": identifier(s.version), "language": identifier(s.language)},
		Wiki:      importfile.Wiki{Capabilities: capabilities.Version(), Mapping: mf.Version},
		Needs:     []string{"type:core.html"},
		Questions: []string{"target", "users"},
	}
	for need := range b.conv.needs {
		m.Needs = append(m.Needs, need)
	}
	if b.conv.embeds > 0 {
		// things of other sites the old site showed inside its pages: the
		// import lists them, a person decides which become embeds again
		b.questions["embeds"] = true
	}
	for q := range b.questions {
		m.Questions = append(m.Questions, q)
	}
	sort.Strings(m.Needs)
	sort.Strings(m.Questions[2:])
	for what, n := range b.conv.losses {
		m.Losses = append(m.Losses, importfile.Loss{What: what, Count: n})
	}
	sort.Slice(m.Losses, func(i, j int) bool { return m.Losses[i].What < m.Losses[j].What })
	data, err := json.MarshalIndent(rep, "", " ")
	if err != nil {
		w.Abort()
		return nil, err
	}
	if err := w.Close(m, data); err != nil {
		return nil, err
	}
	// the finished file is read again as the wiki will read it
	if _, err := importfile.Verify(out, 64<<20); err != nil {
		_ = os.Remove(out)
		return nil, fmt.Errorf("the import file did not pass its own check and was removed: %w", err)
	}
	sum, size, err := fileSum(out)
	if err != nil {
		return nil, err
	}
	return &BuildResult{Manifest: m, SHA256: sum, Bytes: size}, nil
}

func fileSum(name string) (string, int64, error) {
	// #nosec G304 -- the file this program just wrote
	f, err := os.Open(name)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	return hex.EncodeToString(h.Sum(nil)), n, err
}

var identifierForm = settingName

// identifier keeps a value of the export out of the manifest unless it
// has the form of a name or a version.
func identifier(v string) string {
	if len(v) <= 40 && (identifierForm.MatchString(v) || versionForm.MatchString(v)) {
		return v
	}
	return ""
}

func (b *builder) skip(kind, id, reason string) {
	b.skipped = append(b.skipped, importfile.Line{Kind: "skipped", Reason: reason, Source: &importfile.Source{Kind: kind, ID: id}})
}

// tags are the terms of an item: its tags and its categories.
func (b *builder) tags(it *item) []string {
	var names []string
	for _, t := range it.terms {
		if (t.domain == "post_tag" || t.domain == "category") && t.name != "" {
			names = append(names, t.name)
		}
	}
	// the wiki takes tags without spaces and signs, and a limited number
	out, renamed, left := importfile.Tags(names)
	if renamed > 0 {
		b.conv.losses["name of a category or tag changed to fit the tags of the wiki (spaces become -, other signs are left out)"] += renamed
	}
	if left > 0 {
		b.conv.losses["category or tag that found no place as a tag (nothing of its name fits, or more than the wiki keeps at one element)"] += left
	}
	return out
}

type comment struct {
	id, parent, item, author, name, at, body string
}

func (b *builder) write(w *importfile.Writer) error {
	s := b.s
	add := func(l importfile.Line) error { return w.Add(&l) }
	// people
	sort.SliceStable(s.authors, func(i, j int) bool { return s.authors[i].login < s.authors[j].login })
	written := map[string]bool{}
	for _, a := range s.authors {
		ref := b.users[strings.ToLower(a.login)]
		if ref == "" || written[ref] {
			continue
		}
		written[ref] = true
		if err := add(importfile.Line{Kind: "user", Ref: ref, Username: a.login, DisplayName: a.name, Email: a.email}); err != nil {
			return err
		}
	}
	// categories: the site, the blog, every page with child pages
	title := s.title
	if title == "" {
		title = "WordPress"
	}
	if err := add(importfile.Line{Kind: "category", Ref: rootRef, Title: title, Source: &importfile.Source{Kind: "site"}}); err != nil {
		return err
	}
	posts, pages := s.ofType("post"), s.ofType("page")
	hasPosts := false
	for _, it := range posts {
		hasPosts = hasPosts || b.isElement[it.id]
	}
	if hasPosts {
		if err := add(importfile.Line{Kind: "category", Ref: blogRef, Parent: rootRef, Title: "Blog", Source: &importfile.Source{Kind: "posts"}}); err != nil {
			return err
		}
	}
	// a category for every type of items a plugin added
	for _, typ := range sortedKeys(b.types) {
		if err := add(importfile.Line{Kind: "category", Ref: typeRef(typ), Parent: rootRef, Title: typ, Source: &importfile.Source{Kind: "item type", ID: typ}}); err != nil {
			return err
		}
	}
	if len(b.forms) > 0 {
		if err := add(importfile.Line{Kind: "category", Ref: formsRef, Parent: rootRef, Title: "Forms", Source: &importfile.Source{Kind: "forms"}}); err != nil {
			return err
		}
	}
	// a category after the category it lies in
	depth := func(it *item) int {
		n := 0
		for p := it.parent; p != "" && s.byID[p] != nil && n < 100; p = s.byID[p].parent {
			n++
		}
		return n
	}
	sort.SliceStable(pages, func(i, j int) bool { return depth(pages[i]) < depth(pages[j]) })
	for _, it := range pages {
		if b.category[it.id] == "" {
			continue
		}
		parent := rootRef
		if p := s.byID[it.parent]; p != nil && b.category[p.id] != "" && depth(it) < 100 {
			parent = b.category[p.id]
		}
		if err := add(importfile.Line{Kind: "category", Ref: b.category[it.id], Parent: parent, Title: it.title, Position: it.order,
			Source: &importfile.Source{Kind: "page", ID: it.id}}); err != nil {
			return err
		}
	}
	// elements
	if hasPosts {
		b.conv.needs["type:content.blog"] = true
		if err := add(importfile.Line{Kind: "element", Ref: "e-blog", Category: rootRef, Type: "content.blog", State: "current", Source: &importfile.Source{Kind: "posts"}}); err != nil {
			return err
		}
	}
	for _, id := range sortedKeys(b.forms) {
		it := b.formItem(id)
		b.conv.needs["type:content.forms"] = true
		if !b.forms[id].complete {
			b.conv.lose("form of a form plugin (became a form element without the fields and targets the conversion does not know)")
		}
		if err := add(importfile.Line{Kind: "element", Ref: "e-" + id, Category: formsRef, Type: "content.forms", State: b.formState(it),
			CreatedBy: b.userRef(it.creator), CreatedAt: it.date, Source: &importfile.Source{Kind: b.formKind(id), ID: id, Title: b.forms[id].title}}); err != nil {
			return err
		}
	}
	needMedia := false
	for _, it := range s.items {
		if it.typ == "attachment" && b.hasFile[it.id] && !b.isElement[it.parent] {
			needMedia = true
		}
	}
	if needMedia {
		if err := add(importfile.Line{Kind: "element", Ref: mediaRef, Category: rootRef, Type: "core.html", State: "draft", Source: &importfile.Source{Kind: "media library"}}); err != nil {
			return err
		}
	}
	for _, it := range s.items {
		if !b.isElement[it.id] {
			continue
		}
		l := importfile.Line{Kind: "element", Ref: "e-" + it.id, Category: b.categoryOf(it), Type: "core.html", State: it.state(), Position: it.order,
			StartPage: b.category[it.id] != "", CreatedBy: b.userRef(it.creator), CreatedAt: it.date, Tags: b.tags(it),
			Source: &importfile.Source{Kind: it.typ, ID: it.id, Title: it.title}}
		for _, t := range it.terms {
			if t.domain == "category" {
				// the categories of the old site are a second set of
				// terms; here they arrive as tags like the tags
				b.questions["wp_categories"] = true
			}
		}
		if it.sticky {
			l.Properties = append(l.Properties, importfile.Property{Name: "sticky", Value: "true"})
		}
		if id := it.meta["_thumbnail_id"]; b.hasFile[id] {
			l.Properties = append(l.Properties, importfile.Property{Name: "featured_image", Value: importfile.RefPrefix + "file/f-" + id})
		}
		l.Properties = append(l.Properties, b.properties(it)...)
		l.Properties = append(l.Properties, b.fieldProperties(it)...)
		// the keys the properties get in the wiki
		importfile.SetPropertyKeys(l.Properties)
		switch {
		case it.restricted != "":
			b.conv.lose("limit of a plugin on who may see a post (the post arrives as a draft; the rule is not carried over)")
		case it.draftType && it.status == "publish":
			b.conv.lose("item of a type of a plugin that is not meant for everybody or needs a function the wiki lacks (arrives as a draft)")
		case it.protected:
			b.conv.lose("protection by a password (the post arrives as a draft; the password is not carried over)")
		case it.status == "private":
			b.conv.lose("private post (arrives as a draft)")
		case it.status == "future":
			b.conv.lose("date of a scheduled post (arrives as a draft)")
		}
		if err := add(l); err != nil {
			return err
		}
	}
	// revisions: the export holds the current content only. The file is
	// read a second time; comments are kept for their turn.
	if hasPosts {
		config, _ := json.Marshal(map[string]any{"category": importfile.RefPrefix + "ref/" + blogRef, "order": "created", "recursive": false})
		if err := add(importfile.Line{Kind: "revision", Element: "e-blog", Number: 1, Title: "Blog", Body: &importfile.Body{Format: "config", Source: string(config)}}); err != nil {
			return err
		}
	}
	for _, id := range sortedKeys(b.forms) {
		it := b.formItem(id)
		if err := add(importfile.Line{Kind: "revision", Element: "e-" + id, Number: 1, Title: b.forms[id].title, Author: b.userRef(it.creator), At: it.date,
			Body: &importfile.Body{Format: "config", Source: b.forms[id].config()}}); err != nil {
			return err
		}
	}
	if needMedia {
		var list strings.Builder
		for _, it := range s.items {
			if it.typ == "attachment" && b.hasFile[it.id] && !b.isElement[it.parent] {
				list.WriteString(`<li><a href="` + importfile.RefPrefix + "file/f-" + it.id + `">` + esc(path.Base(fileAddress(it.attachment))) + `</a></li>`)
			}
		}
		body, err := b.page("<ul>" + list.String() + "</ul>")
		if err != nil {
			return err
		}
		if err := add(importfile.Line{Kind: "revision", Element: mediaRef, Number: 1, Title: "Media", Body: body}); err != nil {
			return err
		}
	}
	var comments []comment
	unapproved, pings := 0, 0
	if _, _, err := readSite(b.e, func(it *item, x *Elem) error {
		if b.isElement[it.id] && strings.TrimSpace(it.title) == "" {
			it.title = "(no title)" // as in plan(): this reading has its own items
		}
		if !b.isElement[it.id] {
			return nil
		}
		b.current = it.id
		b.public[it.id] = it.state() == "current"
		defer func() { b.current = "" }()
		at := it.modified
		if at == "" {
			at = it.date
		}
		b.conv.post = it.id
		body := ""
		if it.typ == "tablepress_table" {
			body = b.table(x.Get("content:encoded"), it.meta["_tablepress_table_options"])
		} else {
			body = b.conv.postBody(x)
		}
		page, err := b.page(body)
		if err != nil {
			return err
		}
		if err := add(importfile.Line{Kind: "revision", Element: "e-" + it.id, Number: 1, Title: it.title, Author: b.userRef(it.creator), At: at,
			Lang: strings.ReplaceAll(it.lang, "_", "-"), Body: page}); err != nil {
			return err
		}
		for _, c := range x.All("wp:comment") {
			switch typ := strings.TrimSpace(c.Get("wp:comment_type")); {
			case typ != "" && typ != "comment":
				pings++
			case strings.TrimSpace(c.Get("wp:comment_approved")) != "1":
				unapproved++
			default:
				// of a visitor only the name is carried over: no address,
				// no site, no network address
				k := comment{id: strings.TrimSpace(c.Get("wp:comment_id")), parent: strings.TrimSpace(c.Get("wp:comment_parent")), item: it.id,
					author: b.byUID[strings.TrimSpace(c.Get("wp:comment_user_id"))], at: moment(c.Get("wp:comment_date_gmt"), c.Get("wp:comment_date")),
					body: b.conv.convert(c.Get("wp:comment_content"))}
				if k.author == "" {
					k.name = strings.TrimSpace(c.Get("wp:comment_author"))
					b.questions["comments_of_visitors"] = true
				}
				if itemID.MatchString(k.id) {
					comments = append(comments, k)
				}
			}
		}
		return nil
	}); err != nil {
		return err
	}
	if unapproved > 0 {
		b.conv.losses["comment that was not approved (not carried over)"] += unapproved
	}
	if pings > 0 {
		b.conv.losses["pingback or trackback (not carried over)"] += pings
	}
	// files of the media library
	for _, it := range s.items {
		if it.typ != "attachment" {
			continue
		}
		if !b.hasFile[it.id] {
			b.skip("attachment", it.id, "the file is not in the export (the export names only its address)")
			continue
		}
		zf := b.e.upload(it.attachment)
		rc, err := zf.Open()
		if err != nil {
			return err
		}
		sum, size, err := w.AddFile(io.LimitReader(rc, maxUploadBytes+1))
		_ = rc.Close()
		if err != nil {
			return err
		}
		if size > maxUploadBytes {
			return fmt.Errorf("a file of the media library is larger than the limit of %d bytes", int64(maxUploadBytes))
		}
		owner := mediaRef
		if b.isElement[it.parent] {
			owner = "e-" + it.parent
		} else if user := b.fileUser["f-"+it.id]; user != "" {
			// it belongs to no post: it goes to the post that shows it
			owner = "e-" + user
		}
		name := path.Base(fileAddress(it.attachment))
		if err := add(importfile.Line{Kind: "file", Ref: "f-" + it.id, Element: owner, Name: name, MediaType: mime.TypeByExtension(path.Ext(name)),
			Description: it.meta["_wp_attachment_image_alt"],
			Versions:    []importfile.FileVersion{{Number: 1, SHA256: sum, Bytes: size, Author: b.userRef(it.creator), At: it.date}},
			Source:      &importfile.Source{Kind: "attachment", ID: it.id, Title: it.title}}); err != nil {
			return err
		}
	}
	// comments, a comment after the one it answers
	sort.SliceStable(comments, func(i, j int) bool {
		return len(comments[i].id) < len(comments[j].id) || len(comments[i].id) == len(comments[j].id) && comments[i].id < comments[j].id
	})
	done := map[string]bool{}
	for _, k := range comments {
		if done[k.id] {
			continue
		}
		done[k.id] = true
		body, err := importfile.CommentBody(htmltidy.Fragment(k.body))
		if body == nil {
			return err
		}
		if err != nil {
			b.conv.losses[importfile.LossCommentChanged]++
			htmltidy.CountChange(b.conv.losses, err)
		}
		l := importfile.Line{Kind: "comment", Ref: "k-" + k.id, Element: "e-" + k.item, Author: k.author, AuthorName: k.name, At: k.at, Body: body}
		// a comment that names itself as the one it answers stands alone
		if k.parent != k.id && done[k.parent] {
			l.Parent = "k-" + k.parent
		}
		if err := add(l); err != nil {
			return err
		}
	}
	// the events of events plugins, in calendars
	if err := b.events(add); err != nil {
		return err
	}
	// the entries of the menus, as links of the navigation of the site
	for _, it := range s.ofType("nav_menu_item") {
		l := importfile.Line{Kind: "shortcut", Category: rootRef, Title: it.title, Position: it.order}
		target := s.byID[it.meta["_menu_item_object_id"]]
		switch {
		case it.restricted != "":
			// Security: an entry some roles saw only is no link for everybody
			b.skip("menu entry", it.id, "a plugin limits who sees the entry; it is not carried over as a link for everybody")
			continue
		case it.meta["_menu_item_type"] == "post_type" && target != nil && b.isElement[target.id]:
			l.To = "e-" + target.id
			if l.Title == "" {
				l.Title = target.title
			}
		case it.meta["_menu_item_type"] == "custom" && safeURL(it.meta["_menu_item_url"]):
			if ref := b.link(it.meta["_menu_item_url"]); ref != "" {
				l.To = strings.TrimPrefix(ref, importfile.RefPrefix+"ref/")
			} else {
				l.URL = it.meta["_menu_item_url"]
			}
		default:
			b.skip("menu entry", it.id, "the entry points to a list of the old site (a category, a tag) or to something that is not imported")
			continue
		}
		b.conv.needs["kind:shortcut"] = true
		b.conv.losses["structure of a menu (its name, entries below entries)"]++
		if err := add(l); err != nil {
			return err
		}
	}
	// the old addresses
	for _, it := range s.items {
		if !b.isElement[it.id] {
			continue
		}
		if key, _, ok := s.addressKey(it.link); ok && key != "" {
			if err := add(importfile.Line{Kind: "redirect", To: "e-" + it.id, Source: &importfile.Source{Kind: it.typ, ID: it.id, Path: key}}); err != nil {
				return err
			}
		}
	}
	// redirects people kept by hand on the old site (from the tables of
	// the database): only from one address of the old site to something
	// that arrives, never to an address outside
	if b.e.db != nil {
		taken := map[string]bool{}
		for _, it := range s.items {
			if key, _, ok := s.addressKey(it.link); ok && b.isElement[it.id] {
				taken[key] = true
			}
		}
		for i, h := range b.e.db.redirects {
			if !h.plain {
				b.conv.lose("redirect of the old site that is not carried over: " + h.why)
				continue
			}
			from, _, ok := s.addressKey(h.from)
			target, _, ok2 := s.addressKey(h.to)
			to := b.paths[target]
			switch {
			case !ok || from == "" || taken[from]:
				b.conv.lose("redirect of the old site that is not carried over: its address is the address of a post, or is not an address of the site")
			case !ok2 || to == "":
				b.conv.lose("redirect of the old site that is not carried over: its target is outside the site or does not arrive")
			default:
				taken[from] = true
				if err := add(importfile.Line{Kind: "redirect", To: to, Source: &importfile.Source{Kind: "redirect", ID: strconv.Itoa(i + 1), Path: from}}); err != nil {
					return err
				}
			}
		}
	}
	// everything else, with the reason
	for _, it := range s.items {
		switch {
		case b.isElement[it.id] || b.forms[it.id] != nil || it.typ == "attachment" || it.typ == "nav_menu_item":
		case it.carried():
			b.skip(it.typ, it.id, "state "+identifier(it.status)+" is not carried over")
		case it.typ == "wp_block":
			b.skip(it.typ, it.id, "a block shared by several posts: its content is copied into every post that uses it")
		default:
			if p := b.cat.types[it.typ]; p != nil {
				b.skip(it.typ, it.id, "belongs to the plugin "+p.ID+" ("+p.State+"): "+p.Export)
			} else {
				b.skip(it.typ, it.id, "items of this type have no counterpart yet")
			}
		}
	}
	for _, l := range b.skipped {
		if err := add(l); err != nil {
			return err
		}
	}
	return nil
}

// page is the converted HTML of a page as the wiki stores it (Markdown,
// importfile.PageBody). What the wiki would change in it is counted as a
// loss (the kind only, never the content).
func (b *builder) page(html string) (*importfile.Body, error) {
	body, err := importfile.PageBody(htmltidy.Fragment(html))
	if body == nil {
		return nil, err
	}
	if err != nil {
		b.conv.losses[importfile.LossPageChanged]++
		htmltidy.CountChange(b.conv.losses, err)
	}
	return body, nil
}
