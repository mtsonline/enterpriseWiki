package confluence

import (
	"errors"
	"html"
	"io"
	"regexp"
	"strings"

	"github.com/mtsonline/enterprisewiki/tools/importhelper/xmlscan"
)

// The storage format is the XHTML-like markup of page bodies: HTML elements
// plus elements with the prefixes ac: (macros, links, images, layouts,
// tasks), ri: (what a link points to) and at: (variables of templates).
// A body is a fragment, not a document, and old or damaged bodies are not
// well-formed; walkBody therefore works on tokens and never fails on
// markup.

// macroUse collects what one body (or the whole export) says about a macro.
type macroUse struct {
	Uses    int
	Legacy  int // written as <ac:macro> (first version of the format)
	Body    map[string]int
	Schema  map[string]int
	Parents map[string]int
	Params  map[string]map[string]int // parameter name -> shape of value -> count
	// Queries counts the queries of the macro by their build (see
	// cqlShape): fields, operators and functions without any value.
	Queries map[string]int
}

// keptParamWords are the values of parameters with a fixed choice that
// stay in the anonymized copy, because the conversion of lists reads
// them: the field a list is sorted by and how its labels are combined.
var keptParamWords = map[string]map[string]bool{
	"sort":     setOf(`title creation modified`),
	"operator": setOf(`and or`),
}

// queryParam is the parameter that holds the query of a list.
const queryParam = "cql"

// maxQueryShapes limits the different builds of queries listed per
// macro; further ones are counted under moreShapes. maxQueryText is what
// is read of one query.
const (
	maxQueryShapes = 200
	moreShapes     = "(more shapes)"
	maxQueryText   = 4000
)

func newMacroUse() *macroUse {
	return &macroUse{Body: map[string]int{}, Schema: map[string]int{}, Parents: map[string]int{}, Params: map[string]map[string]int{}, Queries: map[string]int{}}
}

// bodyFacts is the structure found in one body.
type bodyFacts struct {
	Macros   map[string]*macroUse
	Elements map[string]int
	// Attrs counts the attributes of every element (names only).
	Attrs map[string]map[string]int
	// ValuesOf names a macro whose parameter values are collected in
	// Values (parameter -> value -> count). Values are content: they are
	// only collected when the operator asks for them (see ParamValues).
	ValuesOf string
	Values   map[string]map[string]int
}

// maxListedValues limits the different values listed per parameter;
// further ones are counted under moreValues.
const (
	maxListedValues = 500
	moreValues      = "(more values)"
)

func newBodyFacts() *bodyFacts {
	return &bodyFacts{Macros: map[string]*macroUse{}, Elements: map[string]int{}, Attrs: map[string]map[string]int{}}
}

// unknownAttr stands for attributes whose name is not a known one.
const unknownAttr = "(unknown)"

// Names that are not identifiers are counted under these, never shown.
const (
	unknownElement = "x-unknown"
	invalidName    = "(invalid name)"
)

var htmlElements = setOf(`a abbr b big blockquote br caption center cite code col colgroup dd del div dl dt em font
	h1 h2 h3 h4 h5 h6 hr i img ins kbd label li ol p pre q s samp small span strike strong sub sup table tbody td
	tfoot th thead time tr tt u ul var`)

var htmlAttrs = setOf(`align alt border cellpadding cellspacing cite class colspan datetime dir height href id lang
	name rel rowspan scope span src start style target title type valign width`)

var (
	prefixedElement = regexp.MustCompile(`^(ac|ri|at):[a-z][a-z0-9-]{0,40}$`)
	prefixedAttr    = regexp.MustCompile(`^((ac|ri|at|xmlns):[a-z][a-z0-9-]{0,40}|data-[a-z0-9-]{1,40}|aria-[a-z]{1,30})$`)
)

func setOf(words string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(words) {
		m[w] = true
	}
	return m
}

// elementName keeps the name of a known element. Text that only looks like
// a tag (for example inside damaged code blocks) must not survive as a
// name, so every other name becomes unknownElement.
func elementName(name string) string {
	if htmlElements[name] || prefixedElement.MatchString(name) {
		return name
	}
	return unknownElement
}

// layoutAttrs hold numbers, identifiers and layout choices, not content.
var layoutAttrs = setOf(`ac:schema-version ac:type ac:align ac:layout ac:border ac:thumbnail ac:height ac:width
	ac:vspace ac:hspace ac:breakout-mode ac:breakout-width ac:card-appearance ac:original-height ac:original-width
	ac:custom-width ac:local-id ac:macro-id ac:emoji-shortname ac:emoji-id ri:content-id ri:version-at-save
	colspan rowspan span start type align valign border cellpadding cellspacing width height scope dir target rel
	data-layout data-table-width data-highlight-colour`)

