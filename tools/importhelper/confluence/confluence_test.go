package confluence

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/tools/importhelper/capabilities"
	"github.com/mtsonline/enterprisewiki/tools/importhelper/report"
)

// The test export is built by hand in the shape public descriptions of the
// format give. Every piece of content carries the word SECRET, so that the
// tests can tell content from structure.

const testBody = `<p>SECRET text with <strong>SECRET bold</strong> &amp; more</p>` +
	`<ac:structured-macro ac:name="toc" ac:schema-version="1" ac:macro-id="0a1b2c3d-0000-4000-8000-000000000001">` +
	`<ac:parameter ac:name="maxLevel">3</ac:parameter><ac:parameter ac:name="printable">false</ac:parameter></ac:structured-macro>` +
	`<ac:structured-macro ac:name="info" ac:schema-version="1"><ac:parameter ac:name="title">SECRET title of box</ac:parameter>` +
	`<ac:rich-text-body><p>SECRET inside</p>` +
	`<ac:structured-macro ac:name="code"><ac:parameter ac:name="language">SECRETlang</ac:parameter>` +
	`<ac:plain-text-body><![CDATA[if (a[b[0]] > 1) { SECRET_code(); } <secretTag>]] ></ac:plain-text-body></ac:structured-macro>` +
	`</ac:rich-text-body></ac:structured-macro>` +
	`<ac:structured-macro ac:name="inhouse-secretproject-macro"><ac:parameter ac:name="customer">SECRET customer</ac:parameter>` +
	`<ac:parameter ac:name="page"><ac:link><ri:page ri:content-title="SECRET Page One" ri:space-key="SECRETKEY"/></ac:link></ac:parameter></ac:structured-macro>` +
	`<p><ac:link><ri:page ri:content-title="SECRET Page One"/><ac:plain-text-link-body><![CDATA[SECRET link text]] ></ac:plain-text-link-body></ac:link>` +
	`<ac:link><ri:user ri:userkey="ff8080814a2b3c4d014a2b3c4d5e0001"/></ac:link>` +
	`<ac:image ac:width="200" ac:alt="SECRET alt"><ri:attachment ri:filename="SECRET plan.PDF"/></ac:image>` +
	`<a href="https://secret.example.org/SECRET">SECRET</a><!-- SECRET comment --><secretelement secretattr="SECRET">x</secretelement></p>` +
	`<ac:macro ac:name="note"><ac:rich-text-body><p>SECRET old style</p></ac:rich-text-body></ac:macro>` +
	`<table class="confluenceTable secretclass"><tbody><tr><td colspan="2" style="background-image: url(SECRET)">SECRET cell</td></tr></tbody></table>`

func obj(class, pkg, id, inner string) string {
	return `<object class="` + class + `" package="` + pkg + `"><id name="id">` + id + `</id>` + inner + "</object>\n"
}

func str(name, v string) string {
	return `<property name="` + name + `"><![CDATA[` + strings.ReplaceAll(v, "]]>", "]] >") + `]]></property>`
}

func raw(name, v string) string { return `<property name="` + name + `">` + v + `</property>` }

func ref(name, class, id string) string {
	return `<property name="` + name + `" class="` + class + `" package="x"><id name="id">` + id + `</id></property>`
}

const userRef = `<property name="creator" class="ConfluenceUserImpl" package="com.atlassian.confluence.user"><id name="key"><![CDATA[ff8080814a2b3c4d014a2b3c4d5e0001]]></id></property>`

