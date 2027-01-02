//go:build linux

package sdkhost

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Limits of one call to the Content service.
const (
	contentPageDefault = 50
	contentPageMax     = 100
	maxTypes           = 20      // element types of one list
	maxTypeName        = 128     // bytes of an element type
	maxTitle           = 250     // characters of a title, as in the wiki
	maxLang            = 35      // bytes of a language tag
	maxIdemKey         = 128     // bytes of an idempotency key
	maxComment         = 500     // characters of a note for the history
	maxBody            = 4 << 20 // bytes of a body; the wiki's own limits apply too
	maxTags            = 50
)

// contentService is the Content service of one run of the plugin
// (capability content@1, contract host_content.proto). It answers the
// calls on elements and categories for the person of the call token:
// reading with the grant content.read, creating, changing and moving to
// the trash with content.write. The rules of who may do what are the
// wiki's, applied by the ContentBackend; what the person may not see
// answers like what does not exist. The plugin's own values on elements
// (element_data) are read with content.read and written with
// content.write. The other calls (revisions, search, comments) answer
// "unimplemented" until the wiki offers them.
type contentService struct {
	pluginv1.UnimplementedContentServer
	p *Plugin
}

// query checks the grant the call needs and finds whom it acts for.
// Without a person (the plugin's account) nothing is found.
func (s *contentService) query(ctx context.Context, grant string) (ContentQuery, ContentBackend, error) {
	b := s.p.spec.Content
	if b == nil {
		return ContentQuery{}, nil, errNoBackend
	}
	if !slices.Contains(s.p.spec.Granted, grant) {
		return ContentQuery{}, nil, status.Errorf(codes.PermissionDenied, "the administrator did not confirm the grant %s for this plugin", grant)
	}
	c, err := s.p.CallerOf(ctx)
	if err != nil {
		return ContentQuery{}, nil, status.Error(codes.Unauthenticated, err.Error())
	}
	if c == nil {
		return ContentQuery{}, nil, status.Error(codes.NotFound, "not found")
	}
	return ContentQuery{PluginID: s.p.spec.ID, Caller: c}, b, nil
}

// objectID returns the id of a reference to an object of this wiki of the
// given kind. A reference to another wiki (federation, which this wiki
// does not have) finds nothing.
func objectID(ref *pluginv1.ObjectRef, kind string, optional bool) (int64, error) {
	if ref == nil && optional {
		return 0, nil
	}
	if ref.GetScope().GetInstance() != "" {
		return 0, status.Error(codes.NotFound, "not found")
	}
	if ref.GetKind() != kind {
		return 0, status.Errorf(codes.InvalidArgument, "the reference needs the kind %q", kind)
	}
	id, err := strconv.ParseInt(ref.GetId(), 10, 64)
	if err != nil || id <= 0 {
		return 0, status.Error(codes.InvalidArgument, "the reference needs an id")
	}
	return id, nil
}

// offsetPage reads a page request of a list that is counted from its
// start: the size (default 50, at most 100) and the cursor, which is the
// position of the first entry.
func offsetPage(p *pluginv1.PageRequest) (offset, size int, err error) {
	size = int(p.GetSize())
	switch {
	case size == 0:
		size = contentPageDefault
	case size < 0 || size > contentPageMax:
		return 0, 0, status.Errorf(codes.InvalidArgument, "a page has between 1 and %d entries", contentPageMax)
	}
	if c := p.GetCursor(); c != "" {
		offset, err = strconv.Atoi(c)
		if err != nil || offset <= 0 {
			return 0, 0, status.Error(codes.InvalidArgument, "not a cursor of this list")
		}
	}
	return offset, size, nil
}

// offsetNext is the cursor of the next page; next < 0 is the last page.
func offsetNext(next int) *pluginv1.PageResponse {
	if next < 0 {
		return &pluginv1.PageResponse{}
	}
	return &pluginv1.PageResponse{NextCursor: strconv.Itoa(next)}
}

// GetElement returns an element the caller may view, in the language asked
// for when it has a translation in it; its body only with with_body and the
// right to edit.
func (s *contentService) GetElement(ctx context.Context, req *pluginv1.GetElementRequest) (*pluginv1.Element, error) {
	q, b, err := s.query(ctx, "content.read")
	if err != nil {
		return nil, err
	}
	id, err := objectID(req.GetRef(), "element", false)
	if err != nil {
		return nil, err
	}
	if req.GetRevision() != 0 {
		return nil, status.Error(codes.Unimplemented, "the wiki does not offer past revisions to plugins yet")
	}
	lang := req.GetLanguage()
	if !languageTag(lang) {
		return nil, status.Error(codes.InvalidArgument, "language: not a language tag")
	}
	res, err := b.GetElement(ctx, q, id, lang, req.GetWithBody())
	if err != nil {
		return nil, backendError(err)
	}
	return res, nil
}

