package content

import (
	"encoding/json"
	"strings"
	"testing"
)

// boxMacro is a block with a choice of sizes and a required title.
type boxMacro struct{ nameOnlyMacro }

func (boxMacro) Params() []MacroParam {
	return []MacroParam{{Name: "size", Type: "select", Options: []string{"s", "m"}}, {Name: "title", Type: "text", Required: true}}
}

// htmlBody is an element type whose blocks lie in the HTML of its body.
type htmlBody struct{ ElementType }

func (htmlBody) MacroHTML(body json.RawMessage) (string, bool) {
	var b struct {
		Source string `json:"source"`
	}
	return b.Source, json.Unmarshal(body, &b) == nil
}

// TestCheckTreeBlocks: the blocks in content of a template must be on and
// fit their form (as the editor writes them); plain text passes.
func TestCheckTreeBlocks(t *testing.T) {
	s := &Service{enabled: func(id string) bool { return id != "p.off" }}
	s.RegisterMacro("p.one", boxMacro{nameOnlyMacro{"box"}})
	s.RegisterMacro("p.off", boxMacro{nameOnlyMacro{"gone"}})
	check := func(html string) error {
		body, _ := json.Marshal(map[string]string{"source": html})
		return s.checkTreeBlocks(&elementPlan{t: htmlBody{}, body: body})
	}
	block := func(name, params string) string {
		return `<p>x</p><div data-macro="` + name + `" data-params='` + params + `'></div>`
	}
	if err := check(`<p>only text</p>`); err != nil {
		t.Fatalf("text: %v", err)
	}
	if err := check(block("box", `{"size": "m", "title": "Plan"}`)); err != nil {
		t.Fatalf("a block that fits: %v", err)
	}
	for name, c := range map[string]struct{ html, want string }{
		"unknown block":   {block("nothing", `{}`), "not available"},
		"plugin off":      {block("gone", `{"title": "x"}`), "not available"},
		"choice":          {block("box", `{"size": "xl", "title": "x"}`), "box"},
		"unknown param":   {block("box", `{"title": "x", "color": "red"}`), "box"},
		"required absent": {block("box", `{"size": "s"}`), "box"},
	} {
		if err := check(c.html); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
