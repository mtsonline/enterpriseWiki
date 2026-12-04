package confluence

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"

	"github.com/mtsonline/enterprisewiki/tools/importhelper/importfile"
)

// A form built inside a page (macro mail-form with field macros in its
// body) becomes a form element of the wiki: the element type content.forms
// holds the fields, keeps the submissions and can send them by e-mail. In
// the page a marked block stays at the place of the form, with a link to
// the new element and everything of the source inside.

// formDef is a form found in a body.
type formDef struct {
	ref, title, config string
	mail               bool // the form sends e-mail
}

// formField is a field in the settings of a form element of the wiki.
type formField struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Label    string `json:"label"`
	Help     string `json:"help,omitempty"`
	Required bool   `json:"required,omitempty"`
	Default  string `json:"default,omitempty"`
	Prefill  string `json:"prefill,omitempty"`
	Rows     int    `json:"rows,omitempty"`
	// Options are the choices of a field to choose from.
	Options []formOption `json:"options,omitempty"`
	// ShowIf shows the field only when a field above it has a value.
	ShowIf *formCondition `json:"show_if,omitempty"`
}

// formCondition is the condition of a field in the settings of the wiki.
type formCondition struct {
	Field string `json:"field"`
	Op    string `json:"op"`
	Value string `json:"value,omitempty"`
}

// formOption is one choice of a field.
type formOption struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// maxFormOptions is the limit of the wiki for the choices of one field.
const maxFormOptions = 200

// formFieldTypes: field macro of the source -> type of the wiki.
var formFieldTypes = map[string]string{
	"mail-input": "text", "mail-textarea": "textarea", "hidden-field-macro": "hidden", "mail-date-picker": "date", "star-rating": "rating",
}

// formInputTypes: type of a mail-input -> type of the wiki.
var formInputTypes = map[string]string{"text": "text", "hidden": "hidden", "email": "email", "number": "number", "tel": "tel", "url": "url", "date": "date"}

// formChoiceTypes: field macro with a list of choices -> type of the wiki.
// The manufacturer does not publish how these macros store their choices.
// The conversion reads the two forms a macro can hold them in (see
// formOptions) and builds the field only when it finds choices; else the
// macro stays in the marked block and the form counts as incomplete.
var formChoiceTypes = map[string]string{
	"dropdown-list": "select", "mail-select": "select", "radio-button-group": "radio", "checkbox-button-group": "checkboxes",
}

// formOpenMacros are fields the conversion cannot build.
var formOpenMacros = setOf(`user-picker`)

// formMatrixTypes: matrix macro -> type of the field each of its rows
// becomes.
var formMatrixTypes = map[string]string{"radio-matrix": "radio", "checkbox-matrix": "checkboxes"}

// formOptions reads the choices of a field: from option macros in its body
// (the older form: one macro per choice, the text is the label), or from a
// parameter that holds a list of objects with a label or a value. It
// returns the choices, the value chosen by default, and whether every
// choice could be taken over.
func (c *converter) formOptions(n *node, params map[string]string) (options []formOption, chosen string, complete bool) {
	complete = true
	seen := map[string]bool{}
	add := func(value, label string, selected bool) {
		value, label = strings.TrimSpace(value), strings.TrimSpace(label)
		if value == "" {
			value = label
		}
		if label == "" {
			label = value
		}
		// the wiki wants different values and has a limit
		if value == "" || seen[value] || len(value) > 200 || len(options) >= maxFormOptions {
			complete = false
			return
		}
		seen[value] = true
		options = append(options, formOption{Value: value, Label: label})
		if selected && chosen == "" {
			chosen = value
		}
	}
	var walk func(*node, int)
	walk = func(parent *node, depth int) {
		if parent == nil || depth > 20 {
			return
		}
		for _, k := range parent.kids {
			if (k.name == "ac:structured-macro" || k.name == "ac:macro") && k.attr("ac:name") == "mail-option" {
				p := c.macroParams(k)
				label := ""
				if body := k.child("ac:rich-text-body", "ac:plain-text-body"); body != nil {
					label = body.plain()
				}
				add(p["value"], label, p["selected"] == "true")
				continue
			}
			walk(k, depth+1)
		}
	}
	walk(n.child("ac:rich-text-body"), 0)
	if len(options) > 0 {
		return options, chosen, complete
	}
	for _, key := range sortedKeys(params) {
		if optionList(params[key], add) && len(options) > 0 {
			return options, chosen, complete
		}
	}
	return nil, "", false
}

