// Package uitree checks trees of building blocks in the format ewiki.ui.v1:
// the interface an SDK plugin describes and the wiki draws with its own
// components (plan-sdk-oberflaeche-ui.md, way 1). A plugin never sends
// HTML or script: every node is one of the kinds below with a fixed set of
// fields, texts are plain text, links only http(s) or paths of the wiki,
// and buttons and forms name an action of the plugin, which the browser
// calls through the wiki like any other action. Anything unknown is
// refused, not skipped, so a plugin learns at once that the wiki does not
// draw it.
package uitree

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Format is the name and version of the tree format.
const Format = "ewiki.ui.v1"

// Limits of a tree.
type Limits struct {
	Nodes int // nodes in all
	Depth int
	Bytes int // of the JSON
}

// DefaultLimits are the limits the wiki starts with (expert settings
// core.plugins.ui_nodes and core.plugins.ui_kb).
var DefaultLimits = Limits{Nodes: 2000, Depth: 20, Bytes: 256 << 10}

// Lengths of texts and lists.
const (
	maxText      = 2000  // characters of one text
	maxMarkdown  = 20000 // characters of Markdown (a markdown node, the value of a markdown field)
	maxLabel     = 200
	maxItems     = 500 // entries of a list, rows of a table
	maxColumns   = 20
	maxFields    = 50
	maxOptions   = 200
	maxTabs      = 20
	maxURL       = 2048
	maxParams    = 4 << 10 // bytes of the parameters of a button or form
	maxPathValue = 200     // characters of a value in an action's path
	maxLanguage  = 10      // languages of one text
)

// Text is a text in one or more languages: a plain string, or an object
// of language codes ("en", "de") to strings. Never HTML.
type Text map[string]string

// UnmarshalJSON reads a string or an object of languages.
func (t *Text) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) == nil {
		*t = Text{"": s}
		return nil
	}
	var m map[string]string
	if err := json.Unmarshal(b, &m); err != nil {
		return errors.New("a text is a string or an object of languages")
	}
	*t = m
	return nil
}

// In returns the text in lang, else English, else the only one.
func (t Text) In(lang string) string {
	if s, ok := t[lang]; ok {
		return s
	}
	if s, ok := t["en"]; ok {
		return s
	}
	return t[""]
}

