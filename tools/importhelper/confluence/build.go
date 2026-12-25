package confluence

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/importfile"
	"github.com/mtsonline/enterprisewiki/tools/importhelper/capabilities"
	"github.com/mtsonline/enterprisewiki/tools/importhelper/htmltidy"
	"github.com/mtsonline/enterprisewiki/tools/importhelper/xmlscan"
)

// Build writes the import file for an XML export (see package importfile
// and the documentation of the format). It reads the export twice: first
// everything but the bodies, to know the tree of pages and the targets of
// links, then the bodies, which it converts and keeps in a temporary file
// next to the result until their place in the file comes.
//
// What has no place in the wiki is not dropped: it travels as the block
// import-missing or as a line of the kind "skipped", and the manifest
// counts it under losses.

// BuildResult says what the import file holds.
type BuildResult struct {
	Manifest *importfile.Manifest
	SHA256   string // of the whole file; to be given to the import
	Bytes    int64
	// Statuses of an app whose colours live in tables outside the pages:
	// how many the pages hold (all versions) and how many got their
	// colours from such tables.
	Statuses, StatusesColoured int
}

// ErrBlocked is returned when the report says that the wiki does not cover
// the export and gaps were not allowed.
var ErrBlocked = errors.New("the wiki does not cover everything in this export; see the report, or allow gaps to write the file with what is missing marked in it")

type bContent struct {
	id, class, title, status, orig, parent, space string
	creator, modifier, created, modified, comment string
	version, position                             int
	hasPosition                                   bool
	// attachments
	container, media string
}

type bSpace struct{ id, key, name, home, status, kind string }

type bUser struct{ ref, name, display, email string }

// bPerm is one permission in a space. unknown says why its subject cannot
// be named; such a permission is never granted.
type bPerm struct{ space, kind, group, user, all, unknown string }

// bAssignment gives a role of the Cloud variant to a person or a group in
// a space.
type bAssignment struct{ id, space, role, kind, principal, group string }

type bRestriction struct{ set, kind, user, group string }

// bMark is something a person attached to content for themselves: a
// watch, a favourite or a like.
type bMark struct{ kind, content, space, user, label, at string }

type bodyAt struct {
	off, n int64
	lang   string // "" = the page names no language
}

type builder struct {
	e    *Export
	wiki *capabilities.List
	conv *converter
	loc  *time.Location

	content    map[string]*bContent // every version of pages, posts, comments, attachments
	spaces     map[string]*bSpace
	users      map[string]*bUser // by ref
	userByKey  map[string]string // key or name -> ref
	labels     map[string][2]string
	labelOf    map[string][]string // content id -> label ids
	labelOwner map[string]string   // label id -> name of its owner (personal labels)
	descSpace  map[string]string   // description of a space -> space
	perms      []bPerm
	roles      map[string]string   // role of the Cloud variant -> name
	rolePerms  map[string][]string // role -> permissions
	assigned   []bAssignment
	extGroups  map[string]string // id of a group in the directory of the Cloud -> name
	plugins    pluginData        // from the tables of plugins, see plugindata.go
	// kinds of calendars written, for the questions of the manifest
	calendarKinds map[string]bool
	sets          map[string][2]string // restriction set -> owner, kind
	restr         []bRestriction
	groups        map[string]bool
	members       map[string][]string // group name -> user names
	iUsers        map[string]string   // internal user id -> name
	iGroups       map[string]string
	templates     []*Node
	marks         []bMark
	fileStore     map[string]string                // attachment version -> name of its file in newer exports
	mediaType     map[string]string                // attachment -> media type from its properties
	pageProps     map[string][]importfile.Property // current page -> properties found in its body
	pageForms     map[string][]formDef             // current page -> forms found in its body
	props         map[string][2]string             // content property id -> name, value
	propsOf       map[string][]string              // comment id -> ids of its properties

	// derived
	pageCat  map[string]string // current page -> category it lies in
	ownCat   map[string]string // current page with children (or home page) -> its category
	titles   map[[2]string]string
	posts    map[[2]string]string // space key, title -> blog post
	blogs    map[string]bool      // spaces with blog posts
	files    map[[2]string]string
	curSpace string
	curPage  string

	spool  *os.File
	spoolN int64
	bodies map[string][]bodyAt // content id -> converted body, one per language

	skipped []importfile.Line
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
	mapping, err := LoadMapping()
	if err != nil {
		return nil, err
	}
	b := &builder{e: e, wiki: wiki, loc: time.UTC,
		content: map[string]*bContent{}, spaces: map[string]*bSpace{}, users: map[string]*bUser{}, userByKey: map[string]string{},
		labels: map[string][2]string{}, labelOf: map[string][]string{}, labelOwner: map[string]string{}, descSpace: map[string]string{}, sets: map[string][2]string{}, roles: map[string]string{}, rolePerms: map[string][]string{}, extGroups: map[string]string{}, calendarKinds: map[string]bool{},
		plugins: pluginData{props: map[string]map[string]string{}, shownIn: map[string][]string{}, invited: map[string][]string{}, excluded: map[string][]string{}}, groups: map[string]bool{},
		members: map[string][]string{}, iUsers: map[string]string{}, iGroups: map[string]string{}, bodies: map[string][]bodyAt{}, fileStore: map[string]string{}, mediaType: map[string]string{},
		pageProps: map[string][]importfile.Property{}, pageForms: map[string][]formDef{}, props: map[string][2]string{}, propsOf: map[string][]string{}}
	b.conv = newConverter(wiki, mapping, b)
	source := map[string]string{"system": "confluence", "format": e.Format(), "timezone": "UTC"}
	lines, err := e.readDescriptor()
	if err != nil {
		return nil, err
	}
	for _, l := range lines {
		if l.Comment {
			continue
		}
		if l.Key == "timezoneId" {
			if loc, err := time.LoadLocation(l.Value); err == nil {
				b.loc, source["timezone"] = loc, l.Value
			}
		}
		if descriptorStructural(l.Key, l.Value) && !strings.HasPrefix(l.Key, "ao.") {
			source[l.Key] = l.Value
		}
	}

	// both formats hold the same objects: as XML, or as rows of tables
	ignore := func(xmlscan.Token) error { return nil }
	each := func(bodies bool, object func(*Node) error) error {
		if e.Format() == "csv" {
			return e.tableObjects(bodies, object)
		}
		_, err := e.stream(ignore, object)
		return err
	}
	if err := each(false, b.collect); err != nil {
		return nil, err
	}
	// the tables of plugins: those of the export itself, then those the
	// operator put next to it, which hold data of the whole system
	if err := e.exportRows(b.pluginRow); err != nil {
		return nil, err
	}
	b.plugins.outside = true
	if err := e.extraRows(b.pluginRow); err != nil {
		return nil, err
	}
	if err := e.sqlRows(b.pluginRow); err != nil {
		return nil, err
	}
	b.plugins.outside = false
	b.settlePlugins()
	for table := range b.plugins.statuses.unread {
		// the table is there, but not in the form this program knows:
		// say so with the names of its columns instead of guessing
		b.conv.lose("table " + table + " of statuses without readable name and colour columns (columns: " + strings.Join(b.plugins.statuses.columns[table], ", ") + ")")
	}
	b.tree()
	// #nosec G304 -- next to the import file
	if b.spool, err = os.OpenFile(out+".bodies.tmp", os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600); err != nil {
		return nil, err
	}
	defer func() {
		_ = b.spool.Close()
		_ = os.Remove(b.spool.Name())
	}()
	if err := each(true, b.convertBody); err != nil {
		return nil, err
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
		Tool:      importfile.Tool{Name: ToolName, Version: ToolVersion},
		Source:    source,
		Wiki:      importfile.Wiki{Capabilities: capabilities.Version(), Mapping: mapping.Version},
		Needs:     []string{"type:core.html"},
		Questions: []string{"target", "users", "permissions"},
	}
	for need := range b.conv.needs {
		m.Needs = append(m.Needs, need)
	}
	if b.conv.rawHTML {
		m.Questions = append(m.Questions, "raw_html")
	}
	if b.conv.icons {
		m.Questions = append(m.Questions, "icons")
	}
	if b.conv.anchors {
		m.Questions = append(m.Questions, "inline_comments")
	}
	for _, forms := range b.pageForms {
		for _, f := range forms {
			if f.mail {
				m.Questions = appendOnce(m.Questions, "form_mail")
			}
		}
	}
	// calendars need a decision where they go; one that follows an address
	// outside must never be subscribed to without asking (the address can
	// hold a secret, and the wiki would call it)
	if len(b.calendarKinds) > 0 {
		m.Questions = append(m.Questions, "calendars")
	}
	if b.calendarKinds["subscription"] {
		m.Questions = append(m.Questions, "calendar_subscriptions")
	}
	for _, c := range b.content {
		if c.orig == "" && c.class == "Page" && c.status == "draft" {
			m.Questions = appendOnce(m.Questions, "drafts")
		}
		if c.orig == "" && c.class == "Page" && c.status == "deleted" {
			m.Questions = appendOnce(m.Questions, "trash")
		}
	}
	for what, n := range b.conv.losses {
		m.Losses = append(m.Losses, importfile.Loss{What: what, Count: n})
	}
	sort.Slice(m.Losses, func(i, j int) bool { return m.Losses[i].What < m.Losses[j].What })
	report, err := json.MarshalIndent(rep, "", " ")
	if err != nil {
		w.Abort()
		return nil, err
	}
	if err := w.Close(m, report); err != nil {
		return nil, err
	}
	// the finished file is read again as the wiki will read it
	if _, err := importfile.Verify(out, 64<<20); err != nil {
		_ = os.Remove(out)
		return nil, fmt.Errorf("the import file failed its own check and was removed: %w", err)
	}
	sum, size, err := fileSum(out)
	if err != nil {
		return nil, err
	}
	return &BuildResult{Manifest: m, SHA256: sum, Bytes: size, Statuses: b.conv.statusSeen, StatusesColoured: b.conv.statusColoured}, nil
}

