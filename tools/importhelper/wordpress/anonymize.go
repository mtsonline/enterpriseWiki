package wordpress

import (
	"archive/zip"
	"bufio"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/url"
	"os"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// The anonymized copy of an export: the same structure (items, their
// types and states, the tree of pages, blocks and shortcodes with the
// names of their settings, links between posts, the names of the files)
// without content, people or files. It is meant for developing the import
// where the original must not leave the house.
//
// The rule: a value stays only when a rule names it as structure. Every
// other value is replaced: text by filler of the same shape, names and
// addresses by pseudonyms that are the same for the same original, so
// that references still match. The pseudonyms are made with a random key
// that exists only during the run. At the end the copy is read again:
// no word of a replaced value may be in it.

// AnonymizeOptions changes what the copy keeps.
type AnonymizeOptions struct {
	KeepDates bool // keep dates and times (they can identify a person or an event)
}

// AnonymizeResult describes the copy.
type AnonymizeResult struct {
	Items     int      // items of the export
	Files     int      // files of the media library, written empty
	KeptNames []string // names that stay readable: please look at them before passing the copy on
}

// ErrLeak is returned when the final check finds a word of a replaced
// value in the copy. The copy is removed.
var ErrLeak = errors.New("anonymized copy failed its final check and was removed")

type anonymizer struct {
	e        *Export
	s        *site
	opt      AnonymizeOptions
	key      []byte
	own      map[string]bool     // names of the old site and of its media library
	secret   map[string]struct{} // words of replaced values
	allowed  map[string]struct{} // words that are structure or made by this program
	kept     map[string]bool
	replaced int
}

// minWord is the shortest run of letters the final check looks at.
const minWord = 5

// words calls f for every run of letters of at least minWord, lower case.
func words(s string, f func(string)) {
	start := -1
	for i, r := range s {
		if unicode.IsLetter(r) {
			if start < 0 {
				start = i
			}
			continue
		}
		if start >= 0 && len([]rune(s[start:i])) >= minWord {
			f(strings.ToLower(s[start:i]))
		}
		start = -1
	}
	if start >= 0 && len([]rune(s[start:])) >= minWord {
		f(strings.ToLower(s[start:]))
	}
}

func (a *anonymizer) protect(v string) {
	words(v, func(w string) { a.secret[w] = struct{}{} })
}

// allow marks a value as structure: it stays as it is.
func (a *anonymizer) allow(v string) string {
	words(v, func(w string) { a.allowed[w] = struct{}{} })
	return v
}

// number is a pseudonym for a value: digits only, the same for the same
// original (in lower case) during this run.
func (a *anonymizer) number(kind, v string) string {
	mac := hmac.New(sha256.New, a.key)
	mac.Write([]byte(kind + "\x00" + strings.ToLower(v)))
	return strconv.FormatUint(binary.BigEndian.Uint64(mac.Sum(nil))%10_000_000_000, 10)
}

// pseudonym replaces a value by a made-up one with the prefix.
func (a *anonymizer) pseudonym(kind, prefix, v string) string {
	if strings.TrimSpace(v) == "" {
		return v
	}
	a.protect(v)
	a.replaced++
	return a.allow(prefix) + a.number(kind, strings.TrimSpace(v))
}

// filler replaces every letter by x and every digit by 0. White space
// and punctuation stay, so that paragraphs and lists keep their shape.
func (a *anonymizer) filler(v string) string {
	if strings.TrimSpace(v) == "" {
		return v
	}
	a.protect(v)
	a.replaced++
	return strings.Map(func(r rune) rune {
		switch {
		case unicode.IsUpper(r):
			return 'X'
		case unicode.IsLetter(r):
			return 'x'
		case unicode.IsDigit(r):
			return '0'
		}
		return r
	}, v)
}

var (
	tokenForm    = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,40}$`)
	numberList   = regexp.MustCompile(`^[0-9, ]{1,400}$`)
	extForm      = regexp.MustCompile(`^\.[a-z0-9]{1,5}$`)
	sizeTail     = regexp.MustCompile(`-(\d{1,5}x\d{1,5}|scaled|rotated)$`)
	digitsOnly   = regexp.MustCompile(`^\d{1,18}$`)
	classKept    = regexp.MustCompile(`^(wp-|has-|is-|align|size-)[a-z0-9-]{0,60}$`)
	htmlName     = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9:-]{0,30}$`)
	htmlAttr     = regexp.MustCompile(`([A-Za-z_:][A-Za-z0-9_:.-]{0,40})(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'>]+)))?`)
	htmlTag      = regexp.MustCompile(`^<(/?)([A-Za-z][A-Za-z0-9:-]{0,30})((?s).*?)(/?)>$`)
	looksLikeURL = regexp.MustCompile(`^(https?:)?//|^/[^/]|^mailto:`)
)

