package confluence

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/mtsonline/enterprisewiki/internal/importfile"
	"github.com/mtsonline/enterprisewiki/tools/importhelper/capabilities"
)

// Lists of pages. Several macros of the source list the pages that match
// a question: the report of page properties, content by label, the table
// of a blueprint, recently updated, blog posts. Newer versions keep the
// question as one query text (parameter "cql"), older ones in parameters
// of their own (labels, spaces, type …).
//
// The blocks of the wiki say where they look in the text form of sources:
//
//	category:12+sub; +tag:hr; -tag:intern; -elements:7
//
// Any source without a sign is enough, a source with "+" must match as
// well, one with "-" never. The report of properties has conditions in
// addition ("tags has a,b; title contains plan; created_at >= today-4w").
// A category or an element is named by its address in the import file at
// the place of the number; the import of the wiki puts the number there.
//
// A question the wiki cannot ask in full still becomes the block, with
// everything that could be said. Such a list can show more pages than in
// the source; it never shows a reader a page they may not see, because
// the wiki resolves every source with the rights of the reader. What is
// missing is counted as a loss, and the query travels with the block.

// listMacros are the macros that list pages by a question, with what the
// source does when the macro does not name spaces: true looks in every
// space, false in the space of the page.
var listMacros = map[string]bool{
	"detailssummary":       false,
	"contentbylabel":       true,
	"content-report-table": true,
	"recently-updated":     false,
	"blog-posts":           false,
}

// kinds of content a question can be limited to
const (
	pagesAndPosts = iota
	onlyPages
	onlyPosts
)

// maxListSources leaves room below the most sources the wiki allows for
// one block (content.MaxSources is 50).
const maxListSources = 45

// pageQuery is the question of a list in a form both ways of writing it
// (query text and parameters) are read into.
type pageQuery struct {
	spaces    []string   // keys of the spaces to look in; "" is the space of the page
	all       bool       // every space
	notSpaces []string   // keys of spaces that are left out
	below     []string   // refs of pages: only what lies below them
	tags      [][]string // of every group one label must be there
	notTags   []string
	kind      int      // pagesAndPosts, onlyPages, onlyPosts
	conds     []string // conditions of the report of properties
	search    string   // words the page must contain
	sort      string   // key of the wiki to sort by ("-" before it: descending)
	complete  bool
}

// plainValue says whether a text can stand as one value in the text form
// of sources and conditions: these split at ";" and ",", and a condition
// reads numbers and true/false as such.
var plainValue = regexp.MustCompile(`^[^\s;,]([^;,]*[^\s;,])?$`)

func plain(v string) bool {
	if !plainValue.MatchString(v) || len(v) > 100 {
		return false
	}
	if _, err := strconv.ParseFloat(v, 64); err == nil {
		return false
	}
	return v != "true" && v != "false" && !strings.EqualFold(v, "me") && !strings.Contains(v, importfile.RefPrefix)
}

// tagValue says whether a label can be named as a source ("tag:x").
func tagValue(v string) bool {
	return plainValue.MatchString(v) && len(v) <= 100 && !strings.ContainsAny(v, ":+") && !strings.HasPrefix(v, "-")
}

// sortKeys are the fields the source sorts by and the keys of the wiki.
var sortKeys = map[string]string{
	"title": "title", "created": "created_at", "creation": "created_at", "lastmodified": "updated_at", "modified": "updated_at",
}

// cqlDate turns a date of a query into the form of the wiki: a day
// ("2024-01-31", "2024/01/31") or a time from today (now("-4w") becomes
// "today-4w"). Times of day and the start of weeks, months and years
// cannot be said.
var (
	cqlDay = regexp.MustCompile(`^(\d{4})[-/](\d{2})[-/](\d{2})$`)
	cqlNow = regexp.MustCompile(`^(?i:now|startOfDay)\((?:["']([+-]?)(\d{1,4})([dwMy])["'])?\)$`)
)

