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
// the result incomplete; the text of the query always travels along. The
// order at the end of a query ("order by created desc") is returned on its
// own, because a list of the wiki has a parameter for it.

// cqlFields are the fields the conversion knows, with the name of the
// filter each becomes.
var cqlFields = map[string]string{
	"label": "tag", "space": "category", "space.key": "category", "type": "type", "creator": "author",
	"contributor": "contributor", "title": "title", "text": "query", "ancestor": "below", "parent": "parent",
	"created": "created", "lastmodified": "updated", "mention": "mention", "id": "page", "content": "page",
}

var (
	cqlCondition = regexp.MustCompile(`(?i)^\s*([a-z.]+)\s*(=|!=|~|!~|>=|<=|>|<|not\s+in|in)\s*(.+?)\s*$`)
	// a value: a text in quotes, a word, or a function with at most one
	// text ("currentSpace()", now("-4w"))
	cqlValue   = regexp.MustCompile(`^(?:"((?:[^"\\]|\\.)*)"|'((?:[^'\\]|\\.)*)'|([^\s,()"']+(?:\((?:"[^"\\]*"|'[^'\\]*')?\))?))$`)
	cqlAnd     = regexp.MustCompile(`(?i)\s+and\s+`)
	cqlOrderBy = regexp.MustCompile(`(?i)\s+order\s+by\s+(.*?)\s*$`)
	cqlOrder   = regexp.MustCompile(`(?i)^([a-z.]+)(?:\s+(asc|desc))?$`)
)

// cqlSort is the order a query asks for: the field as the source names
// it ("created", "title", "lastmodified") and the direction.
type cqlSort struct {
	Field string
	Desc  bool
}

// cqlFilter is one condition of a query. Not says that the values are
// excluded; Op is the comparison for dates and titles ("=", "~", ">" …).
type cqlFilter struct {
	Filter string   `json:"filter"`
	Op     string   `json:"op"`
	Values []string `json:"values"`
	Not    bool     `json:"not,omitempty"`
}

