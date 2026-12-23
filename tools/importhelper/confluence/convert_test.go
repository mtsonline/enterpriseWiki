package confluence

import (
	"strings"
	"testing"
)

func mac(name, params, body string) string {
	s := `<ac:structured-macro ac:name="` + name + `">` + params
	if body != "" {
		s += `<ac:rich-text-body>` + body + `</ac:rich-text-body>`
	}
	return s + `</ac:structured-macro>`
}

func par(name, value string) string {
	return `<ac:parameter ac:name="` + name + `">` + value + `</ac:parameter>`
}

func TestConvertMacrosOfApps(t *testing.T) {
	q := func(s string) string { return strings.ReplaceAll(s, `"`, "&#34;") }
	cases := []struct {
		name, in string
		want     []string
		not      []string
	}{
		{"tabs from a deck", mac("deck", par("id", "d1"), `<p>`+mac("card", par("label", "One"), `<p>first</p>`)+`</p>`+mac("card", par("label", "Two & more"), `<p>second</p>`)),
			[]string{`<div data-macro="tabs"`, q(`"label":"One"`), `<h3>One</h3><p>first</p><hr><h3>Two &amp; more</h3><p>second</p>`}, nil},
		{"steps", mac("ui-steps", "", mac("ui-step", par("title", "A"), `<p>a</p>`)+mac("ui-step", par("title", "B"), `<p>b</p>`)),
			[]string{`data-macro="timeline"`, q(`"direction":"vertical"`), `<h3>A</h3><p>a</p><hr><h3>B</h3><p>b</p>`}, nil},
		{"settings with a secret never travel", mac("sql-query", par("dataSource", "main")+par("password", "hunter2")+par("apiToken", "tok-1"), `<p>select 1</p>`),
			[]string{`data-macro="import-missing"`, q(`"dataSource":"main"`)}, []string{"hunter2", "tok-1", "password", "apiToken"}},
		{"parameter with a link written as HTML", mac("ui-button", par("title", "Go")+`<ac:parameter ac:name="url"><a href="https://example.com/x">shown text</a></ac:parameter>`, ""),
			[]string{`data-macro="button"`, q(`"link":"https://example.com/x"`), q(`"text":"Go"`)}, []string{"shown text"}},
		{"tabs of an app with tabs in the page", mac("localtabgroup", "", mac("localtab", par("title", "One")+par("active", "true"), `<p>first</p>`)+mac("localtab", par("title", "Two"), `<p>second</p>`)),
			[]string{`<div data-macro="tabs"`, `<h3>One</h3><p>first</p><hr><h3>Two</h3><p>second</p>`}, nil},
		{"status a reader can switch", `<p>` + mac("status-handy", par("Status", "In progress")+par("id", "3"), "") + `</p>`,
			[]string{`<span data-macro="status"`, q(`"text":"In progress"`), q(`"color":"grey"`)}, nil},
		{"part of a page with a key", mac("shared-block", par("shared-block-key", "k1"), `<p>shared text</p>`),
			[]string{`data-macro="excerpt"`, q(`"name":"k1"`), `<p>shared text</p>`}, []string{`import-missing`}},
		{"button of an open-source plugin", mac("button", par("button-text", "Go")+par("button-style", "Subtle")+`<ac:parameter ac:name="button-url"><ac:link><ri:page ri:content-title="Other"/></ac:link></ac:parameter>`, ""),
			[]string{`data-macro="button"`, q(`"text":"Go"`), q(`"link":"/.ewiki-import/ref/e-1"`), q(`"look":"secondary"`)}, nil},
		{"button with a menu", mac("split-button", par("button-text", "More")+`<ac:parameter ac:name="button-url"><ac:link/></ac:parameter>`, `<ul><li><a href="https://example.com/a">a</a></li></ul>`),
			[]string{`data-macro="expand"`, q(`"title":"More"`), `<a href="https://example.com/a">a</a>`}, []string{`_import`}},
		{"tabs that show pages", mac("aui-pages-tab", par("vertical", "true"), `<ul><li><ac:link><ri:page ri:content-title="First &amp; best"/></ac:link></li><li><ac:link><ri:page ri:content-title="Second"/></ac:link></li></ul>`),
			[]string{`<div data-macro="tabs"`, q(`"label":"First \u0026 best"`), `<h3>First &amp; best</h3><div data-macro="include" data-params="{&#34;page&#34;:&#34;/.ewiki-import/ref/e-1&#34;}"></div><hr><h3>Second</h3>`, q(`"params":{"vertical":"true"}`)}, nil},
		{"tabs that show pages, without a page", mac("aui-pages-tab", "", `<p>nothing</p>`), []string{`data-macro="import-missing"`, `<p>nothing</p>`}, []string{`data-macro="tabs"`}},
		{"cards written in the page", mac("handy-post-organizer", par("columns-number", "5")+par("type", "custom"), mac("handy-post-organizer-content", `<ac:parameter ac:name="link"><ac:link><ri:page ri:content-title="Other"/></ac:link></ac:parameter>`, `<p>one</p>`)+
			mac("handy-post-organizer-content", par("link", "https://example.com/two"), `<p>two</p>`)),
			[]string{`<div data-macro="cards"`, q(`"columns":"4"`), `<p>one</p><p><a href="/.ewiki-import/ref/e-1">Other</a></p><hr><p>two</p><p><a href="https://example.com/two">https://example.com/two</a></p>`}, nil},
		{"cards built from pages are kept as a marked block", mac("handy-post-organizer", par("type", "labels")+par("labels", "news")+par("limit", "4"), `<p><br/></p>`),
			[]string{`data-macro="import-missing"`, q(`"labels":"news"`), q(`"limit":"4"`)}, []string{`data-macro="cards"`}},
		{"slides with free content", mac("contentslider", par("height", "350"), mac("contentslider-entry", "", `<p>s1</p>`)+mac("contentslider-entry", "", `<p>s2</p>`)),
			[]string{`<div data-macro="slider"`, q(`"label":"Slides"`), `<p>s1</p><hr><p>s2</p>`}, nil},
		{"included page with rules", `<ac:structured-macro ac:name="include-page-with-replacement"><ac:parameter ac:name="page"><ac:link><ri:page ri:content-title="Other"/></ac:link></ac:parameter><ac:plain-text-body><![CDATA[/Monday/Tuesday/]]></ac:plain-text-body></ac:structured-macro>`,
			[]string{`data-macro="include"`, q(`"page":"/.ewiki-import/ref/e-1"`), q(`"_import_body":"/Monday/Tuesday/"`)}, nil},
		{"image of a page named by its id", `<p><ac:image ac:alt="a"><ri:attachment ri:filename="x.png"><ri:content-entity ri:content-id="77"/></ri:attachment></ac:image></p>`,
			[]string{`<img src="/.ewiki-import/file/f-other" alt="a">`}, nil},
		{"image of a page outside the export is never the file of this page", `<p><ac:image><ri:attachment ri:filename="x.png"><ri:content-entity ri:content-id="78"/></ri:attachment></ac:image></p>`,
			[]string{`data-macro="import-missing"`, q(`"container-content-id":"78"`)}, []string{`f-1`, `<img`}},
		{"link to a page named by its id", `<p><ac:link><ri:content-entity ri:content-id="77"/><ac:plain-text-link-body><![CDATA[there]]></ac:plain-text-link-body></ac:link></p>`,
			[]string{`<a href="/.ewiki-import/ref/e-77">there</a>`}, nil},
		{"status with the colours of the app", `<p>` + mac("status-handy", par("Status", "Done")+par("id", "9"), "") + `</p>`,
			[]string{`<span data-macro="status"`, q(`"color":"green"`), q(`"background":"#36B37E"`), q(`"colour":"#ffffff"`)}, nil},
		{"panel with colours", mac("panel", par("title", "T")+par("bgColor", "#FFEBE6")+par("borderColor", "navy")+par("borderWidth", "2")+par("titleBGColor", "#0052CC")+par("titleColor", "white"), `<p>x</p>`),
			[]string{`data-macro="panel"`, q(`"type":"neutral"`), q(`"title_color":"blue"`), q(`"options":"bg_color:%23ffebe6 border_color:%23000080 border_style:solid border_width:2 text_color:%23000000"`), q(`"titleColor":"white"`)}, nil},
		{"panel without a border on a dark background", mac("panel", par("bgColor", "152241")+par("borderWidth", "0"), `<p>x</p>`),
			[]string{q(`"options":"bg_color:%23152241 border_style:none text_color:%23ffffff"`)}, []string{`_import`}},
		{"hidden excerpt", mac("excerpt", par("hidden", "true"), `<p>x</p>`), []string{`data-macro="excerpt"`, q(`"hidden":"true"`)}, []string{`_import`}},
		{"code with line numbers and a title", `<ac:structured-macro ac:name="code"><ac:parameter ac:name="language">js</ac:parameter><ac:parameter ac:name="linenumbers">true</ac:parameter><ac:parameter ac:name="title">a.js</ac:parameter><ac:plain-text-body><![CDATA[let a]]></ac:plain-text-body></ac:structured-macro>`,
			[]string{`<p><strong>a.js</strong></p><pre data-lang="javascript lines"><code>let a</code></pre>`}, nil},
		{"collapsed code", `<ac:structured-macro ac:name="code"><ac:parameter ac:name="collapse">true</ac:parameter><ac:parameter ac:name="title">Long</ac:parameter><ac:plain-text-body><![CDATA[x]]></ac:plain-text-body></ac:structured-macro>`,
			[]string{`data-macro="expand"`, q(`"title":"Long"`), `<pre><code>x</code></pre>`}, nil},
		{"cell colours", `<table><tbody><tr><td class="highlight-grey" data-highlight-colour="grey">a</td><th data-highlight-colour="#ABF5D1">b</th><td style="background-color: rgb(255, 235, 230);">c</td><td data-highlight-colour="nonsense">d</td></tr></tbody></table>`,
			[]string{`<td class="ew-cell--grey">a</td>`, `<th data-ew-bg="#abf5d1">b</th>`, `<td data-ew-bg="#ffebe6">c</td>`, `<td>d</td>`}, []string{`highlight`}},
		// values the wiki does not keep go; titles keep any text (the wiki
		// keeps alt and title as they are since html-attribute-texts)
		{"attributes with values the wiki does not keep", `<table><tbody><tr><td align="middle" colspan="2" width="12.5em">a</td><th scope="col" valign="top" title="a: b?">b</th></tr></tbody></table><p><a href="https://example.com/" title="What? (1:1)">x</a></p>`,
			[]string{`<td colspan="2">a</td>`, `<th scope="col" title="a: b?" valign="top">b</th>`, `<a href="https://example.com/" title="What? (1:1)">x</a>`}, []string{`middle`, `12.5em`}},
		{"alternative text with punctuation", `<p><ac:image ac:alt="Diagramm: Ablauf &quot;A&quot; (2024)?" ac:title="Bild: 1"><ri:url ri:value="https://example.com/a.png"/></ac:image></p>`,
			[]string{`alt="Diagramm: Ablauf &#34;A&#34; (2024)?"`, `title="Bild: 1"`}, nil},
		{"address with letters outside ASCII", `<p><a href="https://example.com/Bär/Löwe?q=ä">x</a> <ac:link><ri:url ri:value="https://example.com/Straße"/><ac:plain-text-link-body><![CDATA[y]]></ac:plain-text-link-body></ac:link></p>`,
			[]string{`href="https://example.com/B%C3%A4r/L%C3%B6we?q=`, `href="https://example.com/Stra%C3%9Fe"`}, []string{`Bär`, `Straße"`}},
		{"attached PDF", mac("view-file", `<ac:parameter ac:name="name"><ri:attachment ri:filename="x.PDF"/></ac:parameter>`+par("height", "250"), ""),
			[]string{`data-macro="pdf"`, q(`"medium":"/.ewiki-import/file/f-1"`), q(`"height":"250"`)}, []string{`import-missing`}},
		{"attached spreadsheet has no preview block", mac("view-file", `<ac:parameter ac:name="name"><ri:attachment ri:filename="x.xlsx"/></ac:parameter>`, ""),
			[]string{`data-macro="import-missing"`}, []string{`data-macro="pdf"`}},
		{"section with columns of different widths", mac("section", "", mac("column", par("width", "30%"), `<p>a</p>`)+mac("column", par("width", "70%"), `<p>b</p>`)),
			[]string{`data-macro="grid"`, q(`"widths":"1 2"`), `<p>a</p><hr><p>b</p>`}, nil},
		{"unknown macro that limits readers by its name", mac("authors-only-block", "", `<p>for authors</p>`), []string{`data-macro="import-missing"`, q(`"restricted":true`), `<p>for authors</p>`}, nil},
		{"unknown macro without such a name", mac("fancy-frame", "", `<p>for all</p>`), []string{`data-macro="import-missing"`, `<p>for all</p>`}, []string{`restricted`}},
		{"parameter without a value loses nothing", mac("expand", par("title", "T")+par("unknown-setting", ""), `<p>x</p>`), []string{`data-macro="expand"`}, []string{`_import`}},
		{"column without a body", mac("section", "", mac("column", "", "")+mac("column", "", `<p>b</p>`)), []string{`data-macro="grid"`, `<hr><p>b</p>`}, nil},
		{"query of a list the wiki has no block for", mac("team-pages", par("cql", `label = "a" and space = "KEY"`)+par("max", "5"), ""),
			[]string{`data-macro="import-missing"`, q(`"query":{"complete":true,"filters":[{"filter":"tag","op":"=","values":["a"]},{"filter":"category","op":"=","values":["KEY"]}]}`)}, nil},
		{"link that creates a page", mac("add-page", par("template", "Minutes")+par("parent", "@home"), `<p>New <strong>minutes</strong></p>`),
			[]string{`data-macro="newpage"`, q(`"text":"New minutes"`), q(`"template":"Minutes"`), q(`"params":{"parent":"@home"}`)}, nil},
		{"roadmap planner", mac("roadmap", par("title", "Plan")+par("hash", "abc")+par("source", "%7B%22title%22%3A%22Plan%202027%22%2C%22timeline%22%3A%7B%22displayOption%22%3A%22MONTH%22%7D%2C%22lanes%22%3A%5B%7B%22title%22%3A%22Team%20A%20%26%20B%22%2C%22bars%22%3A%5B%7B%22title%22%3A%22Build%22%2C%22description%22%3A%22first%20%3Cb%3Estep%3C%2Fb%3E%22%2C%22startDate%22%3A%222027-01-15%2000%3A00%3A00%22%2C%22duration%22%3A2.5%7D%5D%7D%5D%2C%22markers%22%3A%5B%7B%22title%22%3A%22Launch%22%2C%22markerDate%22%3A%222027-04-01%2000%3A00%3A00%22%7D%5D%7D"), ""),
			[]string{`<div data-macro="import-missing"`, q(`"source":"macro roadmap"`), q(`"plan":{"lanes":[{"bars":[{"description":"first \u003cb\u003estep\u003c/b\u003e","duration":2.5`), q(`"params":{"hash":"abc","title":"Plan"}`),
				`<p><strong>Plan 2027</strong></p><p><strong>Team A &amp; B</strong></p><ul><li>Build (2027-01-15, 2.5 month): first &lt;b&gt;step&lt;/b&gt;</li><li>Launch (2027-04-01)</li></ul>`}, []string{`%7B`, `<b>step`}},
		{"roadmap planner without a readable plan", mac("roadmap", par("source", "%7Bbroken"), ""), []string{`data-macro="import-missing"`, `%7Bbroken`}, nil},
		{"link shown as a list of data", `<p><a href="https://example.com/issues" data-card-appearance="block" data-datasource="{&quot;id&quot;:&quot;d1&quot;,&quot;parameters&quot;:{&quot;jql&quot;:&quot;project = X&quot;}}" data-width="80">https://example.com/issues</a></p>`,
			[]string{`<span data-macro="import-missing"`, q(`"source":"link of the Cloud editor"`), q(`"appearance":"block"`), q(`"datasource":{"id":"d1","parameters":{"jql":"project = X"}}`), q(`"width":"80"`), `<a href="https://example.com/issues">https://example.com/issues</a>`},
			[]string{`data-datasource`, `data-card-appearance`}},
		{"link shown inline stays a link", `<p><a href="https://example.com/x" data-card-appearance="inline">x</a></p>`, []string{`<p><a href="https://example.com/x">x</a></p>`}, []string{`import-missing`}},
		{"panel of the Cloud editor", `<ac:adf-extension><ac:adf-node type="panel"><ac:adf-attribute key="panel-type">error</ac:adf-attribute><ac:adf-content><p>stop</p></ac:adf-content></ac:adf-node><ac:adf-fallback><div class="panel"><p>stop</p></div></ac:adf-fallback></ac:adf-extension>`,
			[]string{`data-macro="panel"`, q(`"type":"warning"`), q(`"panel-type":"error"`), `<p>stop</p></div>`}, []string{`<div><p>stop</p></div>`}},
		{"decisions of the Cloud editor", `<ac:adf-extension><ac:adf-node type="decision-list"><ac:adf-node type="decision-item"><ac:adf-attribute key="state">DECIDED</ac:adf-attribute><ac:adf-content>We go <strong>live</strong></ac:adf-content></ac:adf-node></ac:adf-node><ac:adf-fallback><ul><li>We go live</li></ul></ac:adf-fallback></ac:adf-extension>`,
			[]string{`data-macro="decision"`, q(`"status":"decided"`), q(`"title":"We go live"`), `We go <strong>live</strong></div>`}, []string{`<ul>`}},
		{"unknown node of the Cloud editor", `<ac:adf-extension><ac:adf-node type="bodied-thing"><ac:adf-content><p>x</p></ac:adf-content></ac:adf-node><ac:adf-fallback><p>fallback</p></ac:adf-fallback></ac:adf-extension>`,
			[]string{`<p>fallback</p>`}, []string{`data-macro`}},
		{"app of the Cloud editor", `<ac:adf-extension><ac:adf-node type="extension"><ac:adf-attribute key="extension-key">a/b/static/gliffy</ac:adf-attribute><ac:adf-attribute key="text">Gliffy Diagram</ac:adf-attribute><ac:adf-attribute key="parameters"><ac:adf-parameter key="layout">extension</ac:adf-parameter></ac:adf-attribute></ac:adf-node><ac:adf-fallback><p>shown instead</p></ac:adf-fallback></ac:adf-extension>`,
			[]string{`data-macro="import-missing"`, q(`"source":"node of the Cloud editor"`), q(`"extension-key":"a/b/static/gliffy"`), q(`"type":"extension"`), `<p>shown instead</p>`}, []string{`adf-attribute`, `element ac:`}},
		{"part outside its container", mac("card", par("label", "L"), `<p>alone</p>`), []string{`<p>alone</p>`}, []string{"data-macro"}},
		{"message box", mac("auimessage", par("type", "error")+par("title", "T"), `<p>x</p>`),
			[]string{`data-macro="panel"`, q(`"type":"warning"`), q(`"title":"T"`), q(`"params":{"type":"error"}`)}, nil},
		{"status colour", `<p>` + mac("status", par("colour", "Purple")+par("title", "X"), "") + `</p>`, []string{`<span data-macro="status"`, q(`"color":"blue"`)}, nil},
		{"button", mac("ui-button", par("title", "Go")+par("url", "https://example.com/")+par("color", "blue"), ""), []string{`data-macro="button"`, q(`"text":"Go"`), q(`"link":"https://example.com/"`)}, nil},
		{"hidden", mac("scroll-only", "", `<p>only in exports</p>`), []string{`data-macro="import-missing"`, q(`"hidden":true`), `<p>only in exports</p>`}, nil},
		{"restricted", mac("show-if", par("groupIds", "g1"), `<p>for some</p>`), []string{`data-macro="import-missing"`, q(`"restricted":true`), q(`"groupIds":"g1"`)}, nil},
		{"unwrap", mac("scroll-ignore", "", `<p>shown</p>`), []string{`<p>shown</p>`}, []string{"data-macro"}},
		{"element", mac("highlight", "", `text`), []string{`<mark>text</mark>`}, nil},
		{"symbol", `<p>` + mac("copyright", "", "") + ` 2026</p>`, []string{`<p>© 2026</p>`}, nil},
		{"diagram", mac("drawio", par("diagramName", "plan")+par("width", "300"), ""), []string{`data-macro="import-missing"`, q(`"diagram":true`), `<img src="/.ewiki-import/file/f-1" alt="">`, q(`"diagramName":"plan"`)}, nil},
		{"diagram of another page", mac("gliffy", par("name", "net")+par("page", "Other")+par("space", "KEY"), ""), []string{q(`"diagram":true`), `<img src="/.ewiki-import/file/f-other" alt="">`}, nil},
		{"formula", `<ac:structured-macro ac:name="mathblock"><ac:plain-text-body><![CDATA[a < b \\ c]]></ac:plain-text-body></ac:structured-macro>`,
			[]string{`data-macro="math"`, q(`"display":"block"`), q(`"tex":"a \u003c b \\\\ c"`)}, nil},
		{"inline formula", `<p>` + mac("mathinline", par("body", "x^2"), "") + `</p>`, []string{`<span data-macro="math"`, q(`"tex":"x^2"`), q(`"display":"inline"`)}, nil},
		{"text of a diagram", `<ac:structured-macro ac:name="plantuml"><ac:plain-text-body><![CDATA[A -> B]]></ac:plain-text-body></ac:structured-macro>`,
			[]string{`<pre data-lang="plantuml"><code>A -&gt; B</code></pre>`}, nil},
		{"named excerpt", mac("multiexcerpt", par("MultiExcerptName", "intro"), `<p>x</p>`), []string{`data-macro="excerpt"`, q(`"name":"intro"`)}, nil},
		{"include of an excerpt", mac("multiexcerpt-include", par("MultiExcerptName", "intro")+par("PageWithExcerpt", "Other"), ""),
			[]string{`data-macro="include"`, q(`"page":"/.ewiki-import/ref/e-1"`), q(`"excerpt":"true"`), q(`"name":"intro"`)}, nil},
		{"coloured text", `<p><span style="color: rgb(255,0,0);">red</span> <span style="color: #000000">black</span> <span style="color: rgb(0,51,102)"><strong>bold</strong></span></p>`,
			[]string{`<span data-macro="style"`, q(`"color":"red"`), q(`"text":"red"`), q(`"style":{"color":"rgb(255,0,0)"}`), ` black `, `<span><strong>bold</strong></span>`}, nil},
	}
	for _, tc := range cases {
		out, err := testConverter(t).convert(tc.in)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		for _, w := range tc.want {
			if !strings.Contains(out, w) {
				t.Errorf("%s: lacks %s\n%s", tc.name, w, out)
			}
		}
		for _, n := range tc.not {
			if strings.Contains(out, n) {
				t.Errorf("%s: contains %s\n%s", tc.name, n, out)
			}
		}
	}
}

