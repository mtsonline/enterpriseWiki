package wordpress

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Tables of the database of the old site beside the export.
//
// The export of WordPress leaves out what plugins keep in tables of their
// own and what stands in the options: who may see which post (PublishPress
// Permissions), the language of each post (WPML), which plugins are active.
// A folder with the results of fixed queries (one file NAME.tsv per query,
// tab separated as the client of the database writes them, column names in
// the first line) fills these gaps.
//
// Security: only the files named in tableColumns are read, and of each
// only the named columns. Nothing in the folder is executed. Passwords,
// keys and sessions are never read, even when a file holds such a column.
// What limits who may see a post is read to keep that post from becoming
// public, never to give anybody more than the old site did.

// tableColumns names the files that are read and their columns.
var tableColumns = map[string][]string{
	"options":             {"option_name", "option_value"},
	"posts_tree":          {"ID", "post_parent", "post_type"},
	"term_taxonomy":       {"term_taxonomy_id", "term_id", "taxonomy", "parent", "slug"},
	"pp_groups":           {"ID", "metagroup_type", "metagroup_id"},
	"ppc_exceptions":      {"exception_id", "agent_type", "agent_id", "for_item_source", "for_item_type", "operation", "mod_type", "via_item_source"},
	"ppc_exception_items": {"exception_id", "item_id", "assign_for"},
	"icl_translations":    {"element_type", "element_id", "trid", "language_code"},
	// known, counted, not used yet
	"users": nil, "user_roles": nil, "pp_group_members": nil, "ppc_roles": nil, "tec_events": nil, "tec_occurrences": nil,
	"redirection_items": {"url", "regex", "status", "action_type", "action_data", "match_type"},
}

// optionsRead are the only options ever taken from the file of options.
var optionsRead = map[string]bool{"active_plugins": true, "timezone_string": true, "tablepress_tables": true}

const (
	maxTableBytes = 512 << 20
	maxTableRows  = 5_000_000
	maxTableCell  = 1 << 20
)

// TableRead is one file of the folder: its name, its rows, and whether
// this program takes anything from it.
type TableRead struct {
	Name string
	Rows int
	Used bool
}

// tables is what was read from the folder.
type tables struct {
	read []TableRead

	active []string // slugs of the active plugins
	// activeUnread: the list of active plugins was given and not understood
	activeUnread bool
	zone         string
	hasRules     bool // the tables of the plugin for permissions were given

	// limits on who may read: posts, terms (taxonomy and slug), and types
	// of which only the listed posts are open
	limitedPosts map[string]bool
	limitedTerms map[[2]string]bool
	onlyListed   map[string]map[string]bool
	unresolved   int            // rules whose post or term cannot be found
	ruleKinds    map[string]int // kinds of rules, for the report

	lang  map[string]string // post -> language
	group map[string]string // post -> group of translations
	// number of a table of the table plugin -> its item
	tableItem map[string]string
	// redirects kept by hand in a plugin for redirects
	redirects []handRedirect
}

// handRedirect is one redirect of a plugin for redirects. plain is false
// for a redirect this program does not carry over; why says the reason
// (a kind, never an address).
type handRedirect struct {
	from, to string
	plain    bool
	why      string
}

