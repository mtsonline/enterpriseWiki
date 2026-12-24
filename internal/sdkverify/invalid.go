package sdkverify

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
	"sort"
	"strings"

	"github.com/mtsonline/enterprisewiki/internal/actions"
	"github.com/mtsonline/enterprisewiki/internal/actions/examplerun"
	"github.com/mtsonline/enterprisewiki/internal/sdkverify/contract"
)

// Invalid inputs: after the examples, the check sends each action inputs
// that its own schemas forbid (a missing required field, a wrong type, a
// text that is too long, an unknown field, broken JSON). A plugin may
// refuse them or accept them, but never answer with an error of the server
// (5xx) or fail to answer: that is how a crash or an unchecked input shows.

// invalidPerKind bounds the inputs of one kind for one action, so that a
// large schema does not make the check run for long.
const invalidPerKind = 4

// unknownField is the name of the field no schema has.
const unknownField = "ewiki_unknown_field"

// okRequest is a request of an example that passed on the API: the
// invalid inputs are sent the same way, as the same person.
type okRequest struct {
	a   actions.Action
	w   who
	req examplerun.Request
}

// invalidInput is one request the schemas forbid.
type invalidInput struct {
	name  string // what is wrong, for the result
	body  string // "" keeps the example's body
	ctype string
	query map[string]string
}

// invalid sends the invalid inputs of one action; false when its schemas
// forbid nothing the check can send (no check to show).
func (r *runner) invalid(ok okRequest) (Check, bool) {
	c := Check{Action: ok.a.ID, Way: "api", State: Passed, Code: contract.CodeInvalidInput}
	inputs := invalidInputs(ok.a, ok.req)
	if len(inputs) == 0 {
		return c, false
	}
	var failed []string
	for _, in := range inputs {
		req := ok.req
		req.Body = in.body
		if in.query != nil {
			req.Query = in.query
		}
		st, body := r.send(ok.a, ok.w, req, in.ctype)
		if st == 0 || st >= 500 {
			failed = append(failed, fmt.Sprintf("%s: %d %s", in.name, st, short(body)))
		}
	}
	if len(failed) > 0 {
		c.State, c.Detail = Failed, strings.Join(failed, "; ")
		return c, true
	}
	c.Detail = fmt.Sprint(len(inputs))
	return c, true
}

// send runs one request on the API as w, with the content type given.
func (r *runner) send(a actions.Action, w who, req examplerun.Request, ctype string) (int, string) {
	cl := w.cl
	if cl == nil {
		cl = r.client()
	}
	u := req.Path
	if q := encodeQuery(req.Query); q != "" {
		u += "?" + q
	}
	var body io.Reader // nil, not a nil *strings.Reader: no body at all
	if req.Body != "" {
		body = strings.NewReader(req.Body)
	}
	st, raw, _, err := cl.send(a.Method, u, body, ctype)
	if err != nil {
		return 0, err.Error()
	}
	return st, raw
}

// invalidInputs makes the inputs the schemas of action a forbid, starting
// from the request of an example that passed.
func invalidInputs(a actions.Action, req examplerun.Request) []invalidInput {
	var out []invalidInput
	if s := parseSchema(a.Body); s != nil && req.Upload == nil {
		base := map[string]any{}
		if req.Body != "" {
			if err := json.Unmarshal([]byte(req.Body), &base); err != nil {
				base = nil // not an object: only the inputs that need none
			}
		}
		out = append(out, invalidInput{name: "broken JSON", body: `{"`, ctype: "application/json"})
		if s.typ() == "object" {
			out = append(out, invalidInput{name: "not an object", body: `[]`, ctype: "application/json"})
		}
		if base != nil && s.typ() == "object" {
			out = append(out, objectInputs(s, base)...)
		}
	}
	if s := parseSchema(a.Query); s != nil {
		out = append(out, queryInputs(s, req)...)
	}
	return out
}

