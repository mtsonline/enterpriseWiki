package wordpress

import (
	"encoding/json"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/mtsonline/enterprisewiki/internal/importfile"
	"github.com/mtsonline/enterprisewiki/tools/importhelper/formdef"
)

// One page builder keeps the layout of a page not in its content but in
// a setting of the post: a tree of sections, columns, containers and
// widgets as JSON. The content field holds only a plain copy of the
// texts. This file reads the tree, so that columns, tabs, buttons and
// the other widgets arrive as blocks of the wiki.
//
// The names of the widgets and of their settings follow the public source
// of the builder; no export has confirmed them yet. A widget the
// conversion does not know stays a marked block with its settings, so
// nothing is lost.

const (
	layoutKey     = "_elementor_data"
	layoutModeKey = "_elementor_edit_mode"
	// maxLayoutBytes limits the layout of one post that is read.
	maxLayoutBytes = 8 << 20
	// maxWidgetSettings limits the settings kept with an unknown widget.
	maxWidgetSettings = 64 << 10
)

// layoutNode is one node of the tree.
type layoutNode struct {
	ID       string          `json:"id"`
	Type     string          `json:"elType"` // section, column, container, widget
	Widget   string          `json:"widgetType"`
	Settings json.RawMessage `json:"settings"` // an object; an empty list when nothing is set
	Elements []layoutNode    `json:"elements"`
}

// settings of a node, read by name.
type layoutSettings map[string]any