func TestColourName(t *testing.T) {
	for css, want := range map[string]string{
		"rgb(255,0,0)": "red", "#ff9900": "orange", "rgb(0, 128, 0)": "green", "#0000ff": "blue", "#800080": "purple", "rgb(128,128,128)": "grey",
		"#000": "", "#ffffff": "", "rgb(51,102,255)": "blue", "nonsense": "", "gray": "grey", "#fd0": "yellow",
	} {
		if got := colourName(css); got != want {
			t.Errorf("%s: %q, want %q", css, got, want)
		}
	}
}

// Language macros at the top level of a page become one body per language;
// content outside of them belongs to every language.
func TestConvertPageLanguages(t *testing.T) {
	body := `<p>common</p>` + mac("sv-translation", par("language", "en"), `<p>english</p>`) + mac("sv-translation", par("language", "de_AT"), `<p>deutsch</p>`) +
		mac("sv-translation", par("language", "en"), `<p>more english</p>`) + mac("french", "", `<p>français</p>`)
	got, err := testConverter(t).convertPage(body)
	if err != nil {
		t.Fatal(err)
	}
	want := []langBody{{"en", `<p>common</p><p>english</p><p>more english</p>`}, {"de-at", `<p>common</p><p>deutsch</p>`}, {"fr", `<p>common</p><p>français</p>`}}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("language %d: %+v, want %+v", i, got[i], want[i])
		}
	}
	one, _ := testConverter(t).convertPage(`<p>plain</p>`)
	if len(one) != 1 || one[0].lang != "" {
		t.Errorf("a page without languages: %+v", one)
	}
}