// unescapeTSV undoes what the client of the database escapes in a value.
func unescapeTSV(v string) string {
	if !strings.Contains(v, `\`) {
		return v
	}
	var b strings.Builder
	for i := 0; i < len(v); i++ {
		if v[i] != '\\' || i+1 == len(v) {
			b.WriteByte(v[i])
			continue
		}
		i++
		switch v[i] {
		case 'n':
			b.WriteByte('\n')
		case 't':
			b.WriteByte('\t')
		case '0':
			b.WriteByte(0)
		case '\\':
			b.WriteByte('\\')
		default:
			b.WriteByte('\\')
			b.WriteByte(v[i])
		}
	}
	return b.String()
}

// readTSV calls row for every line of a file with the wanted columns.
func readTSV(name string, want []string, row func(map[string]string)) (int, error) {
	f, err := os.Open(name) // #nosec G304 -- a file of the folder the operator named, read as data only
	if err != nil {
		return 0, err
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || st.Size() > maxTableBytes {
		return 0, fmt.Errorf("%s: larger than the limit", filepath.Base(name))
	}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), maxTableCell)
	var index []int
	rows := 0
	for sc.Scan() {
		cells := strings.Split(sc.Text(), "\t")
		if index == nil {
			pos := map[string]int{}
			for i, c := range cells {
				pos[strings.TrimSpace(c)] = i
			}
			for _, w := range want {
				i, ok := pos[w]
				if !ok {
					return 0, fmt.Errorf("%s: column %s is missing", filepath.Base(name), w)
				}
				index = append(index, i)
			}
			index = append(index, -1) // the header is read even when nothing is wanted
			continue
		}
		rows++
		if rows > maxTableRows {
			return rows, fmt.Errorf("%s: more rows than the limit", filepath.Base(name))
		}
		if len(want) == 0 {
			continue
		}
		rec := make(map[string]string, len(want))
		for k, w := range want {
			if i := index[k]; i < len(cells) && cells[i] != "NULL" {
				rec[w] = unescapeTSV(cells[i])
			}
		}
		row(rec)
	}
	return rows, sc.Err()
}

var slugForm = regexp.MustCompile(`^[A-Za-z0-9._-]{1,80}$`)

// UsePluginTables reads the folder with tables of the database.
func (e *Export) UsePluginTables(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	t := &tables{limitedPosts: map[string]bool{}, limitedTerms: map[[2]string]bool{}, onlyListed: map[string]map[string]bool{},
		ruleKinds: map[string]int{}, lang: map[string]string{}, group: map[string]string{}, tableItem: map[string]string{}}
	rows := map[string][]map[string]string{}
	found := false
	for _, en := range entries {
		name := strings.TrimSuffix(en.Name(), ".tsv")
		if en.IsDir() || name == en.Name() {
			continue
		}
		want, known := tableColumns[name]
		if !known {
			t.read = append(t.read, TableRead{Name: name})
			continue
		}
		if info, err := en.Info(); err == nil && info.Size() == 0 {
			continue // the query found no such table: the plugin is not there
		}
		n, err := readTSV(filepath.Join(dir, en.Name()), want, func(rec map[string]string) {
			if name == "options" && !optionsRead[rec["option_name"]] {
				return // never anything else of the options
			}
			rows[name] = append(rows[name], rec)
		})
		if err != nil {
			return err
		}
		found = true
		t.read = append(t.read, TableRead{Name: name, Rows: n, Used: want != nil})
	}
	if !found {
		return errors.New("the folder holds none of the files this program reads (NAME.tsv, see the queries)")
	}
	sort.Slice(t.read, func(i, j int) bool { return t.read[i].Name < t.read[j].Name })
	t.options(rows["options"])
	for _, r := range rows["icl_translations"] {
		// element_type is post_<type>; terms have languages too and are not posts
		if strings.HasPrefix(r["element_type"], "post_") && langForm.MatchString(r["language_code"]) && r["element_id"] != "" {
			t.lang[r["element_id"]] = r["language_code"]
			if groupForm.MatchString(r["trid"]) {
				t.group[r["element_id"]] = "wpml-" + r["trid"]
			}
		}
	}
	for _, r := range rows["redirection_items"] {
		h := handRedirect{from: r["url"], to: r["action_data"], plain: true}
		switch {
		case r["status"] != "" && r["status"] != "enabled":
			continue // switched off on the old site: no redirect
		case r["regex"] == "1":
			h.plain, h.why = false, "a pattern instead of one address"
		case r["action_type"] != "url":
			h.plain, h.why = false, "it does something else than lead to an address (an error page, a random post)"
		case r["match_type"] != "url":
			h.plain, h.why = false, "it depends on who asks (signed in, where from, which browser)"
		case len(h.from) > 2000 || len(h.to) > 2000 || strings.HasPrefix(strings.TrimSpace(h.to), "a:"):
			h.plain, h.why = false, "its target is not one address"
		}
		t.redirects = append(t.redirects, h)
	}
	_, t.hasRules = rows["ppc_exceptions"]
	t.rules(rows)
	e.db = t
	return nil
}

// PluginTablesRead says which files of the folder were taken; names and
// counts only.
func (e *Export) PluginTablesRead() []TableRead {
	if e.db == nil {
		return nil
	}
	return e.db.read
}

func (t *tables) options(rows []map[string]string) {
	for _, r := range rows {
		v := r["option_value"]
		switch r["option_name"] {
		case "active_plugins":
			// a stored list of "folder/file.php"
			list, ok := phpValue(v)
			// a list that cannot be read must not look like "no plugins"
			t.activeUnread = !ok || (len(v) > 6 && phpList(list) == nil)
			if ok {
				for _, p := range phpList(list) {
					slug := strings.TrimSuffix(strings.SplitN(phpText(p), "/", 2)[0], ".php")
					if slugForm.MatchString(slug) {
						t.active = append(t.active, slug)
					}
				}
			}
			sort.Strings(t.active)
		case "timezone_string":
			if zoneOf(v) != nil {
				t.zone = strings.TrimSpace(v)
			}
		case "tablepress_tables":
			var st struct {
				TablePost map[string]json.Number `json:"table_post"`
			}
			if len(v) <= maxPHPBytes && json.Unmarshal([]byte(v), &st) == nil {
				for id, post := range st.TablePost {
					if slugForm.MatchString(id) && idList.MatchString(post.String()) {
						t.tableItem[id] = post.String()
					}
				}
			}
		}
	}
}

// everybody are the groups of the plugin that stand for all visitors.
var everybody = map[string]bool{"wp_anon": true, "wp_all": true, "wp_auth": true}

// rules works out which posts and terms the plugin for permissions limits.
// A rule that takes reading away from anybody ("exclude"), or that leaves
// a group only a list of posts ("include"), means the post is not for
// everybody. This program never says who may read instead; it only keeps
// such posts from becoming public, and counts.
func (t *tables) rules(rows map[string][]map[string]string) {
	wide := map[string]bool{} // groups that stand for all visitors
	for _, g := range rows["pp_groups"] {
		if everybody[g["metagroup_id"]] {
			wide[g["ID"]] = true
		}
	}
	children := map[string][]string{}
	for _, p := range rows["posts_tree"] {
		if p["post_parent"] != "" && p["post_parent"] != "0" {
			children[p["post_parent"]] = append(children[p["post_parent"]], p["ID"])
		}
	}
	// terms by their number in the table of taxonomies; a term names its
	// parent by the number of the term, so the children are looked up by it
	term := map[string][2]string{}
	ttOf := map[[2]string]string{} // term_id and taxonomy -> term_taxonomy_id
	for _, x := range rows["term_taxonomy"] {
		term[x["term_taxonomy_id"]] = [2]string{x["taxonomy"], x["slug"]}
		ttOf[[2]string{x["term_id"], x["taxonomy"]}] = x["term_taxonomy_id"]
	}
	termChildren := map[string][]string{} // term_taxonomy_id -> those below
	for _, x := range rows["term_taxonomy"] {
		if p := ttOf[[2]string{x["parent"], x["taxonomy"]}]; p != "" && x["parent"] != "0" {
			termChildren[p] = append(termChildren[p], x["term_taxonomy_id"])
		}
	}
	below := func(start string, next func(string) []string) []string {
		out, seen, todo := []string{}, map[string]bool{start: true}, []string{start}
		for len(todo) > 0 && len(out) < maxTableRows {
			id := todo[0]
			todo = todo[1:]
			for _, c := range next(id) {
				if !seen[c] {
					seen[c] = true
					out, todo = append(out, c), append(todo, c)
				}
			}
		}
		return out
	}
	items := map[string][]map[string]string{}
	for _, it := range rows["ppc_exception_items"] {
		items[it["exception_id"]] = append(items[it["exception_id"]], it)
	}
	for _, x := range rows["ppc_exceptions"] {
		kind := x["operation"] + " " + x["mod_type"] + " via " + x["via_item_source"]
		if !metaName.MatchString(x["operation"] + x["mod_type"] + x["via_item_source"]) {
			kind = "other"
		}
		t.ruleKinds[kind] += len(items[x["exception_id"]])
		if x["operation"] != "read" || (x["mod_type"] != "exclude" && x["mod_type"] != "include") {
			continue // rules on editing, and rights given in addition, limit no reader
		}
		listed := map[string]bool{}
		for _, it := range items[x["exception_id"]] {
			ids := []string{it["item_id"]}
			deep := it["assign_for"] == "children"
			switch x["via_item_source"] {
			case "term":
				if deep {
					ids = append(ids, below(it["item_id"], func(id string) []string { return termChildren[id] })...)
				}
				for _, id := range ids {
					if tm, ok := term[id]; ok && tm[1] != "" {
						if x["mod_type"] == "exclude" {
							t.limitedTerms[tm] = true
						}
					} else {
						t.unresolved++
					}
				}
				if x["mod_type"] == "include" {
					t.unresolved++ // a group limited to some terms: which posts stay open is not worked out
				}
			default:
				if deep {
					ids = below(it["item_id"], func(id string) []string { return children[id] })
				}
				for _, id := range ids {
					if id == "" || id == "0" {
						t.unresolved++
						continue
					}
					if x["mod_type"] == "exclude" {
						t.limitedPosts[id] = true
					}
					listed[id] = true
				}
			}
		}
		if x["mod_type"] == "include" && x["via_item_source"] != "term" {
			// the group sees only the listed posts of this type
			if x["agent_type"] == "pp_group" && wide[x["agent_id"]] && typeName.MatchString(x["for_item_type"]) {
				if t.onlyListed[x["for_item_type"]] == nil {
					t.onlyListed[x["for_item_type"]] = map[string]bool{}
				}
				for id := range listed {
					t.onlyListed[x["for_item_type"]][id] = true
				}
			} else {
				// a single group or person limited to a list: what that means
				// for every other post cannot be said per post
				t.unresolved++
			}
		}
	}
}

// limited reports whether the tables say that not everybody may read it.
func (t *tables) limited(it *item) bool {
	if t == nil {
		return false
	}
	if t.limitedPosts[it.id] {
		return true
	}
	if only := t.onlyListed[it.typ]; only != nil && !only[it.id] {
		return true
	}
	for _, tm := range it.terms {
		domain := tm.domain
		if domain == "tag" {
			domain = "post_tag"
		}
		if t.limitedTerms[[2]string{domain, tm.slug}] {
			return true
		}
	}
	return false
}