// keptFolders are the folders of a site that are the same on every site.
var keptFolders = map[string]bool{"wp-content": true, "uploads": true, "files": true, "sites": true}

// address replaces an address. One of the old site keeps its shape: the
// same path gives the same new path, numbers (years, ids) and the ending
// of a file stay, so that links and pictures still match their targets.
// Every other address becomes one made-up address.
func (a *anonymizer) address(v string) string {
	raw := strings.TrimSpace(v)
	if raw == "" {
		return v
	}
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 2000 {
		a.protect(raw)
		a.replaced++
		return a.allow("https://example.com/")
	}
	a.protect(raw)
	a.replaced++
	switch {
	case u.Scheme == "mailto":
		return a.allow("mailto:") + a.number("mail", u.Opaque) + a.allow("@example.com")
	case u.Host != "" && !a.own[strings.ToLower(u.Host)]:
		return a.allow("https://example.com/") + a.number("address", raw)
	case u.Host == "" && u.Scheme != "":
		return "#" // javascript:, data: and the like
	}
	var b strings.Builder
	if u.Host != "" {
		b.WriteString(a.allow("https://old.example.com"))
	}
	b.WriteString(a.pathOf(u.Path))
	for _, name := range []string{"p", "page_id"} {
		if id := u.Query().Get(name); digitsOnly.MatchString(id) {
			b.WriteString("?" + name + "=" + id)
			break
		}
	}
	return b.String()
}

// pathOf replaces the parts of a path one by one.
func (a *anonymizer) pathOf(p string) string {
	parts := strings.Split(p, "/")
	for i, part := range parts {
		low := strings.ToLower(part)
		switch {
		case part == "" || digitsOnly.MatchString(part):
		case keptFolders[low]:
			parts[i] = a.allow(low)
		default:
			ext := path.Ext(low)
			if !extForm.MatchString(ext) {
				ext = ""
			}
			base := strings.TrimSuffix(low, ext)
			tail := sizeTail.FindString(base)
			parts[i] = a.allow("p") + a.number("path", strings.TrimSuffix(base, tail)) + a.allow(tail) + a.allow(ext)
		}
	}
	return strings.Join(parts, "/")
}

const (
	fixedDate    = "2000-01-01 00:00:00"
	fixedPubDate = "Sat, 01 Jan 2000 00:00:00 +0000"
)

// leafRules: what the text of an element holds, by the name of the element.
var leafRules = map[string]string{
	"wp:wxr_version": "token", "language": "token", "wp:post_id": "token", "wp:post_parent": "token", "wp:menu_order": "token", "wp:is_sticky": "token",
	"wp:post_type": "token", "wp:status": "token", "wp:comment_status": "token", "wp:ping_status": "token", "wp:term_id": "token", "wp:term_taxonomy": "token",
	"wp:comment_id": "token", "wp:comment_parent": "token", "wp:comment_user_id": "token", "wp:comment_approved": "token", "wp:comment_type": "token", "wp:author_id": "token",
	"wp:post_date": "date", "wp:post_date_gmt": "date", "wp:post_modified": "date", "wp:post_modified_gmt": "date", "wp:comment_date": "date", "wp:comment_date_gmt": "date",
	"pubDate":         "pubdate",
	"wp:author_login": "login", "dc:creator": "login",
	"wp:author_email": "email", "wp:comment_author_email": "email",
	"wp:author_display_name": "name", "wp:author_first_name": "name", "wp:author_last_name": "name", "wp:comment_author": "name",
	"title":        "title",
	"wp:post_name": "slug", "wp:category_nicename": "slug", "wp:tag_slug": "slug", "wp:term_slug": "slug", "wp:category_parent": "slug", "wp:term_parent": "slug",
	"wp:cat_name": "term", "wp:tag_name": "term", "wp:term_name": "term", "category": "term",
	"link": "address", "guid": "address", "wp:attachment_url": "address", "wp:base_site_url": "address", "wp:base_blog_url": "address", "wp:comment_author_url": "address", "generator": "address",
	"wp:comment_author_IP": "ip", "wp:post_password": "password",
	"content:encoded": "content", "wp:comment_content": "content",
}

