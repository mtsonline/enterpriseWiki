package wordpress

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"

	"github.com/mtsonline/enterprisewiki/tools/importhelper/formdef"
)

// Two form plugins keep their forms in the export: one as a template text
// with tags in square brackets in a setting of the form, one as a list of
// fields in JSON. Both become form elements of the wiki (content.forms).
// Forms of other plugins live in tables of their own and are not in the
// export.
//
// Security: a form sends what people enter to an e-mail address. Only one
// plain address becomes an e-mail target, and the import asks before a
// form sends anything (question form_mail). Messages people sent are never
// part of the export.

// form is a form of the old site, converted.
type form struct {
	title    string
	fields   []formdef.Field
	mailTo   string // one plain address, or ""
	subject  string
	complete bool // everything of the form has a place in the wiki
	// page is the post a form built inside a page belongs to ("" for a
	// form that is an item of its own)
	page string
}

// config returns the settings of the form element.
func (f *form) config() string {
	targets := map[string]any{"store": true}
	if f.mailTo != "" {
		subject := f.subject
		if subject == "" || strings.ContainsAny(subject, "[{") {
			subject = f.title
		}
		targets["email"] = []map[string]any{{"to": f.mailTo, "subject": subject, "body": "{{all}}"}}
	}
	data, _ := json.Marshal(map[string]any{"fields": f.fields, "targets": targets})
	return string(data)
}

var (
	// a tag of the template: [type name options "value" …], [/type]
	formTag   = regexp.MustCompile(`\[(/?)([a-z][a-z0-9_-]{0,40})(\*?)((?:\s[^\[\]]{0,1000})?)\]`)
	formToken = regexp.MustCompile(`"([^"]*)"|'([^']*)'|(\S+)`)
	anyTag    = regexp.MustCompile(`(?s)<[^>]*>`)
	spaces    = regexp.MustCompile(`\s+`)
	// s:9:"recipient";s:17:"… — a value in the notation the old site
	// stores a list of settings in
	phpEntry = regexp.MustCompile(`s:\d+:"([a-z_0-9]+)";s:(\d+):"`)
)

// phpString reads one text value from a stored list of settings. The
// length is given in bytes; a value that does not fit is not read.
func phpString(stored, key string) string {
	for _, m := range phpEntry.FindAllStringSubmatchIndex(stored, -1) {
		if stored[m[2]:m[3]] != key {
			continue
		}
		n, err := strconv.Atoi(stored[m[4]:m[5]])
		if err != nil || n < 0 || m[1]+n > len(stored) {
			return ""
		}
		return stored[m[1] : m[1]+n]
	}
	return ""
}

func number(v string) *float64 {
	f, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return nil
	}
	return &f
}

// formText turns a piece of the template between two tags into lines of
// plain text.
func formText(s string) []string {
	var out []string
	for _, line := range strings.Split(anyTag.ReplaceAllString(s, "\n"), "\n") {
		if line = strings.TrimSpace(spaces.ReplaceAllString(line, " ")); line != "" {
			out = append(out, line)
		}
	}
	return out
}

// formTypes: tag of the template -> type of the wiki.
var formTypes = map[string]string{"text": "text", "email": "email", "url": "url", "tel": "tel", "number": "number", "range": "range", "date": "date",
	"textarea": "textarea", "select": "select", "checkbox": "checkboxes", "radio": "radio", "file": "file", "hidden": "hidden", "acceptance": "consent"}

// formDropped are tags that protect the form against misuse or only send
// it. The wiki protects its forms itself and has its own button.
var formDropped = map[string]bool{"submit": true, "quiz": true, "captchac": true, "captchar": true, "recaptcha": true, "turnstile": true, "cf7-turnstile": true,
	"honeypot": true, "count": true, "response": true}