func appendOnce(list []string, s string) []string {
	for _, v := range list {
		if v == s {
			return list
		}
	}
	return append(list, s)
}

func fileSum(path string) (string, int64, error) {
	f, err := os.Open(path) // #nosec G304 -- the file just written
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := f.WriteTo(h)
	return hex.EncodeToString(h.Sum(nil)), n, err
}

func shortHash(s string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(s)))
	return hex.EncodeToString(sum[:8])
}

// userRef returns the ref of a person given by key (newer exports) or by
// name (older ones); people the export only mentions get a line as well.
func (b *builder) userRef(key, name string) string {
	id := key
	if id == "" {
		id = name
	}
	if id == "" {
		return ""
	}
	if ref, ok := b.userByKey[id]; ok {
		return ref
	}
	ref := "u-" + shortHash(id)
	b.userByKey[id] = ref
	b.users[ref] = &bUser{ref: ref, name: name}
	return ref
}

// person reads who created or changed an object.
func (b *builder) person(n *Node, ref, name string) string {
	_, key := n.Ref(ref)
	return b.userRef(key, n.Prop(name))
}

func atoi(s string) (int, bool) {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	return n, err == nil
}

// collect reads everything but the bodies.
func (b *builder) collect(n *Node) error {
	class := n.Attr("class")
	id := n.ID()
	switch class {
	case "Space":
		_, home := n.Ref("homePage")
		b.spaces[id] = &bSpace{id: id, key: n.Prop("key"), name: n.Prop("name"), home: home, status: n.Prop("spaceStatus"), kind: n.Prop("spaceType")}
	case "ConfluenceUserImpl":
		ref := b.userRef(id, n.Prop("name"))
		u := b.users[ref]
		u.name, u.email = n.Prop("name"), n.Prop("email")
		if u.name != "" {
			b.userByKey[u.name] = ref
		}
	case "InternalUser":
		b.iUsers[id] = n.Prop("name")
		ref := b.userRef("", n.Prop("name"))
		if u := b.users[ref]; u != nil {
			u.display = n.Prop("displayName")
			if u.email == "" {
				u.email = n.Prop("emailAddress")
			}
		}
	case "InternalGroup":
		b.iGroups[id] = n.Prop("name")
		b.groups[n.Prop("name")] = true
	case "HibernateMembership":
		_, g := n.Ref("parentGroup")
		_, u := n.Ref("userMember")
		b.members[g] = append(b.members[g], u) // ids; resolved when writing
	case "Label":
		b.labels[id] = [2]string{n.Prop("name"), n.Prop("namespace")}
		if owner := n.Prop("owner"); owner != "" {
			b.labelOwner[id] = owner
			b.userRef("", owner)
		}
	case "SpaceDescription":
		if _, space := n.Ref("space"); space != "" {
			b.descSpace[id] = space
		}
	case "Labelling":
		_, label := n.Ref("label")
		_, content := n.Ref("content")
		b.labelOf[content] = append(b.labelOf[content], label)
		// a personal label "favourite" marks a favourite of its owner
		owner := b.person(n, "owningUser", "user")
		b.marks = append(b.marks, bMark{kind: "favorite", content: content, user: owner, label: label, at: n.Prop("creationDate")})
	case "Notification":
		_, content := n.Ref("content")
		_, space := n.Ref("space")
		b.marks = append(b.marks, bMark{kind: "watch", content: content, space: space, user: b.person(n, "receiver", "userName"), at: n.Prop("creationDate")})
	case "LikeEntity":
		_, content := n.Ref("content")
		b.marks = append(b.marks, bMark{kind: "like", content: content, user: b.person(n, "user", "username"), at: n.Prop("creationDate")})
	case "SpacePermission":
		_, space := n.Ref("space")
		_, user := n.Ref("userSubject")
		p := bPerm{space: space, kind: n.Prop("type"), group: n.Prop("group"), user: user, all: n.Prop("allUsersSubject")}
		// a person the export only names here still gets a line
		if p.user != "" {
			b.userRef(p.user, "")
		} else if p.user = n.Prop("userName"); p.user != "" {
			b.userRef("", p.user)
		}
		if p.group != "" {
			b.groups[p.group] = true
			if ext := n.Prop("externalGroup"); ext != "" {
				b.extGroups[ext] = p.group
			}
		}
		// Security: a permission that is switched off grants nothing, and
		// neither does one whose subject the export does not name. Only
		// the XML format writes the permission of visitors without a
		// subject; a row of a table without one is not read as "everyone".
		if off := strings.ToLower(n.Prop("active")); off == "f" || off == "false" || off == "0" {
			b.skip("permission", id, p.kind, "the permission is switched off in the source")
			return nil
		}
		if p.group == "" && p.user == "" && p.all == "" {
			if n.Attr("package") == "table" {
				p.unknown = "the permission names no subject"
				if n.Prop("externalGroup") != "" {
					p.unknown = "the permission names a group only by an id of the directory"
				}
			} else {
				// a subject that is there but could not be read must not
				// turn the permission into one for visitors
				for _, name := range []string{"userSubject", "userName", "group", "allUsersSubject"} {
					if c := n.Child("property", name); c != nil {
						if v, _ := c.Value(); v != "" || !c.Leaf() {
							p.unknown = "the permission names a subject that cannot be read"
						}
					}
				}
			}
		}
		b.perms = append(b.perms, p)
	case "SpaceRole":
		if n.Prop("deleted") == "" {
			name := n.Prop("name")
			if name == "" {
				name = n.Prop("tag")
			}
			b.roles[id] = name
		}
	case "SpaceRolePermission":
		if n.Prop("deleted") == "" {
			b.rolePerms[n.Prop("role")] = append(b.rolePerms[n.Prop("role")], n.Prop("permission"))
		}
	case "SpaceRoleAssignment":
		if n.Prop("deleted") == "" {
			_, space := n.Ref("space")
			a := bAssignment{id: id, space: space, role: n.Prop("role"), kind: strings.ToUpper(n.Prop("principalType")), principal: n.Prop("principal"), group: n.Prop("group")}
			if a.kind == "GROUP" && a.group != "" {
				b.groups[a.group] = true
			}
			b.assigned = append(b.assigned, a)
		}
	case "ContentPermissionSet":
		_, owner := n.Ref("owningContent")
		b.sets[id] = [2]string{owner, n.Prop("type")}
	case "ContentPermission":
		_, set := n.Ref("owningSet")
		_, user := n.Ref("userSubject")
		r := bRestriction{set: set, kind: n.Prop("type"), user: user, group: n.Prop("groupName")}
		if r.user != "" {
			b.userRef(r.user, "")
		} else if r.user = n.Prop("userName"); r.user != "" {
			b.userRef("", r.user)
		}
		if r.group != "" {
			b.groups[r.group] = true
		}
		b.restr = append(b.restr, r)
	case "PageTemplate":
		b.templates = append(b.templates, n)
	case "ContentProperty":
		switch name := n.Prop("name"); name {
		case "FILESTORE_ID", "MEDIA_TYPE":
			// newer exports name the file and the media type of an
			// attachment in properties of the attachment
			if _, owner := n.Ref("content"); owner != "" {
				if name == "FILESTORE_ID" {
					b.fileStore[owner] = n.Prop("stringValue")
				} else {
					b.mediaType[owner] = n.Prop("stringValue")
				}
			}
		case "inline-comment", "inline-marker-ref", "inline-original-selection", "status":
			b.props[id] = [2]string{name, n.Prop("stringValue")}
			if _, owner := n.Ref("content"); owner != "" {
				b.propsOf[owner] = append(b.propsOf[owner], id)
			}
		}
	case "Page", "BlogPost", "Comment", "Attachment":
		// the Cloud variant keeps the unpublished changes of a page as a
		// row of its own that points to the page: not a version of it
		if _, orig := n.Ref("originalVersion"); orig != "" && n.Prop("contentStatus") == "draft" {
			b.skip("unpublished changes", id, "", "changes to a page that were never published are not carried over")
			return nil
		}
		c := &bContent{id: id, class: class, title: n.Prop("title"), status: n.Prop("contentStatus"), comment: n.Prop("versionComment"),
			created: n.Prop("creationDate"), modified: n.Prop("lastModificationDate")}
		if _, c.orig = n.Ref("originalVersion"); c.orig == "" {
			c.orig = n.Prop("originalVersionId")
		}
		_, c.parent = n.Ref("parent")
		_, c.space = n.Ref("space")
		c.creator = b.person(n, "creator", "creatorName")
		c.modifier = b.person(n, "lastModifier", "lastModifierName")
		c.version, _ = atoi(n.Prop("version"))
		if c.version == 0 {
			c.version, _ = atoi(n.Prop("attachmentVersion"))
		}
		c.position, c.hasPosition = atoi(n.Prop("position"))
		if _, c.container = n.Ref("containerContent"); c.container == "" {
			_, c.container = n.Ref("content")
		}
		if class == "Comment" {
			// newer exports list the properties of a comment inside it
			if col := n.Child("collection", "contentProperties"); col != nil {
				for _, k := range col.Kids {
					if k.Node != nil {
						b.propsOf[id] = append(b.propsOf[id], k.Node.ID())
					}
				}
			}
		}
		if class == "Attachment" {
			if c.title == "" {
				c.title = n.Prop("fileName")
			}
			c.media = n.Prop("mediaType") + n.Prop("contentType")
			if c.comment == "" {
				c.comment = n.Prop("comment")
			}
		}
		b.content[id] = c
	}
	return nil
}