func cqlDate(v string) string {
	if m := cqlDay.FindStringSubmatch(v); m != nil {
		return m[1] + "-" + m[2] + "-" + m[3]
	}
	if m := cqlNow.FindStringSubmatch(v); m != nil {
		if m[2] == "" {
			return "today"
		}
		sign := m[1]
		if sign == "" {
			sign = "+"
		}
		return "today" + sign + m[2] + strings.ToLower(m[3])
	}
	return ""
}

// queryOfCQL reads the filters of a query text.
func (c *converter) queryOfCQL(filters []cqlFilter, order *cqlSort, complete bool) *pageQuery {
	q := &pageQuery{complete: complete, all: true}
	spaces := 0
	for _, f := range filters {
		switch f.Filter {
		case "tag":
			if f.Not {
				q.notTags = append(q.notTags, f.Values...)
			} else {
				q.tags = append(q.tags, f.Values)
			}
		case "category":
			keys := make([]string, len(f.Values))
			for i, v := range f.Values {
				if keys[i] = v; strings.EqualFold(v, "currentSpace()") {
					keys[i] = ""
				}
			}
			switch {
			case f.Not:
				q.notSpaces = append(q.notSpaces, keys...)
			case spaces > 0:
				q.complete = false // two lists of spaces: only pages in both
			default:
				q.spaces, q.all = keys, false
				spaces++
			}
		case "type":
			has := map[string]bool{}
			for _, v := range f.Values {
				has[strings.ToLower(v)] = true
			}
			pages, posts := has["page"], has["blogpost"]
			switch {
			case f.Not && pages && posts:
				q.complete = false // neither pages nor posts: nothing a list of pages shows
			case f.Not && pages:
				q.kind = onlyPosts
			case f.Not && posts:
				q.kind = onlyPages
			case f.Not:
				// comments or attachments are left out: a list of pages
				// never shows them
			case !pages && !posts:
				q.complete = false
			default:
				if pages != posts {
					q.kind = onlyPages
					if posts {
						q.kind = onlyPosts
					}
				}
				n := 0
				for _, known := range []bool{pages, posts} {
					if known {
						n++
					}
				}
				if len(has) > n {
					q.complete = false // attachments, comments: not in a list of pages
				}
			}
		case "below", "parent":
			// "parent" means the pages directly below a page. In the wiki
			// a page with pages below it is a category of its own, so the
			// direct children are spread over the category and the start
			// pages of the categories below it; no source says "one level".
			// The list looks at everything below the page and is counted
			// as incomplete: it can show pages from deeper levels too.
			if f.Filter == "parent" {
				q.complete = false
			}
			ok := !f.Not && f.Op == "=" && len(f.Values) == 1
			if ok {
				ref := ""
				if v := f.Values[0]; strings.EqualFold(v, "currentContent()") {
					ref = c.res.current()
				} else {
					ref = c.res.byID(v)
				}
				if ok = ref != ""; ok {
					q.below = append(q.below, ref)
				}
			}
			if !ok {
				q.complete = false
			}
		case "title":
			v := f.Values[0]
			switch {
			case len(f.Values) != 1 || !plain(v):
				q.complete = false
			case f.Op == "~" && !f.Not:
				q.conds = append(q.conds, "title contains "+v)
			case f.Op == "=" && !f.Not:
				q.conds = append(q.conds, "title = "+v)
			case f.Op == "=":
				q.conds = append(q.conds, "title != "+v)
			default:
				q.complete = false
			}
		case "query":
			if v := f.Values[0]; len(f.Values) == 1 && f.Op == "~" && !f.Not && q.search == "" && !strings.Contains(v, ";") && strings.TrimSpace(v) != "" {
				q.search = strings.TrimSpace(v)
			} else {
				q.complete = false
			}
		case "created", "updated":
			day := ""
			if len(f.Values) == 1 && !f.Not {
				day = cqlDate(f.Values[0])
			}
			if day == "" || !strings.Contains("= >= <= > <", f.Op) {
				q.complete = false
				continue
			}
			q.conds = append(q.conds, f.Filter+"_at "+f.Op+" "+day)
		case "author":
			var who []string
			for _, v := range f.Values {
				if strings.EqualFold(v, "currentUser()") {
					who = append(who, "me")
				} else if ref := c.res.user(v, v); ref != "" {
					who = append(who, importfile.RefPrefix+"user/"+ref)
				}
			}
			switch {
			case len(who) != len(f.Values) || f.Op != "=":
				q.complete = false
			case len(who) == 1 && who[0] == "me" && !f.Not:
				q.conds = append(q.conds, "created_by = me")
			case slicesContain(who, "me"):
				q.complete = false // the reader next to named people
			case f.Not:
				q.conds = append(q.conds, "created_by hasnot "+strings.Join(who, ","))
			default:
				q.conds = append(q.conds, "created_by has "+strings.Join(who, ","))
			}
		default:
			q.complete = false // contributor, mention, a single page
		}
	}
	if order != nil {
		if key := sortKeys[order.Field]; key != "" {
			q.sort = key
			if order.Desc {
				q.sort = "-" + key
			}
		} else {
			q.complete = false
		}
	}
	return q
}