// templateForm converts the template of a form. The text in front of a
// tag is the label of its field; lines before that stay as paragraphs.
func templateForm(title, template, mail string) *form {
	f := &form{title: title, complete: true}
	used := map[string]bool{}
	text := func(lines []string) {
		for _, line := range lines {
			if len(f.fields) < formdef.MaxFields && len(line) <= formdef.MaxLabel {
				f.fields = append(f.fields, formdef.Field{Type: "paragraph", Label: line, ID: formdef.ID("text", used)})
			} else {
				f.complete = false
			}
		}
	}
	last := 0
	tags := formTag.FindAllStringSubmatchIndex(template, -1)
	for i := 0; i < len(tags); i++ {
		m := tags[i]
		closing, typ, rest := template[m[2]:m[3]] == "/", template[m[4]:m[5]], template[m[8]:m[9]]
		before := formText(template[last:m[0]])
		last = m[1]
		if closing {
			text(before)
			continue
		}
		var name string
		var flags, values []string
		for j, tok := range formToken.FindAllStringSubmatch(rest, -1) {
			switch {
			case tok[3] == "":
				values = append(values, tok[1]+tok[2])
			case j == 0 && !strings.Contains(tok[3], ":"):
				name = tok[3]
			default:
				flags = append(flags, tok[3])
			}
		}
		flag := func(key string) (string, bool) {
			for _, fl := range flags {
				if fl == key {
					return "", true
				}
				if v, ok := strings.CutPrefix(fl, key+":"); ok {
					return v, true
				}
			}
			return "", false
		}
		wiki := formTypes[typ]
		switch {
		case formDropped[typ]:
			text(before)
			continue
		case wiki == "" || name == "" || len(f.fields) >= formdef.MaxFields:
			// a tag of an add-on, or one the wiki has no field for
			text(before)
			f.complete = false
			continue
		}
		fd := formdef.Field{Type: wiki, Required: template[m[6]:m[7]] == "*", ID: formdef.ID(name, used)}
		if len(before) > 0 {
			fd.Label = before[len(before)-1]
			text(before[:len(before)-1])
		}
		if fd.Label == "" || len(fd.Label) > formdef.MaxLabel {
			fd.Label = name
		}
		switch wiki {
		case "select", "radio", "checkboxes":
			seen := map[string]bool{}
			for _, v := range values {
				// "label|value": the form shows the label and sends the value
				label, value, piped := strings.Cut(v, "|")
				if !piped {
					value = label
				}
				if value == "" || seen[value] || len(value) > 200 || len(fd.Options) >= formdef.MaxOptions {
					f.complete = false
					continue
				}
				seen[value] = true
				fd.Options = append(fd.Options, formdef.Option{Value: value, Label: label})
			}
			if len(fd.Options) == 0 {
				f.complete = false // choices from another source
				continue
			}
			if _, ok := flag("multiple"); ok && wiki == "select" {
				fd.Type = "multiselect"
			}
			if _, ok := flag("exclusive"); ok && wiki == "checkboxes" {
				fd.Type = "radio"
			}
			if v, ok := flag("default"); ok {
				n, err := strconv.Atoi(v)
				if (fd.Type == "select" || fd.Type == "radio") && err == nil && n >= 1 && n <= len(fd.Options) {
					fd.Default = fd.Options[n-1].Value
				} else {
					f.complete = false // several preselected choices, or a value of the visitor
				}
			}
		case "consent":
			// the text of the consent stands between the tag and its end
			if i+1 < len(tags) && template[tags[i+1][2]:tags[i+1][3]] == "/" && template[tags[i+1][4]:tags[i+1][5]] == typ {
				if inner := formText(template[m[1]:tags[i+1][0]]); len(inner) > 0 {
					fd.Label = strings.Join(inner, " ")
					if len(fd.Label) > formdef.MaxLabel {
						fd.Label = fd.Label[:formdef.MaxLabel]
						f.complete = false
					}
				}
				last = tags[i+1][1]
				i++
			}
			if _, optional := flag("optional"); !optional {
				fd.Required = true
			}
		case "file":
			if v, ok := flag("limit"); ok {
				v = strings.ToLower(v)
				n, err := strconv.Atoi(strings.TrimRight(v, "kmgb"))
				switch {
				case err != nil:
				case strings.Contains(v, "mb"):
					fd.MaxSizeMB = n
				case strings.Contains(v, "gb"):
					fd.MaxSizeMB = n * 1024
				default:
					fd.MaxSizeMB = 1
				}
			}
			if v, ok := flag("filetypes"); ok {
				for _, ext := range strings.Split(v, "|") {
					if ext = strings.TrimPrefix(strings.ToLower(ext), "."); fileExt.MatchString(ext) {
						fd.Accept = append(fd.Accept, "."+ext)
					}
				}
			}
		default:
			value := ""
			if len(values) > 0 {
				value = values[0]
			}
			_, placeholder := flag("placeholder")
			_, watermark := flag("watermark")
			def, _ := flag("default")
			switch {
			case def == "user_email":
				fd.Prefill = "user.email"
			case def == "user_display_name" || def == "user_nickname":
				fd.Prefill = "user.name"
			case def == "user_login":
				fd.Prefill = "user.username"
			case def != "":
				f.complete = false // a value from the address of the page or from the post
			case placeholder || watermark:
				fd.Placeholder = value
			case wiki != "date":
				fd.Default = value
			}
			if v, ok := flag("min"); ok {
				fd.Min = number(v)
			}
			if v, ok := flag("max"); ok {
				fd.Max = number(v)
			}
			if fd.Min != nil && fd.Max != nil && *fd.Max < *fd.Min {
				fd.Min, fd.Max = nil, nil
			}
			if v, ok := flag("step"); ok {
				if n := number(v); n != nil && *n > 0 {
					fd.Step = *n
				}
			}
			if v, ok := flag("minlength"); ok {
				fd.MinLen, _ = strconv.Atoi(v)
			}
			if v, ok := flag("maxlength"); ok {
				fd.MaxLen, _ = strconv.Atoi(v)
			}
			if fd.MaxLen > 0 && fd.MinLen > fd.MaxLen {
				fd.MinLen = 0
			}
			if wiki == "textarea" {
				fd.Rows = 5
			}
		}
		f.fields = append(f.fields, fd)
	}
	text(formText(template[last:]))
	f.mail(phpString(mail, "recipient"), phpString(mail, "subject"))
	return f
}