func (b *builder) stable(id string) string {
	if c := b.content[id]; c != nil && c.orig != "" {
		return c.orig
	}
	return id
}

func current(c *bContent) bool { return c.orig == "" && (c.status == "current" || c.status == "") }

// tree turns the tree of pages into categories and elements: a space is a
// category, a page with child pages is a category with the page as its
// start page, every other page lies in the category of its parent. The
// home page of a space is the start page of the category of the space.
func (b *builder) tree() {
	b.pageCat, b.ownCat = map[string]string{}, map[string]string{}
	b.titles, b.files = map[[2]string]string{}, map[[2]string]string{}
	children := map[string]int{}
	for _, c := range b.content {
		if c.class == "Page" && current(c) {
			if p := b.content[c.parent]; p != nil && p.class == "Page" && current(p) {
				children[c.parent]++
			}
		}
	}
	home := map[string]bool{}
	for _, s := range b.spaces {
		home[s.home] = true
	}
	for id, c := range b.content {
		if c.class != "Page" || !current(c) {
			continue
		}
		switch {
		case home[id]:
			b.ownCat[id] = "c-s" + c.space
		case children[id] > 0:
			b.ownCat[id] = "c-p" + id
		}
	}
	for id, c := range b.content {
		if c.class != "Page" || c.orig != "" {
			continue
		}
		cat := "c-s" + c.space
		switch {
		case b.ownCat[id] != "":
			cat = b.ownCat[id]
		case current(c) && b.ownCat[c.parent] != "":
			cat = b.ownCat[c.parent]
		}
		b.pageCat[id] = cat
		if current(c) {
			key := ""
			if s := b.spaces[c.space]; s != nil {
				key = s.key
			}
			b.titles[[2]string{strings.ToLower(key), strings.ToLower(c.title)}] = "e-" + id
		}
	}
	// the blog of a space becomes a category of its own below the space
	b.posts = map[[2]string]string{}
	b.blogs = map[string]bool{}
	for id, c := range b.content {
		if c.class != "BlogPost" || c.orig != "" {
			continue
		}
		b.pageCat[id] = "c-b" + c.space
		b.blogs[c.space] = true
		if s := b.spaces[c.space]; s != nil && current(c) {
			b.posts[[2]string{strings.ToLower(s.key), strings.ToLower(c.title)}] = "e-" + id
		}
	}
	for id, c := range b.content {
		if c.class == "Attachment" && current(c) && b.pageCat[b.stable(c.container)] != "" {
			b.files[[2]string{b.stable(c.container), strings.ToLower(c.title)}] = "f-" + id
		}
	}
}