// Node is one building block. Which fields apply depends on Kind.
type Node struct {
	Kind     string  `json:"kind"`
	Children []*Node `json:"children,omitempty"`
	// texts
	Text  Text   `json:"text,omitempty"`
	Title Text   `json:"title,omitempty"`
	Label Text   `json:"label,omitempty"`
	Tone  string `json:"tone,omitempty"`
	Level int    `json:"level,omitempty"`
	Href  string `json:"href,omitempty"`
	// list
	Items []Text `json:"items,omitempty"`
	// table
	Columns []Column            `json:"columns,omitempty"`
	Rows    []map[string]string `json:"rows,omitempty"`
	// button and form
	Action  string          `json:"action,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Variant string          `json:"variant,omitempty"`
	Fields  []Field         `json:"fields,omitempty"`
	Submit  Text            `json:"submit,omitempty"`
	// tabs
	Tabs []Tab `json:"tabs,omitempty"`
	// progress
	Value int `json:"value,omitempty"`
	Max   int `json:"max,omitempty"`
	// markdown: the Markdown of the plugin; HTML is what the wiki made of
	// it, cleaned (set by the wiki after the check, never by the plugin)
	Source string `json:"source,omitempty"`
	HTML   string `json:"html,omitempty"`
}

// Walk calls f for n and every node below it (children and tabs).
func (n *Node) Walk(f func(*Node)) {
	if n == nil {
		return
	}
	f(n)
	for _, c := range n.Children {
		c.Walk(f)
	}
	for _, tb := range n.Tabs {
		for _, c := range tb.Children {
			c.Walk(f)
		}
	}
}

// Column is a column of a table: the key of the rows and its heading.
type Column struct {
	Key   string `json:"key"`
	Label Text   `json:"label"`
}

// Field is an input of a form.
type Field struct {
	Name     string   `json:"name"`
	Label    Text     `json:"label"`
	Type     string   `json:"type"` // text, textarea, markdown, number, date, datetime, bool, select, file
	Value    string   `json:"value,omitempty"`
	Help     Text     `json:"help,omitempty"`
	Required bool     `json:"required,omitempty"`
	Options  []Option `json:"options,omitempty"`
	// Accept lists, for a file field, the extensions and types the browser
	// offers (the action checks the file itself, see x-ewiki-file)
	Accept []string `json:"accept,omitempty"`
}

// Option is a choice of a select field.
type Option struct {
	Value string `json:"value"`
	Label Text   `json:"label"`
}

// Tab is one tab with its content.
type Tab struct {
	Title    Text    `json:"title"`
	Children []*Node `json:"children"`
}

// Kinds of nodes and of their fields.
var (
	containers = map[string]bool{"stack": true, "columns": true, "section": true}
	tones      = map[string]map[string]bool{
		"text":   {"": true, "muted": true, "strong": true},
		"notice": {"info": true, "success": true, "warning": true, "error": true},
	}
	variants = map[string]bool{"": true, "primary": true, "secondary": true, "danger": true}
	// markdown: written with the editor of the wiki; the plugin gets the Markdown
	fieldTypes = map[string]bool{"text": true, "textarea": true, "markdown": true, "number": true, "date": true, "datetime": true, "bool": true, "select": true, "file": true}
	acceptRe   = regexp.MustCompile(`^(\.[a-z0-9]{1,16}|[a-z0-9][a-z0-9!#$&^_.+-]{0,63}/([a-z0-9][a-z0-9!#$&^_.+-]{0,99}|\*))$`)
	nameRe     = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)
	langRe     = regexp.MustCompile(`^[a-z]{2,3}(-[A-Za-z0-9]{2,8})?$`)
)

// ActionOf tells whether an action id belongs to the plugin (the check of
// buttons and forms), names the parameters of its path ({name} segments),
// which the params of the button or form must fill, and the properties of
// its body that take a file, the only ones a file field may fill.
type ActionOf func(id string) (pathParams, files []string, ok bool)

// Parse reads and checks a tree: its size, every node, every text and
// link, and that buttons and forms name an action of the plugin.
func Parse(raw []byte, lim Limits, action ActionOf) (*Node, error) {
	if len(raw) > lim.Bytes {
		return nil, fmt.Errorf("the tree is larger than %d KB", lim.Bytes>>10)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var root Node
	if err := dec.Decode(&root); err != nil {
		return nil, fmt.Errorf("the tree is not valid: %w", err)
	}
	if dec.More() {
		return nil, errors.New("the tree is not valid: more than one value")
	}
	c := &checker{lim: lim, action: action}
	if err := c.node(&root, 1, "tree"); err != nil {
		return nil, err
	}
	return &root, nil
}

type checker struct {
	lim    Limits
	action ActionOf
	nodes  int
}

func (c *checker) node(n *Node, depth int, at string) error {
	if n == nil {
		return fmt.Errorf("%s: empty node", at)
	}
	c.nodes++
	switch {
	case c.nodes > c.lim.Nodes:
		return fmt.Errorf("more than %d nodes", c.lim.Nodes)
	case depth > c.lim.Depth:
		return fmt.Errorf("%s: deeper than %d", at, c.lim.Depth)
	}
	at = at + "/" + n.Kind
	if err := c.only(n, at); err != nil {
		return err
	}
	switch n.Kind {
	case "stack", "columns":
		return c.children(n.Children, depth, at)
	case "section":
		if err := text(n.Title, maxLabel, true, at+".title"); err != nil {
			return err
		}
		return c.children(n.Children, depth, at)
	case "heading":
		if n.Level < 2 || n.Level > 4 {
			return fmt.Errorf("%s: level 2 to 4", at)
		}
		return text(n.Text, maxLabel, true, at+".text")
	case "text", "notice":
		if !tones[n.Kind][n.Tone] {
			return fmt.Errorf("%s: tone %q is not offered", at, n.Tone)
		}
		return text(n.Text, maxText, true, at+".text")
	case "markdown":
		if strings.TrimSpace(n.Source) == "" || utf8.RuneCountInString(n.Source) > maxMarkdown {
			return fmt.Errorf("%s: a source of 1 to %d characters", at, maxMarkdown)
		}
		return nil
	case "link":
		if err := text(n.Text, maxLabel, true, at+".text"); err != nil {
			return err
		}
		return link(n.Href, at)
	case "list":
		if len(n.Items) == 0 || len(n.Items) > maxItems {
			return fmt.Errorf("%s: 1 to %d items", at, maxItems)
		}
		for i, it := range n.Items {
			if err := text(it, maxText, true, fmt.Sprintf("%s.items[%d]", at, i)); err != nil {
				return err
			}
		}
		return nil
	case "table":
		return tableOK(n, at)
	case "button":
		if err := text(n.Label, maxLabel, true, at+".label"); err != nil {
			return err
		}
		if !variants[n.Variant] {
			return fmt.Errorf("%s: variant %q is not offered", at, n.Variant)
		}
		_, _, err := c.actionOK(n, at)
		return err
	case "form":
		return c.formOK(n, at)
	case "tabs":
		if err := text(n.Label, maxLabel, true, at+".label"); err != nil {
			return err
		}
		if len(n.Tabs) == 0 || len(n.Tabs) > maxTabs {
			return fmt.Errorf("%s: 1 to %d tabs", at, maxTabs)
		}
		for i, tb := range n.Tabs {
			if err := text(tb.Title, maxLabel, true, fmt.Sprintf("%s.tabs[%d].title", at, i)); err != nil {
				return err
			}
			if err := c.children(tb.Children, depth, fmt.Sprintf("%s.tabs[%d]", at, i)); err != nil {
				return err
			}
		}
		return nil
	case "progress":
		if err := text(n.Label, maxLabel, true, at+".label"); err != nil {
			return err
		}
		if n.Max < 1 || n.Value < 0 || n.Value > n.Max {
			return fmt.Errorf("%s: 0 <= value <= max, max at least 1", at)
		}
		return nil
	}
	return fmt.Errorf("%s: the kind %q is not offered", at, n.Kind)
}

func (c *checker) children(ch []*Node, depth int, at string) error {
	for i, n := range ch {
		if err := c.node(n, depth+1, fmt.Sprintf("%s[%d]", at, i)); err != nil {
			return err
		}
	}
	return nil
}

// only refuses fields a kind does not use (a plugin must not rely on a
// field the wiki ignores).
func (c *checker) only(n *Node, at string) error {
	used := map[string]bool{
		"children": len(n.Children) > 0, "text": n.Text != nil, "title": n.Title != nil, "label": n.Label != nil,
		"tone": n.Tone != "", "level": n.Level != 0, "href": n.Href != "", "items": n.Items != nil,
		"columns": n.Columns != nil, "rows": n.Rows != nil, "action": n.Action != "", "params": n.Params != nil,
		"variant": n.Variant != "", "fields": n.Fields != nil, "submit": n.Submit != nil, "tabs": n.Tabs != nil,
		"value": n.Value != 0, "max": n.Max != 0, "source": n.Source != "", "html": n.HTML != "",
	}
	allowed := map[string][]string{
		"stack": {"children"}, "columns": {"children"}, "section": {"title", "children"},
		"heading": {"text", "level"}, "text": {"text", "tone"}, "notice": {"text", "tone"}, "link": {"text", "href"},
		"list": {"items"}, "table": {"label", "columns", "rows"}, "button": {"label", "action", "params", "variant"},
		"form": {"label", "action", "params", "fields", "submit"}, "tabs": {"label", "tabs"}, "progress": {"label", "value", "max"},
		// (html is filled by the wiki: no kind takes it from a plugin)
		"markdown": {"source"},
	}
	ok, known := allowed[n.Kind]
	if !known {
		return fmt.Errorf("%s: the kind %q is not offered", at, n.Kind)
	}
	for f, set := range used {
		if set && !contains(ok, f) {
			return fmt.Errorf("%s: the field %q does not belong to %s", at, f, n.Kind)
		}
	}
	if containers[n.Kind] && len(n.Children) == 0 {
		return fmt.Errorf("%s: no children", at)
	}
	return nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// actionOK checks that a button or form names an action of the plugin
// and that its params are an object that gives every parameter of the
// action's path a value of exactly one segment. It returns the params.
func (c *checker) actionOK(n *Node, at string) (params map[string]any, files []string, err error) {
	var path []string
	ok := false
	if n.Action != "" && c.action != nil {
		path, files, ok = c.action(n.Action)
	}
	if !ok {
		return nil, nil, fmt.Errorf("%s: %q is not an action of the plugin", at, n.Action)
	}
	if len(n.Params) > maxParams {
		return nil, nil, fmt.Errorf("%s: the parameters are larger than %d KB", at, maxParams>>10)
	}
	params = map[string]any{}
	if len(n.Params) > 0 {
		dec := json.NewDecoder(bytes.NewReader(n.Params))
		dec.UseNumber()
		if dec.Decode(&params) != nil || params == nil {
			return nil, nil, fmt.Errorf("%s: the parameters must be an object", at)
		}
	}
	for _, name := range path {
		if !PathValueOK(params[name]) {
			return nil, nil, fmt.Errorf("%s: the parameter %q of the action's path needs a value of one segment", at, name)
		}
	}
	return params, files, nil
}

// PathValueOK tells whether a value can fill a {name} segment of an
// action's path: a string or number that stays exactly one segment (the
// path reaches the plugin as it is, so never a step elsewhere).
func PathValueOK(v any) bool {
	var s string
	switch t := v.(type) {
	case string:
		s = t
	case json.Number:
		s = t.String()
	default:
		return false
	}
	return s != "" && s != "." && s != ".." && utf8.RuneCountInString(s) <= maxPathValue && !strings.ContainsAny(s, "/?#%\\") && !hasControl(s)
}

// PathParams names the parameters of a path ({name} segments).
func PathParams(path string) []string {
	var names []string
	for _, seg := range strings.Split(path, "/") {
		if name, ok := strings.CutPrefix(seg, "{"); ok {
			if name, ok = strings.CutSuffix(name, "}"); ok {
				names = append(names, name)
			}
		}
	}
	return names
}

func hasControl(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

func (c *checker) formOK(n *Node, at string) error {
	if err := text(n.Label, maxLabel, true, at+".label"); err != nil {
		return err
	}
	params, files, err := c.actionOK(n, at)
	if err != nil {
		return err
	}
	if err := text(n.Submit, maxLabel, true, at+".submit"); err != nil {
		return err
	}
	if len(n.Fields) == 0 || len(n.Fields) > maxFields {
		return fmt.Errorf("%s: 1 to %d fields", at, maxFields)
	}
	seen := map[string]bool{}
	for i, f := range n.Fields {
		fat := fmt.Sprintf("%s.fields[%d]", at, i)
		switch {
		case !nameRe.MatchString(f.Name) || seen[f.Name]:
			return fmt.Errorf("%s: the name %q is not valid or not unique", fat, f.Name)
		case params[f.Name] != nil:
			// a value of the form never replaces one of the params (the
			// instance the form is for, for example)
			return fmt.Errorf("%s: the name %q is also a parameter of the form", fat, f.Name)
		case !fieldTypes[f.Type]:
			return fmt.Errorf("%s: the type %q is not offered", fat, f.Type)
		case utf8.RuneCountInString(f.Value) > maxText && (f.Type != "markdown" || utf8.RuneCountInString(f.Value) > maxMarkdown):
			return fmt.Errorf("%s: the value is too long", fat)
		case f.Type == "select" && (len(f.Options) == 0 || len(f.Options) > maxOptions):
			return fmt.Errorf("%s: 1 to %d options", fat, maxOptions)
		case f.Type != "select" && len(f.Options) > 0:
			return fmt.Errorf("%s: options only for select", fat)
		case (f.Type == "file") != slices.Contains(files, f.Name):
			// a file goes only where the action checks a file, and no
			// other value goes there
			return fmt.Errorf("%s: a file field fills exactly a property of the action that takes a file", fat)
		case f.Type == "datetime" && f.Value != "" && !isInstant(f.Value):
			// a moment with its offset: the browser shows it in the reader's
			// time zone and sends the chosen one back as such
			return fmt.Errorf("%s: the value of a datetime field is a moment in RFC 3339 (2027-01-02T09:30:00Z)", fat)
		case f.Type == "file" && f.Value != "":
			return fmt.Errorf("%s: a file field has no value", fat)
		case f.Type != "file" && len(f.Accept) > 0:
			return fmt.Errorf("%s: accept only for a file field", fat)
		case len(f.Accept) > maxOptions || slices.ContainsFunc(f.Accept, func(a string) bool { return !acceptRe.MatchString(a) }):
			return fmt.Errorf("%s: accept lists up to %d extensions (.csv) or types (text/csv)", fat, maxOptions)
		}
		seen[f.Name] = true
		if err := text(f.Label, maxLabel, true, fat+".label"); err != nil {
			return err
		}
		if err := text(f.Help, maxText, false, fat+".help"); err != nil {
			return err
		}
		for j, o := range f.Options {
			if utf8.RuneCountInString(o.Value) > maxLabel {
				return fmt.Errorf("%s.options[%d]: the value is too long", fat, j)
			}
			if err := text(o.Label, maxLabel, true, fmt.Sprintf("%s.options[%d].label", fat, j)); err != nil {
				return err
			}
		}
	}
	return nil
}

func tableOK(n *Node, at string) error {
	if err := text(n.Label, maxLabel, true, at+".label"); err != nil {
		return err
	}
	if len(n.Columns) == 0 || len(n.Columns) > maxColumns {
		return fmt.Errorf("%s: 1 to %d columns", at, maxColumns)
	}
	if len(n.Rows) > maxItems {
		return fmt.Errorf("%s: at most %d rows", at, maxItems)
	}
	keys := map[string]bool{}
	for i, col := range n.Columns {
		if !nameRe.MatchString(col.Key) || keys[col.Key] {
			return fmt.Errorf("%s.columns[%d]: the key %q is not valid or not unique", at, i, col.Key)
		}
		keys[col.Key] = true
		if err := text(col.Label, maxLabel, true, fmt.Sprintf("%s.columns[%d].label", at, i)); err != nil {
			return err
		}
	}
	for i, r := range n.Rows {
		for k, v := range r {
			if !keys[k] {
				return fmt.Errorf("%s.rows[%d]: %q is not a column", at, i, k)
			}
			if utf8.RuneCountInString(v) > maxText {
				return fmt.Errorf("%s.rows[%d].%s: too long", at, i, k)
			}
		}
	}
	return nil
}

// text checks a text: present if required, at most max characters in
// each language, language codes valid. Texts are drawn as text, so
// markup in them shows as it is; that is not an error.
func text(t Text, max int, required bool, at string) error {
	if len(t) == 0 {
		if required {
			return fmt.Errorf("%s: a text is required", at)
		}
		return nil
	}
	if len(t) > maxLanguage {
		return fmt.Errorf("%s: at most %d languages", at, maxLanguage)
	}
	for lang, s := range t {
		if lang != "" && !langRe.MatchString(lang) {
			return fmt.Errorf("%s: %q is not a language", at, lang)
		}
		if !utf8.ValidString(s) || utf8.RuneCountInString(s) > max {
			return fmt.Errorf("%s: at most %d characters of valid text", at, max)
		}
		if required && strings.TrimSpace(s) == "" {
			return fmt.Errorf("%s: a text is required", at)
		}
	}
	return nil
}

// link allows https and http addresses and absolute paths of the wiki
// (not "//host", which leaves the wiki).
func link(href, at string) error {
	if href == "" || len(href) > maxURL {
		return fmt.Errorf("%s: an address of at most %d characters is required", at, maxURL)
	}
	if strings.HasPrefix(href, "/") {
		if strings.HasPrefix(href, "//") || strings.ContainsAny(href, "\\\x00") {
			return fmt.Errorf("%s: %q is not a path of the wiki", at, href)
		}
		return nil
	}
	u, err := url.Parse(href)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return fmt.Errorf("%s: only https, http or a path of the wiki", at)
	}
	return nil
}

// isInstant tells whether v is a moment in RFC 3339 with its offset.
func isInstant(v string) bool {
	_, err := time.Parse(time.RFC3339, v)
	return err == nil
}
