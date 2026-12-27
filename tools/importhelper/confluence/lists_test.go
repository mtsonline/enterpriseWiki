package confluence

import (
	"encoding/json"
	"html"
	"regexp"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/importfile"
	"github.com/mtsonline/enterprisewiki/plugins/core_properties"
)

var (
	blockParams = regexp.MustCompile(`data-macro="([a-z-]+)" data-params="([^"]*)"`)
	refAddress  = regexp.MustCompile(regexp.QuoteMeta(importfile.RefPrefix) + `(?:ref|user)/[a-z0-9-]+`)
)

// listBlock converts one macro and returns the block it became and the
// parameters of the block.
func listBlock(t *testing.T, c *converter, storage string) (string, map[string]any) {
	t.Helper()
	out, err := c.convert(storage)
	if err != nil {
		t.Fatal(err)
	}
	m := blockParams.FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("no block in %s", out)
	}
	params := map[string]any{}
	if err := json.Unmarshal([]byte(html.UnescapeString(m[2])), &params); err != nil {
		t.Fatal(err)
	}
	return m[1], params
}

// wikiReads checks that the wiki itself reads the sources and conditions
// of a block, once its import has put numbers at the place of the
// addresses.
func wikiReads(t *testing.T, name string, params map[string]any) {
	t.Helper()
	numbered := func(v any) string {
		s, _ := v.(string)
		return refAddress.ReplaceAllString(s, "7")
	}
	if src := numbered(params["source"]); src != "" {
		list, err := content.ParseSources(src)
		if err != nil {
			t.Errorf("%s: the wiki does not read the sources %q: %v", name, src, err)
		}
		if !content.HasInclude(list) {
			t.Errorf("%s: no source to include in %q", name, src)
		}
	}
	if conds := numbered(params["conditions"]); conds != "" {
		if _, err := core_properties.ParseFilters(conds); err != nil {
			t.Errorf("%s: the wiki does not read the conditions %q: %v", name, conds, err)
		}
	}
}

