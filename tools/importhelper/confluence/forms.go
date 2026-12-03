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
}

// formFieldTypes: field macro of the source -> type of the wiki. Fields
// with a list of choices are not here: where the source keeps the choices
// is not researched yet.
var formFieldTypes = map[string]string{
	"mail-input": "text", "mail-textarea": "textarea", "hidden-field-macro": "hidden", "mail-date-picker": "date", "star-rating": "rating",
}

// formInputTypes: type of a mail-input -> type of the wiki.
var formInputTypes = map[string]string{"text": "text", "hidden": "hidden", "email": "email", "number": "number", "tel": "tel", "url": "url", "date": "date"}

// formChoiceMacros are fields the conversion cannot build yet.
var formChoiceMacros = setOf(`dropdown-list radio-button-group checkbox-button-group checkbox-matrix radio-matrix user-picker
	forms-attachment conditional-fields mail-fieldset mail-select mail-option mail-checkbox mail-radio`)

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
	complete := true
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
			typ, ok := formFieldTypes[name]
			if !ok {
				if formChoiceMacros[name] {
					complete = false
				}
				walk(k.child("ac:rich-text-body"), depth+1)
				continue
			}
			p := c.macroParams(k)
			if name == "mail-input" {
				if t := formInputTypes[strings.ToLower(p["type"])]; t != "" {
					typ = t
				} else if p["type"] != "" {
					complete = false // a kind of input the wiki does not have
				}
			}
			f := formField{Type: typ, Label: p["label"], Help: p["description"], Required: p["required"] == "true"}
			if f.Label == "" {
				f.Label = p["name"]
			}
			if f.Label == "" {
				f.Label = name
			}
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
			fields = append(fields, f)
		}
	}
	walk(n.child("ac:rich-text-body"), 0)
	if len(fields) == 0 {
		return false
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