// metaRules: what the value of a setting of an item holds, for the
// settings the conversion reads. Every other value becomes filler.
var metaRules = map[string]string{"_thumbnail_id": "token", "_menu_item_object_id": "token", "_menu_item_menu_item_parent": "token", "_menu_item_type": "token",
	"_menu_item_object": "token", "_menu_item_url": "address", layoutModeKey: "token", layoutKey: "layout"}

// layoutKept are the settings of a layout tree whose values are names of
// the page builder, not content.
var layoutKept = map[string]bool{"elType": true, "widgetType": true, "isInner": true, "header_size": true, "flex_direction": true, "container_type": true,
	"video_type": true, "link_to": true, "alert_type": true}

// layout keeps the tree of a layout (nodes, names of widgets and of their
// settings, numbers of pictures) and replaces every other value.
func (a *anonymizer) layout(v any, key string, depth int) any {
	if depth > maxContentDepth {
		return nil
	}
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, inner := range x {
			if !tokenForm.MatchString(k) {
				continue // no name of a setting
			}
			out[a.allow(k)] = a.layout(inner, k, depth+1)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, inner := range x {
			out[i] = a.layout(inner, key, depth+1)
		}
		return out
	case string:
		if (layoutKept[key] && tokenForm.MatchString(x)) || (key == "id" && digitsOnly.MatchString(x)) {
			return a.allow(x)
		}
		return a.filler(x)
	case float64:
		if key == "id" {
			return x
		}
		a.replaced++
		return 0
	}
	return v
}

func (a *anonymizer) value(rule, v string) string {
	if strings.TrimSpace(v) == "" {
		return v
	}
	switch rule {
	case "layout":
		var tree any
		if len(v) > maxLayoutBytes || json.Unmarshal([]byte(v), &tree) != nil {
			return a.filler(v)
		}
		data, err := json.Marshal(a.layout(tree, "", 0))
		if err != nil {
			return a.filler(v)
		}
		return string(data)
	case "token":
		if tokenForm.MatchString(strings.TrimSpace(v)) {
			return a.allow(v)
		}
	case "date":
		if a.opt.KeepDates && wpDate.MatchString(v) {
			return v
		}
		a.replaced++
		return fixedDate
	case "pubdate":
		if a.opt.KeepDates && len(v) <= 40 {
			return a.allow(v)
		}
		a.replaced++
		return a.allow(fixedPubDate)
	case "login":
		return a.pseudonym("login", "user-", v)
	case "email":
		return a.pseudonym("email", "mail-", v) + a.allow("@example.com")
	case "name":
		return a.pseudonym("name", "Name ", v)
	case "title":
		return a.pseudonym("title", "Title ", v)
	case "slug":
		return a.pseudonym("path", "p", v) // like a part of a path: the address of a post ends in it
	case "term":
		return a.pseudonym("term", "Term ", v)
	case "address":
		return a.address(v)
	case "ip":
		a.protect(v)
		a.replaced++
		return "192.0.2.1"
	case "password":
		// that a post is protected is structure; its password is not
		a.protect(v)
		a.replaced++
		return "x"
	case "content":
		return a.content(v)
	}
	return a.filler(v)
}

// elem replaces the values inside one element of the export.
func (a *anonymizer) elem(x *Elem, depth int) {
	if depth > 40 {
		x.Kids, x.Text = nil, ""
		return
	}
	for k, v := range x.Attrs {
		switch {
		case x.Name == "category" && k == "domain", x.Name == "guid" && k == "isPermaLink":
			x.Attrs[k] = a.value("token", v)
		case x.Name == "category" && k == "nicename":
			x.Attrs[k] = a.value("slug", v)
		default:
			x.Attrs[k] = a.filler(v)
		}
	}
	if x.Name == "wp:postmeta" {
		key := x.Get("wp:meta_key")
		for _, k := range x.Kids {
			switch k.Name {
			case "wp:meta_key":
				if metaName.MatchString(key) {
					a.kept["setting "+hexTail.ReplaceAllString(key, "_*")] = true
					k.Text = a.allow(key)
				} else {
					k.Text = a.filler(key)
				}
			case "wp:meta_value":
				if rule := metaRules[key]; rule != "" {
					k.Text = a.value(rule, k.Text)
				} else if fieldKey.MatchString(k.Text) {
					k.Text = a.allow(k.Text) // the key of the definition of a custom field: no content
				} else {
					k.Text = a.filler(k.Text)
				}
			default:
				a.elem(k, depth+1)
			}
		}
		return
	}
	if len(x.Kids) > 0 {
		x.Text = ""
		for _, k := range x.Kids {
			a.elem(k, depth+1)
		}
		return
	}
	x.Text = a.value(leafRules[x.Name], x.Text)
	switch x.Name {
	case "wp:post_type":
		a.kept["type "+x.Text] = true
	case "wp:term_taxonomy":
		a.kept["taxonomy "+x.Text] = true
	}
}

