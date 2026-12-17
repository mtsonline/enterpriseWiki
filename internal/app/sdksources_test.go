package app

import (
	"context"
	"fmt"
	"strings"
	"testing"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// TestSourceURL: only http and https addresses with a host and without a
// user are kept as links.
func TestSourceURL(t *testing.T) {
	for raw, want := range map[string]string{
		"https://example.com/a?b=1":  "https://example.com/a?b=1",
		" http://example.com/x ":     "http://example.com/x",
		"javascript:alert(1)":        "",
		"data:text/html,<b>x</b>":    "",
		"https://user@example.com/":  "",
		"/e/12":                      "",
		"https://":                   "",
		"ftp://example.com/file.txt": "",
		"https://example.com/" + strings.Repeat("a", 2100): "",
	} {
		if got := sourceURL(raw); got != want {
			t.Errorf("sourceURL(%.40q) = %q, want %q", raw, got, want)
		}
	}
}

// TestSourceProps: texts, numbers and yes/no values by name, at most ten,
// as text without control characters; anything else shows none.
func TestSourceProps(t *testing.T) {
	got := sourceProps(`{"b": 2.5, "a": "x\u0000y", "c": true, "d": {"x": 1}, "e": [1], "f": null}`, "de")
	want := [][2]string{{"a", "x y"}, {"b", "2.5"}, {"c", "ja"}}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("props: %v", got)
	}
	var many strings.Builder
	many.WriteString("{")
	for i := range 15 {
		if i > 0 {
			many.WriteString(",")
		}
		fmt.Fprintf(&many, `"k%02d": %d`, i, i)
	}
	many.WriteString("}")
	if n := len(sourceProps(many.String(), "en")); n != sourcePropsShown {
		t.Fatalf("at most %d properties, got %d", sourcePropsShown, n)
	}
	for _, raw := range []string{`[1, 2]`, `"text"`, `{"a": `, `{"a": "` + strings.Repeat("x", sourcePropsMax) + `"}`} {
		if p := sourceProps(raw, "en"); p != nil {
			t.Errorf("sourceProps(%.30q) = %v, want none", raw, p)
		}
	}
}

// TestSourceList: entries of other systems as escaped text; an entry
// without a title is left out; an address that is not http or https
// shows no link; the first sourcePageSize entries are shown, with a note
// when the source has more.
func TestSourceList(t *testing.T) {
	a := &App{}
	item := func(title, url, excerpt string) *pluginv1.SourceResolveResponse_Item {
		return &pluginv1.SourceResolveResponse_Item{Title: &pluginv1.LocalizedText{Text: map[string]string{"en": title}}, Url: url, Excerpt: excerpt}
	}
	res := &pluginv1.SourceResolveResponse{Items: []*pluginv1.SourceResolveResponse_Item{
		item("<b>Ticket</b>", "https://example.com/t/1", `<script>alert(1)</script>`),
		item("", "https://example.com/t/2", "no title"),
		item("Linkless", "javascript:alert(1)", ""),
		{Ref: &pluginv1.ObjectRef{Kind: "category", Id: "3"}}, // only elements are referenced
	}}
	out, err := a.sourceList(context.Background(), "en", res, listShown{})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`data-source-state="loaded"`, `data-source-count="2"`, `&lt;b&gt;Ticket&lt;/b&gt;`, `&lt;script&gt;`,
		`<a href="https://example.com/t/1" rel="noopener noreferrer" target="_blank">`, `<li class="ew-source-item">Linkless</li>`} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s in %s", want, out)
		}
	}
	if strings.Contains(out, "<script>") || strings.Contains(out, "javascript:") || strings.Contains(out, "no title") || strings.Contains(out, "first") {
		t.Fatalf("list: %s", out)
	}
	// more than shown: a note
	res = &pluginv1.SourceResolveResponse{}
	for i := range sourcePageSize + 3 {
		res.Items = append(res.Items, item(fmt.Sprintf("T%d", i), "", ""))
	}
	if out, _ = a.sourceList(context.Background(), "de", res, listShown{}); !strings.Contains(out, "Die ersten 50 Einträge der Quelle.") || strings.Contains(out, ">T50<") {
		t.Fatalf("more than shown: %s", out)
	}
	// nothing for the reader
	if out, _ = a.sourceList(context.Background(), "en", &pluginv1.SourceResolveResponse{}, listShown{}); !strings.Contains(out, `data-source-state="empty"`) {
		t.Fatalf("empty: %s", out)
	}
}

// TestCheckSourceAnswer: an answer of more than sourceItemsMax entries is
// refused as a whole.
func TestCheckSourceAnswer(t *testing.T) {
	res := &pluginv1.SourceResolveResponse{}
	for range sourceItemsMax {
		res.Items = append(res.Items, &pluginv1.SourceResolveResponse_Item{})
	}
	if err := checkSourceAnswer(res); err != nil {
		t.Fatal(err)
	}
	res.Items = append(res.Items, &pluginv1.SourceResolveResponse_Item{})
	if checkSourceAnswer(res) == nil {
		t.Fatal("too many entries accepted")
	}
}