// resolver: the targets of links inside the export
func (b *builder) page(space, title string) string {
	if space == "" {
		space = b.curSpace
	}
	return b.titles[[2]string{strings.ToLower(space), strings.ToLower(title)}]
}

func (b *builder) byID(id string) string {
	id = b.stable(id)
	c := b.content[id]
	if c == nil || !current(c) || (c.class != "Page" && c.class != "BlogPost") || b.pageCat[id] == "" {
		return ""
	}
	return "e-" + id
}

func (b *builder) statusColours(macroID, text string) (background, colour string, outline bool) {
	l, why := b.plugins.statuses.look(macroID, text)
	if why != statusFound && why != statusNoTables && b.conv != nil {
		b.conv.lose(why)
	}
	return l.background, l.text, l.background != "" && b.plugins.statuses.outline[macroID]
}

func (b *builder) post(space, title string) string {
	if space == "" {
		space = b.curSpace
	}
	return b.posts[[2]string{strings.ToLower(space), strings.ToLower(title)}]
}

func (b *builder) blog(space string) string {
	if space == "" {
		space = b.curSpace
	}
	for id, s := range b.spaces {
		if strings.EqualFold(s.key, space) && b.blogs[id] {
			return "c-b" + id
		}
	}
	return ""
}

func (b *builder) file(pageRef, name string) string {
	page := b.curPage
	if pageRef != "" {
		page = strings.TrimPrefix(pageRef, "e-")
	}
	return b.files[[2]string{page, strings.ToLower(name)}]
}

func (b *builder) user(key, name string) string { return b.userRef(key, name) }

func (b *builder) space(key string) string {
	for _, s := range b.spaces {
		if strings.EqualFold(s.key, key) {
			return "c-s" + s.id
		}
	}
	return ""
}

func (b *builder) categoryOf(space, title string) string {
	id := b.curPage
	if title != "" {
		id = strings.TrimPrefix(b.page(space, title), "e-")
	}
	if cat := b.ownCat[id]; cat != "" {
		return cat
	}
	return b.pageCat[id]
}

func (b *builder) ownCategory(pageRef string) string {
	id := b.curPage
	if pageRef != "" {
		id = strings.TrimPrefix(pageRef, "e-")
	}
	return b.ownCat[id]
}

func (b *builder) categoryIn(pageRef string) string {
	return b.pageCat[strings.TrimPrefix(pageRef, "e-")]
}

func (b *builder) parentCategory() string {
	c := b.content[b.curPage]
	if c == nil {
		return ""
	}
	if own := b.ownCat[b.stable(c.parent)]; c.parent != "" && own != "" {
		return own
	}
	if b.spaces[c.space] != nil {
		return "c-s" + c.space
	}
	return ""
}

func (b *builder) current() string {
	if b.pageCat[b.curPage] == "" {
		return ""
	}
	return "e-" + b.curPage
}

func (b *builder) currentSpace() string { return b.curSpace }

func (b *builder) spaceKeys() []string {
	keys := make([]string, 0, len(b.spaces))
	for _, s := range b.spaces {
		keys = append(keys, s.key)
	}
	sort.Strings(keys)
	return keys
}

