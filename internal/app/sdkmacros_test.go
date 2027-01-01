package app

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/sdkplugins"
	"github.com/mtsonline/enterprisewiki/internal/uitree"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// TestSDKMacroPolicy: what an SDK plugin's block may hand to readers:
// text, lists, tables and links stay; scripts, styles, forms, frames,
// event handlers, pictures from other sites and blocks of the core do not.
func TestSDKMacroPolicy(t *testing.T) {
	p := sdkMacroPolicy()
	keep := `<p class="a b">Text <strong>bold</strong> <a href="https://example.com/x">link</a></p><table><tr><th scope="col">H</th></tr></table><img src="/api/v1/media/12/view" alt="x">`
	out := p.Sanitize(keep)
	for _, want := range []string{`<p class="a b">`, `<strong>bold</strong>`, `href="https://example.com/x"`, `noreferrer`, `<th scope="col">`, `src="/api/v1/media/12/view"`} {
		if !strings.Contains(out, want) {
			t.Errorf("kept %q? %s", want, out)
		}
	}
	for _, bad := range []string{
		`<script>alert(1)</script>`, `<style>body{display:none}</style>`, `<p onclick="x()">a</p>`, `<iframe src="https://example.com"></iframe>`,
		`<form action="/api/v1/x"><input name="a"></form>`, `<img src="https://example.com/pixel.png" alt="">`, `<a href="javascript:alert(1)">x</a>`,
		`<div data-macro="include" data-params="{}"></div>`, `<p style="position:fixed">a</p>`, `<h1 id="main">a</h1>`, `<svg><script>x</script></svg>`,
	} {
		out := p.Sanitize(bad)
		for _, word := range []string{"script", "style", "onclick", "iframe", "form", "input", "example.com/pixel", "javascript", "data-macro", "position", `id="main"`, "svg"} {
			if strings.Contains(out, word) {
				t.Errorf("%s left %q: %s", bad, word, out)
			}
		}
	}
}

// TestRenderSDKMacro: the way of a block through the host with a plugin
// that misbehaves: hostile HTML is cleaned, too much HTML and errors give
// a note, settings outside the schema never reach the plugin, the plugin
// is asked without a person, and a result is kept for its time.
func TestRenderSDKMacro(t *testing.T) {
	schema := `{"type": "object", "additionalProperties": false, "properties": {"n": {"type": "integer", "maximum": 5}, "on": {"type": "boolean"}}}`
	compiled, err := compileForTest(schema)
	if err != nil {
		t.Fatal(err)
	}
	m := sdkplugins.Macro{Plugin: "acme.x", Version: "1.0.0", Params: compiled,
		Def: &pluginv1.MacroDef{Name: "card", Params: &pluginv1.Schema{Json: schema}}}
	cfg := &config.Config{}
	log := slog.New(slog.DiscardHandler)
	calls := 0
	var answer *pluginv1.RenderMacroResponse
	var failure error
	render := func(_ context.Context, req *pluginv1.RenderMacroRequest) (*pluginv1.RenderMacroResponse, error) {
		calls++
		if req.GetContext().GetPrincipal() != nil || req.GetContext().GetCallToken() != "" {
			t.Errorf("the plugin was asked with a person: %v", req.GetContext())
		}
		if req.GetParamsJson() != `{"n":3,"on":true}` {
			t.Errorf("settings: %s", req.GetParamsJson())
		}
		return answer, failure
	}
	mc := func(element int64, params map[string]string) content.MacroContext {
		return content.MacroContext{RenderContext: content.RenderContext{ElementID: element, Lang: "en"}, Params: params}
	}
	ok := map[string]string{"n": "3", "on": "yes", "options": "{}"}

	answer = &pluginv1.RenderMacroResponse{Html: `<p onclick="x()">Hi<script>alert(1)</script><img src="https://example.com/p.png" alt=""></p>`, MaxAgeSeconds: 60}
	out, err := renderSDKMacro(context.Background(), m, mc(1, ok), cfg, "main", render, log)
	if err != nil || out != `<p>Hi<img alt=""></p>` { // the picture of another site loses its address
		t.Fatalf("cleaned: %q %v", out, err)
	}
	// kept: the plugin is not asked again for the same block
	if out, _ := renderSDKMacro(context.Background(), m, mc(1, ok), cfg, "main", render, log); out != `<p>Hi<img alt=""></p>` || calls != 1 {
		t.Fatalf("kept: %q after %d calls", out, calls)
	}
	// settings outside the schema: the plugin is never asked
	for _, p := range []map[string]string{{"n": "9"}, {"n": "x"}, {"other": "1"}} {
		if _, err := renderSDKMacro(context.Background(), m, mc(2, p), cfg, "main", render, log); err == nil {
			t.Errorf("settings %v accepted", p)
		}
	}
	if calls != 1 {
		t.Fatalf("the plugin saw invalid settings: %d calls", calls)
	}
	// too large, or an error: a note (the error), nothing of the plugin
	answer = &pluginv1.RenderMacroResponse{Html: strings.Repeat("x", 256<<10+1)}
	if out, err := renderSDKMacro(context.Background(), m, mc(3, ok), cfg, "main", render, log); err == nil || out != "" {
		t.Fatalf("too large: %d bytes, %v", len(out), err)
	}
	answer, failure = nil, errors.New("crashed")
	if out, err := renderSDKMacro(context.Background(), m, mc(4, ok), cfg, "main", render, log); err == nil || out != "" {
		t.Fatalf("an error: %q %v", out, err)
	}
}

func compileForTest(schema string) (*jsonschema.Schema, error) {
	doc, err := jsonschema.UnmarshalJSON(strings.NewReader(schema))
	if err != nil {
		return nil, err
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource("t.json", doc); err != nil {
		return nil, err
	}
	return c.Compile("t.json")
}

// A property with the format markdown is a field written with the editor
// of the wiki (SDK field type markdown, decision of 31.12.2026).
func TestSchemaParamsMarkdown(t *testing.T) {
	ps := schemaParams(`{"type":"object","properties":{"about":{"type":"string","format":"markdown","title":"About"},"note":{"type":"string"}},"required":["about"]}`)
	if len(ps) != 2 || ps[0].Name != "about" || ps[0].Type != "markdown" || !ps[0].Required || ps[1].Type != "text" {
		t.Fatalf("params: %+v", ps)
	}
}

// The Markdown of a plugin's view is rendered and cleaned by the wiki: the
// browser shows it without trusting the plugin.
func TestRenderMarkdownNodes(t *testing.T) {
	tree := &uitree.Node{Kind: "stack", Children: []*uitree.Node{
		{Kind: "markdown", Source: "Some **bold** [link](/app/help) <script>alert(1)</script> <img src=\"https://example.com/p.png\">"},
	}}
	renderMarkdownNodes(tree)
	h := tree.Children[0].HTML
	if !strings.Contains(h, "<strong>bold</strong>") || !strings.Contains(h, `href="/app/help"`) || strings.Contains(h, "<script") || strings.Contains(h, "example.com") {
		t.Fatalf("html: %s", h)
	}
}