// languageTag reports whether l is empty or shaped like a language tag
// ("de", "pt-BR"); whether the wiki offers it, the backend decides.
func languageTag(l string) bool {
	if len(l) > 35 {
		return false
	}
	for i, c := range l {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' && i > 0) {
			return false
		}
	}
	return true
}

// ListElements lists the elements of a category the caller may view.
func (s *contentService) ListElements(ctx context.Context, req *pluginv1.ListElementsRequest) (*pluginv1.ListElementsResponse, error) {
	q, b, err := s.query(ctx, "content.read")
	if err != nil {
		return nil, err
	}
	cat, err := objectID(req.GetCategory(), "category", false)
	if err != nil {
		return nil, err
	}
	var since time.Time
	if req.GetUpdatedSince() != nil {
		if err := req.GetUpdatedSince().CheckValid(); err != nil {
			return nil, status.Error(codes.InvalidArgument, "updated_since: not a valid moment")
		}
		since = req.GetUpdatedSince().AsTime()
	}
	types := req.GetTypes()
	if len(types) > maxTypes {
		return nil, status.Errorf(codes.InvalidArgument, "at most %d types", maxTypes)
	}
	for _, t := range types {
		if _, err := cleanText(t, maxTypeName, maxTypeName); err != nil || t == "" {
			return nil, status.Error(codes.InvalidArgument, "not a valid element type")
		}
	}
	offset, size, err := offsetPage(req.GetPage())
	if err != nil {
		return nil, err
	}
	list, next, err := b.ListElements(ctx, q, cat, req.GetRecursive(), types, since, offset, size)
	if err != nil {
		return nil, backendError(err)
	}
	return &pluginv1.ListElementsResponse{Elements: list, Page: offsetNext(next)}, nil
}

// GetCategory returns a category the caller may view.
func (s *contentService) GetCategory(ctx context.Context, req *pluginv1.GetCategoryRequest) (*pluginv1.Category, error) {
	q, b, err := s.query(ctx, "content.read")
	if err != nil {
		return nil, err
	}
	id, err := objectID(req.GetRef(), "category", false)
	if err != nil {
		return nil, err
	}
	res, err := b.GetCategory(ctx, q, id)
	if err != nil {
		return nil, backendError(err)
	}
	return res, nil
}

// ListCategories lists the categories below a parent (none: the top
// level) that the caller may view.
func (s *contentService) ListCategories(ctx context.Context, req *pluginv1.ListCategoriesRequest) (*pluginv1.ListCategoriesResponse, error) {
	q, b, err := s.query(ctx, "content.read")
	if err != nil {
		return nil, err
	}
	parent, err := objectID(req.GetParent(), "category", true)
	if err != nil {
		return nil, err
	}
	offset, size, err := offsetPage(req.GetPage())
	if err != nil {
		return nil, err
	}
	all, err := b.ListCategories(ctx, q, parent)
	if err != nil {
		return nil, backendError(err)
	}
	if offset >= len(all) {
		return &pluginv1.ListCategoriesResponse{Page: &pluginv1.PageResponse{}}, nil
	}
	end, next := offset+size, -1
	if end < len(all) {
		next = end
	} else {
		end = len(all)
	}
	return &pluginv1.ListCategoriesResponse{Categories: all[offset:end], Page: offsetNext(next)}, nil
}

// title reads a title: exactly one language, a valid text within the
// limit. It returns the language and the text.
func title(t *pluginv1.LocalizedText) (lang, text string, err error) {
	if len(t.GetText()) != 1 {
		return "", "", status.Error(codes.InvalidArgument, "the title needs exactly one language (one revision is one language)")
	}
	for l, v := range t.GetText() {
		lang, text = l, v
	}
	if lang, err = cleanText(lang, maxLang, maxLang); err != nil || lang == "" {
		return "", "", status.Error(codes.InvalidArgument, "not a valid language")
	}
	if text, err = cleanText(text, 4*maxTitle, maxTitle); err != nil {
		return "", "", err
	}
	if text == "" {
		return "", "", status.Error(codes.InvalidArgument, "the title is empty")
	}
	return lang, text, nil
}