// optionList reads a parameter that holds a list of objects with a label
// or a value and hands every object to add. It reports whether the value
// is such a list.
func optionList(v string, add func(value, label string, selected bool)) bool {
	if !strings.HasPrefix(v, "[") {
		return false
	}
	var list []map[string]any
	if json.Unmarshal([]byte(v), &list) != nil || len(list) == 0 {
		return false
	}
	for _, item := range list {
		var value, label string
		selected := false
		for key, raw := range item {
			text, _ := raw.(string)
			switch strings.ToLower(key) {
			case "value":
				value = text
			case "label", "text":
				label = text
			case "selected", "checked", "default":
				selected = raw == true || text == "true"
			}
		}
		add(value, label, selected)
	}
	return true
}

var (
	notIDChar   = regexp.MustCompile(`[^a-z0-9_]+`)
	mailAddress = regexp.MustCompile(`^[^\s@,;<>"]{1,64}@[A-Za-z0-9.-]{1,200}\.[A-Za-z]{2,24}$`)
)

// fieldID makes the id of a field from its name: lower case letters,
// digits and underscores, starting with a letter, unique in the form.
func fieldID(name string, used map[string]bool) string {
	id := strings.Trim(notIDChar.ReplaceAllString(strings.ToLower(name), "_"), "_")
	if id == "" || id[0] < 'a' || id[0] > 'z' {
		id = "f_" + id
	}
	if len(id) > 36 {
		id = id[:36]
	}
	id = strings.TrimRight(id, "_")
	for base, n := id, 2; used[id]; n++ {
		id = base + "_" + strconv.Itoa(n)
	}
	used[id] = true
	return id
}