func testEntities() string {
	const pages, core = "com.atlassian.confluence.pages", "com.atlassian.confluence.core"
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n" + `<hibernate-generic datetime="2026-11-30 10:11:12">` + "\n")
	b.WriteString(obj("Space", "com.atlassian.confluence.spaces", "100",
		str("name", "SECRET Space")+str("key", "SECRETKEY")+str("lowerKey", "secretkey")+str("spaceType", "global")+str("spaceStatus", "CURRENT")+
			ref("homePage", "Page", "200")+raw("creationDate", "2020-05-06 07:08:09.123")+userRef))
	b.WriteString(obj("Page", pages, "200",
		str("title", "SECRET Page One")+str("lowerTitle", "secret page one")+raw("version", "2")+raw("hibernateVersion", "7")+
			str("contentStatus", "current")+str("versionComment", "SECRET comment on version")+ref("space", "Space", "100")+userRef+
			`<collection name="bodyContents" class="java.util.Collection"><element class="BodyContent" package="`+core+`"><id name="id">300</id></element></collection>`+
			raw("creationDate", "2021-01-02 03:04:05.678")))
	b.WriteString(obj("Page", pages, "201",
		str("title", "SECRET Page One")+str("lowerTitle", "secret page one")+raw("version", "1")+str("contentStatus", "current")+
			ref("originalVersion", "Page", "200")+ref("space", "Space", "100")))
	b.WriteString(obj("BodyContent", core, "300", str("body", testBody)+ref("content", "Page", "200")+raw("bodyType", "2")))
	b.WriteString(obj("BodyContent", core, "301",
		str("body", `<p>SECRET old</p><ac:structured-macro ac:name="toc"/>`)+ref("content", "Page", "201")+raw("bodyType", "2")))
	b.WriteString(obj("Comment", pages, "210", str("contentStatus", "current")+ref("containerContent", "Page", "200")))
	b.WriteString(obj("BodyContent", core, "310", str("body", "h1. SECRET wiki {toc}")+ref("content", "Comment", "210")+raw("bodyType", "0")))
	b.WriteString(obj("Attachment", pages, "400",
		str("title", "SECRET plan.PDF")+str("lowerTitle", "secret plan.pdf")+raw("version", "1")+str("contentStatus", "current")+
			ref("containerContent", "Page", "200")+str("mediaType", "application/pdf")+raw("fileSize", "13")))
	b.WriteString(obj("Attachment", pages, "401",
		str("title", "SECRET missing.docx")+raw("version", "3")+str("contentStatus", "current")+ref("containerContent", "Page", "200")))
	b.WriteString(obj("CustomContentEntityObject", "com.atlassian.confluence.content", "500",
		str("title", "SECRET question")+str("contentStatus", "current")+str("pluginModuleKey", "com.example.questions:question")))
	b.WriteString(obj("Label", "com.atlassian.confluence.labels", "600", str("name", "secretlabel")+str("namespace", "global")))
	b.WriteString(obj("SpacePermission", "com.atlassian.confluence.security", "700",
		str("type", "VIEWSPACE")+str("group", "SECRET-group")+ref("space", "Space", "100")))
	b.WriteString(`<object class="ConfluenceUserImpl" package="com.atlassian.confluence.user"><id name="key"><![CDATA[ff8080814a2b3c4d014a2b3c4d5e0001]]></id>` +
		str("name", "secret.person") + str("lowerName", "secret.person") + str("email", "secret.person@secret.example.org") + "</object>\n")
	b.WriteString(obj("SomethingNew", "com.example", "800", str("surprise", "SECRET unknown property")+raw("counter", "42")))
	b.WriteString("</hibernate-generic>\n")
	return b.String()
}

func writeTestExport(t *testing.T, entities string) string {
	t.Helper()
	return writeTestExportFiles(t, entities, "SECRET bytes!")
}

// writeTestExportFiles writes the export with the given content for the
// files of attachments.
func writeTestExportFiles(t *testing.T, entities, attachment string) string {
	t.Helper()
	return writeTestExportWith(t, entities, attachment, "ID,CONTENT_ID,BODY\n1,200,SECRET task\n", "SECRET plugin data")
}

// writeTestExportWith also sets the content of the table of a plugin and
// of a file of plugin data.
func writeTestExportWith(t *testing.T, entities, attachment, table, pluginData string) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "export.zip")
	f, err := os.Create(file)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	add := func(name, content string) {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, content); err != nil {
			t.Fatal(err)
		}
	}
	add("exportDescriptor.properties", "#Mon Nov 30 10:11:12 CET 2026 SECRET\nexportType=space\nbuildNumber=9012\nspaceKey=SECRETKEY\nbackupAttachments=true\ndefaultUsersGroup=SECRET-users\nao.data.version.com.example.plugin=1.2.3\n")
	add("entities.xml", entities)
	add("attachments/200/400/1", attachment)
	add("attachments/200/999/1", attachment)
	add("AO_BAF3AA_AOINLINE_TASK.csv", table)
	add("plugin-data/SECRET folder/SECRET file.txt", pluginData)
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return file
}