func TestListsOfPages(t *testing.T) {
	ref := func(r string) string { return importfile.RefPrefix + "ref/" + r }
	space1, space2 := "category:"+ref("c-s1")+"+sub", "category:"+ref("c-s2")+"+sub"
	blog1, blog2 := "category:"+ref("c-b1"), "category:"+ref("c-b2")
	cases := []struct {
		name    string
		storage string
		block   string
		want    map[string]string
		absent  []string
		lost    bool // the block cannot ask everything
	}{
		{"report of properties, query", mac("detailssummary", par("cql", `label = "risk" and space = currentSpace()`)+par("headings", `Status, Zuständige Abteilung, "Owner, deputy", Type`)+par("sortBy", "Status")+par("reverseSort", "true"), ""),
			"properties", map[string]string{"source": space1 + "; +tag:risk", "columns": "status,zustaendige_abteilung,owner_deputy,p_type", "sorting": "-status", "view": "table", "rows": "pages", "limit": "1000"},
			[]string{"conditions", "_import_query"}, false},
		{"report of properties, every space", mac("detailssummary", par("cql", `label in ("a","b") and label = "c"`)+par("showLastModified", "true")+par("showCreator", "true")+par("showPageLabels", "true"), ""),
			"properties", map[string]string{"source": space1 + "; " + space2 + "; +tag:c", "conditions": "tags has a,b", "columns": "updated_at,created_by,tags"}, []string{"sorting"}, false},
		{"report of properties, older form", mac("detailssummary", par("label", "meeting-notes")+par("sortBy", "Title")+par("firstcolumn", "Sitzung"), ""),
			"properties", map[string]string{"source": space1 + "; +tag:meeting-notes", "sorting": "title"}, []string{"columns", "conditions"}, false},
		{"report sorted by the first column under its own name", mac("detailssummary", par("label", "x")+par("sortBy", "Sitzung")+par("firstcolumn", "Sitzung")+par("reverseSort", "true"), ""),
			"properties", map[string]string{"sorting": "-title"}, nil, false},
		{"report below a page, dates, author, title, words", mac("detailssummary", par("cql", `ancestor = 77 and created >= now("-4w") and lastmodified < "2026/01/31" and creator = currentUser() and title ~ "Plan" and text ~ "budget 2027" and label != "draft" and type = page order by created desc`), ""),
			"properties", map[string]string{
				"source":     "category:" + ref("c-p77") + "+sub; +search:budget 2027; -" + blog1 + "; -" + blog2 + "; -elements:" + ref("e-77") + "; -tag:draft",
				"conditions": "created_at >= today-4w; updated_at < 2026-01-31; created_by = me; title contains Plan", "sorting": "-created_at"}, nil, false},
		{"report below a page inside one space", mac("detailssummary", par("cql", `space = "OTHER" and ancestor = currentContent() and creator in ("anna","bert")`), ""),
			"properties", nil, nil, true}, // the page of the test has nothing below it
		{"report of the pages directly below a page", mac("detailssummary", par("cql", `label = "a" and space = currentSpace() and parent = 77`), ""),
			"properties", map[string]string{"source": "category:" + ref("c-p77") + "+sub; +" + space1 + "; +tag:a; -elements:" + ref("e-77")}, nil, true},
		{"functions of a query in any case", mac("detailssummary", par("cql", `label = "a" and space = currentspace() and creator = CURRENTUSER() and created > NOW("-2w")`), ""),
			"properties", map[string]string{"source": space1 + "; +tag:a", "conditions": "created_by = me; created_at > today-2w"}, nil, false},
		{"report with a part the wiki cannot ask", mac("detailssummary", par("cql", `label = "a" and (space = X or space = Y)`), ""),
			"properties", map[string]string{"source": space1 + "; " + space2 + "; +tag:a"}, nil, true},
		{"report in two spaces, one outside the export", mac("detailssummary", par("cql", `label = "a" and space in ("GONE", "OTHER")`), ""),
			"properties", map[string]string{"source": space2 + "; +tag:a"}, nil, true},
		{"report with a label that reads like a number", mac("detailssummary", par("cql", `label in ("2026","2027")`), ""),
			"properties", map[string]string{"source": "tag:2026; tag:2027"}, []string{"conditions"}, false},
		{"content by label, query", mac("contentbylabel", par("cql", `label = "howto" and space = "OTHER" and type = "page"`)+par("max", "5")+par("showLabels", "false")+par("sort", "title")+par("title", "How to"), ""),
			"properties", map[string]string{"source": space2 + "; +tag:howto; -" + blog2, "view": "list", "limit": "5", "columns": "category", "sorting": "title", "title": "How to"}, nil, false},
		{"content by label, older form", mac("contentbylabel", par("labels", "+a, b c, -d")+par("spaces", "KEY")+par("type", "blogpost")+par("sort", "creation")+par("reverse", "true")+par("showSpace", "false"), ""),
			"properties", map[string]string{"source": blog1 + "; +tag:a; -tag:d", "conditions": "tags has b,c", "limit": "15", "columns": "tags", "sorting": "created_at"}, nil, false},
		{"content by label, all labels, every space", mac("contentbylabel", par("labels", "a,b")+par("operator", "AND"), ""),
			"properties", map[string]string{"source": space1 + "; " + space2 + "; +tag:a; +tag:b", "sorting": "-updated_at", "columns": "tags,category"}, []string{"conditions"}, false},
		{"content by label, groups of spaces", mac("contentbylabel", par("labels", "a")+par("spaces", "@personal"), ""),
			"properties", nil, nil, true},
		{"table of a blueprint", mac("content-report-table", par("labels", "meeting-notes")+par("spaces", "KEY")+par("maxResults", "8"), ""),
			"properties", map[string]string{"source": space1 + "; +tag:meeting-notes", "view": "table", "columns": "created_by,updated_at", "limit": "8", "sorting": "-updated_at"}, nil, false},
		{"recently updated, own space", mac("recently-updated", par("max", "7"), ""),
			"recent", map[string]string{"source": space1, "count": "7"}, []string{"scope"}, false},
		{"recently updated, every space", mac("recently-updated", par("spaces", "@all"), ""),
			"recent", map[string]string{"scope": "all", "count": "15"}, []string{"source"}, false},
		{"recently updated, one of two labels in two spaces without a third", mac("recently-updated", par("spaces", "KEY, OTHER, -GONE")+par("labels", "a, b, -c")+par("types", "page"), ""),
			"recent", map[string]string{"source": space1 + "; " + space2 + "; -" + blog1 + "; -" + blog2 + "; -tag:c"}, nil, true},
		{"recently updated, one of two labels in one space", mac("recently-updated", par("labels", "a, b"), ""),
			"recent", map[string]string{"source": "tag:a; tag:b; +" + space1}, nil, false},
		{"recently updated, by one person", mac("recently-updated", par("author", "anna"), ""),
			"recent", map[string]string{"source": space1}, nil, true},
		{"blog posts of the space", mac("blog-posts", par("max", "5"), ""),
			"blog", map[string]string{"source": blog1, "limit": "5", "order": "created"}, nil, false},
		{"blog posts of two spaces with a label, by change", mac("blog-posts", par("spaces", "KEY,OTHER")+par("labels", "news")+par("sort", "modified"), ""),
			"blog", map[string]string{"source": blog1 + "; " + blog2 + "; +tag:news", "order": "updated", "limit": "15"}, nil, false},
		{"blog posts, oldest first", mac("blog-posts", par("sort", "creation")+par("reverse", "true"), ""),
			"blog", map[string]string{"source": blog1}, nil, true},
	}
	// nothing of the question is understood: no list of every page
	c := testConverter(t)
	block, params := listBlock(t, c, mac("detailssummary", par("cql", `lorem ipsum dolor sit amet`)+par("headings", "A"), ""))
	if query, _ := params["query"].(map[string]any); block != importfile.BlockMissing || query == nil || query["complete"] != false || params["source"] != "macro detailssummary" {
		t.Errorf("a list whose question is not understood became %s %v", block, params)
	}
	// a list of pages in a space outside the export: no list of the pages
	// of another space in its place
	c = testConverter(t)
	block, params = listBlock(t, c, mac("contentbylabel", par("cql", `label = "a" and space = "GONE"`)+par("max", "5"), ""))
	if block != importfile.BlockMissing || params["reason"] != "space outside the export" || len(c.losses) != 1 {
		t.Errorf("a list in a space outside the export became %s %v, losses %v", block, params, c.losses)
	}
	for _, tc := range cases {
		c := testConverter(t)
		block, params := listBlock(t, c, tc.storage)
		if block != tc.block {
			t.Errorf("%s: block %s, want %s", tc.name, block, tc.block)
			continue
		}
		for k, want := range tc.want {
			if got, _ := params[k].(string); got != want {
				t.Errorf("%s: %s\n got %q\nwant %q", tc.name, k, got, want)
			}
		}
		for _, k := range tc.absent {
			if _, there := params[k]; there {
				t.Errorf("%s: %s should not be set: %v", tc.name, k, params[k])
			}
		}
		wikiReads(t, tc.name, params)
		lost := false
		for l := range c.losses {
			lost = lost || strings.Contains(l, "whose question the wiki cannot ask in full")
		}
		query, _ := params["_import_query"].(map[string]any)
		if lost != tc.lost {
			t.Errorf("%s: loss counted %v, want %v (%v)", tc.name, lost, tc.lost, c.losses)
		}
		if tc.lost && (query == nil || query["complete"] != false) {
			t.Errorf("%s: the question does not travel with the block as incomplete: %v", tc.name, params["_import_query"])
		}
		if !tc.lost && query != nil {
			t.Errorf("%s: a question that is asked in full still travels as open: %v", tc.name, query)
		}
	}
}

