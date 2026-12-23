package core_html

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/markdown"
)

func mdBody(src string) json.RawMessage {
	b, _ := json.Marshal(Body{Format: "markdown", Source: src})
	return b
}

// TestVariables: the names of the variable blocks once each, in order;
// values put in escaped for their place, never as Markdown or HTML.
func TestVariables(t *testing.T) {
	ty := &Type{}
	body := mdBody("Dear :variable{name=Customer},\n\n::variable{name=Notes}\n\n- item :variable{name=Customer}\n\n| a | b |\n|---|---|\n| x | :variable{name=Notes} |\n\n`:variable{name=Code}`\n")
	names, err := ty.VariableNames(body)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(names, ",") != "Customer,Notes" {
		t.Fatalf("names %v", names)
	}
	vals := map[string]string{"Customer": "<b>ACME</b> & *Co* :status[X]{color=red}", "Notes": "# not a heading\n\n    not code\nline [link](javascript:x)"}
	out, err := ty.FillVariables(body, func(n string) (string, bool) { v, ok := vals[n]; return v, ok })
	if err != nil {
		t.Fatal(err)
	}
	var b Body
	if err := json.Unmarshal(out, &b); err != nil {
		t.Fatal(err)
	}
	html, err := markdown.ToHTML(b.Source)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"<b>", "<h1", "<pre", "<a ", "data-macro=\"status\"", "<em>"} {
		if strings.Contains(html, bad) {
			t.Errorf("a value became markup %q:\n%s\n%s", bad, b.Source, html)
		}
	}
	for _, want := range []string{"&lt;b&gt;ACME&lt;/b&gt; &amp; *Co*", "# not a heading", "not code<br", "<td>x</td>", "<code>:variable{name=Code}</code>"} {
		if !strings.Contains(html, want) {
			t.Errorf("missing %q in\n%s\n%s", want, b.Source, html)
		}
	}
	if strings.Contains(b.Source, "::variable") || strings.Count(b.Source, ":variable{") != 1 {
		t.Errorf("places left (only the one in code stays):\n%s", b.Source)
	}
}