// attrKind says what the value of an attribute of a body element is.
func attrKind(element, attr string) kind {
	switch attr {
	case "ac:name":
		switch element {
		case "ac:structured-macro", "ac:macro":
			return kMacroName
		case "ac:parameter":
			return kParamName
		}
		return kToken
	case "ri:content-title":
		return kTitle
	case "ri:space-key":
		return kSpaceKey
	case "ri:filename":
		return kFile
	case "ri:userkey", "ri:account-id", "ri:username":
		return kUserKey
	case "ri:value", "href", "src", "cite":
		return kURL
	case "ac:anchor", "ri:anchor", "id", "name":
		return kAnchor
	case "class":
		return kClass
	case "style":
		return kStyle
	case "datetime":
		return kDate
	}
	if layoutAttrs[attr] {
		return kAttrToken
	}
	return kFiller
}

type bodyFrame struct {
	name  string
	macro *pendingMacro
	param bool
	pname string
	ptext []byte
	pelem bool
	// query is the text of a parameter that holds a query
	query []byte
}

type pendingMacro struct {
	name, parent, schema, body string
	legacy                     bool
}

// walkBody reads a body in storage format. With facts it records macros,
// parameters and elements; with a valuer it returns the anonymized body
// (same markup, every text and every attribute value decided by kind).
// Either may be nil.
func walkBody(body string, val valuer, facts *bodyFacts) (string, error) {
	sc := xmlscan.NewString(body)
	sc.SpacedCDATAEnd = true
	var out strings.Builder
	var stack []bodyFrame

	nearestMacro := func() *pendingMacro {
		for i := len(stack) - 1; i >= 0; i-- {
			if stack[i].macro != nil {
				return stack[i].macro
			}
		}
		return nil
	}
	closeMacro := func(m *pendingMacro) {
		if facts == nil {
			return
		}
		u := facts.Macros[m.name]
		if u == nil {
			u = newMacroUse()
			facts.Macros[m.name] = u
		}
		u.Uses++
		if m.legacy {
			u.Legacy++
		}
		u.Body[m.body]++
		if m.schema != "" {
			u.Schema[m.schema]++
		}
		if m.parent != "" {
			u.Parents[m.parent]++
		}
	}
	closeFrame := func(f bodyFrame) {
		if f.macro != nil {
			closeMacro(f.macro)
		}
		if !f.param || facts == nil {
			return
		}
		m := nearestMacro()
		if m == nil {
			return
		}
		shape := "reference"
		if !f.pelem {
			shape = shapeOf(strings.TrimSpace(html.UnescapeString(string(f.ptext))), false)
		}
		u := facts.Macros[m.name]
		if u == nil {
			u = newMacroUse()
			facts.Macros[m.name] = u
		}
		if u.Params[f.pname] == nil {
			u.Params[f.pname] = map[string]int{}
		}
		u.Params[f.pname][shape]++
		if f.pname == queryParam && !f.pelem {
			q := cqlShape(html.UnescapeString(string(f.query)))
			if _, known := u.Queries[q]; !known && len(u.Queries) >= maxQueryShapes {
				q = moreShapes
			}
			u.Queries[q]++
		}
		if facts.ValuesOf == m.name && facts.Values != nil && !f.pelem {
			v := strings.TrimSpace(html.UnescapeString(string(f.ptext)))
			if facts.Values[f.pname] == nil {
				facts.Values[f.pname] = map[string]int{}
			}
			if _, known := facts.Values[f.pname][v]; known || len(facts.Values[f.pname]) < maxListedValues {
				facts.Values[f.pname][v]++
			} else {
				facts.Values[f.pname][moreValues]++
			}
		}
	}
	text := func(raw []byte, cdata bool) string {
		if len(stack) > 0 && stack[len(stack)-1].param {
			top := &stack[len(stack)-1]
			if len(top.ptext) < 64 {
				top.ptext = append(top.ptext, raw...)
			}
			if top.pname == queryParam && !top.pelem {
				// a query keeps its build in the copy, with pseudonyms at
				// the place of labels, spaces and titles and no other value
				if len(top.query) < maxQueryText {
					top.query = append(top.query, raw...)
				}
				if _, reading := val.(readOnly); reading {
					return string(raw)
				}
				if cdata {
					return cqlCopy(string(raw), val)
				}
				return xmlscan.Escape(cqlCopy(html.UnescapeString(string(raw)), val))
			}
			if keptParamWords[top.pname][strings.ToLower(strings.TrimSpace(string(raw)))] {
				// a word of a fixed choice says nothing about the site
				if a, ok := val.(interface{ allow(string) }); ok {
					a.allow(string(raw))
				}
				return string(raw)
			}
			return val.value(kParamValue, string(raw))
		}
		return val.value(kFiller, string(raw))
	}
	if val == nil {
		val = readOnly{}
	}

	for {
		tok, err := sc.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", err
		}
		switch tok.Kind {
		case xmlscan.Text:
			out.WriteString(text(tok.Raw, false))
		case xmlscan.CDATA:
			out.WriteString("<![CDATA[" + text(tok.Data, true) + "]]>")
		case xmlscan.Other:
			out.WriteString("<!---->") // comments can hold anything
		case xmlscan.StartTag:
			name := elementName(tok.Name)
			if facts != nil {
				facts.Elements[name]++
			}
			if len(stack) > 0 && stack[len(stack)-1].param {
				stack[len(stack)-1].pelem = true
			}
			f := bodyFrame{name: name}
			switch name {
			case "ac:structured-macro", "ac:macro":
				raw, _ := tok.Attr("ac:name")
				m := &pendingMacro{name: identifier(kMacroName, html.UnescapeString(raw)), body: "none", legacy: name == "ac:macro"}
				if v, ok := tok.Attr("ac:schema-version"); ok && keepShape[kAttrToken].MatchString(v) {
					m.schema = v
				}
				if p := nearestMacro(); p != nil {
					m.parent = p.name
				}
				f.macro = m
			case "ac:rich-text-body":
				if m := nearestMacro(); m != nil {
					m.body = "rich-text"
				}
			case "ac:plain-text-body":
				if m := nearestMacro(); m != nil {
					m.body = "plain-text"
				}
			case "ac:parameter":
				raw, _ := tok.Attr("ac:name")
				f.param, f.pname = true, identifier(kParamName, html.UnescapeString(raw))
			case "ac:default-parameter": // first version of the format: the parameter without a name
				f.param = true
			}
			attrs := make([]xmlscan.Attr, 0, len(tok.Attrs))
			unknown := 0
			for _, a := range tok.Attrs {
				an, counted := a.Name, a.Name
				if !htmlAttrs[an] && !prefixedAttr.MatchString(an) {
					unknown++
					an = "x-unknown" + strings.Repeat("x", unknown-1) // stays an unknown name in the copy
					counted = unknownAttr
				}
				if facts != nil {
					if facts.Attrs[name] == nil {
						facts.Attrs[name] = map[string]int{}
					}
					facts.Attrs[name][counted]++
				}
				v := val.value(attrKind(name, a.Name), html.UnescapeString(a.Value))
				attrs = append(attrs, xmlscan.Attr{Name: an, Value: xmlscan.Escape(v)})
			}
			out.Write(xmlscan.StartTagBytes(name, attrs, tok.SelfClosing))
			if tok.SelfClosing {
				closeFrame(f)
			} else {
				stack = append(stack, f)
			}
		case xmlscan.EndTag:
			name := elementName(tok.Name)
			for i := len(stack) - 1; i >= 0; i-- {
				if stack[i].name != name {
					continue
				}
				for j := len(stack) - 1; j >= i; j-- {
					f := stack[j]
					stack = stack[:j]
					closeFrame(f)
				}
				break
			}
			out.WriteString("</" + name + ">")
		}
	}
	for j := len(stack) - 1; j >= 0; j-- {
		f := stack[j]
		stack = stack[:j]
		closeFrame(f)
	}
	return out.String(), nil
}

// identifier returns a name for the report when it looks like one.
func identifier(k kind, name string) string {
	if keepShape[k].MatchString(name) {
		return name
	}
	return invalidName
}

// readOnly is the valuer of the analysis: it changes nothing.
type readOnly struct{}

func (readOnly) value(_ kind, v string) string { return v }

// looksLikeStorage reports whether a text is markup of the storage format.
func looksLikeStorage(v string) bool {
	return strings.Contains(v, "<ac:") || strings.Contains(v, "</p>") || strings.Contains(v, "<p>") || strings.Contains(v, "<p ")
}
