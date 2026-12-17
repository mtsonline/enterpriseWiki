package confluence

import (
	"archive/zip"
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/importfile"
	"github.com/mtsonline/enterprisewiki/plugins/content_forms"
	"github.com/mtsonline/enterprisewiki/plugins/core_html"
)

// readImport returns the manifest and the lines of an import file.
func readImport(t *testing.T, path string) (*importfile.Manifest, []importfile.Line, map[string]string) {
	t.Helper()
	m, err := importfile.Verify(path, 16<<20)
	if err != nil {
		t.Fatal(err)
	}
	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	var lines []importfile.Line
	files := map[string]string{}
	for _, zf := range zr.File {
		rc, err := zf.Open()
		if err != nil {
			t.Fatal(err)
		}
		switch {
		case zf.Name == importfile.ContentName:
			sc := bufio.NewScanner(rc)
			sc.Buffer(nil, 16<<20)
			for sc.Scan() {
				var l importfile.Line
				if err := json.Unmarshal(sc.Bytes(), &l); err != nil {
					t.Fatal(err)
				}
				lines = append(lines, l)
			}
		default:
			data, _ := io.ReadAll(rc)
			files[zf.Name] = string(data)
		}
		_ = rc.Close()
	}
	return m, lines, files
}

func ofKind(lines []importfile.Line, kind string) []importfile.Line {
	var out []importfile.Line
	for _, l := range lines {
		if l.Kind == kind {
			out = append(out, l)
		}
	}
	return out
}