// The rows of a page properties box become properties of the element.
func TestConvertPageProperties(t *testing.T) {
	c := testConverter(t)
	body := mac("details", par("id", "facts")+par("hidden", "true"), `<table><tbody><tr><th>Owner </th><td><ac:link><ri:user ri:userkey="k"/></ac:link></td></tr>`+
		`<tr><th>Status</th><td>`+mac("status", par("title", "OK")+par("colour", "Green"), "")+`</td></tr><tr><td>ignored</td></tr></tbody></table>`) +
		mac("details", "", `<table><tbody><tr><th>A</th><th>B</th></tr><tr><td>1</td><td>2</td></tr></tbody></table>`)
	out, err := c.convert(body)
	if err != nil {
		t.Fatal(err)
	}
	// at the place of the box the block of the wiki shows the properties;
	// a hidden box shows nothing
	if strings.Count(out, `data-macro="pageproperties"`) != 1 || strings.Contains(out, "<td>") ||
		!strings.Contains(out, `&#34;names&#34;:[&#34;A&#34;,&#34;B&#34;]`) || strings.Contains(out, "import-missing") {
		t.Errorf("the block of the properties: %s", out)
	}
	if len(c.props) != 4 {
		t.Fatalf("properties: %+v", c.props)
	}
	p := c.props
	if p[0].Group != "facts" || p[0].Name != "Owner" || !p[0].Hidden || p[0].Value != `<a href="/.ewiki-import/user/u-1">@</a>` ||
		p[1].Name != "Status" || !strings.Contains(p[1].Value, `data-macro="status"`) || p[2].Name != "A" || p[2].Value != "1" || p[3].Name != "B" || p[3].Value != "2" || p[2].Hidden {
		t.Errorf("properties: %+v", p)
	}
	if len(c.losses) != 0 {
		t.Errorf("losses: %v", c.losses)
	}
}