func (s layoutSettings) text(key string) string {
	switch v := s[key].(type) {
	case string:
		return strings.TrimSpace(v)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	return ""
}

// in returns a value of an object inside the settings ("link" -> "url").
func (s layoutSettings) in(key, inner string) string {
	if m, ok := s[key].(map[string]any); ok {
		return layoutSettings(m).text(inner)
	}
	return ""
}

func (s layoutSettings) list(key string) []layoutSettings {
	var out []layoutSettings
	items, _ := s[key].([]any)
	for _, it := range items {
		if m, ok := it.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

// postBody converts the content of a post: its layout tree when the page
// builder wrote one, else its content field.
func (c *converter) postBody(x *Elem) string {
	c.page = x.Get("wp:post_id")
	layout := layoutOf(x)
	if layout != "" {
		if body, ok := c.layout(layout); ok {
			return body
		}
	}
	return c.convert(x.Get("content:encoded"))
}

// layoutOf returns the layout tree of a post the page builder wrote, or "".
func layoutOf(x *Elem) string {
	layout, mode := "", ""
	for _, k := range x.Kids {
		if k.Name != "wp:postmeta" {
			continue
		}
		switch k.Get("wp:meta_key") {
		case layoutKey:
			layout = k.Get("wp:meta_value")
		case layoutModeKey:
			mode = k.Get("wp:meta_value")
		}
	}
	if mode != "builder" || len(layout) > maxLayoutBytes {
		return ""
	}
	return layout
}

// layoutForms returns the forms built inside the layout of a post, by the
// id of their widget.
func layoutForms(x *Elem) map[string]*form {
	var nodes []layoutNode
	layout := layoutOf(x)
	if layout == "" || !strings.Contains(layout, `"form"`) || json.Unmarshal([]byte(layout), &nodes) != nil {
		return nil
	}
	out := map[string]*form{}
	var walk func(list []layoutNode, depth int)
	walk = func(list []layoutNode, depth int) {
		for i := range list {
			n := &list[i]
			if n.Type == "widget" && n.Widget == "form" && widgetID.MatchString(n.ID) && depth <= maxContentDepth {
				set := layoutSettings{}
				_ = json.Unmarshal(n.Settings, &set)
				if f := widgetForm(set); len(f.fields) > 0 {
					out[n.ID] = f
				}
			}
			if depth < maxContentDepth {
				walk(n.Elements, depth+1)
			}
		}
	}
	walk(nodes, 0)
	return out
}

var widgetID = regexp.MustCompile(`^[a-z0-9]{1,16}$`)

// widgetTypes: type of a field of the form widget -> type of the wiki.
var widgetTypes = map[string]string{"": "text", "text": "text", "email": "email", "textarea": "textarea", "url": "url", "tel": "tel", "number": "number",
	"date": "date", "time": "time", "radio": "radio", "select": "select", "checkbox": "checkboxes", "acceptance": "consent", "upload": "file", "hidden": "hidden"}

// widgetDropped are fields that protect the form against misuse.
var widgetDropped = map[string]bool{"recaptcha": true, "recaptcha_v3": true, "honeypot": true}

// widgetForm converts the form widget of the page builder. The same rules
// as for the forms of form plugins apply (see forms.go): only one plain
// address becomes an e-mail target, and everything the wiki has no place
// for marks the form as incomplete.
func widgetForm(set layoutSettings) *form {
	f := &form{title: set.text("form_name"), complete: true}
	if f.title == "" {
		f.title = "Form"
	}
	used := map[string]bool{}
	for _, fs := range set.list("form_fields") {
		typ := fs.text("field_type")
		wiki, known := widgetTypes[typ]
		switch {
		case widgetDropped[typ]:
			continue
		case !known || len(f.fields) >= formdef.MaxFields:
			f.complete = false // password, HTML written by hand, steps
			continue
		}
		label := fs.text("field_label")
		if len(label) > formdef.MaxLabel {
			label = label[:formdef.MaxLabel]
		}
		name := fs.text("custom_id")
		if name == "" {
			name = label
		}
		fd := formdef.Field{Type: wiki, Label: label, Required: fs.text("required") == "true", Placeholder: fs.text("placeholder"), ID: formdef.ID(name, used)}
		if fd.Label == "" && wiki != "hidden" {
			fd.Label = name
		}
		switch wiki {
		case "select", "radio", "checkboxes":
			seen := map[string]bool{}
			for _, line := range strings.Split(fs.text("field_options"), "\n") {
				// "label|value": the form shows the label and sends the value
				label, value, piped := strings.Cut(strings.TrimSpace(line), "|")
				if !piped {
					value = label
				}
				if value == "" {
					continue
				}
				if seen[value] || len(value) > 200 || len(fd.Options) >= formdef.MaxOptions {
					f.complete = false
					continue
				}
				seen[value] = true
				fd.Options = append(fd.Options, formdef.Option{Value: value, Label: label})
			}
			if len(fd.Options) == 0 {
				f.complete = false
				continue
			}
			if wiki == "select" && fs.text("allow_multiple") == "true" {
				fd.Type = "multiselect"
			}
			fd.Placeholder = ""
		case "consent":
			if text := strings.Join(formText(fs.text("acceptance_text")), " "); text != "" && len(text) <= formdef.MaxLabel {
				fd.Label = text
			}
			fd.Placeholder = ""
		case "textarea":
			fd.Rows = 5
		case "hidden":
			fd.Default, fd.Placeholder = fs.text("field_value"), ""
		case "file":
			fd.Placeholder = ""
			if n, err := strconv.Atoi(fs.text("file_sizes")); err == nil && n > 0 {
				fd.MaxSizeMB = n
			}
			for _, ext := range strings.Split(fs.text("file_types"), ",") {
				if ext = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(ext)), "."); fileExt.MatchString(ext) {
					fd.Accept = append(fd.Accept, "."+ext)
				}
			}
		}
		f.fields = append(f.fields, fd)
	}
	f.mail(set.text("email_to"), set.text("email_subject"))
	// what else the form did when it was sent (a second mail, a call to a
	// service, a redirect) has no counterpart
	if actions, _ := set["submit_actions"].([]any); len(actions) > 1 {
		f.complete = false
	}
	return f
}

// layout converts a layout tree. It reports false when the tree cannot be
// read or holds nothing; the content field is used then.
func (c *converter) layout(data string) (string, bool) {
	var nodes []layoutNode
	if len(data) > maxLayoutBytes || json.Unmarshal([]byte(data), &nodes) != nil || len(nodes) == 0 {
		c.lose("layout of a page builder that cannot be read (the copy in the content field is carried over)")
		return "", false
	}
	var b strings.Builder
	for i := range nodes {
		b.WriteString(c.layoutNode(&nodes[i], 0))
	}
	out := strings.TrimSpace(b.String())
	if out == "" {
		return "", false
	}
	c.lose("layout of a page builder (columns and widgets became blocks; widths, colours and animations lost)")
	return out, true
}

func (c *converter) layoutNode(n *layoutNode, depth int) string {
	if depth > maxContentDepth {
		return ""
	}
	set := layoutSettings{}
	_ = json.Unmarshal(n.Settings, &set) // an empty list stays an empty map
	if n.Type == "widget" {
		var b strings.Builder
		c.widgetID = n.ID
		c.widget(&b, n.Widget, set, n.Settings)
		return b.String()
	}
	var parts []string
	for i := range n.Elements {
		if s := strings.TrimSpace(c.layoutNode(&n.Elements[i], depth+1)); s != "" {
			parts = append(parts, s)
		}
	}
	// a section holds columns; a container lays its children out in a row
	// only when its settings say so
	row := n.Type == "section" || strings.HasPrefix(set.text("flex_direction"), "row") || set.text("container_type") == "grid"
	usable := row && len(parts) >= 2 && c.wiki.Macro("grid") != nil
	for _, p := range parts {
		usable = usable && !strings.Contains(p, "<hr") // a line would be read as the end of a part
	}
	if !usable {
		return strings.Join(parts, "")
	}
	var b strings.Builder
	c.out(&b, "grid", map[string]any{"desktop": strconv.Itoa(min(len(parts), 5))}, strings.Join(parts, "<hr>"), false)
	return b.String()
}

// link returns the address in a link setting, resolved; "" when the wiki
// would not keep it.
func (c *converter) layoutLink(set layoutSettings, key string) string {
	return c.address(set.in(key, "url"))
}

// layoutPicture returns a picture named by number or address.
func (c *converter) layoutPicture(set layoutSettings, key string) string {
	if m, ok := set[key].(map[string]any); ok {
		s := layoutSettings(m)
		if ref := c.res.fileByID(s.text("id")); ref != "" {
			return ref
		}
		return c.res.file(s.text("url"))
	}
	return ""
}

// widget converts one widget.
func (c *converter) widget(b *strings.Builder, name string, set layoutSettings, raw json.RawMessage) {
	keys := make([]string, 0, len(set))
	for k := range set {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	c.used("elementor:"+name, keys)
	figure := func(ref, alt, caption, link string) {
		img := `<img alt="` + esc(alt) + `" src="` + esc(ref) + `">`
		if link != "" {
			img = `<a href="` + esc(link) + `">` + img + `</a>`
		}
		b.WriteString("<figure>" + img)
		if caption != "" {
			b.WriteString("<figcaption>" + esc(caption) + "</figcaption>")
		}
		b.WriteString("</figure>")
	}
	titled := func(title, text, link string) {
		if title != "" && link != "" {
			b.WriteString(`<h3><a href="` + esc(link) + `">` + esc(title) + `</a></h3>`)
		} else if title != "" {
			b.WriteString("<h3>" + esc(title) + "</h3>")
		}
		if text != "" {
			b.WriteString(c.convert(text))
		}
	}
	parts := func(target string) bool {
		var out []string
		for i, t := range set.list("tabs") {
			title := t.text("tab_title")
			if title == "" {
				title = strconv.Itoa(i + 1)
			}
			body := c.convert(t.text("tab_content"))
			if strings.Contains(body, "<hr") {
				return false
			}
			out = append(out, "<h3>"+esc(title)+"</h3>"+body)
		}
		if len(out) == 0 || c.wiki.Macro(target) == nil {
			return false
		}
		c.out(b, target, map[string]any{}, strings.Join(out, "<hr>"), false)
		return true
	}
	switch name {
	case "heading":
		text := set.text("title")
		if text == "" {
			return
		}
		level := "2"
		if t := headingTag.FindStringSubmatch(set.text("header_size")); t != nil {
			level = t[1]
		}
		inner := esc(text)
		if link := c.layoutLink(set, "link"); link != "" {
			inner = `<a href="` + esc(link) + `">` + inner + `</a>`
		}
		b.WriteString("<h" + level + ">" + inner + "</h" + level + ">")
	case "text-editor":
		b.WriteString(c.convert(set.text("editor")))
	case "image":
		ref := c.layoutPicture(set, "image")
		if ref == "" {
			c.lose("picture of a page builder that is not in the export (removed)")
			return
		}
		link := ""
		if set.text("link_to") == "custom" {
			link = c.layoutLink(set, "link")
		}
		figure(ref, set.in("image", "alt"), set.text("caption"), link)
	case "button":
		text, link := set.text("text"), c.layoutLink(set, "link")
		switch {
		case text == "":
		case link == "":
			b.WriteString("<p>" + esc(text) + "</p>")
			c.lose("button of a page builder without an address the wiki keeps (text kept)")
		case c.wiki.Macro("button") == nil:
			b.WriteString(`<p><a href="` + esc(link) + `">` + esc(text) + `</a></p>`)
		default:
			c.out(b, "button", map[string]any{"text": text, "link": link, "look": "primary"}, "", false)
		}
	case "divider":
		if c.wiki.Macro("divider") != nil {
			c.out(b, "divider", map[string]any{}, "", false)
		}
	case "spacer", "menu-anchor":
		c.lose("widget " + name + " of a page builder (only spacing or a jump mark; dropped)")
	case "icon-list":
		b.WriteString("<ul>")
		for _, it := range set.list("icon_list") {
			text := esc(it.text("text"))
			if link := c.layoutLink(it, "link"); link != "" {
				text = `<a href="` + esc(link) + `">` + text + `</a>`
			}
			b.WriteString("<li>" + text + "</li>")
		}
		b.WriteString("</ul>")
	case "image-box":
		if ref := c.layoutPicture(set, "image"); ref != "" {
			figure(ref, "", "", "")
		}
		titled(set.text("title_text"), set.text("description_text"), c.layoutLink(set, "link"))
	case "icon-box":
		titled(set.text("title_text"), set.text("description_text"), c.layoutLink(set, "link"))
	case "accordion", "toggle":
		if !parts("accordion") {
			for _, t := range set.list("tabs") {
				titled(t.text("tab_title"), t.text("tab_content"), "")
			}
		}
	case "tabs":
		if !parts("tabs") {
			for _, t := range set.list("tabs") {
				titled(t.text("tab_title"), t.text("tab_content"), "")
			}
		}
	case "image-gallery", "image-carousel":
		key := "wp_gallery"
		if name == "image-carousel" {
			key = "carousel"
		}
		for _, it := range set.list(key) {
			ref := c.res.fileByID(it.text("id"))
			if ref == "" {
				ref = c.res.file(it.text("url"))
			}
			if ref != "" {
				figure(ref, "", "", "")
			}
		}
		c.lose("widget " + name + " of a page builder (the pictures follow one after another)")
	case "testimonial":
		who, text := set.text("testimonial_name"), c.convert(set.text("testimonial_content"))
		if who != "" && len(who) <= 300 && c.wiki.Macro("testimonial") != nil {
			params := map[string]any{"name": who}
			if role := set.text("testimonial_job"); role != "" && len(role) <= 300 {
				params["role"] = role
			}
			c.out(b, "testimonial", params, text, false)
		} else {
			b.WriteString("<blockquote>" + text + "</blockquote>")
		}
	case "counter":
		value, label := set.text("ending_number"), set.text("title")
		if numberForm.MatchString(value) && label != "" && len(label) <= 300 && c.wiki.Macro("counter") != nil {
			params := map[string]any{"value": value, "label": label}
			for _, k := range []string{"prefix", "suffix"} {
				if v := set.text(k); v != "" && len(v) <= 40 {
					params[k] = v
				}
			}
			c.out(b, "counter", params, "", false)
		} else {
			b.WriteString("<p>" + esc(strings.TrimSpace(set.text("prefix")+value+set.text("suffix")+" "+label)) + "</p>")
		}
	case "progress":
		value, label := set.in("percent", "size"), set.text("title")
		if numberForm.MatchString(value) && label != "" && len(label) <= 300 && c.wiki.Macro("progress") != nil {
			c.out(b, "progress", map[string]any{"label": label, "value": value}, "", false)
		} else {
			b.WriteString("<p>" + esc(strings.TrimSpace(label+" "+value)) + "</p>")
		}
	case "alert":
		body := "<p>" + esc(set.text("alert_description")) + "</p>"
		if c.wiki.Macro("panel") != nil {
			kind := map[string]string{"info": "info", "success": "success", "warning": "warning", "danger": "warning"}[set.text("alert_type")]
			if kind == "" {
				kind = "info"
			}
			params := map[string]any{"type": kind}
			if title := set.text("alert_title"); title != "" && len(title) <= 300 {
				params["title"] = title
			}
			c.out(b, "panel", params, body, false)
		} else {
			titled(set.text("alert_title"), "", "")
			b.WriteString(body)
		}
	case "call-to-action":
		title, button, link := set.text("title"), set.text("button"), c.layoutLink(set, "link")
		body := c.convert(set.text("description"))
		if title != "" && button != "" && link != "" && len(title) <= 300 && len(button) <= 300 && c.wiki.Macro("cta") != nil {
			c.out(b, "cta", map[string]any{"title": title, "button": button, "link": link}, body, false)
		} else {
			titled(title, "", link)
			b.WriteString(body)
		}
	case "social-icons":
		b.WriteString("<ul>")
		for _, it := range set.list("social_icon_list") {
			if link := c.layoutLink(it, "link"); link != "" {
				b.WriteString(`<li><a href="` + esc(link) + `">` + esc(link) + `</a></li>`)
			}
		}
		b.WriteString("</ul>")
	case "google_maps":
		place := set.text("address")
		if place != "" && len(place) <= 300 && c.wiki.Macro("map") != nil {
			// the block shows a map only after the reader agrees; the place is text
			c.out(b, "map", map[string]any{"place": place}, "", false)
		} else {
			c.missing(b, "widget google_maps", map[string]any{"address": place}, "<p>"+esc(place)+"</p>")
		}
	case "video":
		// a video of another site is never embedded without a decision
		src := ""
		for _, k := range []string{"youtube_url", "vimeo_url", "dailymotion_url"} {
			if src == "" && strings.HasPrefix(k, set.text("video_type")) {
				src = set.text(k)
			}
		}
		if src == "" {
			src = set.in("hosted_url", "url") + set.in("external_url", "url")
		}
		params := map[string]any{"source": "widget video"}
		link := ""
		if ref := c.res.file(src); ref != "" {
			params["file"], link = ref, `<a href="`+esc(ref)+`">`+esc(ref[strings.LastIndex(ref, "/")+1:])+`</a>`
		} else if safeURL(src) {
			params["address"], link = src, `<a href="`+esc(src)+`">`+esc(src)+`</a>`
		}
		c.embed(params, "video")
		c.lose("widget video of a page builder (kept as " + importfile.BlockMissing + " with a link)")
		c.out(b, importfile.BlockMissing, params, link, false)
	case "html":
		// HTML written by hand: kept apart for a decision, never shown as it is
		c.lose("widget html of a page builder (kept as " + importfile.BlockRawHTML + ")")
		c.out(b, importfile.BlockRawHTML, map[string]any{"source": "widget html", "html": strings.ToValidUTF8(set.text("html"), "")}, "", false)
	case "shortcode":
		b.WriteString(c.convert(set.text("shortcode")))
	case "form":
		if ref, complete := c.res.layoutForm(c.page, c.widgetID); ref != "" {
			href := importfile.RefPrefix + "ref/" + ref
			title := set.text("form_name")
			if title == "" {
				title = "Form"
			}
			c.needs["type:content.forms"] = true
			c.lose("form widget of a page builder (became a form element; the page links to it)")
			// the settings of the widget stay out: the form element holds
			// what was converted, and the rest may name recipients
			c.out(b, importfile.BlockMissing, map[string]any{"source": "widget form", "form": href, "complete": complete},
				`<a href="`+esc(href)+`">`+esc(title)+`</a>`, false)
			return
		}
		fallthrough
	default:
		// a widget of an add-on, a form, a list of posts, a template: its
		// settings stay with the block
		// Security: the settings of a widget nobody knows may hold what
		// only editors saw on the old site (the recipient of a form, rules
		// for members). The block is shown to editors only until a person
		// has decided; settings that hold a secret are left out altogether.
		if text := c.addonTexts(name, set); text != "" {
			// a widget of a collection of content widgets: its texts stay
			// in the page for readers; the widget itself follows below
			b.WriteString(text)
			c.lose("widget of an add-on of a page builder that this program does not know by name (its texts are kept for readers, in the order of the names of its settings; layout lost)")
		}
		var params any = keys
		if len(raw) <= maxWidgetSettings {
			params = map[string]any(set) // the plain type: the check for secrets reads it
		}
		c.lose("widget " + lossName(name) + " of a page builder (kept as " + importfile.BlockMissing + ", shown to editors only)")
		c.out(b, importfile.BlockMissing, map[string]any{"source": "widget " + name, "params": params, "restricted": true}, "", false)
		return
	}
}
