//go:build linux

package sdkhost

import (
	"context"
	"slices"
	"strconv"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Limits of one call to the Content service.
const (
	contentPageDefault = 50
	contentPageMax     = 100
	maxTypes           = 20  // element types of one list
	maxTypeName        = 128 // bytes of an element type
)

// contentService is the Content service of one run of the plugin
// (capability content@1, contract host_content.proto). It answers the
// reading calls: elements and categories as the person of the call token
// may see them, with the grant content.read. The rules of who may see
// what are the wiki's, applied by the ContentBackend; what the person may
// not see answers like what does not exist. The other calls (writing,
// revisions, search, comments, data of the plugin) answer
// "unimplemented" until the wiki offers them.
type contentService struct {
	pluginv1.UnimplementedContentServer
	p *Plugin
}

// caller checks the grant content.read and finds whom the call acts for.
// Without a person (the plugin's account) nothing is found.
func (s *contentService) caller(ctx context.Context) (*Caller, ContentBackend, error) {
	b := s.p.spec.Content
	if b == nil {
		return nil, nil, errNoBackend
	}
	if !slices.Contains(s.p.spec.Granted, "content.read") {
		return nil, nil, status.Error(codes.PermissionDenied, "the administrator did not confirm the grant content.read for this plugin")
	}
	c, err := s.p.CallerOf(ctx)
	if err != nil {
		return nil, nil, status.Error(codes.Unauthenticated, err.Error())
	}
	if c == nil {
		return nil, nil, status.Error(codes.NotFound, "not found")
	}
	return c, b, nil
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

// GetElement returns an element the caller may view; its body only with
// with_body and the right to edit.
func (s *contentService) GetElement(ctx context.Context, req *pluginv1.GetElementRequest) (*pluginv1.Element, error) {
	c, b, err := s.caller(ctx)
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
	res, err := b.GetElement(ctx, c, id, req.GetWithBody())
	if err != nil {
		return nil, backendError(err)
	}
	return res, nil
}

// ListElements lists the elements of a category the caller may view.
func (s *contentService) ListElements(ctx context.Context, req *pluginv1.ListElementsRequest) (*pluginv1.ListElementsResponse, error) {
	c, b, err := s.caller(ctx)
	if err != nil {
		return nil, err
	}
	cat, err := objectID(req.GetCategory(), "category", false)
	if err != nil {
		return nil, err
	}
	if req.GetUpdatedSince() != nil {
		return nil, status.Error(codes.Unimplemented, "the wiki does not filter lists by updated_since yet; the events tell about changes")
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
	list, next, err := b.ListElements(ctx, c, cat, req.GetRecursive(), types, offset, size)
	if err != nil {
		return nil, backendError(err)
	}
	return &pluginv1.ListElementsResponse{Elements: list, Page: offsetNext(next)}, nil
}

// GetCategory returns a category the caller may view.
func (s *contentService) GetCategory(ctx context.Context, req *pluginv1.GetCategoryRequest) (*pluginv1.Category, error) {
	c, b, err := s.caller(ctx)
	if err != nil {
		return nil, err
	}
	id, err := objectID(req.GetRef(), "category", false)
	if err != nil {
		return nil, err
	}
	res, err := b.GetCategory(ctx, c, id)
	if err != nil {
		return nil, backendError(err)
	}
	return res, nil
}

// ListCategories lists the categories below a parent (none: the top
// level) that the caller may view.
func (s *contentService) ListCategories(ctx context.Context, req *pluginv1.ListCategoriesRequest) (*pluginv1.ListCategoriesResponse, error) {
	c, b, err := s.caller(ctx)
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
	all, err := b.ListCategories(ctx, c, parent)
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