func TestTreeRoots(t *testing.T) {
	ref := func(r string) string { return importfile.RefPrefix + "ref/" + r }
	for name, tc := range map[string]struct{ storage, block, category string }{
		"children of the page":         {mac("children", "", ""), "children", ref("c-p1")},
		"children of a linked page":    {mac("children", `<ac:parameter ac:name="page"><ac:link><ri:page ri:content-title="Other"/></ac:link></ac:parameter>`, ""), "children", ref("c-p9")},
		"tree of the parent":           {mac("pagetree", par("root", "@parent"), ""), "pagetree", ref("c-p0")},
		"tree of the space":            {mac("pagetree", par("root", "@home"), ""), "pagetree", ref("c-s1")},
		"tree without a root":          {mac("pagetree", par("root", "@none"), ""), "pagetree", ref("c-s1")},
		"tree of a page by title":      {mac("pagetree", par("root", "Handbook"), ""), "pagetree", ref("c-p1")},
		"search below a page by title": {mac("pagetreesearch", par("rootPage", "OTHER:Handbook"), ""), "searchbox", ref("c-p1")},
	} {
		block, params := listBlock(t, testConverter(t), tc.storage)
		if got, _ := params["category"].(string); block != tc.block || got != tc.category {
			t.Errorf("%s: block %s with category %q, want %s with %q", name, block, got, tc.block, tc.category)
		}
	}
}

