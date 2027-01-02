package main

import (
	"testing"
	"time"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// TestDigestPage: the oldest page first, each title as text (never a
// link, a block or markup of its own), the title in the person's language.
func TestDigestPage(t *testing.T) {
	since := time.Date(2027, 1, 2, 10, 0, 0, 0, time.UTC)
	page := func(id, title string, at time.Time) *pluginv1.Element {
		return &pluginv1.Element{Ref: &pluginv1.ObjectRef{Kind: "element", Id: id}, Language: "en",
			Title: &pluginv1.LocalizedText{Text: map[string]string{"en": title}}, CreatedAt: timestamppb.New(at)}
	}
	pages := []*pluginv1.Element{
		page("8", "# Big *news*\n<b>x</b>", since.Add(2*time.Hour)),
		page("7", "[a](javascript:x)", since.Add(time.Hour)),
	}
	pages[0].Summary = "Line one\n\n- not a list <script>"
	title, source := digestPage(pages, since, "de")
	if title != "Neu seit 02.01.2027" {
		t.Fatalf("the title: %q", title)
	}
	want := "- [\\[a\\]\\(javascript\\:x\\)](/e/7)\n- [\\# Big \\*news\\* \\<b\\>x\\</b\\>](/e/8)\n\n  Line one \\- not a list \\<script\\>\n\n"
	if source != want {
		t.Fatalf("the source:\n%s\nwants\n%s", source, want)
	}
	if title, _ := digestPage(pages, since, "en"); title != "New since 2 January 2027" {
		t.Fatalf("the title in English: %q", title)
	}
}