// body checks a body: valid JSON within the limit; the element type
// checks the rest.
func body(js string) ([]byte, error) {
	if len(js) > maxBody {
		return nil, status.Errorf(codes.InvalidArgument, "the body is larger than %d bytes", maxBody)
	}
	if !json.Valid([]byte(js)) {
		return nil, status.Error(codes.InvalidArgument, "the body is not valid JSON")
	}
	return []byte(js), nil
}

// tags checks the tags: at most maxTags valid texts; the wiki
// normalizes them.
func tags(list []string) ([]string, error) {
	if len(list) > maxTags {
		return nil, status.Errorf(codes.InvalidArgument, "at most %d tags", maxTags)
	}
	out := make([]string, 0, len(list))
	for _, t := range list {
		t, err := cleanText(t, 400, 100)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, nil
}

// CreateElement creates an element for the caller, as the API does.
func (s *contentService) CreateElement(ctx context.Context, req *pluginv1.CreateElementRequest) (*pluginv1.Element, error) {
	q, b, err := s.query(ctx, "content.write")
	if err != nil {
		return nil, err
	}
	switch {
	case req.GetDraft():
		return nil, status.Error(codes.Unimplemented, "the wiki does not create drafts for plugins yet")
	case req.GetPropertiesJson() != "":
		return nil, status.Error(codes.Unimplemented, "the wiki does not set properties for plugins yet")
	}
	in := NewElement{}
	if in.Category, err = objectID(req.GetCategory(), "category", false); err != nil {
		return nil, err
	}
	if in.Type, err = cleanText(req.GetType(), maxTypeName, maxTypeName); err != nil || in.Type == "" {
		return nil, status.Error(codes.InvalidArgument, "not a valid element type")
	}
	if in.Lang, in.Title, err = title(req.GetTitle()); err != nil {
		return nil, err
	}
	if js := req.GetBodyJson(); js != "" {
		if in.Body, err = body(js); err != nil {
			return nil, err
		}
	}
	if in.Tags, err = tags(req.GetTags()); err != nil {
		return nil, err
	}
	if k := req.GetIdempotencyKey(); k != "" {
		if len(k) > maxIdemKey || !utf8.ValidString(k) || strings.ContainsFunc(k, func(r rune) bool { return unicode.IsSpace(r) || !unicode.IsPrint(r) }) {
			return nil, status.Errorf(codes.InvalidArgument, "the idempotency key has 1 to %d characters without spaces", maxIdemKey)
		}
		in.Key = k
	}
	res, err := b.CreateElement(ctx, q, in)
	if err != nil {
		return nil, backendError(err)
	}
	return res, nil
}

// UpdateElement saves a new revision for the caller, as the API does.
// Nothing is overwritten silently: base_revision must be the current one.
func (s *contentService) UpdateElement(ctx context.Context, req *pluginv1.UpdateElementRequest) (*pluginv1.Element, error) {
	q, b, err := s.query(ctx, "content.write")
	if err != nil {
		return nil, err
	}
	if req.PropertiesJson != nil {
		return nil, status.Error(codes.Unimplemented, "the wiki does not set properties for plugins yet")
	}
	in := ChangedElement{Base: req.GetBaseRevision(), SetTags: req.GetSetTags()}
	if in.ID, err = objectID(req.GetRef(), "element", false); err != nil {
		return nil, err
	}
	if in.Base <= 0 {
		return nil, status.Error(codes.InvalidArgument, "base_revision: the revision the change starts from")
	}
	if req.GetTitle() != nil {
		lang, text, err := title(req.GetTitle())
		if err != nil {
			return nil, err
		}
		in.Lang, in.Title = lang, &text
	}
	if req.BodyJson != nil {
		if in.Body, err = body(req.GetBodyJson()); err != nil {
			return nil, err
		}
	}
	switch {
	case in.SetTags:
		if in.Tags, err = tags(req.GetTags()); err != nil {
			return nil, err
		}
	case len(req.GetTags()) > 0:
		return nil, status.Error(codes.InvalidArgument, "tags change only with set_tags")
	}
	if in.Title == nil && in.Body == nil && !in.SetTags {
		return nil, status.Error(codes.InvalidArgument, "nothing to change")
	}
	if in.Comment, err = cleanText(req.GetComment(), 4*maxComment, maxComment); err != nil {
		return nil, err
	}
	res, err := b.UpdateElement(ctx, q, in)
	if err != nil {
		return nil, backendError(err)
	}
	return res, nil
}

// TrashElement moves an element to the trash for the caller; nothing is
// deleted for good.
func (s *contentService) TrashElement(ctx context.Context, req *pluginv1.TrashElementRequest) (*pluginv1.TrashElementResponse, error) {
	q, b, err := s.query(ctx, "content.write")
	if err != nil {
		return nil, err
	}
	id, err := objectID(req.GetRef(), "element", false)
	if err != nil {
		return nil, err
	}
	if err := b.TrashElement(ctx, q, id); err != nil {
		return nil, backendError(err)
	}
	return &pluginv1.TrashElementResponse{}, nil
}

// maxElementData is the most bytes of a value on an element (as the wiki
// keeps it).
const maxElementData = 32 << 10

// GetElementData reads the plugin's value of a key on an element the
// caller may view.
func (s *contentService) GetElementData(ctx context.Context, req *pluginv1.GetElementDataRequest) (*pluginv1.ElementData, error) {
	q, b, err := s.query(ctx, "content.read")
	if err != nil {
		return nil, err
	}
	id, err := objectID(req.GetElement(), "element", false)
	if err != nil {
		return nil, err
	}
	return b.GetElementData(ctx, q, id, req.GetKey())
}

// PutElementData writes the plugin's value of a key on an element the
// caller may edit.
func (s *contentService) PutElementData(ctx context.Context, req *pluginv1.PutElementDataRequest) (*pluginv1.ElementData, error) {
	q, b, err := s.query(ctx, "content.write")
	if err != nil {
		return nil, err
	}
	id, err := objectID(req.GetElement(), "element", false)
	if err != nil {
		return nil, err
	}
	if len(req.GetValueJson()) > maxElementData {
		return nil, status.Errorf(codes.InvalidArgument, "a value has at most %d bytes", maxElementData)
	}
	if req.GetBaseVersion() < 0 {
		return nil, status.Error(codes.InvalidArgument, "base_version is 0 or a version")
	}
	return b.PutElementData(ctx, q, id, req.GetKey(), req.GetValueJson(), req.GetBaseVersion())
}

// DeleteElementData removes the plugin's value of a key from an element
// the caller may edit.
func (s *contentService) DeleteElementData(ctx context.Context, req *pluginv1.DeleteElementDataRequest) (*pluginv1.DeleteElementDataResponse, error) {
	q, b, err := s.query(ctx, "content.write")
	if err != nil {
		return nil, err
	}
	id, err := objectID(req.GetElement(), "element", false)
	if err != nil {
		return nil, err
	}
	if err := b.DeleteElementData(ctx, q, id, req.GetKey()); err != nil {
		return nil, err
	}
	return &pluginv1.DeleteElementDataResponse{}, nil
}

// maxPolicyText is the most text a plugin has checked at once.
const maxPolicyText = 1 << 20

// CheckPolicies asks the content policies about content the person of the
// call wrote and the plugin keeps itself (manifest: content_kinds). The
// kind must be declared (checked by the backend); the text and the title
// are checked for their form here.
func (s *contentService) CheckPolicies(ctx context.Context, req *pluginv1.CheckPoliciesRequest) (*pluginv1.CheckPoliciesResponse, error) {
	b := s.p.spec.Content
	if b == nil {
		return nil, errNoBackend
	}
	c, err := s.p.CallerOf(ctx)
	if err != nil {
		return nil, status.Error(codes.Unauthenticated, err.Error())
	}
	if c == nil {
		return nil, status.Error(codes.FailedPrecondition, "content policies are asked with the call token of the person who wrote it")
	}
	in := PolicyCheck{AcceptWarnings: req.GetAcceptWarnings()}
	if in.Kind, err = cleanText(req.GetKind(), maxTypeName, maxTypeName); err != nil || in.Kind == "" {
		return nil, status.Error(codes.InvalidArgument, "not a valid content kind")
	}
	if len(req.GetText()) > maxPolicyText || !utf8.ValidString(req.GetText()) {
		return nil, status.Errorf(codes.InvalidArgument, "the text has at most %d bytes of UTF-8", maxPolicyText)
	}
	in.Text = req.GetText()
	if len(req.GetTitle().GetText()) > 0 {
		if in.Lang, in.Title, err = title(req.GetTitle()); err != nil {
			return nil, err
		}
	}
	if r := req.GetOverrideReason(); r != "" {
		if in.OverrideReason, err = cleanText(r, 1000, 1000); err != nil {
			return nil, err
		}
	}
	if o := req.GetObject(); o != nil {
		if in.Object, err = cleanText(o.GetKind()+"/"+o.GetId(), 200, 200); err != nil {
			return nil, err
		}
	}
	res, err := b.CheckPolicies(ctx, ContentQuery{PluginID: s.p.spec.ID, Caller: c}, in)
	if err != nil {
		return nil, backendError(err)
	}
	return res, nil
}