func slicesContain(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// listWords splits a parameter that holds several values: at commas, and
// for labels and spaces at white space too.
func listWords(v string) []string {
	return strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' || r == '\n' })
}

// queryOfParams reads the question of a list from the parameters older
// versions of the source use. everywhere says where the macro looks when
// it names no space.
func (c *converter) queryOfParams(params map[string]string, everywhere bool) *pageQuery {
	q := &pageQuery{complete: true, all: everywhere}
	if !everywhere {
		q.spaces = []string{""}
	}
	// labels: "a, b" is one of them, "+a" must be there, "-a" must not;
	// with the operator AND all of them must be there
	var any []string
	for _, l := range listWords(params["labels"] + "," + params["label"]) {
		switch {
		case strings.HasPrefix(l, "-") && len(l) > 1:
			q.notTags = append(q.notTags, l[1:])
		case strings.HasPrefix(l, "+") && len(l) > 1:
			q.tags = append(q.tags, []string{l[1:]})
		case strings.EqualFold(params["operator"], "AND"):
			q.tags = append(q.tags, []string{l})
		default:
			any = append(any, l)
		}
	}
	if len(any) > 0 {
		q.tags = append(q.tags, any)
	}
	// spaces: keys, "@self", "@all" or "*", "-KEY"; groups of spaces
	// (personal, global, favourites) cannot be said
	var keys []string
	for _, s := range listWords(params["spaces"]) {
		switch {
		case s == "@all" || s == "*":
			q.all, keys = true, nil
			q.spaces = nil
		case s == "@self":
			keys = append(keys, "")
		case strings.HasPrefix(s, "@"):
			q.complete = false
		case strings.HasPrefix(s, "-") && len(s) > 1:
			q.notSpaces = append(q.notSpaces, s[1:])
		default:
			keys = append(keys, strings.TrimPrefix(s, "+"))
		}
	}
	if len(keys) > 0 {
		q.spaces, q.all = keys, false
	}
	// kinds of content: "page, blogpost", "-blogpost"
	pages, posts, said := false, false, false
	for _, t := range listWords(params["type"] + "," + params["types"]) {
		said = true
		switch strings.ToLower(t) {
		case "page":
			pages = true
		case "blogpost", "blog", "news":
			posts = true
		case "-blogpost", "-blog", "-news":
			pages = true
		case "-page":
			posts = true
		default:
			q.complete = false // comments, attachments, status updates
		}
	}
	switch {
	case pages && !posts:
		q.kind = onlyPages
	case posts && !pages:
		q.kind = onlyPosts
	case said && !pages && !posts:
		q.complete = false
	}
	q.sort = c.sortOfParams(params, q)
	if params["author"] != "" {
		var who []string
		for _, a := range listWords(params["author"]) {
			if ref := c.res.user(a, a); ref != "" {
				who = append(who, importfile.RefPrefix+"user/"+ref)
			}
		}
		if len(who) == len(listWords(params["author"])) {
			q.conds = append(q.conds, "created_by has "+strings.Join(who, ","))
		} else {
			q.complete = false
		}
	}
	return q
}

// sortOfParams reads the parameters "sort" and "reverse" of the list
// macros: by title from A to Z, by a date with the newest first, and
// "reverse" turns the order round. Without a field "reverse" says nothing.
func (c *converter) sortOfParams(params map[string]string, q *pageQuery) string {
	field := strings.ToLower(strings.TrimSpace(params["sort"]))
	key := sortKeys[field]
	if key == "" {
		if field != "" {
			q.complete = false
		}
		return ""
	}
	desc := key != "title"
	if strings.EqualFold(params["reverse"], "true") {
		desc = !desc
	}
	if desc {
		return "-" + key
	}
	return key
}

// categorySource is the source of a category with all below it in the
// text form of the wiki.
func categorySource(ref string) string {
	return "category:" + importfile.RefPrefix + "ref/" + ref + "+sub"
}

// sources writes where a list looks. withConds says that the block has
// conditions as well; the labels that sources cannot name go there.
// postsOnly is for the list of blog posts, which looks at posts whatever
// the question says. What cannot be said makes the query incomplete.
func (c *converter) sources(q *pageQuery, withConds, postsOnly bool) (source string, conds []string) {
	if postsOnly {
		q.kind = onlyPosts
	}
	// the spaces in question
	keys := q.spaces
	if q.all {
		keys = c.res.spaceKeys()
	}
	var include, require, exclude []string
	var blogs []string
	seen := map[string]bool{}
	for _, k := range keys {
		ref := c.res.space(k)
		if k == "" {
			ref = c.res.space(c.res.currentSpace())
		}
		if ref == "" {
			q.complete = false // a space that is not part of the export
			continue
		}
		if seen[ref] {
			continue
		}
		seen[ref] = true
		if q.kind != onlyPosts {
			include = append(include, categorySource(ref))
		}
		key := k
		if k == "" {
			key = c.res.currentSpace()
		}
		if blog := c.res.blog(key); blog != "" {
			// the posts of a space lie in one category without others below
			blogs = append(blogs, "category:"+importfile.RefPrefix+"ref/"+blog)
		}
	}
	switch q.kind {
	case onlyPosts:
		include = blogs
	case onlyPages:
		exclude = append(exclude, blogs...)
	}
	// only what lies below a page: the category the page stands for,
	// without the page itself
	if len(q.below) > 0 {
		if q.kind == onlyPosts || len(q.below) > 1 {
			q.complete = false
		} else {
			page := q.below[0]
			own := c.res.ownCategory(page)
			if own == "" {
				// a page without pages below it: the list is empty in the
				// source; no source of the wiki says "nothing"
				q.complete = false
			} else {
				if !q.all && len(include) == 1 {
					require = append(require, "+"+include[0])
				} else if !q.all && len(include) > 1 {
					q.complete = false
				}
				include = []string{categorySource(own)}
				exclude = append(exclude, "-elements:"+importfile.RefPrefix+"ref/"+page)
			}
		}
	}
	for _, k := range q.notSpaces {
		ref := c.res.space(k)
		if k == "" {
			ref = c.res.space(c.res.currentSpace())
		}
		if ref != "" { // a space outside the export has nothing to leave out
			exclude = append(exclude, categorySource(ref))
		}
	}
	// labels
	anyGroup := false
	for _, group := range q.tags {
		ok := len(group) > 0
		for _, t := range group {
			ok = ok && tagValue(strings.ToLower(t))
		}
		switch {
		case !ok:
			q.complete = false
		case len(group) == 1:
			require = append(require, "+tag:"+strings.ToLower(group[0]))
		case withConds && allPlain(group):
			conds = append(conds, "tags has "+strings.ToLower(strings.Join(group, ",")))
		case !anyGroup && (q.all && len(q.below) == 0 || len(include) == 1):
			// one of several labels: the labels are the sources that are
			// enough, the place becomes a source that must match as well
			if !(q.all && len(q.below) == 0) {
				require = append(require, "+"+include[0])
			} else if q.kind == onlyPosts {
				q.complete = false // posts of every space with one of several labels
			}
			include = nil
			for _, t := range group {
				include = append(include, "tag:"+strings.ToLower(t))
			}
			anyGroup = true
		default:
			q.complete = false
		}
	}
	for _, t := range q.notTags {
		if tagValue(strings.ToLower(t)) {
			exclude = append(exclude, "tag:"+strings.ToLower(t))
		} else {
			q.complete = false
		}
	}
	if q.search != "" {
		require = append(require, "+search:"+q.search)
	}
	if withConds {
		conds = append(conds, q.conds...)
	} else if len(q.conds) > 0 {
		q.complete = false
	}
	if len(include) == 0 {
		// nothing that can be looked at is left (no space of the export,
		// no blog): the list stays in the space of the page
		q.complete = false
		if ref := c.res.space(c.res.currentSpace()); ref != "" {
			include = []string{categorySource(ref)}
		}
	}
	parts := append([]string{}, include...)
	parts = append(parts, require...)
	for _, e := range exclude {
		parts = append(parts, "-"+strings.TrimPrefix(e, "-"))
	}
	if len(parts) > maxListSources {
		// more spaces than one block can name
		q.complete = false
		parts = nil
		if ref := c.res.space(c.res.currentSpace()); ref != "" {
			parts = []string{categorySource(ref)}
		}
		parts = append(parts, require...)
	}
	return strings.Join(parts, "; "), conds
}

func allPlain(list []string) bool {
	for _, v := range list {
		if !plain(v) {
			return false
		}
	}
	return len(list) > 0
}

// headingNames splits the list of columns of a report: names separated
// by commas, a name with a comma in quotes.
func headingNames(v string) []string {
	var out []string
	var cur strings.Builder
	quoted := false
	flush := func() {
		if s := strings.Join(strings.Fields(cur.String()), " "); s != "" {
			out = append(out, s)
		}
		cur.Reset()
	}
	for _, r := range v {
		switch {
		case r == '"':
			quoted = !quoted
		case r == ',' && !quoted:
			flush()
		default:
			cur.WriteRune(r)
		}
	}
	flush()
	return out
}

// says reports whether anything of the question was understood: a list
// that would show every page because nothing of its question could be
// read is no stand-in for the list of the source.
func (q *pageQuery) says() bool {
	return q.complete || !q.all || q.search != "" || q.kind != pagesAndPosts ||
		len(q.tags)+len(q.notTags)+len(q.notSpaces)+len(q.below)+len(q.conds) > 0
}

// elsewhere reports whether a list names spaces and none of them is part
// of the export. Such a list showed pages of another space; in the wiki
// it would have nothing to show, or, with the space of the page in its
// place, the wrong pages. It stays a block that says what is missing
// until the other space is imported as well.
func (c *converter) elsewhere(q *pageQuery) bool {
	if q.all || len(q.spaces) == 0 || len(q.below) > 0 {
		return false
	}
	for _, k := range q.spaces {
		if k == "" || c.res.space(k) != "" {
			return false
		}
	}
	return true
}

// list fills the parameters of the block of the wiki that stands for a
// list macro. complete is false when the block cannot ask everything the
// macro asked; the caller keeps the query with the block then. usable is
// false when nothing of the question was understood: the caller keeps
// the macro as a block that says what is missing.
func (c *converter) list(name string, target *capabilities.Macro, params map[string]string, filters []cqlFilter, order *cqlSort, parsed bool, out map[string]any) (complete, usable bool) {
	var q *pageQuery
	if params["cql"] != "" {
		q = c.queryOfCQL(filters, order, parsed)
		if q.sort == "" {
			// the order stays a parameter of its own next to the query
			q.sort = c.sortOfParams(params, q)
		}
	} else {
		q = c.queryOfParams(params, listMacros[name])
	}
	if !q.says() {
		return false, false
	}
	if c.elsewhere(q) {
		c.foreignList = true
		return false, false
	}
	isTrue := func(p string, preset bool) bool {
		if v, given := params[p]; given && v != "" {
			return strings.EqualFold(v, "true")
		}
		return preset
	}
	switch target.Name {
	case "properties":
		source, conds := c.sources(q, true, false)
		out["source"] = source
		if len(conds) > 0 {
			out["conditions"] = strings.Join(conds, "; ")
		}
		out["rows"] = "pages"
		var cols []string
		switch name {
		case "detailssummary":
			out["view"] = "table"
			// the report shows every page, in pages of some rows; the
			// wiki shows them in one table up to its limit
			out["limit"] = "1000"
			var named []map[string]string
			for _, h := range headingNames(params["headings"]) {
				key := importfile.PropertyKey(h)
				cols = append(cols, key)
				named = append(named, map[string]string{"name": h, "key": key})
			}
			if len(named) > 0 {
				out["_import_columns"] = named
			}
			if isTrue("showLastModified", false) {
				cols = append(cols, "updated_at")
			}
			if isTrue("showCreator", false) {
				cols = append(cols, "created_by")
			}
			if isTrue("showPageLabels", false) {
				cols = append(cols, "tags")
			}
			if by := strings.Join(strings.Fields(params["sortBy"]), " "); by != "" {
				first := strings.Join(strings.Fields(params["firstcolumn"]), " ")
				key := importfile.PropertyKey(by)
				if strings.EqualFold(by, "title") || first != "" && strings.EqualFold(by, first) {
					key = "title"
				}
				if isTrue("reverseSort", false) {
					key = "-" + key
				}
				q.sort = key
			} else if isTrue("reverseSort", false) && q.sort == "" {
				q.sort = "-title"
			}
		case "contentbylabel":
			out["view"] = "list"
			if isTrue("showLabels", true) {
				cols = append(cols, "tags")
			}
			if isTrue("showSpace", true) {
				cols = append(cols, "category")
			}
			out["limit"] = firstNumber(params["max"], params["maxResults"], "15")
			if q.sort == "" {
				q.sort = "-updated_at" // the order of the macro without a field
			}
			if t := strings.TrimSpace(params["title"]); t != "" {
				out["title"] = t
			}
		case "content-report-table":
			out["view"] = "table"
			cols = []string{"created_by", "updated_at"}
			out["limit"] = firstNumber(params["maxResults"], "20")
			if q.sort == "" {
				q.sort = "-updated_at"
			}
		}
		if len(cols) > 0 {
			out["columns"] = strings.Join(cols, ",")
		}
		if q.sort != "" {
			out["sorting"] = q.sort
		}
	case "recent":
		if q.sort != "" && q.sort != "-updated_at" || q.kind == onlyPosts {
			q.complete = false // the list is always sorted by the last change
		}
		if q.all && len(q.tags)+len(q.notTags)+len(q.notSpaces)+len(q.below)+len(q.conds) == 0 && q.kind == pagesAndPosts && q.search == "" {
			out["scope"] = "all"
		} else {
			out["source"], _ = c.sources(q, false, false)
		}
		if out["count"] == nil {
			out["count"] = "15"
		}
	case "blog":
		out["source"], _ = c.sources(q, false, true)
		// the list of the wiki shows the newest first, by the date it
		// was written or changed
		switch q.sort {
		case "", "-created_at":
			out["order"] = "created"
		case "-updated_at":
			out["order"] = "updated"
		default:
			q.complete = false
		}
		if out["limit"] == nil {
			out["limit"] = "15"
		}
	default:
		return false, false
	}
	return q.complete, true
}

// firstNumber returns the first of the values that is a whole number
// above zero.
func firstNumber(values ...string) string {
	for _, v := range values {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n > 0 {
			return strconv.Itoa(n)
		}
	}
	return ""
}