var fileExt = regexp.MustCompile(`^[a-z0-9]{1,10}$`)

// mail sets the e-mail target of the form. A placeholder (the address of
// the administrator of the old site, the address a visitor entered) and a
// list of addresses are no target: the form then only keeps what is sent,
// and counts as incomplete.
func (f *form) mail(to, subject string) {
	to = strings.TrimSpace(to)
	switch {
	case to == "":
	case formdef.MailAddress.MatchString(to):
		f.mailTo, f.subject = to, strings.TrimSpace(subject)
	default:
		f.complete = false
	}
}

// listTypes: type of a field in the list of fields -> type of the wiki.
var listTypes = map[string]string{"text": "text", "name": "text", "textarea": "textarea", "email": "email", "number": "number", "phone": "tel", "url": "url",
	"select": "select", "radio": "radio", "checkbox": "checkboxes", "file-upload": "file", "hidden": "hidden", "rating": "rating", "gdpr-checkbox": "consent",
	"number-slider": "range", "divider": "heading", "pagebreak": "page", "date-time": "datetime"}

// listDropped are fields that protect the form against misuse.
var listDropped = map[string]bool{"captcha": true, "recaptcha": true, "hcaptcha": true, "turnstile": true}

// listField is a field as the second plugin stores it. Numbers and
// switches are stored as text ("1").
type listField struct {
	ID          any    `json:"id"`
	Type        string `json:"type"`
	Label       string `json:"label"`
	Description string `json:"description"`
	Required    any    `json:"required"`
	Placeholder string `json:"placeholder"`
	Default     string `json:"default_value"`
	Format      string `json:"format"`
	Multiple    any    `json:"multiple"`
	Choices     json.RawMessage
}

func isOn(v any) bool { return v == "1" || v == true || v == float64(1) }