func analyzeFile(t *testing.T, file string) *report.Report {
	t.Helper()
	e, err := Open(file, DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	r, err := Analyze(e)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func macro(r *report.Report, name string) *report.Macro {
	for i := range r.Macros {
		if r.Macros[i].Name == name {
			return &r.Macros[i]
		}
	}
	return nil
}

var secret = regexp.MustCompile(`(?i)secret`)

func TestAnalyzeFindsStructure(t *testing.T) {
	r := analyzeFile(t, writeTestExport(t, testEntities()))

	toc := macro(r, "toc")
	if toc == nil || toc.Uses != 2 || toc.UsesCurrent != 1 || toc.Catalog != "builtin" || toc.Bodies != 2 {
		t.Fatalf("toc: %+v", toc)
	}
	if len(toc.Parameters) != 2 || toc.Parameters[0].Name != "maxLevel" || toc.Parameters[0].Kinds["int"] != 1 || toc.Parameters[1].Kinds["bool"] != 1 {
		t.Fatalf("toc parameters: %+v", toc.Parameters)
	}
	if code := macro(r, "code"); code == nil || code.BodyKinds["plain-text"] != 1 || code.Parents["info"] != 1 {
		t.Fatalf("code: %+v", code)
	}
	if info := macro(r, "info"); info == nil || info.BodyKinds["rich-text"] != 1 || info.Parameters[0].Kinds["text"] != 1 {
		t.Fatalf("info: %+v", info)
	}
	if note := macro(r, "note"); note == nil || note.Legacy != 1 {
		t.Fatalf("note: %+v", note)
	}
	// The in-house macro is reported by name (the name is what a developer
	// has to research), marked as unknown, with its parameter names.
	own := macro(r, "inhouse-secretproject-macro")
	if own == nil || own.Catalog != "unknown" || len(own.Parameters) != 2 || own.Parameters[1].Kinds["reference"] != 1 {
		t.Fatalf("in-house macro: %+v", own)
	}

	a := r.Attachments
	if a.Objects != 2 || a.Files != 2 || a.Matched != 1 || a.MissingFiles != 1 || a.OrphanFiles != 1 {
		t.Fatalf("attachments: %+v", a)
	}
	if r.Export.Descriptor["exportType"] != "space" || r.Export.Descriptor["ao.data.version.com.example.plugin"] != "1.2.3" {
		t.Fatalf("descriptor: %+v", r.Export.Descriptor)
	}
	if _, ok := r.Export.Descriptor["spaceKey"]; ok {
		t.Fatal("the key of the space is content and must not be in the report")
	}
	codes := map[string]bool{}
	for _, f := range r.Findings {
		codes[f.Code] = true
	}
	for _, want := range []string{"macros-not-in-catalog", "wiki-markup-bodies", "unknown-elements", "attachment-files-missing", "attachment-files-unmatched"} {
		if !codes[want] {
			t.Errorf("finding %s is missing", want)
		}
	}
}

// The report lists structure only. The one place where a name from the
// export shows is the name of a macro, a parameter or a plugin key.
func TestReportHasNoContent(t *testing.T) {
	r := analyzeFile(t, writeTestExport(t, testEntities()))
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	clean := strings.ReplaceAll(string(data), "inhouse-secretproject-macro", "")
	if m := secret.FindStringIndex(clean); m != nil {
		t.Fatalf("content in the report near %q", clean[max(0, m[0]-80):min(len(clean), m[1]+40)])
	}
	var text bytes.Buffer
	for _, lang := range []string{"en", "de"} {
		if err := r.WriteText(&text, lang); err != nil {
			t.Fatal(err)
		}
	}
	if secret.MatchString(strings.ReplaceAll(text.String(), "inhouse-secretproject-macro", "")) {
		t.Fatal("content in the text form of the report")
	}
}

func anonymizeFile(t *testing.T, file string, opt AnonymizeOptions) (string, *AnonymizeResult) {
	t.Helper()
	e, err := Open(file, DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	out := filepath.Join(t.TempDir(), "copy.zip")
	res, err := Anonymize(e, out, opt)
	if err != nil {
		t.Fatal(err)
	}
	return out, res
}

func readZip(t *testing.T, file string) map[string]string {
	t.Helper()
	zr, err := zip.OpenReader(file)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	out := map[string]string{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		out[f.Name] = string(data)
	}
	return out
}

func TestAnonymizedCopyHasNoContent(t *testing.T) {
	out, res := anonymizeFile(t, writeTestExport(t, testEntities()), AnonymizeOptions{})
	for name, content := range readZip(t, out) {
		all := strings.ReplaceAll(name+"\n"+content, "inhouse-secretproject-macro", "")
		if m := secret.FindStringIndex(all); m != nil {
			t.Errorf("%s: content near %q", name, all[max(0, m[0]-80):min(len(all), m[1]+40)])
		}
		if strings.Contains(content, "2026-11-30") || strings.Contains(content, "2021-01-02") {
			t.Errorf("%s: a date survived", name)
		}
		if strings.HasPrefix(name, "attachments/") && content != "" {
			t.Errorf("%s is not empty", name)
		}
	}
	if res.Objects != 14 || res.Files != 2 {
		t.Fatalf("result: %+v", res)
	}
	if !contains(res.KeptNames, "macro inhouse-secretproject-macro") || !contains(res.KeptNames, "plugin com.example.questions:question") {
		t.Fatalf("names that stay readable are not listed: %v", res.KeptNames)
	}
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// The copy is only useful if the importer sees the same structure in it:
// the analysis of the copy equals the analysis of the original.
func TestAnonymizedCopyKeepsStructure(t *testing.T) {
	file := writeTestExport(t, testEntities())
	want := analyzeFile(t, file)
	out, _ := anonymizeFile(t, file, AnonymizeOptions{})
	got := analyzeFile(t, out)

	if !reflect.DeepEqual(got.Macros, want.Macros) {
		t.Errorf("macros differ:\n got %+v\nwant %+v", got.Macros, want.Macros)
	}
	if !reflect.DeepEqual(got.Elements, want.Elements) {
		t.Errorf("elements differ:\n got %+v\nwant %+v", got.Elements, want.Elements)
	}
	if !reflect.DeepEqual(got.Content, want.Content) {
		t.Errorf("content differs:\n got %+v\nwant %+v", got.Content, want.Content)
	}
	if !reflect.DeepEqual(got.Objects, want.Objects) {
		t.Errorf("objects differ:\n got %+v\nwant %+v", got.Objects, want.Objects)
	}
	g, w := got.Attachments, want.Attachments
	g.FileBytes, w.FileBytes = 0, 0
	if !reflect.DeepEqual(g, w) {
		t.Errorf("attachments differ:\n got %+v\nwant %+v", g, w)
	}

	// References still match: the title of the page, the link to it, the
	// key of the space and the user are the same pseudonym everywhere.
	entities := readZip(t, out)["entities.xml"]
	title := regexp.MustCompile(`<property name="title"><!\[CDATA\[(Title [0-9a-f]{10})\]\]>`).FindStringSubmatch(entities)
	if title == nil || strings.Count(entities, `ri:content-title="`+title[1]+`"`) != 2 {
		t.Errorf("links do not point to the pseudonym of the page title")
	}
	if strings.Count(entities, "title "+strings.TrimPrefix(title[1], "Title ")) != 2 {
		t.Errorf("lower-case title does not match the title")
	}
	key := regexp.MustCompile(`<property name="key"><!\[CDATA\[(SP[0-9A-F]{8})\]\]>`).FindStringSubmatch(entities)
	if key == nil || !strings.Contains(entities, `ri:space-key="`+key[1]+`"`) ||
		!strings.Contains(readZip(t, out)["exportDescriptor.properties"], "spaceKey="+key[1]) {
		t.Errorf("space key is not the same pseudonym everywhere")
	}
	user := regexp.MustCompile(`<id name="key"><!\[CDATA\[([0-9a-f]{32})\]\]>`).FindStringSubmatch(entities)
	if user == nil || !strings.Contains(entities, `ri:userkey="`+user[1]+`"`) {
		t.Errorf("user key is not the same pseudonym everywhere")
	}
	if !strings.Contains(entities, `ri:filename="file-`) || !strings.Contains(entities, `.PDF"`) {
		t.Errorf("file name lost its extension")
	}
}

func TestKeepDates(t *testing.T) {
	out, _ := anonymizeFile(t, writeTestExport(t, testEntities()), AnonymizeOptions{KeepDates: true})
	if !strings.Contains(readZip(t, out)["entities.xml"], "2021-01-02 03:04:05.678") {
		t.Fatal("dates were not kept")
	}
}

// The final check must notice content that a rule let through.
func TestLeakCheckFindsContent(t *testing.T) {
	const header = "ID,CONTENT_ID,BODY\n"
	file := writeTestExportWith(t, testEntities(), "", header, "")
	p, err := newPseudonymizer(false)
	if err != nil {
		t.Fatal(err)
	}
	if err := leakCheck(file, p, DefaultLimits()); err != nil {
		t.Fatalf("nothing was replaced yet: %v", err)
	}
	for _, v := range []string{"SECRET inside", "SECRET Page One", "SECRET plan.PDF", "secret.person@secret.example.org", "SECRET folder"} {
		p, _ := newPseudonymizer(false)
		p.remember(stateReplaced, v)
		if err := leakCheck(file, p, DefaultLimits()); !errors.Is(err, ErrLeak) {
			t.Errorf("%q in the copy was not found: %v", v, err)
		}
	}
	if err := leakCheck(writeTestExportWith(t, testEntities(), "bytes", header, ""), p, DefaultLimits()); !errors.Is(err, ErrLeak) {
		t.Errorf("a file of an attachment with content was not found: %v", err)
	}
	if err := leakCheck(writeTestExportWith(t, testEntities(), "", header, "data"), p, DefaultLimits()); !errors.Is(err, ErrLeak) {
		t.Errorf("another file with content was not found: %v", err)
	}
	if err := leakCheck(writeTestExportWith(t, testEntities(), "", header+"1,200,task\n", ""), p, DefaultLimits()); !errors.Is(err, ErrLeak) {
		t.Errorf("rows in the table of a plugin were not found: %v", err)
	}
}

func TestHostileInput(t *testing.T) {
	// no entities.xml
	file := filepath.Join(t.TempDir(), "other.zip")
	f, _ := os.Create(file)
	zw := zip.NewWriter(f)
	_, _ = zw.Create("notes.txt")
	_ = zw.Close()
	_ = f.Close()
	if _, err := Open(file, DefaultLimits()); !errors.Is(err, ErrNotAnExport) {
		t.Fatalf("err = %v", err)
	}

	// limits
	big := writeTestExport(t, testEntities())
	for name, lim := range map[string]Limits{
		"xml":    {MaxXMLBytes: 100, MaxObjectBytes: 1 << 20, MaxEntries: 100, MaxDepth: 64},
		"object": {MaxXMLBytes: 1 << 30, MaxObjectBytes: 200, MaxEntries: 100, MaxDepth: 64},
		"depth":  {MaxXMLBytes: 1 << 30, MaxObjectBytes: 1 << 20, MaxEntries: 100, MaxDepth: 1},
	} {
		e, err := Open(big, lim)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Analyze(e); err == nil {
			t.Errorf("limit %s was not enforced", name)
		}
		e.Close()
	}
	if _, err := Open(big, Limits{MaxEntries: 2}); err == nil {
		t.Error("limit of files was not enforced")
	}

	// broken and truncated markup is read without failing
	broken := `<hibernate-generic><object class="Page"><id name="id">1</id><property name="title"><![CDATA[SECRET` +
		`</object><object class="BodyContent"><property name="body"><![CDATA[<p>SECRET <ac:structured-macro ac:name="toc"><b>]]></property>`
	out, _ := anonymizeFile(t, writeTestExport(t, broken), AnonymizeOptions{})
	if secret.MatchString(readZip(t, out)["entities.xml"]) {
		t.Error("content survived in broken markup")
	}
}

// The catalog is complete in itself: unique names, known kinds and sources.
func TestCatalog(t *testing.T) {
	c, err := LoadCatalog()
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Macros) < 70 {
		t.Fatalf("only %d macros", len(c.Macros))
	}
	seen := map[string]bool{}
	for _, m := range c.Macros {
		if seen[m.Name] || !keepShape[kMacroName].MatchString(m.Name) {
			t.Errorf("name %q is double or not an identifier", m.Name)
		}
		seen[m.Name] = true
		if m.Body != "none" && m.Body != "rich-text" && m.Body != "plain-text" {
			t.Errorf("%s: body %q", m.Name, m.Body)
		}
		if c.sourceURL(m.Source) == "" || m.Does == "" || m.Title == "" && m.Origin == "builtin" {
			t.Errorf("%s: source, title or description is missing", m.Name)
		}
		if (m.Origin == "app") != (m.App != "") {
			t.Errorf("%s: a macro of an app names its app, and only such a macro", m.Name)
		}
		if m.Origin != "builtin" && m.Origin != "app" && m.Origin != "observed" {
			t.Errorf("%s: origin %q", m.Name, m.Origin)
		}
	}
}

// writeTableExport writes an export in the table format. Files are named
// .csv.gz whether or not they are compressed, as public samples show.
func writeTableExport(t *testing.T, compress bool) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "tables.zip")
	f, err := os.Create(file)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	add := func(name, content string) {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if compress && strings.HasSuffix(name, ".gz") {
			gz := gzip.NewWriter(w)
			_, _ = io.WriteString(gz, content)
			if err := gz.Close(); err != nil {
				t.Fatal(err)
			}
			return
		}
		if _, err := io.WriteString(w, content); err != nil {
			t.Fatal(err)
		}
	}
	add("exportDescriptor.properties.gz", "exportFormat=csv\nexportType=space\nsource=cloud\nspaceKey=SECRETKEY\n")
	add("content.csv.gz", "contentid,contenttype,title,version,prevver,content_status,pageid,pluginkey\r\n"+
		"200,PAGE,SECRET Page One,2,,current,,\r\n"+
		"201,PAGE,SECRET Page One,1,200,current,,\r\n"+
		"400,ATTACHMENT,SECRET plan.pdf,1,,current,200,\r\n"+
		"401,ATTACHMENT,SECRET site.png,1,,current,200,\r\n"+
		"500,CUSTOM,SECRET custom,1,,current,200,com.example.app:thing\r\n")
	add("contentproperties.csv.gz", "propertyid,propertyname,stringval,longval,dateval,contentid\r\n"+
		"1,MEDIA_TYPE,application/pdf,,,400\r\n2,FILESTORE_ID,0a1b2c3d-0000-4000-8000-00000000abcd,,,401\r\n")
	add("bodycontent.csv.gz", "bodycontentid,body,contentid,bodytypeid\r\n"+
		"300,\"<p>SECRET, with \"\"quotes\"\" and\r\na line break</p><ac:structured-macro ac:name=\"\"toc\"\"><ac:parameter ac:name=\"\"maxLevel\"\">2</ac:parameter></ac:structured-macro>\",200,2\r\n"+
		"301,\"<ac:structured-macro ac:name=\"\"toc\"\"/>\",201,2\r\n"+
		"302,SECRET raw,500,1\r\n")
	add("spaces.csv.gz", "spaceid,spacename,spacekey,spacetype\r\n100,SECRET Space,SECRETKEY,global\r\n")
	add("attachments/200/400/1", "SECRET bytes")
	add("attachments/0a1b2c3d-0000-4000-8000-00000000abcd", "SECRET bytes")
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return file
}

func TestAnalyzeTables(t *testing.T) {
	for _, compress := range []bool{false, true} {
		file := writeTableExport(t, compress)
		r := analyzeFile(t, file)
		if r.Export.Format != "csv" || r.Export.Descriptor["source"] != "cloud" {
			t.Fatalf("export: %+v", r.Export)
		}
		toc := macro(r, "toc")
		if toc == nil || toc.Uses != 2 || toc.UsesCurrent != 1 || toc.Parameters[0].Kinds["int"] != 1 {
			t.Fatalf("toc: %+v", toc)
		}
		a := r.Attachments
		if a.Objects != 2 || a.Files != 2 || a.Matched != 2 || a.MissingFiles != 0 || a.OrphanFiles != 0 || len(a.MediaTypes) != 1 {
			t.Fatalf("attachments: %+v", a)
		}
		var content *report.ObjectClass
		for i := range r.Objects {
			if r.Objects[i].Class == "table:content" {
				content = &r.Objects[i]
			}
		}
		if content == nil || content.Count != 5 {
			t.Fatalf("table content: %+v", content)
		}
		data, _ := json.Marshal(r)
		if secret.Match(data) {
			t.Fatal("content in the report")
		}
	}
}

// The anonymized copy of an export made of tables has none of the content
// and gives the same report as the original.
func TestAnonymizedTablesHaveNoContent(t *testing.T) {
	for _, compress := range []bool{false, true} {
		file := writeTableExport(t, compress)
		want := analyzeFile(t, file)
		out, res := anonymizeFile(t, file, AnonymizeOptions{})
		if res.Objects != 11 || res.Files != 2 {
			t.Fatalf("result: %+v", res)
		}
		entries := readZip(t, out)
		for name, content := range entries {
			if strings.HasPrefix(content, "\x1f\x8b") {
				if !compress {
					t.Errorf("%s: compressed, the original is not", name)
				}
				gz, err := gzip.NewReader(strings.NewReader(content))
				if err != nil {
					t.Fatal(err)
				}
				plain, err := io.ReadAll(gz)
				if err != nil {
					t.Fatal(err)
				}
				content = string(plain)
			} else if compress && strings.HasSuffix(name, ".csv.gz") {
				t.Errorf("%s: not compressed like the original", name)
			}
			if m := secret.FindStringIndex(name + "\n" + content); m != nil {
				t.Errorf("%s: content survived", name)
			}
			if strings.Contains(content, "0a1b2c3d") || strings.Contains(name, "0a1b2c3d") {
				t.Errorf("%s: the name of a stored file survived", name)
			}
			if strings.HasPrefix(name, "attachments/") && content != "" {
				t.Errorf("%s is not empty", name)
			}
		}
		got := analyzeFile(t, out)
		if !reflect.DeepEqual(got.Macros, want.Macros) || !reflect.DeepEqual(got.Elements, want.Elements) ||
			!reflect.DeepEqual(got.Content, want.Content) || !reflect.DeepEqual(got.Objects, want.Objects) {
			t.Errorf("the report of the copy differs from the one of the original")
		}
		g, w := got.Attachments, want.Attachments
		g.FileBytes, w.FileBytes = 0, 0
		if !reflect.DeepEqual(g, w) {
			t.Errorf("attachments differ (the file named by its store id must still match):\n got %+v\nwant %+v", g, w)
		}
	}
}

// A replaced value keeps its shape, and the same original gives the same
// replacement in every table.
func TestAnonymizedTableCells(t *testing.T) {
	p, err := newPseudonymizer(false)
	if err != nil {
		t.Fatal(err)
	}
	a := &anonymizer{p: p, names: map[string]bool{}, res: &AnonymizeResult{}}
	cell := func(table, column, v string, rec map[string]string) string { return a.cell(table, column, v, rec) }
	none := map[string]string{}
	for _, c := range []struct{ table, column, v, shape string }{
		{"content", "title", "2024", "int"},
		{"content", "title", "Secret plan", "text"},
		{"content", "creationdate", "2024-04-02 14:50:39.473+00", "text"},
		{"os_propertyentry", "double_val", "-12.50", "number"},
		{"os_propertyentry", "date_val", "2024-04-02 14:50:39", "date"},
		{"unknown_table", "anything", "internal note", "text"},
		{"unknown_table", "phone", "06641234567", "int"},
	} {
		out := cell(c.table, c.column, c.v, none)
		if out == c.v || shapeOf(out, false) != c.shape || len(out) != len(c.v) && c.column != "title" {
			t.Errorf("%s.%s: %q became %q (shape %s, want %s)", c.table, c.column, c.v, out, shapeOf(out, false), c.shape)
		}
	}
	for _, c := range []struct{ table, column, v string }{
		{"content", "contentid", "12345"}, {"content", "contenttype", "PAGE"}, {"bodycontent", "bodytypeid", "2"},
		{"content", "version", "17"}, {"spacepermissions", "active", "t"}, {"contentproperties", "stringval", "image/png"},
	} {
		if out := cell(c.table, c.column, c.v, none); out != c.v {
			t.Errorf("%s.%s: structure %q became %q", c.table, c.column, c.v, out)
		}
	}
	// one person, named in three tables
	const account = "557058:77d3e10e-d185-43e4-8272-fc66657541e8"
	u := cell("user_mapping", "username", account, none)
	if u == account || u != cell("spacepermissions", "permusername", account, none) || u != cell("spacerole_assignments", "principal_id", account, none) {
		t.Errorf("a person is not replaced the same way in every table")
	}
	// the name of a stored file matches the name of the file in the zip
	store := "0a1b2c3d-0000-4000-8000-00000000abcd"
	if got := cell("contentproperties", "stringval", store, map[string]string{"propertyname": "FILESTORE_ID"}); got != p.value(kFile, store) {
		t.Errorf("store id: %q", got)
	}
}

// The unnamed parameter of the first version of the format is the
// parameter with the empty name.
func TestDefaultParameter(t *testing.T) {
	facts := newBodyFacts()
	if _, err := walkBody(`<ac:macro ac:name="include"><ac:default-parameter>SECRET</ac:default-parameter></ac:macro>`, nil, facts); err != nil {
		t.Fatal(err)
	}
	if u := facts.Macros["include"]; u == nil || u.Params[""]["text"] != 1 {
		t.Fatalf("%+v", facts.Macros["include"])
	}
}

// Every target of the mapping exists in the wiki, with its parameters. When
// a macro of the wiki changes, the list of capabilities changes and this
// test names the entries of the mapping that no longer fit.
func TestMappingFitsTheWiki(t *testing.T) {
	wiki, err := capabilities.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(wiki.Macros) == 0 {
		t.Fatal("the list of capabilities is empty")
	}
	m, err := LoadMapping()
	if err != nil {
		t.Fatal(err)
	}
	for _, problem := range m.Check(wiki) {
		t.Error(problem)
	}
	bad := &Mapping{Macros: []MacroMapping{
		{Source: "a", State: StateMapped, Target: "no-such-macro"},
		{Source: "b", State: StateMapped, Target: "toc", Params: map[string]string{"x": "no-such-parameter"}},
		{Source: "c", State: StateMapped},
		{Source: "c", State: "done"},
	}}
	if got := len(bad.Check(wiki)); got != 5 {
		t.Errorf("a broken mapping gave %d problems, want 5", got)
	}
}

// The report says for every macro in use what shows it in the wiki and
// which of the used parameters have no place there.
func TestReportNamesWhatIsMissing(t *testing.T) {
	r := analyzeFile(t, writeTestExport(t, testEntities()))
	if r.Readiness.State != "blocked" || r.Readiness.Missing == 0 || r.Readiness.ElementsOpen == 0 || r.Tool.Capabilities == "" {
		t.Fatalf("readiness: %+v, tool: %+v", r.Readiness, r.Tool)
	}
	toc := macro(r, "toc")
	if toc.Wiki.State != StatePartial || toc.Wiki.Target != "toc" || len(toc.Wiki.MissingParameters) != 0 {
		t.Fatalf("toc: %+v", toc.Wiki)
	}
	if own := macro(r, "inhouse-secretproject-macro"); own.Wiki.State != StateMissing || len(own.Wiki.MissingParameters) != 0 {
		t.Fatalf("in-house macro: %+v", own.Wiki)
	}
	if got := wikiPlace(&MacroMapping{State: StateMapped, Target: "x", Params: map[string]string{"a": "b"}},
		[]report.MacroParameter{{Name: "a"}, {Name: "new"}}); got.State != StatePartial || len(got.MissingParameters) != 1 {
		t.Fatalf("a parameter without a place must turn mapped into partial: %+v", got)
	}
}

// Elements of bodies get their place in the wiki as well: HTML from the
// measured list of what the wiki keeps, the rest from the mapping.
func TestElementsAndTheWiki(t *testing.T) {
	r := analyzeFile(t, writeTestExport(t, testEntities()))
	byName := map[string]report.Element{}
	for _, el := range r.Elements {
		byName[el.Name] = el
	}
	if td := byName["td"]; td.Wiki.State != StatePartial || len(td.Wiki.MissingParameters) != 1 || td.Wiki.MissingParameters[0] != "style" || td.Attributes["colspan"] != 1 {
		t.Errorf("td keeps colspan and loses style: %+v", td)
	}
	if p := byName["p"]; p.Wiki.State != StateMapped {
		t.Errorf("p: %+v", p.Wiki)
	}
	if img := byName["ac:image"]; img.Wiki.State != StatePartial || img.Attributes["ac:alt"] != 1 {
		t.Errorf("ac:image: %+v", img)
	}
	if l := byName["ac:link"]; l.Wiki.State != StateMapped {
		t.Errorf("ac:link: %+v", l.Wiki)
	}
	if m := byName["ac:structured-macro"]; m.Wiki.State != StateMacro {
		t.Errorf("ac:structured-macro: %+v", m.Wiki)
	}
	if x := byName[unknownElement]; x.Wiki.State != StateMissing || x.Attributes[unknownAttr] != 1 {
		t.Errorf("unknown element: %+v", x)
	}
	wiki, err := capabilities.Load()
	if err != nil {
		t.Fatal(err)
	}
	targets, err := LoadElementMapping()
	if err != nil {
		t.Fatal(err)
	}
	for name, em := range targets {
		switch em.State {
		case StateMapped, StatePartial, StateDesign, StateMissing, StateMacro:
		default:
			t.Errorf("%s: unknown state %q", name, em.State)
		}
		if em.Target != "" && wiki.Macro(em.Target) == nil {
			t.Errorf("%s: the wiki has no macro %q", name, em.Target)
		}
	}
}

// The tree of pages, versions, comments and permissions are counted, and
// every kind of permission gets its rights in the wiki.
func TestStructureAndPermissions(t *testing.T) {
	entities := strings.Replace(testEntities(), "</hibernate-generic>",
		obj("Page", "p", "202", str("title", "SECRET child")+str("contentStatus", "current")+ref("parent", "Page", "200")+ref("space", "Space", "100"))+
			obj("Page", "p", "203", str("title", "SECRET grandchild")+str("contentStatus", "current")+ref("parent", "Page", "202"))+
			obj("Comment", "p", "211", str("contentStatus", "current")+ref("parent", "Comment", "210"))+
			obj("SpacePermission", "s", "701", str("type", "SOMETHINGNEW"))+
			obj("ContentPermission", "s", "702", str("type", "View")+str("groupName", "SECRET-group"))+
			"</hibernate-generic>", 1)
	r := analyzeFile(t, writeTestExport(t, entities))
	st := r.Structure
	if st.Spaces != 1 || st.Pages != 3 || st.PagesWithChildren != 2 || st.MaxDepth != 3 || st.MaxChildren != 1 {
		t.Errorf("tree: %+v", st)
	}
	if st.MaxVersions != 2 || st.Comments != 2 || st.CommentReplies != 1 || st.Labels != 1 || st.Users != 1 {
		t.Errorf("versions, comments, labels, users: %+v", st)
	}
	found := map[string]report.PermissionUse{}
	for _, pu := range st.Permissions {
		found[pu.Kind+"/"+pu.Type] = pu
	}
	if v := found["space/VIEWSPACE"]; v.Wiki.State != StateMapped || v.Wiki.Target != "view, core.comments.read" {
		t.Errorf("VIEWSPACE: %+v", v)
	}
	if v := found["space/SOMETHINGNEW"]; v.Wiki.State != StateMissing {
		t.Errorf("an unknown permission must be missing: %+v", v)
	}
	if v := found["content/View"]; v.Count != 1 || v.Wiki.State != StateDesign {
		t.Errorf("restriction: %+v", v)
	}
	if r.Readiness.PermissionsOpen != 2 {
		t.Errorf("open kinds of permissions: %d", r.Readiness.PermissionsOpen)
	}

	// every right the mapping names exists in the wiki
	wiki, err := capabilities.Load()
	if err != nil {
		t.Fatal(err)
	}
	mapping, err := LoadPermissionMapping()
	if err != nil {
		t.Fatal(err)
	}
	for _, pm := range mapping {
		for _, right := range pm.Rights {
			if !wiki.Permissions.Has(right) {
				t.Errorf("%s: the wiki has no right %q", pm.Type, right)
			}
		}
		if pm.State == StateMapped && len(pm.Rights) == 0 {
			t.Errorf("%s: mapped without rights", pm.Type)
		}
	}
}

// The operator can list the values of the parameters of one macro in the
// current pages; references and other macros are left out, and the report
// stays free of them (TestReportHasNoContent).
func TestParamValues(t *testing.T) {
	e, err := Open(writeTestExport(t, testEntities()), DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	got, err := ParamValues(e, "inhouse-secretproject-macro")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got["customer"]["SECRET customer"] != 1 {
		t.Errorf("values: %v", got)
	}
	none, err := ParamValues(e, "no-such-macro")
	if err != nil || len(none) != 0 {
		t.Errorf("values of an unknown macro: %v %v", none, err)
	}
}