// Decision of the owner (2026-12-03, confirmed 2026-12-21): content by
// label and the content report table get a search block of their own in
// the wiki. Until it exists the properties report stands in, and the
// macros stay marked as open: state "design", counted as a loss, with all
// parameters of the source in the block, so that the import can switch to
// the search block. This test fails when someone marks them as done
// before the search block is the target.
func TestListsThatWaitForTheSearchBlockStayOpen(t *testing.T) {
	mapping, err := LoadMapping()
	if err != nil {
		t.Fatal(err)
	}
	by := mapping.bySource()
	for _, name := range []string{"contentbylabel", "content-report-table"} {
		mm := by[name]
		if mm == nil || mm.Target == "properties" && mm.State != StateDesign {
			t.Errorf("%s: %+v; while the properties report stands in for the search block, the state stays %q", name, mm, StateDesign)
		}
		if mm == nil || mm.Target != "properties" {
			continue // switched to the search block: nothing to keep open here
		}
		c := testConverter(t)
		_, params := listBlock(t, c, mac(name, par("labels", "a")+par("max", "5"), ""))
		imp, _ := params["_import"].(map[string]any)
		src, _ := imp["params"].(map[string]any)
		if imp == nil || imp["open"] != true || imp["source"] != name || src["labels"] != "a" {
			t.Errorf("%s: the block does not carry the parameters of the source as open: %v", name, params["_import"])
		}
		open := false
		for l := range c.losses {
			open = open || strings.Contains(l, "macro "+name+" (converted to properties; the planned extension of the wiki is not there yet)")
		}
		if !open {
			t.Errorf("%s: not counted as open: %v", name, c.losses)
		}
	}
}

// The wiki gives the right "grant" at single elements only and the rights
// "create" and "manage" at categories only; a rule with the wrong one is
// refused as a whole when the import file is written (found in a test
// import). The mapping must never produce such a rule.
func TestRightsFitWhereTheyAreGiven(t *testing.T) {
	perms, err := LoadPermissionMapping()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range perms {
		for _, r := range p.Rights {
			switch {
			case p.Kind != "content" && r == "grant":
				t.Errorf("%s %s: grant at a category", p.Kind, p.Type)
			case p.Kind == "content" && (r == "create" || r == "manage"):
				t.Errorf("%s %s: %s at an element", p.Kind, p.Type, r)
			}
		}
	}
}