// convertBody converts the body of a page version or a comment and keeps
// it in the temporary file.
func (b *builder) convertBody(n *Node) error {
	if n.Attr("class") != "BodyContent" {
		return nil
	}
	_, owner := n.Ref("content")
	c := b.content[owner]
	if c == nil || c.class == "Attachment" {
		return nil
	}
	// the page a body belongs to decides what "this space" and "this page" mean
	page := b.stable(owner)
	if c.class == "Comment" {
		page = b.stable(c.container)
	}
	b.curPage, b.curSpace = page, ""
	if p := b.content[page]; p != nil {
		if s := b.spaces[p.space]; s != nil {
			b.curSpace = s.key
		}
	}
	text := n.Prop("body")
	if n.Prop("bodyType") != "2" {
		if blank(text) {
			return nil
		}
		// the old wiki markup becomes the storage format first
		text = wikiToStorage(text)
		b.conv.lose("body in the old wiki markup (converted; please compare such pages with the source)")
	}
	var out []langBody
	if c.class == "Comment" {
		html, err := b.conv.convert(text)
		if err != nil {
			return err
		}
		out = []langBody{{"", html}}
	} else {
		var err error
		// the forms of the current version of a page become elements
		b.conv.props, b.conv.forms, b.conv.formPrefix = nil, nil, ""
		if c.orig == "" && current(c) && (c.class == "Page" || c.class == "BlogPost") {
			b.conv.formPrefix = owner
		}
		if out, err = b.conv.convertPage(text); err != nil {
			return err
		}
		if len(b.conv.forms) > 0 {
			b.pageForms[owner] = b.conv.forms
		}
		b.conv.formPrefix = ""
		// the properties of an element are those of its current version
		if c.class == "Page" && c.orig == "" {
			b.pageProps[owner] = b.conv.props
		}
	}
	for _, lb := range out {
		nw, err := b.spool.WriteString(lb.html)
		if err != nil {
			return err
		}
		b.bodies[owner] = append(b.bodies[owner], bodyAt{off: b.spoolN, n: int64(nw), lang: lb.lang})
		b.spoolN += int64(nw)
	}
	return nil
}

// readBodies returns the converted bodies of a version or a comment, one
// per language; something without a body has one empty body.
func (b *builder) readBodies(id string) ([]langBody, error) {
	if len(b.bodies[id]) == 0 {
		return []langBody{{}}, nil
	}
	var out []langBody
	for _, at := range b.bodies[id] {
		buf := make([]byte, at.n)
		if _, err := b.spool.ReadAt(buf, at.off); err != nil && at.n > 0 {
			return nil, err
		}
		out = append(out, langBody{at.lang, string(buf)})
	}
	return out, nil
}

func (b *builder) body(id string) (*importfile.Body, error) {
	bodies, err := b.readBodies(id)
	if err != nil {
		return nil, err
	}
	body, err := importfile.CommentBody(htmltidy.Fragment(bodies[0].html))
	if body == nil {
		return nil, err
	}
	if err != nil {
		b.conv.losses[importfile.LossCommentChanged]++
		htmltidy.CountChange(b.conv.losses, err)
		htmltidy.CountContext(b.conv.losses, htmltidy.Fragment(bodies[0].html), err)
	}
	return body, nil
}