// settings replaces the values of the settings of a block. The names
// stay; numbers and switches stay, text becomes filler, an address a
// made-up address.
func (a *anonymizer) settings(v any, depth int) any {
	switch t := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, val := range t {
			if depth > 20 {
				break
			}
			name := "k"
			if settingName.MatchString(k) {
				name = a.allow(k)
			} else {
				a.protect(k)
			}
			out[name] = a.settings(val, depth+1)
		}
		return out
	case []any:
		for i := range t {
			t[i] = a.settings(t[i], depth+1)
		}
		return t
	case string:
		if looksLikeURL.MatchString(t) {
			return a.address(t)
		}
		return a.filler(t)
	}
	return v
}

// content replaces the content of a post and keeps its structure: the
// comments of the block editor with the names of blocks and settings,
// the tags of HTML with the names of their attributes, shortcodes with
// the names of their settings, and every line break.
func (a *anonymizer) content(s string) string {
	s = newlines.Replace(s)
	closers := map[string]int{}
	for _, m := range shortcodeTag.FindAllStringSubmatch(s, -1) {
		if m[1] == "/" {
			closers[m[2]]++
		}
	}
	text := func(t string) string {
		var b strings.Builder
		last := 0
		for _, loc := range shortcodeTag.FindAllStringSubmatchIndex(t, -1) {
			m := shortcodeTag.FindStringSubmatch(t[loc[0]:loc[1]])
			name, rest := m[2], m[3]
			// the same rule as the conversion: only this is a shortcode
			if !coreShortcodes[name] && !shortcodeAttr.MatchString(rest) && closers[name] == 0 && !knownShortcode(name) {
				continue
			}
			b.WriteString(a.filler(t[last:loc[0]]))
			last = loc[1]
			a.kept["shortcode "+name] = true
			b.WriteString("[" + m[1] + a.allow(name))
			for _, at := range shortcodeAttr.FindAllStringSubmatch(rest, -1) {
				val := html.UnescapeString(at[2] + at[3] + at[4])
				switch {
				case numberList.MatchString(val):
				case looksLikeURL.MatchString(val):
					val = a.address(val)
				default:
					val = a.filler(val)
				}
				b.WriteString(" " + a.allow(at[1]) + `="` + strings.NewReplacer(`"`, "", "[", "", "]", "").Replace(val) + `"`)
			}
			if strings.HasSuffix(strings.TrimSpace(rest), "/") {
				b.WriteString(" /")
			}
			b.WriteString("]")
		}
		b.WriteString(a.filler(t[last:]))
		return b.String()
	}
	var b strings.Builder
	for len(s) > 0 {
		i := strings.Index(s, "<")
		if i < 0 {
			b.WriteString(text(s))
			break
		}
		b.WriteString(text(s[:i]))
		s = s[i:]
		switch {
		case strings.HasPrefix(s, "<!--"):
			j := strings.Index(s, "-->")
			if j < 0 {
				b.WriteString(a.filler(s))
				return b.String()
			}
			b.WriteString(a.comment(s[4:j]))
			s = s[j+3:]
		case rawTextStart.MatchString(s):
			name := strings.ToLower(rawTextStart.FindStringSubmatch(s)[1])
			open := strings.Index(s, ">")
			end := strings.Index(strings.ToLower(s), "</"+name)
			if open < 0 || end < open {
				b.WriteString(a.filler(s))
				return b.String()
			}
			b.WriteString(a.tag(s[:open+1]) + a.filler(s[open+1:end]))
			s = s[end:]
		default:
			j := strings.Index(s, ">")
			if j < 0 {
				b.WriteString(a.filler(s))
				return b.String()
			}
			b.WriteString(a.tag(s[:j+1]))
			s = s[j+1:]
		}
	}
	return b.String()
}