// form converts a mail-form. It reports false when the form holds no
// field it can build; the macro then stays a marked block as before.
func (c *converter) form(b *strings.Builder, n *node, params map[string]string, body string) bool {
	var fields []formField
	used := map[string]bool{}
	radios := map[string]int{}  // name of a group of single radio buttons -> index of its field
	names := map[string][]int{} // name of a field in the source -> indices of its fields
	var conds []formCond
	complete := true
	add := func(source string, f formField) {
		if source != "" {
			names[source] = append(names[source], len(fields))
		}
		fields = append(fields, f)
	}
	var walk func(*node, int)
	walk = func(parent *node, depth int) {
		if parent == nil || depth > 50 {
			return
		}
		for _, k := range parent.kids {
			if k.name != "ac:structured-macro" && k.name != "ac:macro" {
				walk(k, depth+1)
				continue
			}
			name := k.attr("ac:name")
			p := c.macroParams(k)
			label := func() string {
				for _, l := range []string{p["label"], p["name"], name} {
					if l != "" {
						return l
					}
				}
				return name
			}
			switch {
			case formChoiceTypes[name] != "":
				options, chosen, all := c.formOptions(k, p)
				if len(options) == 0 {
					complete = false
					continue
				}
				f := formField{Type: formChoiceTypes[name], Label: label(), Help: p["description"], Required: p["required"] == "true", Options: options}
				if f.Type == "select" && (p["multiselect"] == "true" || p["multiple"] == "true") {
					f.Type = "multiselect"
				}
				if f.Type == "select" || f.Type == "radio" {
					f.Default = chosen
				} else if chosen != "" {
					all = false // the wiki has no preselection for several choices
				}
				complete = complete && all
				f.ID = fieldID(p["name"], used)
				add(p["name"], f)
				continue
			case formMatrixTypes[name] != "":
				rows, all := formMatrix(formMatrixTypes[name], label(), p, used)
				if len(rows) == 0 {
					complete = false
					continue
				}
				complete = complete && all
				for _, f := range rows {
					add(p["name"], f)
				}
				continue
			case name == "conditional-fields":
				found, all := formConditions(p)
				conds = append(conds, found...)
				complete = complete && all
				walk(k.child("ac:rich-text-body"), depth+1)
				continue
			case name == "forms-attachment":
				// which files the field takes is a setting of the wiki
				add(p["name"], formField{Type: "file", Label: label(), Help: p["description"], Required: p["required"] == "true", ID: fieldID(p["name"], used)})
				continue
			case name == "mail-fieldset":
				// a group of fields with a title: the title becomes a
				// heading, the fields follow
				for _, title := range []string{p["legend"], p["title"], p["label"], p["name"]} {
					if title != "" {
						fields = append(fields, formField{Type: "heading", Label: title, ID: fieldID("group "+title, used)})
						break
					}
				}
				walk(k.child("ac:rich-text-body"), depth+1)
				continue
			case name == "mail-checkbox":
				f := formField{Type: "checkbox", Label: label(), Help: p["description"], Required: p["required"] == "true"}
				if p["checked"] == "true" {
					f.Default = "true"
				}
				f.ID = fieldID(p["name"], used)
				add(p["name"], f)
				continue
			case name == "mail-radio":
				// single buttons with the same name are one group
				value := p["value"]
				if value == "" || len(value) > 200 {
					complete = false
					continue
				}
				i, ok := radios[p["name"]]
				if !ok {
					i = len(fields)
					radios[p["name"]] = i
					add(p["name"], formField{Type: "radio", Label: label(), Required: p["required"] == "true", ID: fieldID(p["name"], used)})
				}
				f := &fields[i]
				dup := len(f.Options) >= maxFormOptions
				for _, o := range f.Options {
					dup = dup || o.Value == value
				}
				if dup {
					complete = false
					continue
				}
				text := p["label"]
				if text == "" || !ok {
					text = value
				}
				f.Options = append(f.Options, formOption{Value: value, Label: text})
				if p["checked"] == "true" && f.Default == "" {
					f.Default = value
				}
				continue
			}
			typ, ok := formFieldTypes[name]
			if !ok {
				if formOpenMacros[name] {
					complete = false
				}
				walk(k.child("ac:rich-text-body"), depth+1)
				continue
			}
			if name == "mail-input" {
				if t := formInputTypes[strings.ToLower(p["type"])]; t != "" {
					typ = t
				} else if p["type"] != "" {
					complete = false // a kind of input the wiki does not have
				}
			}
			f := formField{Type: typ, Label: label(), Help: p["description"], Required: p["required"] == "true"}
			f.ID = fieldID(p["name"], used)
			// a value written in the template language of the source: the
			// two common ones have a counterpart, the rest is dropped
			switch v := p["vtlValue"] + p["value"]; {
			case strings.Contains(v, "user.email"):
				f.Prefill = "user.email"
			case strings.Contains(v, "user.fullName"):
				f.Prefill = "user.name"
			case strings.Contains(v, "$"):
				complete = false
			case typ != "rating" && typ != "date":
				f.Default = v
			}
			if typ == "textarea" {
				f.Rows = 5
			}
			add(p["name"], f)
		}
	}
	walk(n.child("ac:rich-text-body"), 0)
	if len(fields) == 0 {
		return false
	}
	if !applyConditions(fields, names, conds) {
		complete = false
	}
	targets := map[string]any{"store": true}
	def := formDef{ref: "e-form" + c.formPrefix + "-" + strconv.Itoa(len(c.forms)+1), title: strings.TrimSpace(params["subject"])}
	if def.title == "" {
		def.title = "Form"
	}
	if dest := strings.TrimSpace(params["destination"]); mailAddress.MatchString(dest) {
		targets["email"] = []map[string]any{{"to": dest, "subject": def.title, "body": "{{all}}"}}
		def.mail = true
	} else if dest != "" {
		complete = false // a form id or a user name of the source
	}
	config, _ := json.Marshal(map[string]any{"fields": fields, "targets": targets})
	def.config = string(config)
	c.forms = append(c.forms, def)
	c.needs["type:content.forms"] = true
	if complete {
		c.lose("macro mail-form (became a form element; the page links to it)")
	} else {
		c.lose("macro mail-form (became a form element without the fields and targets the conversion does not know yet)")
	}
	href := importfile.RefPrefix + "ref/" + def.ref
	c.block(b, importfile.BlockMissing, map[string]any{"source": "macro mail-form", "params": params, "form": href, "complete": complete},
		`<p><a href="`+esc(href)+`">`+esc(def.title)+`</a></p>`+body, false)
	return true
}