// ordered reads the values of a JSON object or list in the order they
// stand in the file; the order of the fields is the order of the form.
func ordered(raw json.RawMessage) []json.RawMessage {
	var list []json.RawMessage
	if json.Unmarshal(raw, &list) == nil {
		return list
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil
	}
	for dec.More() {
		if _, err := dec.Token(); err != nil { // the key
			return list
		}
		var v json.RawMessage
		if dec.Decode(&v) != nil {
			return list
		}
		list = append(list, v)
	}
	return list
}

// listForm converts a form stored as a list of fields in JSON.
func listForm(title, content string) *form {
	var doc struct {
		Fields   json.RawMessage `json:"fields"`
		Settings struct {
			Title         string          `json:"form_title"`
			Notifications json.RawMessage `json:"notifications"`
		} `json:"settings"`
	}
	if json.Unmarshal([]byte(content), &doc) != nil {
		return nil
	}
	f := &form{title: title, complete: true}
	if f.title == "" {
		f.title = doc.Settings.Title
	}
	used := map[string]bool{}
	for _, raw := range ordered(doc.Fields) {
		var lf listField
		if json.Unmarshal(raw, &lf) != nil {
			f.complete = false
			continue
		}
		wiki := listTypes[lf.Type]
		switch {
		case listDropped[lf.Type]:
			continue
		case wiki == "" || len(f.fields) >= formdef.MaxFields:
			f.complete = false // payment, password, signature, HTML written by hand, fields of add-ons
			continue
		}
		label := strings.TrimSpace(lf.Label)
		if len(label) > formdef.MaxLabel {
			label = label[:formdef.MaxLabel]
		}
		name := label
		if name == "" {
			name = lf.Type
		}
		fd := formdef.Field{Type: wiki, Label: label, Help: strings.Join(formText(lf.Description), " "), Required: isOn(lf.Required), Placeholder: lf.Placeholder, ID: formdef.ID(name, used)}
		if fd.Label == "" && wiki != "page" && wiki != "hidden" {
			fd.Label = lf.Type
		}
		switch wiki {
		case "select", "radio", "checkboxes":
			seen := map[string]bool{}
			for _, cr := range ordered(lf.Choices) {
				var c struct {
					Label   string `json:"label"`
					Value   string `json:"value"`
					Default any    `json:"default"`
				}
				if json.Unmarshal(cr, &c) != nil {
					continue
				}
				if c.Value == "" {
					c.Value = c.Label
				}
				if c.Value == "" || seen[c.Value] || len(c.Value) > 200 || len(fd.Options) >= formdef.MaxOptions {
					f.complete = false
					continue
				}
				seen[c.Value] = true
				fd.Options = append(fd.Options, formdef.Option{Value: c.Value, Label: c.Label})
				if isOn(c.Default) {
					if wiki != "checkboxes" && fd.Default == "" {
						fd.Default = c.Value
					} else {
						f.complete = false // the wiki has no preselection for several choices
					}
				}
			}
			if len(fd.Options) == 0 {
				f.complete = false
				continue
			}
			if wiki == "select" && isOn(lf.Multiple) {
				fd.Type, fd.Default = "multiselect", ""
			}
		case "datetime":
			if lf.Format == "date" || lf.Format == "time" {
				fd.Type = lf.Format
			}
		case "textarea":
			fd.Rows, fd.Default = 5, lf.Default
		case "text", "email", "tel", "url", "number", "hidden":
			if strings.ContainsAny(lf.Default, "{[") {
				f.complete = false // a placeholder of the plugin
			} else {
				fd.Default = lf.Default
			}
		}
		f.fields = append(f.fields, fd)
	}
	for _, raw := range ordered(doc.Settings.Notifications) {
		var n struct {
			Email   string `json:"email"`
			Subject string `json:"subject"`
		}
		if json.Unmarshal(raw, &n) == nil && f.mailTo == "" {
			f.mail(n.Email, n.Subject)
		} else {
			f.complete = false // a second notification
		}
	}
	return f
}
