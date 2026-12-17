package confluence

import "strings"

// A matrix of the source is a table of questions (rows) with the same
// answers (columns). The form element of the wiki has no table of
// questions, so every row becomes a field of its own with the columns as
// choices: nothing a person can answer is lost, the layout as a table is.

// maxMatrixRows limits the rows taken over from one matrix.
const maxMatrixRows = 100

// formMatrix builds the fields of a matrix: a heading with its label, then
// one field per row. The manufacturer does not publish how the macro
// stores rows and columns; the conversion reads a parameter whose name
// holds "row" and one whose name holds "col", each a list of objects with
// label and value. It reports whether everything could be taken over;
// without readable rows and columns it returns nothing.
func formMatrix(typ, label string, p map[string]string, used map[string]bool) (fields []formField, complete bool) {
	complete = true
	var rows, cols []formOption
	chosen := ""
	read := func(into *[]formOption, v string) {
		seen := map[string]bool{}
		optionList(v, func(value, text string, selected bool) {
			value, text = strings.TrimSpace(value), strings.TrimSpace(text)
			if value == "" {
				value = text
			}
			if text == "" {
				text = value
			}
			if value == "" || seen[value] || len(value) > 200 || len(*into) >= maxMatrixRows {
				complete = false
				return
			}
			seen[value] = true
			*into = append(*into, formOption{Value: value, Label: text})
			if selected && into == &cols && chosen == "" {
				chosen = value
			}
		})
	}
	for _, key := range sortedKeys(p) {
		switch lower := strings.ToLower(key); {
		case strings.Contains(lower, "row") && len(rows) == 0:
			read(&rows, p[key])
		case strings.Contains(lower, "col") && len(cols) == 0:
			read(&cols, p[key])
		}
	}
	if len(rows) == 0 || len(cols) == 0 {
		return nil, false
	}
	if typ != "radio" && chosen != "" {
		complete = false // the wiki has no preselection for several choices
	}
	fields = append(fields, formField{Type: "heading", Label: label, Help: p["description"], ID: fieldID("matrix "+p["name"], used)})
	for _, row := range rows {
		// the label names the question too: a screen reader reads the
		// field without the heading above it
		f := formField{Type: typ, Label: label + ": " + row.Label, Required: p["required"] == "true", Options: cols, ID: fieldID(p["name"]+"_"+row.Value, used)}
		if typ == "radio" {
			f.Default = chosen
		}
		fields = append(fields, f)
	}
	return fields, complete
}