// objectInputs: required fields left out, wrong types, texts too long and
// an unknown field, each in a copy of the example's body.
func objectInputs(s schema, base map[string]any) []invalidInput {
	var out []invalidInput
	with := func(name string, change func(m map[string]any)) {
		m := maps.Clone(base)
		change(m)
		b, err := json.Marshal(m)
		if err != nil {
			return
		}
		out = append(out, invalidInput{name: name, body: string(b), ctype: "application/json"})
	}
	for _, p := range first(s.required()) {
		with("without "+p, func(m map[string]any) { delete(m, p) })
	}
	props := s.properties()
	for _, p := range first(sortedKeys(props, func(ps schema) bool { return ps.typ() != "" })) {
		v := wrongType(props[p].typ())
		with(p+" of a wrong type", func(m map[string]any) { m[p] = v })
	}
	for _, p := range first(sortedKeys(props, func(ps schema) bool { return ps.typ() == "string" && ps.maxLength() > 0 })) {
		n := props[p].maxLength() + 1
		with(fmt.Sprintf("%s longer than %d", p, n-1), func(m map[string]any) { m[p] = strings.Repeat("x", n) })
	}
	if s.closed() {
		with("an unknown field", func(m map[string]any) { m[unknownField] = 1 })
	}
	return out
}

// queryInputs: query parameters of a wrong type and texts too long.
func queryInputs(s schema, req examplerun.Request) []invalidInput {
	var out []invalidInput
	with := func(name, key, value string) {
		q := maps.Clone(req.Query)
		if q == nil {
			q = map[string]string{}
		}
		q[key] = value
		out = append(out, invalidInput{name: name, query: q, ctype: "application/json"})
	}
	props := s.properties()
	for _, p := range first(sortedKeys(props, func(ps schema) bool {
		t := ps.typ()
		return t == "integer" || t == "number" || t == "boolean"
	})) {
		with("query "+p+" of a wrong type", p, "x")
	}
	for _, p := range first(sortedKeys(props, func(ps schema) bool { return ps.typ() == "string" && ps.maxLength() > 0 })) {
		n := props[p].maxLength() + 1
		with(fmt.Sprintf("query %s longer than %d", p, n-1), p, strings.Repeat("x", n))
	}
	return out
}

// wrongType is a value that is not of JSON type t.
func wrongType(t string) any {
	if t == "string" {
		return 12345
	}
	return "x"
}

// schema is a JSON schema as decoded JSON; only what the invalid inputs
// need is read from it.
type schema map[string]any

func parseSchema(s *actions.Schema) schema {
	if s == nil || strings.TrimSpace(s.JSON) == "" {
		return nil
	}
	var m map[string]any
	if json.Unmarshal([]byte(s.JSON), &m) != nil {
		return nil
	}
	return m
}

// typ is the single type of the schema ("" for none or several).
func (s schema) typ() string {
	t, _ := s["type"].(string)
	return t
}

func (s schema) properties() map[string]schema {
	out := map[string]schema{}
	ps, _ := s["properties"].(map[string]any)
	for k, v := range ps {
		if m, ok := v.(map[string]any); ok {
			out[k] = m
		}
	}
	return out
}

func (s schema) required() []string {
	rs, _ := s["required"].([]any)
	var out []string
	for _, v := range rs {
		if k, ok := v.(string); ok {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return slices.Compact(out)
}

func (s schema) maxLength() int {
	f, _ := s["maxLength"].(float64)
	if f < 1 || f > 1<<20 { // longer texts are the body limit's matter
		return 0
	}
	return int(f)
}

// closed: the schema allows no other fields.
func (s schema) closed() bool {
	b, ok := s["additionalProperties"].(bool)
	return ok && !b
}

// sortedKeys lists the names whose schemas match, sorted.
func sortedKeys(m map[string]schema, match func(schema) bool) []string {
	var out []string
	for k, v := range m {
		if match(v) {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

func first(s []string) []string {
	if len(s) > invalidPerKind {
		return s[:invalidPerKind]
	}
	return s
}
