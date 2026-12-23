package sdkverify

import (
	"net"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/actions"
	"github.com/mtsonline/enterprisewiki/internal/actions/examplerun"
)

// TestInvalidInputs: the inputs made from a body schema and a query schema.
func TestInvalidInputs(t *testing.T) {
	a := actions.Action{
		Method: "POST",
		Body: &actions.Schema{JSON: `{"type": "object", "additionalProperties": false, "required": ["title"],
			"properties": {"title": {"type": "string", "maxLength": 5}, "count": {"type": "integer"}, "any": {}}}`},
		Query: &actions.Schema{JSON: `{"type": "object", "properties": {"limit": {"type": "integer"}, "q": {"type": "string"}}}`},
	}
	in := invalidInputs(a, examplerun.Request{Body: `{"title": "abc", "count": 2}`, Query: map[string]string{"q": "a"}})
	got := map[string]string{}
	for _, x := range in {
		got[x.name] = x.body
		if x.query != nil {
			got[x.name] = x.query["limit"] + "|" + x.query["q"]
		}
	}
	want := map[string]string{
		"broken JSON":                 `{"`,
		"not an object":               `[]`,
		"without title":               `{"count":2}`,
		"count of a wrong type":       `{"count":"x","title":"abc"}`,
		"title of a wrong type":       `{"count":2,"title":12345}`,
		"title longer than 5":         `{"count":2,"title":"xxxxxx"}`,
		"an unknown field":            `{"count":2,"ewiki_unknown_field":1,"title":"abc"}`,
		"query limit of a wrong type": "x|a",
	}
	if len(got) != len(want) {
		t.Fatalf("inputs %v", got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: %q, want %q", k, got[k], v)
		}
	}
	// no schema, an upload, or a schema that is not JSON: nothing to send
	if n := len(invalidInputs(actions.Action{Method: "GET"}, examplerun.Request{})); n != 0 {
		t.Errorf("no schema: %d inputs", n)
	}
	up := invalidInputs(actions.Action{Body: a.Body}, examplerun.Request{Upload: &examplerun.Upload{}})
	if len(up) != 0 {
		t.Errorf("an upload: %d inputs", len(up))
	}
	if n := len(invalidInputs(actions.Action{Body: &actions.Schema{JSON: "{"}}, examplerun.Request{})); n != 0 {
		t.Errorf("a broken schema: %d inputs", n)
	}
	// the number of inputs of one kind is bounded
	var props []string
	for _, p := range []string{"a", "b", "c", "d", "e", "f"} {
		props = append(props, `"`+p+`": {"type": "integer"}`)
	}
	many := invalidInputs(actions.Action{Body: &actions.Schema{JSON: `{"type": "object", "properties": {` + strings.Join(props, ",") + `}}`}}, examplerun.Request{Body: "{}"})
	if len(many) != 2+invalidPerKind {
		t.Errorf("many fields: %d inputs", len(many))
	}
}

// TestInvalidServerError: an answer 5xx, or none, to an invalid input
// fails the check; a refusal or an acceptance passes it. The host refuses
// what the schemas forbid before a plugin sees it, so this is a server of
// the test in place of the wiki: the check must still find a server error
// should the host ever let one through.
func TestInvalidServerError(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "s")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	status := http.StatusBadRequest
	srv := &http.Server{ReadHeaderTimeout: time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("n") == "x" {
			w.WriteHeader(status)
			return
		}
		w.WriteHeader(http.StatusOK)
	})}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })

	r := newRunner(nil, sock, t.TempDir(), "", nil)
	ok := okRequest{
		a:   actions.Action{ID: "example.x.list", Method: "GET", Query: &actions.Schema{JSON: `{"properties": {"n": {"type": "integer"}}}`}},
		req: examplerun.Request{Path: "/api/v1/x/example.x/list"},
	}
	for _, tc := range []struct {
		status int
		state  string
	}{{http.StatusBadRequest, Passed}, {http.StatusOK, Passed}, {http.StatusInternalServerError, Failed}, {http.StatusBadGateway, Failed}} {
		status = tc.status
		c, any := r.invalid(ok)
		if !any || c.State != tc.state || c.Code != "invalid_input" {
			t.Errorf("status %d: %+v", tc.status, c)
		}
		if tc.state == Failed && !strings.Contains(c.Detail, "query n of a wrong type: "+strconv.Itoa(tc.status)) {
			t.Errorf("status %d: detail %q", tc.status, c.Detail)
		}
	}
	// no answer at all (the server is gone)
	_ = srv.Close()
	if c, _ := r.invalid(ok); c.State != Failed || !strings.Contains(c.Detail, ": 0 ") {
		t.Errorf("no answer: %+v", c)
	}
}
