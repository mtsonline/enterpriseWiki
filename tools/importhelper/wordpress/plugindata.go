package wordpress

import (
	"encoding/json"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/importfile"
)

// What plugins store in the settings of an item (postmeta) and what the
// conversion carries over of it: as properties of the element, with fixed
// names the import of the wiki can rely on.

var (
	// a title or description built from a template of the plugin
	// ("%%title%% %%sep%% %%sitename%%", "%title%", "#post_title") is no
	// text of this page
	seoTemplate = regexp.MustCompile(`%%|%[a-z_]{2,40}%|#[a-z_]{4,40}`)
	wpTime      = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2}) (\d{2}:\d{2}:\d{2})$`)
)

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// first returns the first setting of the item that is set.
func (it *item) first(keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(it.meta[k]); v != "" {
			return v
		}
	}
	return ""
}

// properties returns what the plugins of the old site stored for an item
// and the wiki can use. The values are text, written as HTML.
func (b *builder) properties(it *item) []importfile.Property {
	var out []importfile.Property
	add := func(name, value string) {
		out = append(out, importfile.Property{Name: name, Value: esc(value)})
	}
	text := func(name, v string, limit int) {
		switch {
		case v == "":
		case seoTemplate.MatchString(v) || len(v) > limit:
			b.conv.lose("title or description for search engines built from a template of a plugin (not carried over)")
		default:
			add(name, v)
		}
	}
	text("seo_title", it.first("_yoast_wpseo_title", "rank_math_title", "_aioseo_title", "_seopress_titles_title", "_genesis_title"), 300)
	text("seo_description", it.first("_yoast_wpseo_metadesc", "rank_math_description", "_aioseo_description", "_seopress_titles_desc", "_genesis_description"), 1000)
	if it.meta["_yoast_wpseo_meta-robots-noindex"] == "1" || strings.Contains(it.meta["rank_math_robots"], "noindex") ||
		it.meta["_seopress_robots_index"] == "yes" || it.meta["_genesis_noindex"] == "1" {
		// the old site asked search engines not to list this page
		add("noindex", "true")
	}
	if v := it.meta["_links_to"]; safeURL(v) {
		add("links_to", v)
	}
	if it.group != "" {
		add("translation_group", it.group)
	}
	// an event: when it starts and ends (UTC)
	for name, key := range map[string]string{"event_start": "_EventStartDateUTC", "event_end": "_EventEndDateUTC"} {
		if m := wpTime.FindStringSubmatch(strings.TrimSpace(it.meta[key])); m != nil {
			add(name, m[1]+"T"+m[2]+"Z")
		}
	}
	if v := it.meta["_EventAllDay"]; v == "yes" || v == "1" {
		add("event_all_day", "true")
	}
	if v := it.meta["_EventURL"]; safeURL(v) {
		add("event_url", v)
	}
	// a plugin of the old site would have taken the post back at this
	// moment (seconds since 1970); the wiki must not show it for ever
	// without anybody knowing
	if n, err := strconv.ParseInt(strings.TrimSpace(it.meta["_expiration-date"]), 10, 64); err == nil && n > 0 && n < 1<<40 && it.meta["_expiration-date-status"] == "saved" {
		add("expires_at", time.Unix(n, 0).UTC().Format(time.RFC3339))
		b.conv.lose("date at which the old site would have taken a post back (kept as the property expires_at; the wiki does not act on it by itself)")
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// maxTableCells limits the cells of one table carried over.
const maxTableCells = 200000

// table turns a table of the table plugin (its content is the list of
// rows as JSON, each a list of cells with HTML) into an HTML table. The
// first row is the head unless the options of the table say otherwise.
func (b *builder) table(content, options string) string {
	var rows [][]any
	if json.Unmarshal([]byte(content), &rows) != nil || len(rows) == 0 {
		b.conv.lose("table of a plugin whose content could not be read (kept as text)")
		return "<pre>" + esc(content) + "</pre>"
	}
	var opt struct {
		Head *bool `json:"table_head"`
	}
	_ = json.Unmarshal([]byte(options), &opt)
	head := opt.Head == nil || *opt.Head
	var out strings.Builder
	out.WriteString("<table>")
	cells := 0
	for i, row := range rows {
		if i == 0 && head {
			out.WriteString("<thead>")
		} else if i == 0 || (i == 1 && head) {
			out.WriteString("<tbody>")
		}
		out.WriteString("<tr>")
		for _, cell := range row {
			if cells++; cells > maxTableCells {
				break
			}
			v, _ := cell.(string)
			tag := "td"
			if i == 0 && head {
				tag = "th"
			}
			// a cell holds HTML and shortcodes like any content
			text := b.conv.convert(v)
			if strings.HasPrefix(text, "<p>") && strings.HasSuffix(text, "</p>") && strings.Count(text, "<p") == 1 {
				text = text[3 : len(text)-4] // one paragraph: the cell holds its text
			}
			out.WriteString("<" + tag + ">" + text + "</" + tag + ">")
		}
		out.WriteString("</tr>")
		if i == 0 && head {
			out.WriteString("</thead>")
		}
	}
	if len(rows) > 1 || !head {
		out.WriteString("</tbody>")
	}
	out.WriteString("</table>")
	if cells > maxTableCells {
		b.conv.lose("cells of a table beyond the limit (not carried over)")
	}
	b.conv.lose("table of a plugin (became an HTML table in a draft page; sorting, search and paging of the plugin lost)")
	return out.String()
}