func buildTestFile(t *testing.T, entities string) (*BuildResult, string) {
	t.Helper()
	e, err := Open(writeTestExport(t, entities), DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	out := filepath.Join(t.TempDir(), "out.ewikiimport")
	// an export the wiki does not cover is only built when gaps are allowed
	res, err := Build(e, out, false)
	if err == nil {
		return res, out
	}
	if !errors.Is(err, ErrBlocked) {
		t.Fatal(err)
	}
	res, err = Build(e, out, true)
	if err != nil {
		t.Fatal(err)
	}
	return res, out
}

func TestBuildImportFile(t *testing.T) {
	res, out := buildTestFile(t, testEntities())
	m, lines, files := readImport(t, out)
	if res.SHA256 == "" || m.Source["system"] != "confluence" || m.Source["exportType"] != "space" {
		t.Errorf("manifest: %+v", m.Source)
	}
	if _, ok := m.Source["spaceKey"]; ok {
		t.Error("the manifest names the key of the space outside the lines")
	}

	cats := ofKind(lines, "category")
	if len(cats) != 1 || cats[0].Title != "SECRET Space" || cats[0].Source.Space != "SECRETKEY" {
		t.Fatalf("categories: %+v", cats)
	}
	els := ofKind(lines, "element")
	if len(els) != 1 || els[0].Category != cats[0].Ref || !els[0].StartPage || els[0].Type != "core.html" || els[0].CreatedBy == "" {
		t.Fatalf("elements: %+v", els)
	}
	users := ofKind(lines, "user")
	if len(users) != 1 || users[0].Username != "secret.person" || users[0].Email != "secret.person@secret.example.org" || users[0].Ref != els[0].CreatedBy {
		t.Errorf("users: %+v", users)
	}

	revs := ofKind(lines, "revision")
	if len(revs) != 2 || revs[0].Number != 1 || revs[1].Number != 2 || revs[1].Comment != "SECRET comment on version" {
		t.Fatalf("revisions: %+v", revs)
	}
	if !strings.Contains(importfile.Shown(revs[0].Body), `<p>SECRET old</p><div data-macro="toc"`) {
		t.Errorf("old revision: %s", importfile.Shown(revs[0].Body))
	}
	body := importfile.Shown(revs[1].Body)
	for _, want := range []string{
		`<p>SECRET text with <strong>SECRET bold</strong> &amp; more</p>`,
		`<div data-macro="toc" data-params="{&#34;levels&#34;:&#34;3&#34;}"></div>`,
		`data-macro="panel"`, `&#34;type&#34;:&#34;info&#34;`, `&#34;title&#34;:&#34;SECRET title of box&#34;`,
		`<pre data-lang="secretlang"><code>if (a[b[0]] &gt; 1) { SECRET_code(); } &lt;secretTag&gt;</code></pre>`,
		`data-macro="import-missing"`, `macro inhouse-secretproject-macro`, `&#34;customer&#34;:&#34;SECRET customer&#34;`,
		`<a href="/.ewiki-import/ref/` + els[0].Ref + `">SECRET link text</a>`,
		`<a href="/.ewiki-import/user/` + users[0].Ref + `">@</a>`,
		`<img src="/.ewiki-import/file/f-400" alt="SECRET alt" width="200">`,
		`<a href="https://secret.example.org/SECRET">SECRET</a>`,
		`&#34;type&#34;:&#34;note&#34;`,
		`<td colspan="2">SECRET cell</td>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the converted body lacks %s\n%s", want, body)
		}
	}
	if strings.Contains(body, "SECRET comment -->") || strings.Contains(body, "background-image") {
		t.Errorf("a comment of the markup or a style got into the body: %s", body)
	}

	fl := ofKind(lines, "file")
	if len(fl) != 1 || fl[0].Name != "SECRET plan.PDF" || fl[0].Element != els[0].Ref || len(fl[0].Versions) != 1 {
		t.Fatalf("files: %+v", fl)
	}
	if files[importfile.FilesDir+fl[0].Versions[0].SHA256] != "SECRET bytes!" {
		t.Error("the content of the file is not stored under its sum")
	}
	comments := ofKind(lines, "comment")
	// comments are Markdown without blocks: the table of contents in the
	// comment is counted as a loss
	if len(comments) != 1 || comments[0].Element != els[0].Ref || comments[0].Body.Format != importfile.FormatMarkdown ||
		!strings.Contains(core_html.CommentSanitized(comments[0].Body.Source), `<h1>SECRET wiki <`) || strings.Contains(comments[0].Body.Source, "toc") {
		t.Errorf("comments: %+v %q", comments, comments[0].Body.Source)
	}
	if lossCount(m, importfile.LossCommentChanged) != 1 {
		t.Errorf("losses: %+v", m.Losses)
	}
	perms := ofKind(lines, "permission")
	groups := ofKind(lines, "group")
	if len(perms) != 1 || len(groups) != 1 || perms[0].Subject != groups[0].Ref || groups[0].Name != "SECRET-group" ||
		len(perms[0].Rights) != 1 || perms[0].Rights[0] != "view" || perms[0].SourceRights[0] != "VIEWSPACE" {
		t.Errorf("permissions: %+v groups: %+v", perms, groups)
	}
	if red := ofKind(lines, "redirect"); len(red) != 1 || red[0].To != els[0].Ref || red[0].Source.Title != "SECRET Page One" {
		t.Errorf("redirects: %+v", red)
	}
	// the attachment without a file is named, not dropped silently
	found := false
	for _, s := range ofKind(lines, "skipped") {
		found = found || s.Source.Kind == "attachment version" && s.Source.ID == "401"
	}
	if !found {
		t.Errorf("the attachment without a file is not among the skipped: %+v", ofKind(lines, "skipped"))
	}

	// nothing but kinds, counts and the names of macros outside the lines and files
	for name, data := range files {
		if (name == importfile.ManifestName || name == importfile.ReportName) && secret.MatchString(strings.ReplaceAll(data, "inhouse-secretproject-macro", "")) {
			t.Errorf("%s holds content: %s", name, data)
		}
	}
	for _, need := range []string{"macro:toc", "macro:panel", "block:import-missing", "right:view", "type:core.html"} {
		if !contains(m.Needs, need) {
			t.Errorf("needs lack %s: %v", need, m.Needs)
		}
	}
}

// A page with child pages becomes a category with the page as its start
// page; the other pages lie in the category of their parent.
func TestBuildPageTree(t *testing.T) {
	const pages = "com.atlassian.confluence.pages"
	page := func(id, title, parent string, position string) string {
		inner := str("title", title) + raw("version", "1") + str("contentStatus", "current") + ref("space", "Space", "100")
		if parent != "" {
			inner += ref("parent", "Page", parent)
		}
		if position != "" {
			inner += raw("position", position)
		}
		return obj("Page", pages, id, inner)
	}
	entities := `<hibernate-generic>` +
		obj("Space", "com.atlassian.confluence.spaces", "100", str("name", "S")+str("key", "KEY")+ref("homePage", "Page", "1")) +
		page("1", "Home", "", "") + page("2", "Chapter", "1", "2") + page("3", "Leaf B", "2", "1") + page("4", "Leaf A", "2", "0") +
		page("5", "Single", "1", "1") + page("6", "Orphan", "", "") +
		obj("ContentPermissionSet", "x", "50", str("type", "View")+ref("owningContent", "Page", "2")) +
		obj("ContentPermission", "x", "51", str("type", "View")+str("groupName", "team")+ref("owningSet", "ContentPermissionSet", "50")) +
		`</hibernate-generic>`
	_, out := buildTestFile(t, entities)
	_, lines, _ := readImport(t, out)

	cat := map[string]importfile.Line{}
	for _, c := range ofKind(lines, "category") {
		cat[c.Title] = c
	}
	if len(cat) != 2 || cat["Chapter"].Parent != cat["S"].Ref {
		t.Fatalf("categories: %+v", cat)
	}
	in := map[string]importfile.Line{}
	for _, e := range ofKind(lines, "element") {
		in[e.Source.Title] = e
	}
	want := map[string]struct {
		cat   string
		start bool
	}{"Home": {"S", true}, "Chapter": {"Chapter", true}, "Leaf A": {"Chapter", false}, "Leaf B": {"Chapter", false}, "Single": {"S", false}, "Orphan": {"S", false}}
	for title, w := range want {
		if in[title].Category != cat[w.cat].Ref || in[title].StartPage != w.start {
			t.Errorf("%s: category %s start %v, want %s %v", title, in[title].Category, in[title].StartPage, cat[w.cat].Ref, w.start)
		}
	}
	if in["Leaf A"].Position >= in["Leaf B"].Position || in["Single"].Position >= in["Chapter"].Position {
		t.Error("the order of the pages is not the one of the source")
	}
	// the restriction of the chapter holds for the page and the pages below
	var onPage, onCategory bool
	for _, p := range ofKind(lines, "permission") {
		if p.Restrict && p.Element == in["Chapter"].Ref {
			onPage = true
		}
		if p.Restrict && p.Category == cat["Chapter"].Ref {
			onCategory = true
		}
	}
	if !onPage || !onCategory {
		t.Errorf("restriction on the page: %v, on its category: %v", onPage, onCategory)
	}
}

// A comment on a piece of text names its marker, the marked text and
// whether it was resolved.
func TestBuildInlineComment(t *testing.T) {
	const pages, core = "com.atlassian.confluence.pages", "com.atlassian.confluence.core"
	prop := func(id, name, value string) string {
		return obj("ContentProperty", "com.atlassian.confluence.content", id, str("name", name)+str("stringValue", value))
	}
	entities := `<hibernate-generic>` +
		obj("Space", "com.atlassian.confluence.spaces", "100", str("name", "S")+str("key", "KEY")+ref("homePage", "Page", "1")) +
		obj("Page", pages, "1", str("title", "Home")+raw("version", "1")+str("contentStatus", "current")+ref("space", "Space", "100")) +
		obj("BodyContent", core, "2", str("body", `<p>a <ac:inline-comment-marker ac:ref="m-1">marked</ac:inline-comment-marker></p>`)+ref("content", "Page", "1")+raw("bodyType", "2")) +
		obj("Comment", pages, "3", str("contentStatus", "current")+ref("containerContent", "Page", "1")+
			`<collection name="contentProperties" class="java.util.Collection"><element class="ContentProperty" package="x"><id name="id">10</id></element>`+
			`<element class="ContentProperty" package="x"><id name="id">11</id></element><element class="ContentProperty" package="x"><id name="id">12</id></element></collection>`) +
		prop("10", "inline-marker-ref", "m-1") + prop("11", "inline-original-selection", "marked") + prop("12", "status", "resolved") +
		`</hibernate-generic>`
	_, out := buildTestFile(t, entities)
	m, lines, _ := readImport(t, out)
	c := ofKind(lines, "comment")
	if len(c) != 1 || c[0].Anchor != "m-1" || c[0].Quote != "marked" || !c[0].Resolved {
		t.Fatalf("comment: %+v", c)
	}
	rev := ofKind(lines, "revision")
	if !strings.Contains(importfile.Shown(rev[0].Body), `data-macro="import-comment-anchor" data-params="{&#34;ref&#34;:&#34;m-1&#34;}">marked</span>`) {
		t.Errorf("body: %s", importfile.Shown(rev[0].Body))
	}
	if !contains(m.Questions, "inline_comments") {
		t.Errorf("questions: %v", m.Questions)
	}
}

// The blog of a space becomes a category below the space; its posts are
// elements in it, and links to a post find it.
func TestBuildBlog(t *testing.T) {
	const pages, core = "com.atlassian.confluence.pages", "com.atlassian.confluence.core"
	entities := `<hibernate-generic>` +
		obj("Space", "com.atlassian.confluence.spaces", "100", str("name", "S")+str("key", "KEY")+ref("homePage", "Page", "1")) +
		obj("Page", pages, "1", str("title", "Home")+raw("version", "1")+str("contentStatus", "current")+ref("space", "Space", "100")) +
		obj("BodyContent", core, "2", str("body", `<p><ac:link><ri:blog-post ri:content-title="News" ri:posting-day="2024/05/06"/></ac:link></p><ac:structured-macro ac:name="blog-posts"><ac:parameter ac:name="max">5</ac:parameter></ac:structured-macro>`)+ref("content", "Page", "1")+raw("bodyType", "2")) +
		obj("BlogPost", pages, "5", str("title", "News")+raw("version", "2")+str("contentStatus", "current")+ref("space", "Space", "100")+raw("creationDate", "2024-05-06 08:00:00.000")) +
		obj("BlogPost", pages, "6", str("title", "News")+raw("version", "1")+str("contentStatus", "current")+ref("originalVersion", "BlogPost", "5")+ref("space", "Space", "100")) +
		obj("BodyContent", core, "7", str("body", `<p>post</p>`)+ref("content", "BlogPost", "5")+raw("bodyType", "2")) +
		obj("Comment", pages, "8", str("contentStatus", "current")+ref("containerContent", "BlogPost", "5")) +
		`</hibernate-generic>`
	_, out := buildTestFile(t, entities)
	_, lines, _ := readImport(t, out)
	var blog importfile.Line
	for _, c := range ofKind(lines, "category") {
		if c.Source.Kind == "blog" {
			blog = c
		}
	}
	if blog.Ref == "" || blog.Parent != "c-s100" {
		t.Fatalf("categories: %+v", ofKind(lines, "category"))
	}
	var post, element importfile.Line
	for _, e := range ofKind(lines, "element") {
		switch e.Source.Kind {
		case "blog post":
			post = e
		case "blog":
			element = e
		}
	}
	// the blog element stands where the blog was, in the category of the
	// space, and shows the category with the posts
	if element.Type != "content.blog" || element.Category != "c-s100" {
		t.Fatalf("blog element: %+v", element)
	}
	if post.Category != blog.Ref || post.CreatedAt != "2024-05-06T08:00:00Z" || post.StartPage {
		t.Fatalf("post: %+v", post)
	}
	revs, home, config := 0, "", ""
	for _, r := range ofKind(lines, "revision") {
		switch r.Element {
		case post.Ref:
			revs++
		case element.Ref:
			if r.Body.Format == "config" {
				config = importfile.Shown(r.Body)
			}
		default:
			home = importfile.Shown(r.Body)
		}
	}
	if !strings.Contains(config, `"category":"/.ewiki-import/ref/`+blog.Ref+`"`) {
		t.Errorf("settings of the blog element: %s", config)
	}
	if !strings.Contains(home, `&#34;source&#34;:&#34;category:/.ewiki-import/ref/`+blog.Ref+`&#34;`) {
		t.Errorf("the list of posts does not name the blog category: %s", home)
	}
	if revs != 2 || !strings.Contains(home, `<a href="/.ewiki-import/ref/`+post.Ref+`">News</a>`) {
		t.Errorf("revisions of the post: %d, link on the home page: %s", revs, home)
	}
	if c := ofKind(lines, "comment"); len(c) != 1 || c[0].Element != post.Ref {
		t.Errorf("comment: %+v", c)
	}
	if len(ofKind(lines, "skipped")) != 0 {
		t.Errorf("skipped: %+v", ofKind(lines, "skipped"))
	}
}

// Watches, favourites and likes become lines that name the person and
// what they belong to.
func TestBuildWatchFavoriteLike(t *testing.T) {
	const pages = "com.atlassian.confluence.pages"
	user := func(name string) string {
		return `<property name="` + name + `" class="ConfluenceUserImpl" package="x"><id name="key"><![CDATA[k1]]></id></property>`
	}
	entities := `<hibernate-generic>` +
		obj("Space", "com.atlassian.confluence.spaces", "100", str("name", "S")+str("key", "KEY")+ref("homePage", "Page", "1")) +
		obj("Page", pages, "1", str("title", "Home")+raw("version", "1")+str("contentStatus", "current")+ref("space", "Space", "100")) +
		obj("Comment", pages, "3", str("contentStatus", "current")+ref("containerContent", "Page", "1")) +
		obj("Notification", "x", "20", ref("content", "Page", "1")+user("receiver")+raw("creationDate", "2024-01-02 03:04:05.000")) +
		obj("Notification", "x", "21", ref("space", "Space", "100")+user("receiver")) +
		obj("LikeEntity", "x", "22", ref("content", "Comment", "3")+user("user")) +
		obj("Label", "x", "30", str("name", "favourite")+str("namespace", "my")+str("owner", "jdoe")) +
		obj("Label", "x", "31", str("name", "topic")+str("namespace", "global")) +
		obj("Labelling", "x", "32", ref("label", "Label", "30")+ref("content", "Page", "1")) +
		obj("Labelling", "x", "33", ref("label", "Label", "31")+ref("content", "Page", "1")) +
		obj("Notification", "x", "23", ref("content", "Page", "999")+user("receiver")) +
		`</hibernate-generic>`
	_, out := buildTestFile(t, entities)
	_, lines, _ := readImport(t, out)
	w := ofKind(lines, "watch")
	if len(w) != 2 || w[0].Element != "e-1" || w[0].At != "2024-01-02T03:04:05Z" || w[1].Category != "c-s100" || w[0].Author == "" {
		t.Errorf("watches: %+v", w)
	}
	if l := ofKind(lines, "like"); len(l) != 1 || l[0].OnComment != "k-3" {
		t.Errorf("likes: %+v", l)
	}
	f := ofKind(lines, "favorite")
	if len(f) != 1 || f[0].Element != "e-1" {
		t.Fatalf("favourites: %+v", f)
	}
	for _, u := range ofKind(lines, "user") {
		if u.Ref == f[0].Author && u.Username != "jdoe" {
			t.Errorf("owner of the favourite: %+v", u)
		}
	}
	if e := ofKind(lines, "element"); len(e[0].Tags) != 1 || e[0].Tags[0] != "topic" {
		t.Errorf("tags: %v", e[0].Tags)
	}
	if s := ofKind(lines, "skipped"); len(s) != 1 || s[0].Source.Kind != "watch" {
		t.Errorf("skipped: %+v", s)
	}
}

// An export the wiki does not cover is refused unless gaps are allowed.
func TestBuildRefusesGaps(t *testing.T) {
	e, err := Open(writeTestExport(t, testEntities()), DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	out := filepath.Join(t.TempDir(), "out.ewikiimport")
	if _, err := Build(e, out, false); !errors.Is(err, ErrBlocked) {
		t.Fatalf("got %v, want ErrBlocked", err)
	}
	if _, err := os.Stat(out); err == nil {
		t.Error("a refused build left a file")
	}
}

// A form inside a page becomes a form element next to the page; the page
// keeps a marked block with a link to it.
func TestBuildForm(t *testing.T) {
	const pages, core = "com.atlassian.confluence.pages", "com.atlassian.confluence.core"
	form := `<ac:structured-macro ac:name="mail-form"><ac:parameter ac:name="subject">Contact us</ac:parameter><ac:parameter ac:name="destination">office@example.com</ac:parameter><ac:rich-text-body>` +
		`<p>Your name <ac:structured-macro ac:name="mail-input"><ac:parameter ac:name="name">Your Name</ac:parameter><ac:parameter ac:name="required">true</ac:parameter></ac:structured-macro></p>` +
		`<ac:structured-macro ac:name="mail-input"><ac:parameter ac:name="name">from</ac:parameter><ac:parameter ac:name="type">hidden</ac:parameter><ac:parameter ac:name="vtlValue">$!user.email</ac:parameter></ac:structured-macro>` +
		`<ac:structured-macro ac:name="mail-textarea"><ac:parameter ac:name="name">message</ac:parameter></ac:structured-macro>` +
		`<ac:structured-macro ac:name="dropdown-list"><ac:parameter ac:name="name">topic</ac:parameter></ac:structured-macro>` +
		`</ac:rich-text-body></ac:structured-macro>`
	entities := `<hibernate-generic>` +
		obj("Space", "com.atlassian.confluence.spaces", "100", str("name", "S")+str("key", "KEY")+ref("homePage", "Page", "1")) +
		obj("Page", pages, "1", str("title", "Home")+raw("version", "1")+str("contentStatus", "current")+ref("space", "Space", "100")) +
		obj("BodyContent", core, "2", str("body", form)+ref("content", "Page", "1")+raw("bodyType", "2")) +
		`</hibernate-generic>`
	_, out := buildTestFile(t, entities)
	m, lines, _ := readImport(t, out)
	var el importfile.Line
	for _, e := range ofKind(lines, "element") {
		if e.Type == "content.forms" {
			el = e
		}
	}
	if el.Ref == "" || el.Category != "c-s100" {
		t.Fatalf("form element: %+v", ofKind(lines, "element"))
	}
	var config, page string
	for _, r := range ofKind(lines, "revision") {
		if r.Element == el.Ref {
			config = importfile.Shown(r.Body)
			if r.Title != "Contact us" || r.Body.Format != "config" {
				t.Errorf("revision of the form: %+v", r)
			}
		} else {
			page = importfile.Shown(r.Body)
		}
	}
	for _, want := range []string{
		`{"id":"your_name","type":"text","label":"Your Name","required":true}`,
		`{"id":"from","type":"hidden","label":"from","prefill":"user.email"}`,
		`{"id":"message","type":"textarea","label":"message","rows":5}`,
		`"email":[{"body":"{{all}}","subject":"Contact us","to":"office@example.com"}]`, `"store":true`,
	} {
		if !strings.Contains(config, want) {
			t.Errorf("settings lack %s\n%s", want, config)
		}
	}
	if !strings.Contains(page, `<a href="/.ewiki-import/ref/`+el.Ref+`">Contact us</a>`) || !strings.Contains(page, `&#34;complete&#34;:false`) || !strings.Contains(page, "macro dropdown-list") {
		t.Errorf("page: %s", page)
	}
	if f, err := content_forms.Decode([]byte(config)); err != nil {
		t.Errorf("the forms element of the wiki cannot read the settings: %v", err)
	} else if err := f.Validate(); err != nil {
		t.Errorf("the forms element of the wiki refuses the settings: %v", err)
	}
	if !contains(m.Questions, "form_mail") || !contains(m.Needs, "type:content.forms") {
		t.Errorf("questions %v needs %v", m.Questions, m.Needs)
	}
}

// Templates keep their variables; a template without a space belongs to
// the whole site.
func TestBuildTemplates(t *testing.T) {
	body := `<at:declarations><at:string at:name="Customer"/><at:textarea at:name="Notes" at:rows="5" at:columns="60"/>` +
		`<at:list at:name="Kind"><at:option at:value="A"/><at:option at:value="B"/></at:list></at:declarations>` +
		`<p>For <at:var at:name="Customer"/> <ac:placeholder>Write the summary here</ac:placeholder></p>`
	entities := `<hibernate-generic>` +
		obj("Space", "com.atlassian.confluence.spaces", "100", str("name", "S")+str("key", "KEY")) +
		obj("PageTemplate", "x", "40", str("name", "Offer")+str("description", "d")+str("content", body)+ref("space", "Space", "100")) +
		obj("PageTemplate", "x", "41", str("name", "Global")+str("content", `<p>g</p>`)) +
		`</hibernate-generic>`
	_, out := buildTestFile(t, entities)
	_, lines, _ := readImport(t, out)
	tpl := ofKind(lines, "template")
	if len(tpl) != 2 {
		t.Fatalf("templates: %+v", tpl)
	}
	byName := map[string]importfile.Line{tpl[0].Name: tpl[0], tpl[1].Name: tpl[1]}
	offer := byName["Offer"]
	if offer.Category != "c-s100" || byName["Global"].Category != "" || len(offer.Variables) != 3 ||
		offer.Variables[0].Type != "text" || offer.Variables[1].Type != "textarea" || offer.Variables[2].Type != "list" || len(offer.Variables[2].Options) != 2 {
		t.Errorf("templates: %+v", tpl)
	}
	for _, want := range []string{`&#34;source&#34;:&#34;template variable&#34;`, `&#34;name&#34;:&#34;Customer&#34;`, `&#34;source&#34;:&#34;template placeholder&#34;`, `Write the summary here`} {
		if !strings.Contains(importfile.Shown(offer.Body), want) {
			t.Errorf("body lacks %s\n%s", want, importfile.Shown(offer.Body))
		}
	}
	if strings.Contains(importfile.Shown(offer.Body), "declarations") {
		t.Errorf("the declarations stayed in the body: %s", importfile.Shown(offer.Body))
	}
}

// The tables of the Cloud format give the same import file as the XML
// format: categories, versions, files named by their store id, people.
func TestBuildFromTables(t *testing.T) {
	file := filepath.Join(t.TempDir(), "tables.zip")
	f, err := os.Create(file)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, content := range map[string]string{
		"exportDescriptor.properties": "exportFormat=csv\nexportType=space\n",
		"spaces.csv":                  "spaceid,spacename,spacekey,homepage,spacetype\n100,Space,KEY,200,global\n",
		"user_mapping.csv":            "user_key,username\nk1,jdoe\n",
		"content.csv": "contentid,contenttype,title,version,creator,creationdate,lastmodifier,lastmoddate,prevver,content_status,pageid,spaceid,parentid\n" +
			"200,PAGE,Home,2,k1,2024-04-02 14:50:39.473+00,k1,2024-05-02 10:00:00.1,,current,,100,\n" +
			"201,PAGE,Home,1,k1,2024-04-02 14:50:39.473+00,k1,2024-04-02 14:50:39.473+00,200,current,,100,\n" +
			"202,PAGE,Home,3,k1,,k1,,200,draft,,100,\n" +
			"210,PAGE,Child,1,k1,,k1,,,current,,100,200\n" +
			"400,ATTACHMENT,plan.pdf,1,k1,,k1,,,current,200,100,\n" +
			"500,CUSTOM,thing,1,k1,,k1,,,current,200,100,\n",
		"contentproperties.csv": "propertyid,propertyname,stringval,contentid\n1,MEDIA_TYPE,application/pdf,400\n2,FILESTORE_ID,abc-store,400\n",
		"bodycontent.csv":       "bodycontentid,body,contentid,bodytypeid\n300,\"<p>new, with \"\"quotes\"\"</p>\",200,2\n301,<p>old</p>,201,2\n302,<p>draft</p>,202,2\n",
		// Security: a switched-off permission (3), one without a subject (4)
		// and one for a group named only by an id (5) grant nothing
		"spacepermissions.csv": "permid,spaceid,permtype,permgroupname,externalgroupid,permusername,permalluserssubject,active\n" +
			"1,100,VIEWSPACE,,,,all-licensed-users,t\n2,100,VIEWSPACE,,,k1,,true\n" +
			"3,100,REMOVEPAGE,,,k1,,f\n4,100,EDITSPACE,,,,,t\n5,100,EDITSPACE,,ext-9,,,t\n6,100,VIEWSPACE,staff,ext-1,,,t\n",
		"spaceroles.csv":            "role_id,spacerole_type,name,translation_tag,deleted_id\nr1,SYSTEM,,system.collaborator,\nr2,CUSTOM,Old,,gone\n",
		"spacerole_permissions.csv": "row_id,role_id,permission_id,deleted_id\na,r1,VIEWSPACE,\nb,r1,EDITSPACE,\nc,r1,REMOVEPAGE,gone\nd,r2,REMOVEPAGE,\n",
		// the role goes to a group by its id (1), to a person (2); a deleted
		// assignment (3), a deleted role (4), a class of users (5) and an
		// unknown person (6) grant nothing
		"spacerole_assignments.csv": "row_id,principal_id,principal_type,role_id,space_id,deleted_id\n" +
			"1,ext-1,GROUP,r1,100,\n2,jdoe,USER,r1,100,\n3,ext-1,GROUP,r1,100,gone\n4,jdoe,USER,r2,100,\n5,anonymous-users,ACCESS_CLASS,r1,100,\n6,nobody,USER,r1,100,\n",
		"notifications.csv":     "notificationid,contentid,spaceid,username,creationdate\n9,200,,k1,2024-04-02 14:50:39.473+00\n",
		"attachments/abc-store": "file bytes",
	} {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, content); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	e, err := Open(file, DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	out := filepath.Join(t.TempDir(), "out.ewikiimport")
	if _, err := Build(e, out, true); err != nil {
		t.Fatal(err)
	}
	m, lines, files := readImport(t, out)
	if m.Source["format"] != "csv" {
		t.Errorf("source: %v", m.Source)
	}
	el := map[string]importfile.Line{}
	for _, e := range ofKind(lines, "element") {
		el[e.Source.Title] = e
	}
	if len(el) != 2 || !el["Home"].StartPage || el["Home"].Category != "c-s100" || el["Child"].Category != "c-s100" || el["Home"].CreatedAt != "2024-04-02T14:50:39Z" {
		t.Fatalf("elements: %+v", el)
	}
	var home []importfile.Line
	for _, r := range ofKind(lines, "revision") {
		if r.Element == el["Home"].Ref {
			home = append(home, r)
		}
	}
	if len(home) != 2 || importfile.Shown(home[0].Body) != "<p>old</p>" || importfile.Shown(home[1].Body) != `<p>new, with &#34;quotes&#34;</p>` || home[1].At != "2024-05-02T10:00:00Z" {
		t.Errorf("revisions of the home page (the unpublished changes must not be one): %+v", home)
	}
	fl := ofKind(lines, "file")
	if len(fl) != 1 || fl[0].MediaType != "application/pdf" || files[importfile.FilesDir+fl[0].Versions[0].SHA256] != "file bytes" {
		t.Errorf("files: %+v", fl)
	}
	if u := ofKind(lines, "user"); len(u) != 1 || u[0].Username != "jdoe" {
		t.Errorf("users: %+v", u)
	}
	perms := map[string]string{}
	for _, p := range ofKind(lines, "permission") {
		perms[p.Subject] = strings.Join(p.SourceRights, " ")
	}
	user := ofKind(lines, "user")[0].Ref
	if len(perms) != 3 || perms["authenticated"] != "VIEWSPACE" || perms[user] != "EDITSPACE VIEWSPACE" || perms["g-"+shortHash("staff")] != "EDITSPACE VIEWSPACE" {
		t.Errorf("permissions (nothing switched off, deleted or without a known subject may be granted): %v", perms)
	}
	if w := ofKind(lines, "watch"); len(w) != 1 || w[0].Element != el["Home"].Ref {
		t.Errorf("watches: %+v", w)
	}
	skipped := map[string]int{}
	for _, s := range ofKind(lines, "skipped") {
		skipped[s.Source.Kind]++
	}
	if skipped["unpublished changes"] != 1 || skipped["permission"] != 3 || skipped["role assignment"] != 3 {
		t.Errorf("skipped: %v", skipped)
	}
}

// Security: only a permission that truly names no subject is the one of
// visitors. A subject that is there but cannot be read grants nothing.
func TestBuildPermissionSubjects(t *testing.T) {
	space := ref("space", "Space", "100")
	_, out := buildTestFile(t, `<hibernate-generic>`+
		obj("Space", "s", "100", str("name", "Space")+str("key", "KEY"))+
		obj("Page", "p", "200", str("title", "Home")+raw("version", "1")+str("contentStatus", "current")+space)+
		obj("SpacePermission", "s", "700", str("type", "VIEWSPACE")+space)+
		obj("SpacePermission", "s", "701", str("type", "EDITSPACE")+space+`<property name="userSubject" class="SomethingElse"><name>who</name></property>`)+
		obj("SpacePermission", "s", "702", str("type", "REMOVEPAGE")+space+str("allUsersSubject", "all-product-admins"))+
		`</hibernate-generic>`)
	_, lines, _ := readImport(t, out)
	perms := ofKind(lines, "permission")
	if len(perms) != 1 || perms[0].Subject != "anonymous" || strings.Join(perms[0].SourceRights, " ") != "VIEWSPACE" {
		t.Errorf("permissions: %+v", perms)
	}
	n := 0
	for _, s := range ofKind(lines, "skipped") {
		if s.Source.Kind == "permission" {
			n++
		}
	}
	if n != 2 {
		t.Errorf("skipped permissions: %d, want 2", n)
	}
}

// Fields with choices: option macros in the body, a list in a parameter,
// and single radio buttons that share a name.
func TestBuildFormChoices(t *testing.T) {
	const pages, core = "com.atlassian.confluence.pages", "com.atlassian.confluence.core"
	mac := func(name, params, body string) string {
		s := `<ac:structured-macro ac:name="` + name + `">` + params
		if body != "" {
			s += `<ac:rich-text-body>` + body + `</ac:rich-text-body>`
		}
		return s + `</ac:structured-macro>`
	}
	par := func(name, v string) string { return `<ac:parameter ac:name="` + name + `">` + v + `</ac:parameter>` }
	form := mac("mail-form", par("subject", "Order")+par("destination", "orders"),
		mac("mail-select", par("name", "size"),
			mac("mail-option", par("value", "s"), "Small")+mac("mail-option", par("value", "l")+par("selected", "true"), "Large"))+
			mac("radio-button-group", par("name", "colour")+par("label", "Colour")+
				par("options", `[{&quot;label&quot;:&quot;Red&quot;,&quot;value&quot;:&quot;r&quot;},{&quot;label&quot;:&quot;Blue&quot;,&quot;value&quot;:&quot;b&quot;,&quot;selected&quot;:true}]`), "")+
			mac("checkbox-button-group", par("name", "extras")+par("items", `[{&quot;label&quot;:&quot;Gift wrap&quot;},{&quot;label&quot;:&quot;Card&quot;}]`), "")+
			mac("dropdown-list", par("name", "country")+par("multiselect", "true")+par("list", `[{&quot;value&quot;:&quot;at&quot;},{&quot;value&quot;:&quot;de&quot;}]`), "")+
			mac("mail-radio", par("name", "pay")+par("value", "card"), "")+mac("mail-radio", par("name", "pay")+par("value", "cash")+par("checked", "true"), "")+
			mac("mail-checkbox", par("name", "news")+par("label", "Newsletter")+par("checked", "true"), "")+
			mac("mail-fieldset", par("legend", "Your files"), mac("forms-attachment", par("name", "proof")+par("label", "Proof")+par("required", "true"), "")))
	entities := `<hibernate-generic>` +
		obj("Space", "com.atlassian.confluence.spaces", "100", str("name", "S")+str("key", "KEY")+ref("homePage", "Page", "1")) +
		obj("Page", pages, "1", str("title", "Home")+raw("version", "1")+str("contentStatus", "current")+ref("space", "Space", "100")) +
		obj("BodyContent", core, "2", str("body", form)+ref("content", "Page", "1")+raw("bodyType", "2")) +
		`</hibernate-generic>`
	_, out := buildTestFile(t, entities)
	_, lines, _ := readImport(t, out)
	config := ""
	for _, r := range ofKind(lines, "revision") {
		if r.Body.Format == "config" {
			config = importfile.Shown(r.Body)
		}
	}
	for _, want := range []string{
		`{"id":"size","type":"select","label":"size","default":"l","options":[{"value":"s","label":"Small"},{"value":"l","label":"Large"}]}`,
		`{"id":"colour","type":"radio","label":"Colour","default":"b","options":[{"value":"r","label":"Red"},{"value":"b","label":"Blue"}]}`,
		`{"id":"extras","type":"checkboxes","label":"extras","options":[{"value":"Gift wrap","label":"Gift wrap"},{"value":"Card","label":"Card"}]}`,
		`{"id":"country","type":"multiselect","label":"country","options":[{"value":"at","label":"at"},{"value":"de","label":"de"}]}`,
		`{"id":"pay","type":"radio","label":"pay","default":"cash","options":[{"value":"card","label":"card"},{"value":"cash","label":"cash"}]}`,
		`{"id":"news","type":"checkbox","label":"Newsletter","default":"true"}`,
		`{"id":"group_your_files","type":"heading","label":"Your files"},{"id":"proof","type":"file","label":"Proof","required":true}`,
	} {
		if !strings.Contains(config, want) {
			t.Errorf("settings lack %s\n%s", want, config)
		}
	}
	// the wiki accepts the settings as they are
	if f, err := content_forms.Decode([]byte(config)); err != nil {
		t.Errorf("the forms element of the wiki cannot read the settings: %v", err)
	} else if err := f.Validate(); err != nil {
		t.Errorf("the forms element of the wiki refuses the settings: %v", err)
	}
	// a name of the source as destination is no e-mail address
	if strings.Contains(config, `"email"`) {
		t.Errorf("an e-mail target was built for a destination that is no address: %s", config)
	}
}

// A matrix becomes one field per row, a condition the show_if of its
// target; what does not fit stays out and the form counts as incomplete.
func TestBuildFormMatrixAndConditions(t *testing.T) {
	const pages, core = "com.atlassian.confluence.pages", "com.atlassian.confluence.core"
	mac := func(name, params string) string {
		return `<ac:structured-macro ac:name="` + name + `">` + params + `</ac:structured-macro>`
	}
	par := func(name, v string) string {
		return `<ac:parameter ac:name="` + name + `">` + strings.ReplaceAll(v, `"`, "&quot;") + `</ac:parameter>`
	}
	build := func(fields string) (string, string) {
		form := `<ac:structured-macro ac:name="mail-form">` + par("subject", "Lunch") + `<ac:rich-text-body>` + fields + `</ac:rich-text-body></ac:structured-macro>`
		entities := `<hibernate-generic>` +
			obj("Space", "com.atlassian.confluence.spaces", "100", str("name", "S")+str("key", "KEY")+ref("homePage", "Page", "1")) +
			obj("Page", pages, "1", str("title", "Home")+raw("version", "1")+str("contentStatus", "current")+ref("space", "Space", "100")) +
			obj("BodyContent", core, "2", str("body", form)+ref("content", "Page", "1")+raw("bodyType", "2")) +
			`</hibernate-generic>`
		_, out := buildTestFile(t, entities)
		_, lines, _ := readImport(t, out)
		config, page := "", ""
		for _, r := range ofKind(lines, "revision") {
			if r.Body.Format == "config" {
				config = importfile.Shown(r.Body)
			} else {
				page += importfile.Shown(r.Body)
			}
		}
		if f, err := content_forms.Decode([]byte(config)); err != nil {
			t.Errorf("the forms element of the wiki cannot read the settings: %v", err)
		} else if err := f.Validate(); err != nil {
			t.Errorf("the forms element of the wiki refuses the settings: %v\n%s", err, config)
		}
		return config, page
	}
	restrictions := mac("radio-button-group", par("name", "restrictions")+par("label", "Dietary restrictions")+par("options", `[{"label":"Yes","value":"y"},{"label":"No","value":"n"}]`))
	preferences := mac("mail-input", par("name", "preferences")+par("label", "Preferences"))
	drinks := mac("radio-matrix", par("name", "drinks")+par("label", "Drinks")+
		par("rows", `[{"label":"Coffee","value":"coffee"},{"label":"Tea","value":"tea"}]`)+
		par("columns", `[{"label":"Like","value":"1","selected":true},{"label":"Dislike","value":"0"}]`))
	times := mac("checkbox-matrix", par("name", "times")+par("label", "Times")+par("rows", `[{"label":"Monday"}]`)+par("columns", `[{"label":"Morning"},{"label":"Evening"}]`))

	config, page := build(restrictions + preferences + drinks + times +
		mac("conditional-fields", par("field", "restrictions")+par("fieldValue", "No")+par("action", "hide")+par("target", "preferences")) +
		mac("conditional-fields", par("conditions", `[{"field":"restrictions","fieldValue":"y","action":"Show","target":"drinks"}]`)))
	for _, want := range []string{
		`{"id":"preferences","type":"text","label":"Preferences","show_if":{"field":"restrictions","op":"ne","value":"n"}}`,
		`{"id":"matrix_drinks","type":"heading","label":"Drinks","show_if":{"field":"restrictions","op":"eq","value":"y"}}`,
		`{"id":"drinks_coffee","type":"radio","label":"Drinks: Coffee","default":"1","options":[{"value":"1","label":"Like"},{"value":"0","label":"Dislike"}],"show_if":{"field":"restrictions","op":"eq","value":"y"}}`,
		`{"id":"drinks_tea","type":"radio","label":"Drinks: Tea","default":"1",`,
		`{"id":"times_monday","type":"checkboxes","label":"Times: Monday","options":[{"value":"Morning","label":"Morning"},{"value":"Evening","label":"Evening"}]}`,
	} {
		if !strings.Contains(config, want) {
			t.Errorf("settings lack %s\n%s", want, config)
		}
	}
	if !strings.Contains(page, `&#34;complete&#34;:true`) && !strings.Contains(page, `"complete":true`) {
		t.Errorf("the form is fully converted but not marked complete:\n%s", page)
	}

	// conditions the wiki cannot hold stay out, and the form says so
	for name, fields := range map[string]string{
		"deciding field below":    preferences + restrictions + mac("conditional-fields", par("field", "restrictions")+par("fieldValue", "y")+par("action", "hide")+par("target", "preferences")),
		"value that is no choice": restrictions + preferences + mac("conditional-fields", par("field", "restrictions")+par("fieldValue", "Maybe")+par("action", "hide")+par("target", "preferences")),
		"other action":            restrictions + preferences + mac("conditional-fields", par("field", "restrictions")+par("fieldValue", "y")+par("action", "goto")+par("target", "preferences")),
		"second condition":        restrictions + preferences + mac("conditional-fields", par("conditions", `[{"field":"restrictions","value":"y","action":"show","target":"preferences"},{"field":"restrictions","value":"n","action":"hide","target":"preferences"}]`)),
		"matrix decides":          drinks + preferences + mac("conditional-fields", par("field", "drinks")+par("fieldValue", "1")+par("action", "show")+par("target", "preferences")),
		"unknown target":          restrictions + preferences + mac("conditional-fields", par("field", "restrictions")+par("fieldValue", "y")+par("action", "show")+par("target", "other")),
		"matrix without rows":     preferences + mac("radio-matrix", par("name", "m")+par("columns", `[{"label":"A"}]`)),
	} {
		config, page := build(fields)
		if strings.Contains(page, `"complete":true`) || strings.Contains(page, `&#34;complete&#34;:true`) {
			t.Errorf("%s: the form is marked complete", name)
		}
		if name != "second condition" && strings.Contains(config, "show_if") {
			t.Errorf("%s: a condition was built: %s", name, config)
		}
		if name == "second condition" && strings.Count(config, "show_if") != 1 {
			t.Errorf("%s: want exactly the first condition: %s", name, config)
		}
	}
}

// pluginBackup builds the backup of plugin tables of an XML export.
// tables: name -> columns and rows; a value "<nil>" is not set, a value
// starting with "#" is an integer, "?" a boolean, else a string.
func pluginBackup(tables map[string][][]string) string {
	var b strings.Builder
	b.WriteString(`<?xml version='1.0' encoding='UTF-8'?>` + "\n" + `<backup xmlns="http://www.atlassian.com/ao" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">` +
		`<database><meta key="database.name" value="SECRET Database"/></database>`)
	names := make([]string, 0, len(tables))
	for name := range tables {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		rows := tables[name]
		b.WriteString(`<data tableName="` + name + `">`)
		for _, c := range rows[0] {
			b.WriteString(`<column name="` + c + `"/>`)
		}
		for _, row := range rows[1:] {
			b.WriteString("\n    <row>")
			for _, v := range row {
				switch {
				case v == "<nil>":
					b.WriteString(`<string xsi:nil="true"/>`)
				case strings.HasPrefix(v, "#"):
					b.WriteString(`<integer>` + v[1:] + `</integer>`)
				case strings.HasPrefix(v, "?"):
					b.WriteString(`<boolean>` + v[1:] + `</boolean>`)
				default:
					b.WriteString(`<string>` + strings.NewReplacer("&", "&amp;", "<", "&lt;").Replace(v) + `</string>`)
				}
			}
			b.WriteString("</row>")
		}
		b.WriteString("\n  </data>")
	}
	return b.String() + "</backup>"
}

// testPluginTables: a calendar with a calendar of events inside it, a
// subscription, two events, rights and links of the navigation.
func testPluginTables() map[string][][]string {
	const store = "com.atlassian.confluence.extra.calendar3.calendarstore."
	return map[string][][]string{
		tableCalendars: {{"ID", "NAME", "DESCRIPTION", "PARENT_ID", "SPACE_KEY", "STORE_KEY", "COLOUR", "TIME_ZONE_ID", "CREATOR", "CREATED", "SUBSCRIPTION_ID"},
			{"c-child", "SECRET Events", "<nil>", "c-top", "<nil>", store + "generic.GenericLocalSubCalendarDataStore", "subcalendar-blue", "Europe/Vienna", "k1", "#1720396800000", "<nil>"},
			{"c-top", "SECRET Team", "SECRET about", "<nil>", "KEY", store + "generic.GenericSubCalendarDataStore", "subcalendar-blue", "Europe/Vienna", "k1", "#1720396800000", "<nil>"},
			{"c-feed", "SECRET Feed", "<nil>", "<nil>", "KEY", store + "SubscriptionCalendarDataStore", "subcalendar-red", "UTC", "k1", "#1720396800000", "<nil>"}},
		tableCalProps:  {{"ID", "KEY", "SUB_CALENDAR_ID", "VALUE"}, {"#1", "sourceLocation", "c-feed", "https://example.com/feed.ics?token=SECRETTOKEN"}},
		tableCalSpaces: {{"ID", "SPACE_KEY", "SUB_CALENDAR_ID"}, {"#1", "KEY", "c-top"}, {"#2", "OTHER", "c-top"}},
		tableCalUsers:  {{"ID", "SUB_CALENDAR_ID", "TYPE", "USER_KEY"}, {"#1", "c-top", "VIEW", "k1"}, {"#2", "c-top", "EDIT", "nobody-known"}, {"#3", "c-top", "<nil>", "k1"}},
		tableEvents: {{"ID", "SUB_CALENDAR_ID", "SUMMARY", "DESCRIPTION", "LOCATION", "URL", "UTC_START", "UTC_END", "ALL_DAY", "RECURRENCE_RULE", "ORGANISER", "VEVENT_UID"},
			{"#1", "c-child", "SECRET Standup", "SECRET text", "SECRET room", "https://example.com/meet", "#1781240400000", "#1781265600000", "?false", "FREQ=WEEKLY;BYDAY=MO", "k1", "uid-1"},
			{"#2", "c-child", "SECRET Day off", "<nil>", "<nil>", "javascript:alert(1)", "#1720396800000", "#1720483200000", "?true", "<nil>", "k1", "uid-2"},
			{"#3", "c-gone", "SECRET lost", "<nil>", "<nil>", "<nil>", "#1720396800000", "#1720483200000", "?true", "<nil>", "k1", "uid-3"}},
		tableEventInvited: {{"EVENT_ID", "ID", "INVITEE_ID"}, {"#1", "#1", "k1"}},
		tableEventExcl:    {{"EVENT_ID", "ID", "EXCLUSION"}, {"#1", "#1", "#1781845200000"}},
		tableSidebarLinks: {{"CATEGORY", "CUSTOM_TITLE", "DEST_PAGE_ID", "HARDCODED_URL", "HIDDEN", "ID", "POSITION", "SPACE_KEY", "TYPE", "WEB_ITEM_KEY"},
			{"MAIN", "<nil>", "#-2", "<nil>", "<nil>", "#1", "#11", "KEY", "WEB_ITEM", "spacebar-pages"},
			{"QUICK", "SECRET Handbook", "#-1", "https://example.com/handbook", "?false", "#2", "#2", "KEY", "EXTERNAL_LINK", "<nil>"},
			{"QUICK", "SECRET Home", "#1", "<nil>", "?false", "#3", "#1", "KEY", "PINNED_PAGE", "<nil>"},
			{"QUICK", "SECRET Bad", "#-1", "javascript:alert(1)", "?false", "#4", "#3", "KEY", "EXTERNAL_LINK", "<nil>"}},
		"AO_123456_SOMETHING": {{"ID", "TITLE"}, {"#1", "SECRET unknown table"}},
	}
}

// writePluginExport writes an XML export with one page and the backup of
// the plugin tables.
func writePluginExport(t *testing.T) string {
	t.Helper()
	const pages = "com.atlassian.confluence.pages"
	entities := `<hibernate-generic>` +
		obj("Space", "com.atlassian.confluence.spaces", "100", str("name", "SECRET Space")+str("key", "KEY")+ref("homePage", "Page", "1")) +
		obj("Page", pages, "1", str("title", "SECRET Home")+raw("version", "1")+str("contentStatus", "current")+ref("space", "Space", "100")+
			`<property name="creator" class="ConfluenceUserImpl" package="x"><id name="key"><![CDATA[k1]]></id></property>`) +
		`<object class="ConfluenceUserImpl" package="x"><id name="key"><![CDATA[k1]]></id>` + str("name", "secret.person") + `</object>` +
		`</hibernate-generic>`
	file := filepath.Join(t.TempDir(), "export.zip")
	f, err := os.Create(file)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for _, entry := range [][2]string{{"entities.xml", entities}, {"exportDescriptor.properties", "exportType=all\n"},
		{"plugin-data/", ""}, {"plugin-data/com.atlassian.activeobjects.confluence.spi/", ""}, {pluginDataName, pluginBackup(testPluginTables())}} {
		w, err := zw.Create(entry[0])
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, entry[1]); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	return file
}

// Calendars, events and links of the navigation come from the tables of
// plugins, in an XML export from their backup.
func TestBuildPluginTables(t *testing.T) {
	e, err := Open(writePluginExport(t), DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	out := filepath.Join(t.TempDir(), "out.ewikiimport")
	if _, err := Build(e, out, true); err != nil {
		t.Fatal(err)
	}
	m, lines, _ := readImport(t, out)
	if !contains(m.Questions, "calendars") || !contains(m.Questions, "calendar_subscriptions") || !contains(m.Needs, "kind:calendar") || !contains(m.Needs, "kind:shortcut") {
		t.Errorf("questions %v needs %v", m.Questions, m.Needs)
	}
	user := ofKind(lines, "user")[0].Ref
	cal := map[string]importfile.Line{}
	var order []string
	for _, c := range ofKind(lines, "calendar") {
		cal[c.Name] = c
		order = append(order, c.Type)
	}
	top, child, feed := cal["SECRET Team"], cal["SECRET Events"], cal["SECRET Feed"]
	if len(cal) != 3 || order[len(order)-1] != "events" || top.Type != "calendar" || top.Category != "c-s100" || len(top.ShownIn) != 0 || top.TimeZone != "Europe/Vienna" ||
		top.CreatedBy != user || top.CreatedAt != "2024-07-08T00:00:00Z" || child.Parent != top.Ref || child.Type != "events" ||
		feed.Type != "subscription" || feed.Settings["sourceLocation"] == "" {
		t.Fatalf("calendars (a calendar before the one inside it): %+v", ofKind(lines, "calendar"))
	}
	ev := ofKind(lines, "event")
	if len(ev) != 2 {
		t.Fatalf("events: %+v", ev)
	}
	if a := ev[0]; a.Calendar != child.Ref || a.Start != "2026-06-12T05:00:00Z" || a.End != "2026-06-12T12:00:00Z" || a.AllDay || a.Recurrence != "FREQ=WEEKLY;BYDAY=MO" ||
		a.URL != "https://example.com/meet" || a.Author != user || len(a.Invitees) != 1 || a.Invitees[0] != user || len(a.Exclusions) != 1 || a.Exclusions[0] != "2026-06-19T05:00:00Z" {
		t.Errorf("event: %+v", a)
	}
	// Security: an address that is no address of the web is not carried over
	if b := ev[1]; !b.AllDay || b.URL != "" {
		t.Errorf("event with an unsafe address: %+v", b)
	}
	sc := ofKind(lines, "shortcut")
	if len(sc) != 2 || sc[0].To != "e-1" || sc[0].Category != "c-s100" || sc[1].URL != "https://example.com/handbook" || sc[1].To != "" {
		t.Errorf("shortcuts (in their order, none for an entry of the system or an unsafe address): %+v", sc)
	}
	// Security: a right without a kind grants nothing
	var rights []importfile.Line
	for _, p := range ofKind(lines, "permission") {
		if p.Calendar != "" {
			rights = append(rights, p)
		}
	}
	if len(rights) != 2 || rights[1].SourceRights[0] != "EDIT" || rights[0].Calendar != top.Ref || rights[0].Subject != user || !rights[0].Restrict || rights[0].SourceRights[0] != "VIEW" || len(rights[0].Rights) != 0 {
		t.Errorf("rights on calendars: %+v", rights)
	}
	skipped := map[string]int{}
	for _, s := range ofKind(lines, "skipped") {
		skipped[s.Source.Kind]++
	}
	if skipped["event"] != 1 || skipped["shortcut"] != 1 || skipped["calendar right"] != 1 {
		t.Errorf("skipped: %v", skipped)
	}
}

// The anonymized copy keeps the tables of plugins without their content,
// and the report and the import file of the copy have the same structure.
func TestAnonymizedPluginTables(t *testing.T) {
	file := writePluginExport(t)
	want := analyzeFile(t, file)
	tables := 0
	for _, o := range want.Objects {
		if strings.HasPrefix(o.Class, "table:AO_") {
			tables++
		}
	}
	if tables != len(testPluginTables()) {
		t.Fatalf("the report lists %d plugin tables, want %d", tables, len(testPluginTables()))
	}
	data, _ := json.Marshal(want)
	if secret.Match(data) {
		t.Fatal("content of a plugin table in the report")
	}
	out, _ := anonymizeFile(t, file, AnonymizeOptions{})
	for name, content := range readZip(t, out) {
		if secret.MatchString(name+"\n"+content) || strings.Contains(content, "1781240400000") || strings.Contains(content, "javascript") {
			t.Errorf("%s: content survived", name)
		}
	}
	got := analyzeFile(t, out)
	if !reflect.DeepEqual(got.Objects, want.Objects) {
		t.Errorf("the report of the copy differs from the one of the original")
	}
	// the copy still gives calendars, events and links
	e, err := Open(out, DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	imp := filepath.Join(t.TempDir(), "copy.ewikiimport")
	if _, err := Build(e, imp, true); err != nil {
		t.Fatal(err)
	}
	_, lines, _ := readImport(t, imp)
	if c, ev := ofKind(lines, "calendar"), ofKind(lines, "event"); len(c) != 3 || len(ev) != 2 || ev[0].Start != "2000-01-01T00:00:00Z" || ev[0].Recurrence != "FREQ=WEEKLY;BYDAY=MO" {
		t.Errorf("calendars %d, events %+v", len(c), ev)
	}
}

// lossCount is the count of a kind of loss in the manifest.
func lossCount(m *importfile.Manifest, kind string) int {
	for _, l := range m.Losses {
		if l.What == kind {
			return l.Count
		}
	}
	return 0
}
