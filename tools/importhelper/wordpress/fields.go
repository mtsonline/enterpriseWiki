package wordpress

import (
	"regexp"
	"strings"

	"github.com/mtsonline/enterprisewiki/tools/importhelper/importfile"
)

// The plugin for custom fields in widest use stores, for every field of a
// post, two settings: the value under the name of the field and, under "_"
// and the name, the key of the definition of the field ("field_…"). That
// pair marks a custom field even when the definitions are not in the
// export (they can live in the code of the theme). Where the definitions
// are in the export (items of the type acf-field), they give the type.
//
// Security: a custom field is shown on the old site only where the theme
// prints it; it can hold notes meant for editors. Every value arrives as a
// hidden property, and the import asks before readers see any of them
// (question custom_fields). A field of the type password is never carried
// over.

const (
	fieldDefType  = "acf-field"
	fieldsGroup   = "custom fields"
	maxFields     = 500     // values of one item that are looked at
	maxFieldBytes = 1 << 16 // a longer value is no field for a property
	maxFieldText  = 2000    // a longer plain value is not carried over
)

var (
	fieldKey  = regexp.MustCompile(`^field_[0-9a-z]{4,40}$`)
	fieldName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]{0,80}$`)
	dayForm   = regexp.MustCompile(`^(\d{4})(\d{2})(\d{2})$`)
	// a list or an object in the notation the old site stores them in
	storedList = regexp.MustCompile(`^[aO]:\d+:`)
)

// customField is the value of one custom field of an item.
type customField struct {
	name, key, value string
}

// fieldProperties returns the custom fields of an item as hidden
// properties. What has no plain value (lists, rows of a repeater as a
// whole, people) is counted and left out.
func (b *builder) fieldProperties(it *item) []importfile.Property {
	var out []importfile.Property
	for _, f := range it.fields {
		v := strings.TrimSpace(f.value)
		typ := b.s.fieldTypes[f.key]
		html := ""
		switch {
		case v == "":
			continue
		case typ == "password":
			b.conv.lose("custom field of the type password (never carried over)")
			continue
		case typ == "repeater" || typ == "group" || typ == "flexible_content" || typ == "clone" || typ == "tab" || typ == "accordion" || typ == "message":
			continue // only a count or nothing: the fields inside carry the values
		case storedList.MatchString(v) || typ == "user" || len(v) > maxFieldText && typ != "wysiwyg":
			b.conv.lose("custom field with a list, a person or a long value (not carried over)")
			continue
		case typ == "wysiwyg":
			html = b.conv.convert(v)
		case typ == "image" || typ == "file":
			if !itemID.MatchString(v) || !b.hasFile[v] {
				b.conv.lose("custom field with a file that is not in the export (not carried over)")
				continue
			}
			ref := importfile.RefPrefix + "file/f-" + v
			html = `<a href="` + ref + `">` + esc(b.s.byID[v].title) + `</a>`
		case typ == "post_object" || typ == "page_link":
			if !itemID.MatchString(v) || !b.isElement[v] {
				b.conv.lose("custom field that points to a post that is not carried over")
				continue
			}
			html = `<a href="` + importfile.RefPrefix + "ref/e-" + v + `">` + esc(b.s.byID[v].title) + `</a>`
		case typ == "true_false":
			html = map[bool]string{true: "true", false: "false"}[v == "1"]
		case typ == "date_picker" && dayForm.MatchString(v):
			html = dayForm.ReplaceAllString(v, "$1-$2-$3")
		default:
			html = esc(v)
		}
		if html != "" {
			out = append(out, importfile.Property{Group: fieldsGroup, Name: f.name, Value: html, Hidden: true})
		}
	}
	if len(out) > 0 {
		b.questions["custom_fields"] = true
		b.conv.lose("custom fields (carried over as hidden properties; where the theme showed them is not known)")
	}
	return out
}