// comment rewrites what stands inside one comment.
func (a *anonymizer) comment(data string) string {
	name, attrs, kind := blockComment(data)
	if kind == "" {
		if t := strings.TrimSpace(data); t == "more" || t == "nextpage" {
			return "<!--" + a.allow(t) + "-->"
		}
		return "<!-- " + a.filler(strings.ReplaceAll(data, "--", "")) + " -->"
	}
	a.kept["block "+name] = true
	out := "<!-- "
	if kind == "close" {
		return out + "/wp:" + a.allow(name) + " -->"
	}
	out += "wp:" + a.allow(name) + " "
	if attrs != nil {
		data, _ := json.Marshal(a.settings(attrs, 0))
		// inside a comment "--" would end it
		out += strings.ReplaceAll(string(data), "--", `--`) + " "
	}
	if kind == "alone" {
		out += "/"
	}
	return out + "-->"
}

// addressAttrs are the attributes that hold an address.
var addressAttrs = map[string]bool{"href": true, "src": true, "action": true, "cite": true, "poster": true, "data": true, "srcset": true}

// numberAttrs are the attributes whose numbers are structure.
var numberAttrs = map[string]bool{"width": true, "height": true, "colspan": true, "rowspan": true, "span": true, "start": true}

// tag rewrites one tag of HTML: the names stay, the values are replaced.
func (a *anonymizer) tag(t string) string {
	m := htmlTag.FindStringSubmatch(t)
	if m == nil || !htmlName.MatchString(m[2]) {
		return a.filler(strings.NewReplacer("<", "", ">", "").Replace(t))
	}
	out := "<" + m[1] + a.allow(m[2])
	if m[1] == "" {
		for _, at := range htmlAttr.FindAllStringSubmatch(m[3], -1) {
			name, val := strings.ToLower(at[1]), html.UnescapeString(at[2]+at[3]+at[4])
			switch {
			case val == "":
			case name == "srcset" || name == "style":
				val = "" // copies of a picture in other sizes; styles of the old site
			case addressAttrs[name]:
				val = a.address(val)
			case numberAttrs[name] && digitsOnly.MatchString(val):
			case name == "class":
				var keep []string
				for _, c := range strings.Fields(val) {
					if classKept.MatchString(c) {
						keep = append(keep, a.allow(c))
					} else {
						a.protect(c)
					}
				}
				val = strings.Join(keep, " ")
			default:
				val = a.filler(val)
			}
			out += " " + a.allow(name)
			if val != "" || at[2]+at[3]+at[4] != "" {
				out += `="` + html.EscapeString(val) + `"`
			}
		}
	}
	return out + m[4] + ">"
}

// writeElem writes an element of the export.
func writeElem(w *strings.Builder, x *Elem, indent string) {
	w.WriteString(indent + "<" + x.Name)
	names := make([]string, 0, len(x.Attrs))
	for k := range x.Attrs {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		w.WriteString(" " + k + `="` + html.EscapeString(x.Attrs[k]) + `"`)
	}
	switch {
	case len(x.Kids) > 0:
		w.WriteString(">\n")
		for _, k := range x.Kids {
			writeElem(w, k, indent+"\t")
		}
		w.WriteString(indent + "</" + x.Name + ">\n")
	case x.Text == "":
		w.WriteString("/>\n")
	case strings.ContainsAny(x.Text, "<>&\n"):
		// the end of a CDATA section inside the text is split in two
		w.WriteString("><![CDATA[" + strings.ReplaceAll(x.Text, "]]>", "]]]]><![CDATA[>") + "]]></" + x.Name + ">\n")
	default:
		w.WriteString(">" + x.Text + "</" + x.Name + ">\n")
	}
}

const wxrHead = `<?xml version="1.0" encoding="UTF-8" ?>
<rss version="2.0" xmlns:excerpt="http://wordpress.org/export/1.2/excerpt/" xmlns:content="http://purl.org/rss/1.0/modules/content/" xmlns:wfw="http://wellformedweb.org/CommentAPI/" xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:wp="http://wordpress.org/export/1.2/">
<channel>
`

