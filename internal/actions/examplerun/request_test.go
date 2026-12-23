package examplerun

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/actions"
)

// TestBuild: an example becomes the same request on every way: path
// parameters, query and body filled in, files of an upload, and the
// arguments of the generated command.
func TestBuild(t *testing.T) {
	a := actions.Action{ID: "acme.board.card.update", Method: "PUT", Path: "boards/{board}/cards/{card}", Plugin: "acme.board",
		Permission: &actions.Permission{Key: "acme.board.edit", Scope: "SCOPE_CATEGORY", CategoryParam: "category"}}
	ex := actions.Example{PathParamsJSON: `{"board": "${b}", "card": 9}`, QueryJSON: `{"category": 4}`, BodyJSON: `{"title": "${b}"}`,
		Form: []actions.FormField{{Name: "note", Value: "${b}"}}, Files: []actions.ExampleFile{{Field: "file", Name: "a.txt", Text: "A"}}}
	fill := func(s string) (string, error) { return strings.ReplaceAll(s, "${b}", "3"), nil }
	req, err := Build(a, ex, fill)
	if err != nil {
		t.Fatal(err)
	}
	if req.Path != "/api/v1/x/acme.board/boards/3/cards/9" || req.Query["category"] != "4" || req.Body != `{"title": "3"}` ||
		req.Upload == nil || req.Upload.Form[0] != [2]string{"note", "3"} || string(req.Upload.Files[0].Data) != "A" {
		t.Fatalf("%+v", req)
	}
	if v, el, err := CategoryValue(a, req); err != nil || v != "4" || el {
		t.Fatalf("category: %s %v %v", v, el, err)
	}
	dir := t.TempDir()
	args, err := CLIArgs(a, req, dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"--board", "3", "--card", "9", "--query", "category=4", "--json", `{"title": "3"}`, "--form", "note=3", "--file"} {
		if !slices.Contains(args, want) {
			t.Fatalf("%v lacks %s", args, want)
		}
	}
	if b, err := os.ReadFile(filepath.Join(dir, "0", "a.txt")); err != nil || string(b) != "A" {
		t.Fatalf("the file of the upload: %q %v", b, err)
	}
	if _, err := Build(a, actions.Example{}, fill); err == nil {
		t.Fatal("a path without its parameters was accepted")
	}
	if _, err := Build(a, actions.Example{PathParamsJSON: `{"board": 1, "card": 2}`, BodyJSON: `{"x": ${b}`}, fill); err == nil {
		t.Fatal("a body that is no JSON was accepted")
	}
}
