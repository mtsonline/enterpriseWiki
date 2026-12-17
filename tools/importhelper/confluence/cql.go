package confluence

import (
	"regexp"
	"strings"
)

// Newer versions of the source store the filters of a list (content by
// label, page properties report …) as one query text in the parameter
// "cql": label = "a" and space in ("X","Y") and type = page. parseCQL
// splits such a query into filters a list of the wiki can use. It reads
// the common form only: conditions joined by "and", each a field, one of
// = != ~ in "not in", and one value or a list. Everything else ("or",
// brackets around conditions, functions with arguments, ordering) makes
// the result incomplete; the text of the query always travels along.

// cqlFields are the fields the conversion knows, with the name of the
// filter each becomes.
var cqlFields = map[string]string{
	"label": "tag", "space": "category", "space.key": "category", "type": "type", "creator": "author",
	"contributor": "contributor", "title": "title", "text": "query", "ancestor": "below", "parent": "parent",
	"created": "created", "lastmodified": "updated", "mention": "mention", "id": "page", "content": "page",
}

var (
	cqlCondition = regexp.MustCompile(`(?i)^\s*([a-z.]+)\s*(=|!=|~|!~|>=|<=|>|<|not\s+in|in)\s*(.+?)\s*$`)
	cqlValue     = regexp.MustCompile(`^(?:"((?:[^"\\]|\\.)*)"|'((?:[^'\\]|\\.)*)'|([^\s,()"']+(?:\(\))?))$`)
	cqlAnd       = regexp.MustCompile(`(?i)\s+and\s+`)
	cqlOrderBy   = regexp.MustCompile(`(?i)\s+order\s+by\s+.*$`)
)

// cqlFilter is one condition of a query. Not says that the values are
// excluded; Op is the comparison for dates and titles ("=", "~", ">" …).
type cqlFilter struct {
	Filter string   `json:"filter"`
	Op     string   `json:"op"`
	Values []string `json:"values"`
	Not    bool     `json:"not,omitempty"`
}

// parseCQL returns the filters of a query and whether they say all of it.
func parseCQL(query string) (filters []cqlFilter, complete bool) {
	complete = true
	if cqlOrderBy.MatchString(query) {
		query = cqlOrderBy.ReplaceAllString(query, "")
		complete = false // the order is a parameter of the block of its own
	}
	for _, part := range splitOutsideQuotes(query, cqlAnd) {
		m := cqlCondition.FindStringSubmatch(part)
		if m == nil || cqlFields[strings.ToLower(m[1])] == "" {
			complete = false
			continue
		}
		op := strings.ToLower(strings.Join(strings.Fields(m[2]), " "))
		f := cqlFilter{Filter: cqlFields[strings.ToLower(m[1])], Op: op}
		raw := []string{m[3]}
		if op == "in" || op == "not in" {
			if !strings.HasPrefix(m[3], "(") || !strings.HasSuffix(m[3], ")") {
				complete = false
				continue
			}
			raw = splitOutsideQuotes(m[3][1:len(m[3])-1], regexp.MustCompile(`\s*,\s*`))
			f.Op = "="
		}
		f.Not = op == "!=" || op == "!~" || op == "not in"
		if op == "!=" {
			f.Op = "="
		} else if op == "!~" {
			f.Op = "~"
		}
		ok := len(raw) > 0
		for _, r := range raw {
			v := cqlValue.FindStringSubmatch(strings.TrimSpace(r))
			if v == nil {
				ok = false
				break
			}
			f.Values = append(f.Values, strings.NewReplacer(`\"`, `"`, `\'`, `'`, `\\`, `\`).Replace(v[1]+v[2]+v[3]))
		}
		if !ok {
			complete = false
			continue
		}
		filters = append(filters, f)
	}
	return filters, complete
}

// splitOutsideQuotes splits s at the matches of sep that are not inside
// quotes or brackets.
func splitOutsideQuotes(s string, sep *regexp.Regexp) []string {
	var out []string
	start, quote, depth := 0, byte(0), 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case quote != 0:
			if c == '\\' {
				i++
			} else if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '(':
			depth++
		case c == ')':
			depth--
		case depth == 0:
			if loc := sep.FindStringIndex(s[i:]); loc != nil && loc[0] == 0 && loc[1] > 0 {
				out = append(out, s[start:i])
				i += loc[1] - 1
				start = i + 1
			}
		}
	}
	return append(out, s[start:])
}
