package confluence

import (
	"encoding/json"
	"strings"
)

// The macro conditional-fields shows or hides a field of the form when
// another field has a value. A field of the wiki has at most one
// condition, on a field above it: show_if with eq (shown when the value is
// chosen) or ne (hidden when it is chosen). Every condition that does not
// fit stays out and the form counts as incomplete; a condition is never
// guessed, because a wrong one hides a question from the people asked.

// formCond is a condition read from the source.
type formCond struct {
	field, value, action, target string
}

// condKey brings the name of a parameter to the form used for comparing:
// "Field Value", "fieldValue" and "field_value" are the same.
func condKey(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(name) {
		if r >= 'a' && r <= 'z' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// set stores one setting of a condition by its name in the source.
func (c *formCond) set(key, value string) {
	value = strings.TrimSpace(value)
	switch condKey(key) {
	case "field", "fieldname", "sourcefield":
		c.field = value
	case "fieldvalue", "value":
		c.value = value
	case "action":
		c.action = strings.ToLower(value)
	case "target", "targetfield", "targetfieldname":
		c.target = value
	}
}

// formConditions reads the conditions of one macro. The manufacturer does
// not publish how the macro stores them; the conversion reads the two
// forms it can have: one condition in the parameters of the macro, or a
// parameter with a list of conditions. It reports whether every condition
// found is one the wiki can hold.
func formConditions(p map[string]string) (conds []formCond, complete bool) {
	complete = true
	take := func(c formCond) {
		if c.field == "" || c.target == "" || c.value == "" || len(c.value) > 200 || (c.action != "show" && c.action != "hide") {
			complete = false // also: go to a page, a condition without a value
			return
		}
		conds = append(conds, c)
	}
	for _, key := range sortedKeys(p) {
		v := p[key]
		if !strings.HasPrefix(v, "[") {
			continue
		}
		var list []map[string]any
		if json.Unmarshal([]byte(v), &list) != nil {
			continue
		}
		for _, item := range list {
			var c formCond
			for k, raw := range item {
				if text, ok := raw.(string); ok {
					c.set(k, text)
				}
			}
			take(c)
		}
	}
	if len(conds) == 0 && complete {
		var c formCond
		for _, key := range sortedKeys(p) {
			c.set(key, p[key])
		}
		take(c)
	}
	return conds, complete
}

// applyConditions writes the conditions to the fields. names: name of a
// field in the source -> indices of its fields. It reports whether every
// condition was taken over.
func applyConditions(fields []formField, names map[string][]int, conds []formCond) bool {
	complete := true
	for _, c := range conds {
		from, to := names[c.field], names[c.target]
		// a matrix has a field per row: which row decides is not known
		if len(from) != 1 || len(to) == 0 {
			complete = false
			continue
		}
		source := fields[from[0]]
		value, known := c.value, len(source.Options) == 0
		for _, o := range source.Options {
			if o.Value == c.value {
				value, known = o.Value, true
				break
			}
			if o.Label == c.value {
				value, known = o.Value, true
			}
		}
		if !known || source.Type == "heading" || source.Type == "file" {
			complete = false
			continue
		}
		op := "eq"
		if c.action == "hide" {
			op = "ne"
		}
		for _, i := range to {
			// the wiki wants the deciding field above; a hidden field is
			// never shown; a second condition has no place
			if i <= from[0] || fields[i].Type == "hidden" || fields[i].ShowIf != nil {
				complete = false
				continue
			}
			fields[i].ShowIf = &formCondition{Field: source.ID, Op: op, Value: value}
		}
	}
	return complete
}