// parseCQL returns the filters of a query, the order it asks for (nil:
// none) and whether filters and order say all of it.
func parseCQL(query string) (filters []cqlFilter, order *cqlSort, complete bool) {
	complete = true
	if m := cqlOrderBy.FindStringSubmatch(query); m != nil {
		query = cqlOrderBy.ReplaceAllString(query, "")
		if o := cqlOrder.FindStringSubmatch(m[1]); o != nil {
			order = &cqlSort{Field: strings.ToLower(o[1]), Desc: strings.EqualFold(o[2], "desc")}
		} else {
			complete = false // several fields: the wiki sorts by what it understands
		}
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
	return filters, order, complete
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

// Shape of a query. The values of a query are content of the site (names
// of labels, keys of spaces, titles); how a query is built is not. The
// report and the anonymized copy keep the build only: fields, operators,
// functions and the words between them, with "x" at the place of every
// value. Only words of the lists below are kept; anything else is a
// value, also a field this tool does not know (it becomes "field").

var (
	cqlShapeWords  = setOf(`and or not in order by asc desc`)
	cqlShapeFields = setOf(`label space space.key space.title space.type type title text creator contributor ancestor parent
		created lastmodified mention id content favourite favorite watcher macro user user.fullname container sitesearch`)
	cqlShapeFuncs = setOf(`currentuser currentspace currentcontent now startofday startofweek startofmonth startofyear
		endofday endofweek endofmonth endofyear favouritespaces favoritespaces recentlyviewedcontent recentlyviewedspaces`)
	cqlShapeToken = regexp.MustCompile(`^(?:"(?:[^"\\]|\\.)*"?|'(?:[^'\\]|\\.)*'?|!=|!~|>=|<=|[=~<>(),]|[^\s"'=~<>!(),]+|.)`)
	cqlShapeOp    = regexp.MustCompile(`^(?:!=|!~|>=|<=|[=~<>])$`)
)

// maxQueryTokens cuts very long queries; the shape of the start is enough
// to see what the conversion has to read.
const maxQueryTokens = 120

// cqlShape returns the build of a query without its values.
func cqlShape(query string) string {
	return cqlRewrite(query, nil)
}

// Values of a query that say nothing about the site and stay in a shape:
// a time from now ("-4w") in a comparison of dates and the kinds of
// content.
var (
	cqlKeptSpan = regexp.MustCompile(`^[+-]?\d{1,4}[dwMyhm]$`)
	cqlKeptKind = setOf(`page blogpost comment attachment`)
)

// cqlRewrite returns a query with every value replaced. value gets the
// field a value belongs to (lower case, "" when it is not known) and the
// value without its quotes and returns what stands in its place, or ""
// for "x". With value nil every value becomes "x": the shape. Fields,
// operators and functions stay as in the shape; a replaced value is
// written in quotes.
func cqlRewrite(query string, value func(field, raw string) string) string {
	var tokens []string
	for rest := strings.TrimSpace(query); rest != ""; rest = strings.TrimSpace(rest) {
		tok := cqlShapeToken.FindString(rest)
		rest = rest[len(tok):]
		tokens = append(tokens, tok)
	}
	var out []string
	ordering, afterFunc := false, false
	field := ""
	unquote := strings.NewReplacer(`\"`, `"`, `\'`, `'`, `\\`, `\`)
	// replaced writes a value: kept when it says nothing about the site,
	// otherwise what the caller puts in its place
	replaced := func(tok string) string {
		raw := tok
		if n := len(tok); n >= 2 && (tok[0] == '"' || tok[0] == '\'') && tok[n-1] == tok[0] {
			raw = unquote.Replace(tok[1 : n-1])
		} else if tok[0] == '"' || tok[0] == '\'' {
			return "x" // a text that does not end
		}
		switch {
		case (field == "created" || field == "lastmodified") && cqlKeptSpan.MatchString(raw),
			field == "type" && cqlKeptKind[strings.ToLower(raw)]:
			return `"` + raw + `"`
		}
		if value != nil {
			if v := value(field, raw); v != "" {
				return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(v) + `"`
			}
		}
		return "x"
	}
	for i, tok := range tokens {
		low := strings.ToLower(tok)
		next, prev := "", ""
		if i+1 < len(tokens) {
			next = strings.ToLower(tokens[i+1])
		}
		if i > 0 {
			prev = strings.ToLower(tokens[i-1])
		}
		// what follows a field: an operator, "in" or "not in"
		compared := cqlShapeOp.MatchString(next) || next == "in" || next == "not" && i+2 < len(tokens) && strings.EqualFold(tokens[i+2], "in")
		wasFunc := afterFunc
		afterFunc = false
		switch {
		case tok == "(" && wasFunc:
			out[len(out)-1] += "("
		case cqlShapeOp.MatchString(tok) || tok == "(" || tok == ")" || tok == ",":
			out = append(out, tok)
		case cqlShapeWords[low]:
			out = append(out, low)
			ordering = ordering || low == "by" && prev == "order"
			if low == "and" || low == "or" {
				field = ""
			}
		case cqlShapeFuncs[low] && next == "(":
			out = append(out, low)
			afterFunc = true
		case cqlShapeFields[low] && (compared || ordering):
			out = append(out, low)
			field = low
		case compared:
			out = append(out, "field") // a field this tool does not know
			field = ""
		default:
			out = append(out, replaced(tok))
		}
	}
	// a long query is cut after a value, so that the shape of a shape is
	// the shape itself (the copy of an export gives the same report)
	if len(out) > maxQueryTokens {
		out = out[:maxQueryTokens]
		for len(out) > 0 && out[len(out)-1] != "x" && out[len(out)-1] != ")" {
			out = out[:len(out)-1]
		}
	}
	shape := strings.Join(out, " ")
	return strings.NewReplacer("( ", "(", " )", ")", " ,", ",").Replace(shape)
}

// cqlNumber is the number of a page in a query.
var cqlNumber = regexp.MustCompile(`^\d{1,20}$`)

// cqlCopy returns a query for the anonymized copy: built like the
// original, with the pseudonyms the copy uses everywhere else at the place
// of labels, spaces and titles, the numbers of pages as they are, and "x"
// for every other value. The lists of the copy so ask what the lists of
// the export ask.
func cqlCopy(query string, val valuer) string {
	return cqlRewrite(query, func(field, raw string) string {
		switch field {
		case "label":
			return val.value(kLabel, raw)
		case "space", "space.key":
			return val.value(kSpaceKey, raw)
		case "title":
			return val.value(kTitle, raw)
		case "ancestor", "parent", "id", "content":
			if cqlNumber.MatchString(raw) {
				return raw
			}
		}
		return ""
	})
}
