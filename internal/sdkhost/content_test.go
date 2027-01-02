//go:build linux

package sdkhost

import (
	"context"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// fakeContent counts what reaches the wiki's side.
type fakeContent struct {
	ContentBackend
	calls int
	cats  int
}

func (f *fakeContent) GetElement(context.Context, ContentQuery, int64, string, bool) (*pluginv1.Element, error) {
	f.calls++
	return &pluginv1.Element{}, nil
}

func (f *fakeContent) ListCategories(context.Context, ContentQuery, int64) ([]*pluginv1.Category, error) {
	f.calls++
	out := make([]*pluginv1.Category, f.cats)
	for i := range out {
		out[i] = &pluginv1.Category{}
	}
	return out, nil
}

func (f *fakeContent) CreateElement(context.Context, ContentQuery, NewElement) (*pluginv1.Element, error) {
	f.calls++
	return &pluginv1.Element{}, nil
}

func (f *fakeContent) UpdateElement(context.Context, ContentQuery, ChangedElement) (*pluginv1.Element, error) {
	f.calls++
	return &pluginv1.Element{}, nil
}

func (f *fakeContent) TrashElement(context.Context, ContentQuery, int64) error {
	f.calls++
	return nil
}

// TestContentWriteChecks: creating, changing and trashing need the grant
// content.write (content.read is not enough) and checked arguments
// before the wiki sees them.
func TestContentWriteChecks(t *testing.T) {
	ctx := context.Background()
	f := &fakeContent{}
	s := &contentService{p: &Plugin{spec: Spec{ID: "acme.x", Granted: []string{"content.read"}, Content: f}}}
	s.p.tokens = map[string]caller{"tok": {Caller: Caller{Site: "main"}, expires: time.Now().Add(time.Minute)}}
	pctx := metadata.NewIncomingContext(ctx, metadata.Pairs(CallTokenHeader, "tok"))
	cat := &pluginv1.ObjectRef{Kind: "category", Id: "1"}
	el := &pluginv1.ObjectRef{Kind: "element", Id: "1"}
	title := func(m map[string]string) *pluginv1.LocalizedText { return &pluginv1.LocalizedText{Text: m} }
	ok := &pluginv1.CreateElementRequest{Type: "core.html", Category: cat, Title: title(map[string]string{"en": "A"})}
	if _, err := s.CreateElement(pctx, ok); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("create without content.write: %v", err)
	}
	if _, err := s.TrashElement(pctx, &pluginv1.TrashElementRequest{Ref: el}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("trash without content.write: %v", err)
	}
	s.p.spec.Granted = []string{"content.write"}
	body := func(v string) *string { return &v }
	for name, req := range map[string]*pluginv1.CreateElementRequest{
		"no type":        {Category: cat, Title: ok.Title},
		"no category":    {Type: "core.html", Title: ok.Title},
		"no title":       {Type: "core.html", Category: cat},
		"two languages":  {Type: "core.html", Category: cat, Title: title(map[string]string{"en": "A", "de": "B"})},
		"empty title":    {Type: "core.html", Category: cat, Title: title(map[string]string{"en": " "})},
		"long title":     {Type: "core.html", Category: cat, Title: title(map[string]string{"en": strings.Repeat("a", 251)})},
		"bad language":   {Type: "core.html", Category: cat, Title: title(map[string]string{"e\x00n": "A"})},
		"bad body":       {Type: "core.html", Category: cat, Title: ok.Title, BodyJson: "{"},
		"key with space": {Type: "core.html", Category: cat, Title: ok.Title, IdempotencyKey: "a b"},
		"long key":       {Type: "core.html", Category: cat, Title: ok.Title, IdempotencyKey: strings.Repeat("k", 129)},
		"many tags":      {Type: "core.html", Category: cat, Title: ok.Title, Tags: make([]string, 51)},
		"draft":          {Type: "core.html", Category: cat, Title: ok.Title, Draft: true},
		"properties":     {Type: "core.html", Category: cat, Title: ok.Title, PropertiesJson: "{}"},
	} {
		if _, err := s.CreateElement(pctx, req); err == nil {
			t.Errorf("create, %s: accepted", name)
		}
	}
	for name, req := range map[string]*pluginv1.UpdateElementRequest{
		"no base":           {Ref: el, BodyJson: body("{}")},
		"nothing":           {Ref: el, BaseRevision: 1},
		"tags without set":  {Ref: el, BaseRevision: 1, Tags: []string{"a"}},
		"bad body":          {Ref: el, BaseRevision: 1, BodyJson: body("[")},
		"long comment":      {Ref: el, BaseRevision: 1, BodyJson: body("{}"), Comment: strings.Repeat("c", 501)},
		"properties":        {Ref: el, BaseRevision: 1, PropertiesJson: body("{}")},
		"category, not elm": {Ref: cat, BaseRevision: 1, BodyJson: body("{}")},
	} {
		if _, err := s.UpdateElement(pctx, req); err == nil {
			t.Errorf("update, %s: accepted", name)
		}
	}
	if f.calls != 0 {
		t.Fatalf("invalid calls reached the wiki: %d", f.calls)
	}
	// valid calls reach it; the plugin's account (no token) finds nothing
	if _, err := s.CreateElement(pctx, ok); err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateElement(pctx, &pluginv1.UpdateElementRequest{Ref: el, BaseRevision: 1, SetTags: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.TrashElement(pctx, &pluginv1.TrashElementRequest{Ref: el}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CreateElement(ctx, ok); status.Code(err) != codes.NotFound {
		t.Fatalf("plugin account: %v", err)
	}
	if f.calls != 3 {
		t.Fatalf("calls: %d", f.calls)
	}
}

// TestContentChecks: the host refuses Content calls without the confirmed
// grant content.read, without a person, with invalid arguments or for
// other wikis before the wiki sees them, and pages the categories.
func TestContentChecks(t *testing.T) {
	ctx := context.Background()
	service := func(granted ...string) (*contentService, *fakeContent) {
		f := &fakeContent{}
		return &contentService{p: &Plugin{spec: Spec{ID: "acme.x", Granted: granted, Content: f}}}, f
	}
	el := func(id string) *pluginv1.GetElementRequest {
		return &pluginv1.GetElementRequest{Ref: &pluginv1.ObjectRef{Kind: "element", Id: id}}
	}
	s, f := service("users.read")
	if _, err := s.GetElement(ctx, el("1")); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("without content.read: %v", err)
	}
	if _, err := s.ListCategories(ctx, &pluginv1.ListCategoriesRequest{}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("categories without content.read: %v", err)
	}
	if f.calls != 0 {
		t.Fatalf("refused calls reached the wiki: %d", f.calls)
	}
	s, f = service("content.read")
	// the plugin's account (no call token) finds nothing
	if _, err := s.GetElement(ctx, el("1")); status.Code(err) != codes.NotFound {
		t.Fatalf("plugin account: %v", err)
	}
	if f.calls != 0 {
		t.Fatal("a refused call reached the wiki")
	}
	// the arguments, checked with a person
	s.p.tokens = map[string]caller{"tok": {Caller: Caller{Site: "main"}, expires: time.Now().Add(time.Minute)}}
	pctx := metadata.NewIncomingContext(ctx, metadata.Pairs(CallTokenHeader, "tok"))
	for name, req := range map[string]*pluginv1.GetElementRequest{
		"no id":      el(""),
		"bad id":     el("x"),
		"negative":   el("-3"),
		"kind":       {Ref: &pluginv1.ObjectRef{Kind: "category", Id: "1"}},
		"other wiki": {Ref: &pluginv1.ObjectRef{Kind: "element", Id: "1", Scope: &pluginv1.Scope{Instance: "wiki.example.com"}}},
		"revision":   {Ref: &pluginv1.ObjectRef{Kind: "element", Id: "1"}, Revision: 2},
		"language":   {Ref: &pluginv1.ObjectRef{Kind: "element", Id: "1"}, Language: "de;x"},
		"dash first": {Ref: &pluginv1.ObjectRef{Kind: "element", Id: "1"}, Language: "-de"},
		"long":       {Ref: &pluginv1.ObjectRef{Kind: "element", Id: "1"}, Language: strings.Repeat("a", 36)},
	} {
		if _, err := s.GetElement(pctx, req); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	cat := &pluginv1.ObjectRef{Kind: "category", Id: "1"}
	for name, req := range map[string]*pluginv1.ListElementsRequest{
		"no category":    {},
		"page too large": {Category: cat, Page: &pluginv1.PageRequest{Size: 101}},
		"bad cursor":     {Category: cat, Page: &pluginv1.PageRequest{Cursor: "x"}},
		"zero cursor":    {Category: cat, Page: &pluginv1.PageRequest{Cursor: "0"}},
		"many types":     {Category: cat, Types: strings.Split(strings.Repeat("t,", 21)[:41], ",")},
		"empty type":     {Category: cat, Types: []string{""}},
		"control":        {Category: cat, Types: []string{"a\x00b"}},
		"bad moment":     {Category: cat, UpdatedSince: &timestamppb.Timestamp{Seconds: 1 << 62}},
	} {
		if _, err := s.ListElements(pctx, req); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if f.calls != 0 {
		t.Fatalf("invalid calls reached the wiki: %d", f.calls)
	}
	if _, err := s.GetElement(pctx, el("7")); err != nil || f.calls != 1 {
		t.Fatalf("a valid call: %v %d", err, f.calls)
	}
	// categories in pages: a cursor while more follow, none after the last
	f.cats = 5
	res, err := s.ListCategories(pctx, &pluginv1.ListCategoriesRequest{Page: &pluginv1.PageRequest{Size: 2}})
	if err != nil || len(res.GetCategories()) != 2 || res.GetPage().GetNextCursor() != "2" {
		t.Fatalf("first page: %v %v", res, err)
	}
	res, err = s.ListCategories(pctx, &pluginv1.ListCategoriesRequest{Page: &pluginv1.PageRequest{Size: 2, Cursor: "4"}})
	if err != nil || len(res.GetCategories()) != 1 || res.GetPage().GetNextCursor() != "" {
		t.Fatalf("last page: %v %v", res, err)
	}
	res, err = s.ListCategories(pctx, &pluginv1.ListCategoriesRequest{Page: &pluginv1.PageRequest{Size: 2, Cursor: "9"}})
	if err != nil || len(res.GetCategories()) != 0 || res.GetPage().GetNextCursor() != "" {
		t.Fatalf("after the end: %v %v", res, err)
	}
}