var tableTime = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2})(?:\.\d+)?(\+00(?::?00)?|Z)?$`)

// when turns a date of the export into UTC.
func (b *builder) when(s string) string {
	// the tables write a time zone and more or fewer digits of the second
	if m := tableTime.FindStringSubmatch(s); m != nil {
		loc := b.loc
		if m[2] != "" {
			loc = time.UTC // "+00": the tables are written in UTC
		}
		if t, err := time.ParseInLocation("2006-01-02 15:04:05", m[1], loc); err == nil {
			return t.UTC().Format(time.RFC3339)
		}
	}
	for _, layout := range []string{"2006-01-02 15:04:05.000", "2006-01-02 15:04:05", "2006-01-02"} {
		if t, err := time.ParseInLocation(layout, s, b.loc); err == nil {
			return t.UTC().Format(time.RFC3339)
		}
	}
	return ""
}

// rolePermissions turns the roles of the Cloud variant into permissions:
// every assignment gives its subject the permissions of the role.
//
// Security: only a person or a group the export names gets them. Any
// other subject (a class of users, an app, a team) and any role the export
// does not describe is written down as skipped and grants nothing.
func (b *builder) rolePermissions() {
	for _, a := range b.assigned {
		if b.spaces[a.space] == nil {
			continue
		}
		p := bPerm{space: a.space}
		role, known := b.roles[a.role]
		switch {
		case !known:
			p.unknown = "the role of the assignment is not in the export"
		case a.kind == "USER":
			if _, ok := b.userByKey[a.principal]; ok {
				p.user = a.principal
			} else {
				p.unknown = "the role is assigned to a person the export does not name"
			}
		case a.kind == "GROUP":
			if p.group = a.group; p.group == "" {
				p.group = b.extGroups[a.principal]
			}
			if p.group == "" {
				p.unknown = "the role is assigned to a group the export names only by an id"
			}
		default:
			p.unknown = "the role is assigned to a kind of subject without a counterpart (" + identifier(kToken, a.kind) + ")"
		}
		if p.unknown != "" {
			b.skip("role assignment", a.id, identifier(kToken, role), p.unknown)
			continue
		}
		for _, kind := range b.rolePerms[a.role] {
			p.kind = kind
			b.perms = append(b.perms, p)
		}
	}
}

func (b *builder) skip(kind, id, title, reason string) {
	b.skipped = append(b.skipped, importfile.Line{Kind: "skipped", Reason: reason, Source: &importfile.Source{Kind: kind, ID: id, Title: title}})
}

func (b *builder) tags(id string) []string {
	var out []string
	for _, l := range b.labelOf[id] {
		label := b.labels[l]
		switch label[1] {
		case "", "global":
			out = appendOnce(out, label[0])
		case "my":
			if label[0] == "favourite" || label[0] == "favorite" {
				continue // written as a line of the kind favorite
			}
			b.conv.lose("personal label (not carried over)")
		default:
			b.conv.lose("label of the kind " + identifier(kToken, label[1]) + " (personal or team labels are not carried over)")
		}
	}
	sort.Strings(out)
	// the wiki takes tags without spaces and signs, and a limited number
	out, renamed, left := importfile.Tags(out)
	if renamed > 0 {
		b.conv.losses["name of a label changed to fit the tags of the wiki (signs the wiki does not take are left out)"] += renamed
	}
	if left > 0 {
		b.conv.losses["label that found no place as a tag (nothing of its name fits, or more than the wiki keeps at one element)"] += left
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// write emits all lines in the order of the format.
func (b *builder) write(w *importfile.Writer) error {
	add := func(l importfile.Line) error { return w.Add(&l) }

	// people and groups
	for _, ref := range sortedKeys(b.users) {
		u := b.users[ref]
		if err := add(importfile.Line{Kind: "user", Ref: ref, Username: u.name, DisplayName: u.display, Email: u.email}); err != nil {
			return err
		}
	}
	groupRef := func(name string) string { return "g-" + shortHash(name) }
	groupID := map[string]string{}
	for id, name := range b.iGroups {
		groupID[name] = id
	}
	// names that only differ in case are one group
	groupLines := map[string]*importfile.Line{}
	for _, name := range sortedKeys(b.groups) {
		if name == "" {
			continue
		}
		l := groupLines[groupRef(name)]
		if l == nil {
			l = &importfile.Line{Kind: "group", Ref: groupRef(name), Name: name}
			groupLines[l.Ref] = l
		}
		for _, uid := range b.members[groupID[name]] {
			if un := b.iUsers[uid]; un != "" {
				l.Members = appendOnce(l.Members, b.userRef("", un))
			}
		}
	}
	for _, ref := range sortedKeys(groupLines) {
		sort.Strings(groupLines[ref].Members)
		if err := add(*groupLines[ref]); err != nil {
			return err
		}
	}

	// categories: spaces, then pages with children, parents first
	for _, id := range sortedKeys(b.spaces) {
		s := b.spaces[id]
		if err := add(importfile.Line{Kind: "category", Ref: "c-s" + id, Title: s.name, Archived: s.status == "ARCHIVED", Personal: s.kind == "personal",
			Source: &importfile.Source{Kind: "space", ID: id, Space: s.key}}); err != nil {
			return err
		}
	}
	for _, id := range sortedKeys(b.blogs) {
		if b.spaces[id] == nil {
			continue
		}
		if err := add(importfile.Line{Kind: "category", Ref: "c-b" + id, Parent: "c-s" + id, Title: "Blog",
			Source: &importfile.Source{Kind: "blog", Space: b.spaces[id].key}}); err != nil {
			return err
		}
	}
	kind := map[string]string{"Page": "page", "BlogPost": "blog post"}
	pages := []*bContent{} // pages and blog posts: both become elements
	for _, c := range b.content {
		if kind[c.class] != "" && c.orig == "" {
			pages = append(pages, c)
		}
	}
	sort.Slice(pages, func(i, j int) bool {
		a, c := pages[i], pages[j]
		if a.hasPosition != c.hasPosition {
			return a.hasPosition
		}
		if a.position != c.position {
			return a.position < c.position
		}
		if a.title != c.title {
			return a.title < c.title
		}
		return a.id < c.id
	})
	position := map[string]int{}
	for _, c := range pages {
		position[c.id] = len(position) + 1
	}
	done := map[string]bool{}
	var category func(c *bContent) error
	category = func(c *bContent) error {
		ref := b.ownCat[c.id]
		if ref == "" || strings.HasPrefix(ref, "c-s") || done[ref] {
			return nil
		}
		done[ref] = true
		parent := "c-s" + c.space
		if p := b.content[c.parent]; p != nil && b.ownCat[c.parent] != "" {
			if err := category(p); err != nil {
				return err
			}
			parent = b.ownCat[c.parent]
		}
		return add(importfile.Line{Kind: "category", Ref: ref, Parent: parent, Title: c.title, Position: position[c.id],
			Source: &importfile.Source{Kind: "page", ID: c.id, Title: c.title}})
	}
	for _, c := range pages {
		if b.spaces[c.space] == nil {
			continue
		}
		if err := category(c); err != nil {
			return err
		}
	}

	// elements
	history := map[string][]*bContent{}
	for _, c := range b.content {
		if c.orig != "" {
			history[c.orig] = append(history[c.orig], c)
		}
	}
	isElement := map[string]bool{}
	for _, c := range pages {
		if b.spaces[c.space] == nil {
			b.skip(kind[c.class], c.id, c.title, "the space of the page is not in the export")
			continue
		}
		state := "current"
		switch c.status {
		case "draft":
			state = "draft"
		case "deleted":
			state = "trash"
		}
		key := b.spaces[c.space].key
		// the creator is the one of the oldest version that names one
		first := c
		for _, h := range history[c.id] {
			if h.creator != "" && (first.creator == "" || h.version < first.version) {
				first = h
			}
		}
		isElement[c.id] = true
		if err := add(importfile.Line{Kind: "element", Ref: "e-" + c.id, Category: b.pageCat[c.id], Type: "core.html", StartPage: b.ownCat[c.id] != "",
			State: state, Position: position[c.id], CreatedBy: first.creator, CreatedAt: b.when(c.created), Tags: b.tags(c.id), Properties: b.pageProps[c.id],
			Source: &importfile.Source{Kind: kind[c.class], ID: c.id, Title: c.title, Space: key}}); err != nil {
			return err
		}
	}

	// forms that stood inside pages: form elements next to their page
	for _, id := range sortedKeys(b.pageForms) {
		if !isElement[id] {
			continue
		}
		for _, f := range b.pageForms[id] {
			if err := add(importfile.Line{Kind: "element", Ref: f.ref, Category: b.pageCat[id], Type: "content.forms", State: "current",
				Position: len(position) + 2, Source: &importfile.Source{Kind: "form", ID: id}}); err != nil {
				return err
			}
		}
	}

	// the blog of a space: a blog element of the wiki where the blog was
	// (in the category of the space); it shows the category with the posts
	for _, id := range sortedKeys(b.blogs) {
		if b.spaces[id] == nil {
			continue
		}
		b.conv.needs["type:content.blog"] = true
		if err := add(importfile.Line{Kind: "element", Ref: "e-blog" + id, Category: "c-s" + id, Type: "content.blog", State: "current",
			Position: len(position) + 1, Source: &importfile.Source{Kind: "blog", Space: b.spaces[id].key}}); err != nil {
			return err
		}
	}

	// revisions, oldest first
	for _, id := range sortedKeys(b.pageForms) {
		if !isElement[id] {
			continue
		}
		for _, f := range b.pageForms[id] {
			if err := add(importfile.Line{Kind: "revision", Element: f.ref, Number: 1, Title: f.title,
				Body: &importfile.Body{Format: "config", Source: f.config}}); err != nil {
				return err
			}
		}
	}
	for _, id := range sortedKeys(b.blogs) {
		if b.spaces[id] == nil {
			continue
		}
		config, _ := json.Marshal(map[string]any{"category": importfile.RefPrefix + "ref/c-b" + id, "recursive": false, "order": "created"})
		if err := add(importfile.Line{Kind: "revision", Element: "e-blog" + id, Number: 1, Title: "Blog",
			Body: &importfile.Body{Format: "config", Source: string(config)}}); err != nil {
			return err
		}
	}
	for _, c := range pages {
		if !isElement[c.id] {
			continue
		}
		versions := append([]*bContent{c}, history[c.id]...)
		sort.Slice(versions, func(i, j int) bool {
			if versions[i].version != versions[j].version {
				return versions[i].version < versions[j].version
			}
			return versions[i].modified < versions[j].modified
		})
		for i, v := range versions {
			bodies, err := b.readBodies(v.id)
			if err != nil {
				return err
			}
			author := v.modifier
			if author == "" {
				author = v.creator
			}
			// one line per language of the page
			for _, lb := range bodies {
				body, err := b.pageBody(lb.html)
				if err != nil {
					return err
				}
				if err := add(importfile.Line{Kind: "revision", Element: "e-" + c.id, Number: i + 1, Lang: lb.lang, Title: v.title,
					Body: body, Author: author,
					At: b.when(v.modified), Comment: v.comment, Source: &importfile.Source{Kind: "version", ID: v.id, Title: strconv.Itoa(v.version)}}); err != nil {
					return err
				}
			}
		}
	}

	// files
	fileNames := map[string]string{}
	for _, zf := range b.e.zr.File {
		fileNames[zf.Name] = zf.Name
	}
	isFile := map[string]bool{}
	for _, id := range sortedKeys(b.content) {
		c := b.content[id]
		if c.class != "Attachment" || c.orig != "" {
			continue
		}
		page := b.stable(c.container)
		if !isElement[page] {
			b.skip("attachment", id, c.title, "the attachment does not belong to a page that is imported")
			continue
		}
		if c.media == "" {
			c.media = b.mediaType[id]
		}
		l := importfile.Line{Kind: "file", Ref: "f-" + id, Element: "e-" + page, Name: c.title, MediaType: c.media, Tags: b.tags(id),
			Source: &importfile.Source{Kind: "attachment", ID: id}}
		versions := append([]*bContent{c}, history[id]...)
		sort.Slice(versions, func(i, j int) bool { return versions[i].version < versions[j].version })
		for _, v := range versions {
			name := ""
			for _, cand := range []string{page + "/" + v.id + "/", page + "/" + id + "/", v.container + "/" + v.id + "/", v.container + "/" + id + "/"} {
				if n := "attachments/" + cand + strconv.Itoa(v.version); fileNames[n] != "" {
					name = n
					break
				}
			}
			if store := b.fileStore[v.id]; name == "" && store != "" && fileNames["attachments/"+store] != "" {
				name = "attachments/" + store
			}
			if name == "" {
				b.skip("attachment version", v.id, c.title, "the export holds no file for version "+strconv.Itoa(v.version))
				continue
			}
			rc, err := b.e.zr.Open(name)
			if err != nil {
				return err
			}
			sum, size, err := w.AddFile(rc)
			_ = rc.Close()
			if err != nil {
				return err
			}
			l.Versions = append(l.Versions, importfile.FileVersion{Number: len(l.Versions) + 1, SHA256: sum, Bytes: size,
				Author: v.creator, At: b.when(v.modified), Comment: v.comment})
		}
		if len(l.Versions) == 0 {
			continue
		}
		isFile[id] = true
		if err := add(l); err != nil {
			return err
		}
	}

	// comments, a comment before its answers
	comments := map[string]*bContent{}
	for id, c := range b.content {
		if c.class == "Comment" && current(c) {
			comments[id] = c
		}
	}
	written := map[string]bool{}
	var comment func(id string, depth int) error
	comment = func(id string, depth int) error {
		c := comments[id]
		if c == nil || written[id] || depth > 1000 {
			return nil
		}
		written[id] = true
		owner := b.stable(c.container)
		l := importfile.Line{Kind: "comment", Ref: "k-" + id, Author: c.creator, At: b.when(c.created), Source: &importfile.Source{Kind: "comment", ID: id}}
		switch {
		case isElement[owner]:
			l.Element = "e-" + owner
		case isFile[owner]:
			l.File = "f-" + owner
		default:
			b.skip("comment", id, "", "the comment does not belong to a page or file that is imported")
			return nil
		}
		if comments[c.parent] != nil {
			if err := comment(c.parent, depth+1); err != nil {
				return err
			}
			if written[c.parent] {
				l.Parent = "k-" + c.parent
			}
		}
		// a comment on a piece of text names the marker in the body of the page
		for _, pid := range b.propsOf[id] {
			switch prop := b.props[pid]; prop[0] {
			case "inline-marker-ref":
				l.Anchor = prop[1]
			case "inline-original-selection":
				l.Quote = prop[1]
			case "status":
				l.Resolved = prop[1] == "resolved"
			}
		}
		var err error
		if l.Body, err = b.body(id); err != nil {
			return err
		}
		return add(l)
	}
	for _, id := range sortedKeys(comments) {
		if err := comment(id, 0); err != nil {
			return err
		}
	}

	// watches, favourites and likes, in the order of the format
	for _, kind := range []string{"watch", "favorite", "like"} {
		for _, mk := range b.marks {
			if mk.kind != kind {
				continue
			}
			if kind == "favorite" {
				if l := b.labels[mk.label]; l[1] != "my" || l[0] != "favourite" && l[0] != "favorite" {
					continue
				}
				if mk.user == "" { // older exports name the owner at the label
					mk.user = b.userByKey[b.labelOwner[mk.label]]
				}
			}
			l := importfile.Line{Kind: kind, Author: mk.user, At: b.when(mk.at)}
			target := b.stable(mk.content)
			switch {
			case mk.user == "":
				b.skip(kind, mk.content, "", "names no person")
				continue
			case isElement[target]:
				l.Element = "e-" + target
			case isFile[target]:
				l.File = "f-" + target
			case written[target]:
				l.OnComment = "k-" + target
			case b.spaces[mk.space] != nil:
				l.Category = "c-s" + mk.space
			case b.spaces[mk.content] != nil || b.descSpace[mk.content] != "":
				// favourite spaces hang on the description of the space
				id := mk.content
				if b.spaces[id] == nil {
					id = b.descSpace[id]
				}
				l.Category = "c-s" + id
			default:
				b.skip(kind, mk.content, "", "belongs to nothing that is imported")
				continue
			}
			if err := add(l); err != nil {
				return err
			}
		}
	}

	if err := b.writePlugins(add, isElement); err != nil {
		return err
	}

	// permissions on spaces
	mapping, err := LoadPermissionMapping()
	if err != nil {
		return err
	}
	rights := map[string]*PermissionMapping{}
	for i := range mapping {
		rights[mapping[i].Kind+"/"+mapping[i].Type] = &mapping[i]
	}
	type target struct{ cat, subject string }
	grants := map[target]*importfile.Line{}
	var order []target
	b.rolePermissions()
	for _, p := range b.perms {
		if b.spaces[p.space] == nil {
			continue
		}
		if p.unknown != "" {
			b.skip("permission", "", p.kind, p.unknown)
			continue
		}
		subject := ""
		switch {
		case p.group != "":
			subject = groupRef(p.group)
		case p.user != "":
			subject = b.userByKey[p.user]
		case p.all == "all-licensed-users":
			subject = "authenticated"
		case p.all == "anonymous-users", p.all == "":
			// a permission without group and person is the one of visitors
			// who are not logged in (older exports name no subject for it)
			subject = "anonymous"
		}
		if subject == "" {
			b.skip("permission", "", p.kind, "the permission names a subject without a counterpart ("+identifier(kToken, p.all)+")")
			continue
		}
		t := target{"c-s" + p.space, subject}
		l := grants[t]
		if l == nil {
			l = &importfile.Line{Kind: "permission", Category: t.cat, Subject: subject}
			grants[t] = l
			order = append(order, t)
		}
		l.SourceRights = appendOnce(l.SourceRights, p.kind)
		if pm := rights["space/"+p.kind]; pm != nil && pm.State == StateMapped {
			for _, r := range pm.Rights {
				l.Rights = appendOnce(l.Rights, r)
				b.conv.needs["right:"+r] = true
			}
		} else {
			b.conv.lose("permission " + identifier(kToken, p.kind) + " (kept as source right, not granted)")
		}
	}
	for _, t := range order {
		sort.Strings(grants[t].Rights)
		sort.Strings(grants[t].SourceRights)
		if err := add(*grants[t]); err != nil {
			return err
		}
	}
	// restrictions of single pages
	for _, r := range b.restr {
		set := b.sets[r.set]
		page := b.stable(set[0])
		if !isElement[page] {
			continue
		}
		subject := ""
		if r.group != "" {
			subject = groupRef(r.group)
		} else {
			subject = b.userByKey[r.user]
		}
		right := strings.ToLower(r.kind)
		if subject == "" || right != "view" && right != "edit" {
			b.skip("restriction", set[0], r.kind, "the restriction names nobody the export describes, or an unknown kind")
			continue
		}
		b.conv.needs["right:"+right] = true
		if err := add(importfile.Line{Kind: "permission", Element: "e-" + page, Subject: subject, Rights: []string{right}, SourceRights: []string{r.kind}, Restrict: true}); err != nil {
			return err
		}
		// viewing is restricted for the pages below as well
		if cat := b.ownCat[page]; right == "view" && strings.HasPrefix(cat, "c-p") {
			if err := add(importfile.Line{Kind: "permission", Category: cat, Subject: subject, Rights: []string{right}, SourceRights: []string{r.kind}, Restrict: true}); err != nil {
				return err
			}
		}
	}

	if err := b.writeCalendarRights(add, groupRef); err != nil {
		return err
	}

	// templates
	for _, n := range b.templates {
		_, space := n.Ref("space")
		if n.Prop("name") == "" || space != "" && b.spaces[space] == nil {
			b.skip("template", n.ID(), "", "has no name or belongs to a space that is not in the export")
			continue
		}
		// a template without a space is one of the whole site
		category := ""
		b.curSpace, b.curPage = "", ""
		if space != "" {
			category, b.curSpace = "c-s"+space, b.spaces[space].key
		}
		b.conv.variables = nil
		html, err := b.conv.convert(n.Prop("content"))
		if err != nil {
			return err
		}
		body, err := b.pageBody(html)
		if err != nil {
			return err
		}
		if err := add(importfile.Line{Kind: "template", Category: category, Name: n.Prop("name"), Description: n.Prop("description"), Title: n.Prop("name"), Variables: b.conv.variables,
			Body: body, Source: &importfile.Source{Kind: "template", ID: n.ID()}}); err != nil {
			return err
		}
	}

	// old addresses
	for _, c := range pages {
		if isElement[c.id] && current(c) {
			if err := add(importfile.Line{Kind: "redirect", To: "e-" + c.id, Source: &importfile.Source{Kind: kind[c.class], ID: c.id, Title: c.title, Space: b.spaces[c.space].key}}); err != nil {
				return err
			}
		}
	}
	for i := range b.skipped {
		if err := w.Add(&b.skipped[i]); err != nil {
			return err
		}
	}
	return nil
}

// pageBody is the converted HTML of a page as the wiki stores it (Markdown,
// importfile.PageBody). What the wiki would change in it is counted as a
// loss (the kind only, never the content).
func (b *builder) pageBody(html string) (*importfile.Body, error) {
	body, err := importfile.PageBody(htmltidy.Fragment(html))
	if body == nil {
		return nil, err
	}
	if err != nil {
		b.conv.losses[importfile.LossPageChanged]++
		htmltidy.CountChange(b.conv.losses, err)
		htmltidy.CountContext(b.conv.losses, htmltidy.Fragment(html), err)
	}
	return body, nil
}
