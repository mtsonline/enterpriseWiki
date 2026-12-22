package server_test

import (
	"fmt"
	"strings"
	"testing"
)

// TestTemplateVariables: a page template has one variable per name its
// blocks variable use (declared settings kept by name, unused ones left
// out); filling checks every value and puts it in as plain text; only who
// may use the template fills it.
func TestTemplateVariables(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	type variable struct {
		Name     string   `json:"name"`
		Type     string   `json:"type"`
		Options  []string `json:"options"`
		Required bool     `json:"required"`
	}
	type tpl struct {
		ID        int64      `json:"id"`
		Variables []variable `json:"variables"`
		Body      struct {
			Source string `json:"source"`
		} `json:"body"`
	}
	src := "Dear :variable{name=Customer},\n\n::variable{name=Notes}\n\nPlan: :variable{name=Plan} for :variable{name=Customer}\n\nRef :variable{name=Ref}\n"
	var p tpl
	admin.must("POST", "/api/v1/templates", map[string]any{"name": "Offer", "type": "core.html", "title": "Offer",
		"body":      map[string]any{"format": "markdown", "source": src},
		"variables": []map[string]any{{"name": "Plan", "type": "list", "options": []string{"Basic", "Plus"}}, {"name": "Customer", "type": "text", "required": true}, {"name": "Notes", "type": "textarea"}, {"name": "Unused", "type": "text"}}}, &p, 201)
	got := ""
	for _, v := range p.Variables {
		got += fmt.Sprintf("%s:%s:%v:%d;", v.Name, v.Type, v.Required, len(v.Options))
	}
	if got != "Customer:text:true:0;Notes:textarea:false:0;Plan:list:false:2;Ref:text:false:0;" {
		t.Fatalf("variables of the template: %s", got)
	}
	fill := func(values map[string]string) (tpl, int) {
		var out tpl
		code := admin.do("POST", fmt.Sprintf("/api/v1/templates/%d/fill", p.ID), map[string]any{"values": values}, &out)
		return out, code
	}
	for name, bad := range map[string]map[string]string{
		"required missing":       {"Plan": "Basic"},
		"not an option":          {"Customer": "ACME", "Plan": "Gold"},
		"unknown variable":       {"Customer": "ACME", "Other": "x"},
		"line break in text":     {"Customer": "AC\nME"},
		"line break, undeclared": {"Customer": "ACME", "Ref": "a\nb"},
		"too long":               {"Customer": strings.Repeat("x", 1001)},
	} {
		if _, code := fill(bad); code != 400 {
			t.Errorf("%s: %d", name, code)
		}
	}
	out, code := fill(map[string]string{"Customer": "<b>ACME</b> *Ltd*", "Notes": "one\ntwo\n\n# three", "Ref": "R-1"})
	if code != 200 {
		t.Fatalf("fill: %d", code)
	}
	if strings.Contains(out.Body.Source, ":variable") || !strings.Contains(out.Body.Source, `Dear \<b\>ACME\</b\> \*Ltd\*,`) ||
		!strings.Contains(out.Body.Source, "one\\\ntwo\n\n\\# three") || !strings.Contains(out.Body.Source, "Plan:  for ") {
		t.Fatalf("filled body: %q", out.Body.Source)
	}
	// nothing is stored: the template keeps its places
	var again tpl
	admin.must("GET", fmt.Sprintf("/api/v1/templates/%d", p.ID), nil, &again, 200)
	if again.Body.Source != src {
		t.Fatalf("the template changed: %q", again.Body.Source)
	}
	// a page from the filled body shows the values as text
	var c struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Offers"}}, &c, 201)
	var el struct {
		HTML string `json:"html"`
	}
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": c.ID, "type": "core.html", "title": "Offer ACME", "body": map[string]any{"format": "markdown", "source": out.Body.Source}}, &el, 201)
	if !strings.Contains(el.HTML, "&lt;b&gt;ACME&lt;/b&gt; *Ltd*") || strings.Contains(el.HTML, "<b>") || strings.Contains(el.HTML, "<h1") {
		t.Fatalf("page from the template: %s", el.HTML)
	}
	// a block variable left in a page shows as such
	var left struct {
		HTML string `json:"html"`
	}
	admin.must("POST", "/api/v1/elements/preview", map[string]any{"type": "core.html", "lang": "en", "body": map[string]any{"format": "markdown", "source": src}}, &left, 200)
	if !strings.Contains(left.HTML, `class="ew-variable"`) {
		t.Fatalf("variable shown: %s", left.HTML)
	}
	// another person may not use (or fill) a personal template
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "vera", "password": "Passw0rd!Passw0rd"}, nil, 201)
	vera := e.client()
	vera.login("vera", "Passw0rd!Passw0rd")
	if code := vera.do("POST", fmt.Sprintf("/api/v1/templates/%d/fill", p.ID), map[string]any{"values": map[string]string{"Customer": "x"}}, nil); code != 404 {
		t.Fatalf("filled the template of another person: %d", code)
	}
	// declarations are checked; block templates have no variables
	for name, vars := range map[string][]map[string]any{
		"list without options": {{"name": "Plan", "type": "list"}},
		"options of a text":    {{"name": "Plan", "type": "text", "options": []string{"a"}}},
		"named twice":          {{"name": "Plan", "type": "text"}, {"name": "Plan", "type": "text"}},
		"unknown type":         {{"name": "Plan", "type": "html"}},
		"empty name":           {{"name": " ", "type": "text"}},
	} {
		if code := admin.do("PUT", fmt.Sprintf("/api/v1/templates/%d", p.ID), map[string]any{"name": "Offer", "type": "core.html", "body": map[string]any{"format": "markdown", "source": src}, "variables": vars}, nil); code != 400 {
			t.Errorf("%s: %d", name, code)
		}
	}
	if code := admin.do("POST", "/api/v1/templates", map[string]any{"kind": "block", "name": "B", "type": "core.html", "body": map[string]any{"format": "markdown", "source": ":variable{name=X}"},
		"variables": []map[string]any{{"name": "X", "type": "text"}}}, nil); code != 400 {
		t.Fatalf("block template with variables: %d", code)
	}
	// changing the content: the settings stay by name, a removed place goes
	admin.must("PUT", fmt.Sprintf("/api/v1/templates/%d", p.ID), map[string]any{"name": "Offer", "type": "core.html",
		"body": map[string]any{"format": "markdown", "source": "Plan :variable{name=Plan}"}, "variables": p.Variables}, &again, 200)
	if len(again.Variables) != 1 || again.Variables[0].Name != "Plan" || again.Variables[0].Type != "list" {
		t.Fatalf("after the change: %+v", again.Variables)
	}
}