// Anonymize writes the anonymized copy of the export to out (must not
// exist): a zip with the XML file and the files of the media library,
// empty, when the export is a zip, else the XML file alone.
func Anonymize(e *Export, out string, opt AnonymizeOptions) (*AnonymizeResult, error) {
	s, _, err := readSite(e, nil)
	if err != nil {
		return nil, err
	}
	a := &anonymizer{e: e, s: s, opt: opt, key: make([]byte, 32), own: map[string]bool{}, secret: map[string]struct{}{}, allowed: map[string]struct{}{}, kept: map[string]bool{}}
	if _, err := rand.Read(a.key); err != nil {
		return nil, err
	}
	for h := range s.hosts {
		a.own[h] = true
	}
	for _, it := range s.items {
		if h := host(it.attachment); h != "" {
			a.own[h] = true // the media library may be served under another name
		}
	}
	a.allow(wxrHead + " channel rss export.xml cdata nicename domain ispermalink")
	// #nosec G304 -- the path is given by the person running the tool
	f, err := os.OpenFile(out, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, fmt.Errorf("create copy: %w", err)
	}
	res := &AnonymizeResult{}
	fail := func(err error) (*AnonymizeResult, error) {
		_ = f.Close()
		_ = os.Remove(out)
		return nil, err
	}
	var xmlOut io.Writer = f
	var zw *zip.Writer
	if e.zr != nil {
		zw = zip.NewWriter(f)
		if xmlOut, err = zw.Create("export.xml"); err != nil {
			return fail(err)
		}
	}
	bw := bufio.NewWriterSize(xmlOut, 1<<16)
	if _, err := bw.WriteString(wxrHead); err != nil {
		return fail(err)
	}
	if _, err := e.Read(func(x *Elem) error {
		if x.Name == "item" {
			res.Items++
		}
		a.elem(x, 0)
		a.names(x)
		var one strings.Builder
		writeElem(&one, x, "")
		_, err := bw.WriteString(one.String())
		return err
	}); err != nil {
		return fail(err)
	}
	if _, err := bw.WriteString("</channel>\n</rss>\n"); err != nil {
		return fail(err)
	}
	if err := bw.Flush(); err != nil {
		return fail(err)
	}
	if zw != nil {
		// the files of the media library: their names as the addresses
		// in the copy name them, without content
		names := make([]string, 0, len(e.uploads))
		for rel := range e.uploads {
			names = append(names, rel)
		}
		sort.Strings(names)
		for _, rel := range names {
			if _, err := zw.Create(a.allow("wp-content/uploads") + a.pathOf("/"+rel)); err != nil {
				return fail(err)
			}
			a.protect(rel)
			res.Files++
		}
		if err := zw.Close(); err != nil {
			return fail(err)
		}
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(out)
		return nil, err
	}
	if err := a.check(out); err != nil {
		_ = os.Remove(out)
		return nil, err
	}
	for name := range a.kept {
		res.KeptNames = append(res.KeptNames, name)
	}
	sort.Strings(res.KeptNames)
	return res, nil
}

// names marks the names of the elements of the export as structure.
func (a *anonymizer) names(x *Elem) {
	a.allow(x.Name)
	for k := range x.Attrs {
		a.allow(k)
	}
	for _, k := range x.Kids {
		a.names(k)
	}
}

// check reads the copy again as a stranger would: every word of a value
// that was replaced must be gone, unless the same word is structure.
func (a *anonymizer) check(out string) error {
	scan := func(r io.Reader) error {
		br := bufio.NewReaderSize(r, 1<<16)
		var word []rune
		flush := func() error {
			defer func() { word = word[:0] }()
			if len(word) < minWord {
				return nil
			}
			w := strings.ToLower(string(word))
			if _, bad := a.secret[w]; bad {
				if _, ok := a.allowed[w]; !ok && strings.Trim(w, "x") != "" {
					return fmt.Errorf("%w: a word of the content is still in the copy", ErrLeak)
				}
			}
			return nil
		}
		for {
			r, _, err := br.ReadRune()
			if err == io.EOF {
				return flush()
			}
			if err != nil {
				return err
			}
			if unicode.IsLetter(r) {
				if len(word) < 200 {
					word = append(word, r)
				}
				continue
			}
			if err := flush(); err != nil {
				return err
			}
		}
	}
	zr, err := zip.OpenReader(out)
	if err != nil {
		// #nosec G304 -- the file this program just wrote
		f, err := os.Open(out)
		if err != nil {
			return err
		}
		defer f.Close()
		return scan(f)
	}
	defer zr.Close()
	for _, zf := range zr.File {
		if err := scan(strings.NewReader(zf.Name)); err != nil {
			return err
		}
		if zf.Name != "export.xml" && zf.UncompressedSize64 != 0 {
			return fmt.Errorf("%w: a file of the media library is not empty", ErrLeak)
		}
		rc, err := zf.Open()
		if err != nil {
			return err
		}
		err = scan(rc)
		_ = rc.Close()
		if err != nil {
			return err
		}
	}
	return nil
}
