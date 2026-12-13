package core_template

import (
	"encoding/json"
	"flag"
	"fmt"
	"github.com/mtsonline/enterprisewiki/internal/content"
	"math"
	"os"
	"slices"
	"strings"
	"testing"
)

func example(t *testing.T, name string) *Design {
	t.Helper()
	raw, err := os.ReadFile("examples/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	d, err := ParseDesign(raw)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return d
}

func TestExamplesAreValid(t *testing.T) {
	for _, n := range []string{"wiki", "cms"} {
		example(t, n)
	}
}

func problemsOf(t *testing.T, change func(d *Design)) string {
	t.Helper()
	d := example(t, "wiki")
	change(d)
	var out []string
	for _, p := range d.Problems() {
		out = append(out, p.Error())
	}
	return strings.Join(out, "\n")
}

func TestDesignProblems(t *testing.T) {
	cases := []struct {
		name   string
		change func(d *Design)
		want   string
	}{
		{"no content", func(d *Design) { d.Rows = d.Rows[3:] }, "exactly one area is the content"},
		{"two contents", func(d *Design) { d.Rows[0].Blocks[0].Kind = "content" }, "exactly one area is the content"},
		{"only content", func(d *Design) {
			d.Rows = []Row{d.Rows[2]}
			d.Rows[0].Blocks = d.Rows[0].Blocks[1:]
			d.Rows[0].Tablet, d.Rows[0].Mobile = nil, nil
		}, "at least one more area"},
		{"no room beside the content", func(d *Design) {
			b := d.Rows[2].Blocks[0]
			for i := 0; i < 3; i++ {
				c := b
				c.ID = "side" + string(rune('a'+i))
				c.Positions = []string{"extra-" + string(rune('a'+i))}
				c.Label = map[string]string{"en": "Side " + string(rune('a'+i))}
				d.Rows[2].Blocks = append(d.Rows[2].Blocks, c)
			}
		}, "the desktop has"},
		{"four narrow columns below the content fit", func(d *Design) {
			r := d.Rows[3]
			r.ID, r.Blocks = "cols", nil
			for i := 0; i < 4; i++ {
				r.Blocks = append(r.Blocks, Block{ID: "col" + string(rune('a'+i)), Kind: "area", Role: "none", Width: 12, Positions: []string{"col-" + string(rune('a'+i))}, Layout: "column", Align: "start"})
			}
			d.Rows = append(d.Rows, r)
		}, ""},
		{"tablet side by side without room", func(d *Design) { d.Rows[2].Tablet = &View{Stack: false} }, "tablet: the blocks need"},
		{"mobile side by side without room", func(d *Design) { d.Rows[2].Mobile = &View{Stack: false} }, "mobile: the blocks need"},
		{"content hidden", func(d *Design) { d.Rows[2].Mobile = &View{Stack: true, Hidden: []string{"content"}} }, "the content cannot be hidden"},
		{"unknown block in a view", func(d *Design) { d.Rows[2].Mobile = &View{Stack: true, Drawer: []string{"nope"}} }, `no block "nope"`},
		{"logo in a drawer", func(d *Design) { d.Rows[1].Mobile = &View{Drawer: []string{"brand"}} }, "the logo cannot"},
		{"the menu in a drawer on the desktop", func(d *Design) { d.Rows[1].Desktop = &View{Drawer: []string{"menu"}} }, ""},
		{"header shrinks without being sticky", func(d *Design) { d.Options.StickyHeader, d.Options.HeaderShrink = false, true }, "must be sticky"},
		{"header goes away without being sticky", func(d *Design) { d.Options.StickyHeader, d.Options.HeaderHide = false, true }, "must be sticky"},
		{"header shrinks and hides", func(d *Design) {
			d.Options.StickyHeader, d.Options.HeaderShrink, d.Options.HeaderHide, d.Options.PrintPlain = true, true, true, true
		}, ""},
		{"a sticky menu", func(d *Design) { d.Rows[1].Blocks[1].Sticky = true }, "only a side column"},
		{"a collapsible content", func(d *Design) { d.Rows[2].Blocks[1].Collapsible = true }, "only a side column"},
		{"a sticky, collapsible side column", func(d *Design) { d.Rows[2].Blocks[0].Sticky, d.Rows[2].Blocks[0].Collapsible = true, true }, ""},
		{"a collapsible side column in a desktop drawer", func(d *Design) {
			d.Rows[2].Blocks[0].Collapsible = true
			d.Rows[2].Desktop = &View{Drawer: []string{d.Rows[2].Blocks[0].ID}}
		}, "cannot also be sticky or collapsible"},
		{"a footer without names that collapses", func(d *Design) { d.Rows[3].CollapseMobile = true; d.Rows[3].Blocks[0].Label = nil }, "needs a name"},
		{"collapsing a row that is no footer", func(d *Design) { d.Rows[1].CollapseMobile = true }, "only a footer row"},
		{"the logo in a drawer on the desktop", func(d *Design) { d.Rows[1].Desktop = &View{Drawer: []string{"brand"}} }, "desktop: the logo cannot"},
		{"the content in a drawer on the desktop", func(d *Design) { d.Rows[2].Desktop = &View{Drawer: []string{"content"}} }, "desktop: the content cannot"},
		{"the desktop changes the layout", func(d *Design) { d.Rows[1].Desktop = &View{Stack: true} }, "desktop: only areas behind a button"},
		{"positions side by side without room", func(d *Design) {
			b := &d.Rows[1].Blocks[2]
			b.Fit, b.Width, b.Layout = false, 10, "row"
			b.Positions = []string{"tool-a", "tool-b", "tool-c"}
		}, "its 3 positions side by side need 13.0 rem, the area is 10 rem wide"},
		{"positions side by side fit", func(d *Design) {
			b := &d.Rows[1].Blocks[2]
			b.Fit, b.Width, b.Layout = false, 14, "row"
			b.Positions = []string{"tool-a", "tool-b", "tool-c"}
			d.Rows[1].Mobile = &View{Stack: true, Drawer: []string{"menu"}}
		}, ""},
		{"positions one below the other need no room side by side", func(d *Design) {
			b := &d.Rows[1].Blocks[2]
			b.Fit, b.Width, b.Layout = false, 10, "column"
			b.Positions = []string{"tool-a", "tool-b", "tool-c"}
			d.Rows[1].Mobile = &View{Stack: true, Drawer: []string{"menu"}}
		}, ""},
		{"positions side by side without room on the tablet", func(d *Design) {
			b := &d.Rows[1].Blocks[2]
			b.Fit, b.Width, b.Layout = false, 14, "row"
			b.Positions = []string{"tool-a", "tool-b", "tool-c"}
			d.Rows[1].Tablet = &View{Widths: map[string]int{b.ID: 10}}
		}, `tablet: the 3 positions of "tools" side by side need 13.0 rem`},
		{"a row of blocks with many positions has no room", func(d *Design) {
			for i := range d.Rows[1].Blocks {
				b := &d.Rows[1].Blocks[i]
				if b.Kind == "area" {
					b.Fit, b.Width, b.Layout = false, 0, "row"
					for j := 0; j < 7; j++ {
						b.Positions = append(b.Positions, b.ID+"-"+string(rune('a'+j)))
					}
				}
			}
		}, "the desktop has"},
		{"too narrow", func(d *Design) { d.Rows[1].Blocks[2].Width = 3 }, "the width is 8 to 40 rem"},
		{"too wide", func(d *Design) { d.Rows[1].Blocks[2].Width = 41 }, "the width is 8 to 40 rem"},
		{"position twice", func(d *Design) { d.Rows[0].Blocks[0].Positions = []string{"footer"} }, `the position "footer" is used twice`},
		{"reserved position", func(d *Design) { d.Rows[0].Blocks[0].Positions = []string{"element-header"} }, "belongs to the pages themselves"},
		{"bad position name", func(d *Design) { d.Rows[0].Blocks[0].Positions = []string{"Top Bar"} }, "must be lowercase"},
		{"id twice", func(d *Design) { d.Rows[3].Blocks[0].ID = "menu" }, `the id "menu" is used twice`},
		{"header in two parts", func(d *Design) { d.Rows[3].Role = "banner" }, "the rows of the header must follow each other"},
		{"content in the header", func(d *Design) { d.Rows[2].Role = "banner" }, "the content cannot be in the header"},
		{"footer above the content", func(d *Design) { d.Rows[0].Role = "contentinfo"; d.Rows[1].Role = "none"; d.Rows[3].Role = "none" }, "the footer must be below the content"},
		{"block role banner", func(d *Design) { d.Rows[0].Blocks[0].Role = "banner" }, "role: one of"},
		{"sticky without header", func(d *Design) { d.Rows[0].Role, d.Rows[1].Role = "none", "none" }, "no header"},
		{"header on the hero without header", func(d *Design) {
			d.Options.StickyHeader, d.Options.HeaderOverlay, d.Rows[0].Role, d.Rows[1].Role = false, true, "none", "none"
		}, "to lie on the hero banner"},
		{"header on the hero", func(d *Design) { d.Options.HeaderOverlay = true }, ""},
		{"two navigations without labels", func(d *Design) { d.Rows[0].Blocks[0].Role = "navigation" }, "needs a label"},
		{"two navigations with the same label", func(d *Design) {
			d.Rows[0].Blocks[0].Role = "navigation"
			d.Rows[0].Blocks[0].Label = d.Rows[1].Blocks[1].Label
		}, "need different labels"},
		{"region without label", func(d *Design) { d.Rows[0].Blocks[0].Role = "region" }, "needs a label"},
		{"label with markup", func(d *Design) { d.Rows[1].Blocks[1].Label = map[string]string{"en": "<b>x</b>"} }, "plain text"},
		{"low contrast text", func(d *Design) { d.Tokens.Text = "#aaaaaa" }, "text on bg has a contrast of"},
		{"low contrast focus", func(d *Design) { d.Tokens.Focus = "#f0f0f0" }, "focus on bg"},
		{"low contrast header", func(d *Design) { d.Tokens.HeaderText = "#777777"; d.Tokens.HeaderBg = "#666666" }, "header_text on header_bg"},
		{"color format", func(d *Design) { d.Tokens.Bg = "red" }, "a color as #rrggbb"},
		{"low contrast heading", func(d *Design) { d.Tokens.Heading = "#bbbbbb" }, "tokens.heading: heading on bg has a contrast of"},
		{"low contrast heading in the dark", func(d *Design) { d.Tokens.Dark = darkOK(); d.Tokens.Dark.Heading = "#30363d" }, "tokens.dark.heading: heading on bg"},
		{"heading format", func(d *Design) { d.Tokens.Heading = "navy" }, "tokens.heading: a color as #rrggbb"},
		{"large headings", func(d *Design) { d.Tokens.Headings = "large" }, ""},
		{"unknown size of headings", func(d *Design) { d.Tokens.Headings = "huge" }, "tokens.headings: one of [normal large]"},
		{"headings as bars", func(d *Design) { d.Tokens.HeadingStyle = "bar" }, ""},
		{"underlined headings", func(d *Design) { d.Tokens.HeadingStyle = "underline" }, ""},
		{"unknown style of headings", func(d *Design) { d.Tokens.HeadingStyle = "shadow" }, "tokens.heading_style: one of [plain underline bar]"},
		{"a menu bar in the main colour", func(d *Design) { d.Rows[1].Background = "primary" }, ""},
		{"unknown background", func(d *Design) { d.Rows[1].Background = "accent" }, "background: one of"},
		{"lines of a row", func(d *Design) { d.Rows[1].Lines = []string{"top", "bottom"} }, ""},
		{"a row has no line at its side", func(d *Design) { d.Rows[1].Lines = []string{"start"} }, "row 2: lines: each of [top bottom] at most once"},
		{"a line twice", func(d *Design) { d.Rows[1].Lines = []string{"top", "top"} }, "lines: each of [top bottom] at most once"},
		{"lines of an area", func(d *Design) { d.Rows[1].Blocks[0].Lines = []string{"end", "bottom"} }, ""},
		{"unknown line of an area", func(d *Design) { d.Rows[1].Blocks[0].Lines = []string{"middle"} }, "lines: each of [top bottom start end] at most once"},
		{"dark colors", func(d *Design) { d.Tokens.Dark = darkOK() }, ""},
		{"dark colors with a default", func(d *Design) { d.Tokens.Dark, d.Options.ColorScheme = darkOK(), "dark" }, ""},
		{"low contrast in the dark", func(d *Design) { d.Tokens.Dark = darkOK(); d.Tokens.Dark.Text = "#333333" }, "tokens.dark.text: text on bg has a contrast of"},
		{"dark color format", func(d *Design) { d.Tokens.Dark = darkOK(); d.Tokens.Dark.Link = "blue" }, "tokens.dark.link: a color as #rrggbb"},
		{"scheme without dark colors", func(d *Design) { d.Tokens.Dark, d.Options.ColorScheme = nil, "dark" }, "only with dark colors"},
		{"unknown scheme", func(d *Design) { d.Tokens.Dark, d.Options.ColorScheme = darkOK(), "night" }, "one of system, light, dark"},
		{"foreign font", func(d *Design) { d.Tokens.Font = "Comic Sans" }, "tokens.font"},
		{"logo elsewhere", func(d *Design) { d.Tokens.Logo = "https://example.com/x.png" }, "tokens.logo"},
		{"scale", func(d *Design) { d.Tokens.Scale = 80 }, "tokens.scale"},
		{"too many rows", func(d *Design) {
			for len(d.Rows) <= 20 {
				r := d.Rows[0]
				r.ID = "r" + strings.Repeat("x", len(d.Rows))
				r.Blocks = []Block{{ID: "b" + strings.Repeat("x", len(d.Rows)), Kind: "area", Role: "none", Layout: "row", Align: "start", Positions: []string{}}}
				d.Rows = append(d.Rows, r)
			}
		}, "1 to 20 rows"},
		{"height of an area", func(d *Design) { d.Rows[0].Blocks[0].Height = 6 }, ""},
		{"height too low", func(d *Design) { d.Rows[0].Blocks[0].Height = 1 }, "the height is 2 to 40 rem"},
		{"layout of a page", func(d *Design) { d.Page = pageOK() }, ""},
		{"page: the side column left out", func(d *Design) {
			d.Page = pageOK()
			d.Page.Rows[2].Blocks[1].Positions = []string{"element-properties"}
		}, ""},
		{"page: a required position missing", func(d *Design) {
			d.Page = pageOK()
			d.Page.Rows[4].Blocks[0].Positions = []string{"element-footer"}
		}, `"element-controls" is missing`},
		{"page: a position twice", func(d *Design) {
			d.Page = pageOK()
			d.Page.Rows[3].Blocks[0].Positions = append(d.Page.Rows[3].Blocks[0].Positions, "element-content")
		}, `the position "element-content" is used twice`},
		{"page: a position of the frame", func(d *Design) {
			d.Page = pageOK()
			d.Page.Rows[3].Blocks[0].Positions = append(d.Page.Rows[3].Blocks[0].Positions, "sidebar")
		}, `"sidebar" is no position of a page`},
		{"page: an empty area", func(d *Design) {
			d.Page = pageOK()
			d.Page.Rows[3].Blocks = append(d.Page.Rows[3].Blocks, PageBlock{ID: "empty", Layout: "column", Align: "start"})
		}, "at least one position"},
		{"page: too narrow", func(d *Design) { d.Page = pageOK(); d.Page.Rows[2].Blocks[1].Width = 4 }, "the width is 8 to 40 rem"},
		{"page: width and fit", func(d *Design) { d.Page = pageOK(); d.Page.Rows[2].Blocks[1].Fit = true }, "no width of its own"},
		{"page: a height", func(d *Design) { d.Page = pageOK(); d.Page.Rows[2].Blocks[1].Height = 12 }, ""},
		{"page: too high", func(d *Design) { d.Page = pageOK(); d.Page.Rows[2].Blocks[1].Height = 41 }, "the height is 2 to 40 rem"},
		{"page: ids twice", func(d *Design) { d.Page = pageOK(); d.Page.Rows[1].ID = "head" }, `the id "head" is used twice`},
		{"page: unknown layout", func(d *Design) { d.Page = pageOK(); d.Page.Rows[0].Blocks[0].Layout = "grid" }, "layout: one of"},
		{"page: no rows", func(d *Design) { d.Page = &Page{} }, "1 to 10 rows"},
	}
	for _, c := range cases {
		got := problemsOf(t, c.change)
		if c.want == "" && got != "" || c.want != "" && !strings.Contains(got, c.want) {
			t.Errorf("%s: want %q, got:\n%s", c.name, c.want, got)
		}
	}
}

func TestParseDesignRefusesUnknownFields(t *testing.T) {
	raw, _ := os.ReadFile("examples/wiki.json")
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	m["script"] = "alert(1)"
	b, _ := json.Marshal(m)
	if _, err := ParseDesign(b); err == nil || !strings.Contains(err.Error(), "unknown field") {
		t.Fatalf("unknown field: %v", err)
	}
	if _, err := ParseDesign([]byte(strings.Repeat(" ", 70000))); err == nil {
		t.Fatal("too large")
	}
}

func TestContrast(t *testing.T) {
	if c := Contrast("#000000", "#ffffff"); c < 20.9 || c > 21.1 {
		t.Fatalf("black on white: %v", c)
	}
	if c := Contrast("#767676", "#ffffff"); c < 4.5 || c > 4.6 {
		t.Fatalf("#767676 on white: %v", c)
	}
}

var update = flag.Bool("update", false, "write testdata/room.json")

// TestRoomShared: the numbers of room the server computes for the shipped
// examples are in testdata/room.json; the unit test of the browser checks
// the engine against the same file, so designer and server always agree.
// go test ./plugins/core_template -run TestRoomShared -update writes it.
func TestRoomShared(t *testing.T) {
	type rowRoom struct {
		Row       string             `json:"row"`
		View      string             `json:"view"`
		Need      float64            `json:"need"`
		Room      float64            `json:"room"`
		Positions map[string]float64 `json:"positions"`
	}
	got := map[string][]rowRoom{}
	for _, name := range []string{"wiki", "cms", "cms_boxed"} {
		raw, err := os.ReadFile("examples/" + strings.TrimSuffix(name, "_boxed") + ".json")
		if err != nil {
			t.Fatal(err)
		}
		d, err := ParseDesign(raw)
		if err != nil {
			t.Fatal(err)
		}
		// boxed: every row has at most the content width
		if strings.HasSuffix(name, "_boxed") {
			d.Options.Boxed, d.Tokens.ContentWidth = true, 50
		}
		for _, r := range d.Rows {
			for _, view := range []string{"desktop", "tablet", "mobile"} {
				var v *View
				switch view {
				case "tablet":
					v = r.Tablet
				case "mobile":
					v = r.Mobile
				}
				pos := map[string]float64{}
				for _, b := range r.Blocks {
					pos[b.ID] = positionsRoom(b)
				}
				got[name] = append(got[name], rowRoom{r.ID, view, d.needRoom(r, view, v), d.room(r, view), pos})
			}
		}
	}
	out, _ := json.MarshalIndent(got, "", " ")
	out = append(out, '\n')
	if *update {
		if err := os.WriteFile("testdata/room.json", out, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile("testdata/room.json")
	if err != nil {
		t.Fatal(err)
	}
	if string(want) != string(out) {
		t.Fatalf("testdata/room.json is not what the server computes; run with -update and check the browser unit test\n%s", out)
	}
}

// TestContrastShared: the contrast the server computes for the pairs of the
// shipped examples and a few fixed colors is in testdata/contrast.json; the
// unit test of the browser checks the designer against the same file.
func TestContrastShared(t *testing.T) {
	type c struct {
		A     string  `json:"a"`
		B     string  `json:"b"`
		Ratio float64 `json:"ratio"`
	}
	var got []c
	add := func(a, b string) { got = append(got, c{a, b, math.Round(Contrast(a, b)*1e6) / 1e6}) }
	for _, p := range [][2]string{{"#000000", "#ffffff"}, {"#777777", "#ffffff"}, {"#bbbbbb", "#ffffff"}, {"#7a1f5c", "#f6f7f9"}, {"#ff0000", "#00ff00"}} {
		add(p[0], p[1])
	}
	for _, name := range []string{"wiki", "cms"} {
		raw, err := os.ReadFile("examples/" + name + ".json")
		if err != nil {
			t.Fatal(err)
		}
		var d struct {
			Tokens map[string]any `json:"tokens"`
		}
		if err := json.Unmarshal(raw, &d); err != nil {
			t.Fatal(err)
		}
		for _, p := range ContrastPairs {
			add(d.Tokens[p.Fore].(string), d.Tokens[p.Back].(string))
		}
	}
	out, _ := json.MarshalIndent(got, "", " ")
	out = append(out, '\n')
	if *update {
		if err := os.WriteFile("testdata/contrast.json", out, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile("testdata/contrast.json")
	if err != nil {
		t.Fatal(err)
	}
	if string(want) != string(out) {
		t.Fatalf("testdata/contrast.json is not what the server computes; run with -update\n%s", out)
	}
	if len(ContrastPairs) < 10 {
		t.Fatalf("contrast pairs from limits.json: %d", len(ContrastPairs))
	}
}

// TestCSSCases: own CSS is checked by the rules of limits.json; the browser
// unit test checks the designer with the same cases.
func TestCSSCases(t *testing.T) {
	raw, err := os.ReadFile("testdata/css_cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		CSS string `json:"css"`
		OK  bool   `json:"ok"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		var got []string
		cssProblems(c.CSS, func(where, format string, args ...any) { got = append(got, fmt.Sprintf(format, args...)) })
		if (len(got) == 0) != c.OK {
			t.Errorf("%q: ok=%v, problems %v", c.CSS, c.OK, got)
		}
	}
	// the size
	var got []string
	cssProblems(strings.Repeat("a", limits.CSS.MaxBytes+1), func(where, format string, args ...any) { got = append(got, format) })
	if len(got) == 0 {
		t.Error("too large CSS accepted")
	}
}

// darkOK is a dark palette whose pairs all pass (as darkFrom in contrast.ts
// makes it for the shipped example).
func darkOK() *Palette {
	return &Palette{Bg: "#1d2125", BgSubtle: "#22272b", Text: "#dee4ea", Heading: "#dee4ea", TextMuted: "#b6c2cf", Border: "#8c9bab", Primary: "#85b8ff",
		OnPrimary: "#10151a", Link: "#85b8ff", Focus: "#85b8ff", HeaderBg: "#161a1d", HeaderText: "#dee4ea", FooterBg: "#161a1d", FooterText: "#dee4ea"}
}

func TestDesignScheme(t *testing.T) {
	d := Design{}
	if d.Scheme() != "" {
		t.Fatal("light only without dark colors")
	}
	d.Tokens.Dark = darkOK()
	if d.Scheme() != "system" {
		t.Fatal("default system")
	}
	d.Options.ColorScheme = "dark"
	if d.Scheme() != "dark" {
		t.Fatal("chosen default")
	}
}

// A design saved before there was a colour, a size and a style of headings
// keeps its look: the headings get its text colour (in both schemes), their
// normal size and the plain style, and the design stays valid.
func TestDesignBeforeHeadings(t *testing.T) {
	raw, err := examplesFS.ReadFile("examples/cms.json")
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	tokens := m["tokens"].(map[string]any)
	delete(tokens, "heading")
	delete(tokens, "headings")
	delete(tokens["dark"].(map[string]any), "heading")
	old, _ := json.Marshal(m)
	d, err := ParseDesign(old)
	if err != nil {
		t.Fatalf("a design without headings: %v", err)
	}
	if d.Tokens.Heading != d.Tokens.Text || d.Tokens.Dark.Heading != d.Tokens.Dark.Text || d.Tokens.Headings != "normal" {
		t.Fatalf("defaults: heading %q (text %q), dark %q (text %q), size %q", d.Tokens.Heading, d.Tokens.Text, d.Tokens.Dark.Heading, d.Tokens.Dark.Text, d.Tokens.Headings)
	}
	if d.Tokens.HeadingStyle != "plain" {
		t.Fatalf("a design saved before the style of headings: %q, want plain", d.Tokens.HeadingStyle)
	}
}

// pageOK is the default layout of an element page (web/src/core/pageLayout.ts).
func pageOK() *Page {
	a := func(id string, w int, layout, align string, positions ...string) PageBlock {
		return PageBlock{ID: id, Positions: positions, Width: w, Layout: layout, Align: align}
	}
	return &Page{Rows: []PageRow{
		{ID: "head", Blocks: []PageBlock{a("head", 0, "row", "between", "element-header", "element-toolbar")}},
		{ID: "info", Blocks: []PageBlock{a("info", 0, "column", "start", "element-info")}},
		{ID: "main", Blocks: []PageBlock{a("body", 0, "column", "start", "element-format", "element-content", "element-fields"), a("side", 20, "column", "start", "element-properties", "element-aside")}},
		{ID: "foot", Blocks: []PageBlock{a("foot", 0, "column", "start", "element-footer")}},
		{ID: "controls", Blocks: []PageBlock{a("controls", 0, "column", "start", "element-controls")}},
	}}
}

// The positions of a design: those of its areas and those of its page;
// without a layout of the page all positions of a page.
func TestDesignPositionsOfThePage(t *testing.T) {
	raw, _ := os.ReadFile("examples/wiki.json")
	d, err := ParseDesign(raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range limits.PagePositions {
		if !slices.Contains(d.Positions(), p) {
			t.Errorf("without a layout of the page: %q missing", p)
		}
	}
	d.Page = pageOK()
	d.Page.Rows[2].Blocks[1].Positions = []string{"element-properties"}
	if slices.Contains(d.Positions(), "element-aside") || !slices.Contains(d.Positions(), "element-properties") {
		t.Errorf("with a layout of the page: %v", d.Positions())
	}
}

// The positions of a page are the same for the designer (limits.json) and
// the server (content.ElementPositions).
func TestPagePositionsOfTheCore(t *testing.T) {
	a, b := slices.Clone(limits.PagePositions), slices.Clone(content.ElementPositions)
	slices.Sort(a)
	slices.Sort(b)
	if !slices.Equal(a, b) {
		t.Fatalf("limits.json page_positions %v, content.ElementPositions %v", a, b)
	}
}
