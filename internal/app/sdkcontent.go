package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// sdkContent answers the SDK plugins' calls to the Content service
// with exactly the rules of the API for the person of the call token (an
// API key's limits and --as hold, because the call token carries the
// identity of the request):
//
//   - an element as GET /api/v1/elements/{id} shows it (content.GetElement):
//     view right, its body only with the right to edit, a view logged
//     when the administrator logs views;
//   - the elements of a category as the lists of the wiki show them
//     (content.ListIn with sources): the category must be visible, then
//     only the elements the person may view, without hidden ones;
//   - categories as GET /api/v1/categories/{id} and GET /api/v1/categories
//     show them;
//   - creating, saving and moving to the trash through the same functions
//     as the API (rights, checks of the element type, limits, audit and
//     what follows in one transaction); the audit entries name the plugin
//     (via plugin:<id>) and keep the person as the actor.
//
// Without a person (the plugin's account) nothing is found. What the
// caller may not see answers like what does not exist.
type sdkContent struct{ in *Instance }

// errNothing is the answer for whatever the caller may not see.
var errNothing = status.Error(codes.NotFound, "not found")

// as returns the site of the call and a context that acts for its person
// on that site, with the audit entries naming the plugin; ok is false for
// the plugin's account or an unknown site.
func (b sdkContent) as(ctx context.Context, q sdkhost.ContentQuery) (*App, context.Context, bool) {
	if q.Caller == nil {
		return nil, nil, false
	}
	p, ok := q.Caller.Identity.(*identity.Principal)
	a := b.in.Site(q.Caller.Site)
	if !ok || p == nil || a == nil {
		return nil, nil, false
	}
	ctx = audit.ThroughPlugin(identity.With(identity.WithScope(identity.WithSite(ctx, a.Site), a.Scope), p), q.PluginID)
	return a, ctx, true
}

// contentError turns the wiki's answers into gRPC codes; a refusal (401,
// 403) is "not found" too, so a plugin learns nothing about content its
// caller may not see.
func contentError(err error) error {
	code, _, msg := apperr.Status(err)
	switch code {
	case http.StatusNotFound, http.StatusUnauthorized, http.StatusForbidden:
		return errNothing
	case http.StatusTooManyRequests:
		return status.Error(codes.ResourceExhausted, msg)
	case http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity:
		return status.Error(codes.InvalidArgument, msg)
	case http.StatusConflict:
		return status.Error(codes.Aborted, "conflict: "+msg)
	}
	return err
}

func elementRef(id int64) *pluginv1.ObjectRef {
	return &pluginv1.ObjectRef{Kind: "element", Id: strconv.FormatInt(id, 10)}
}

func categoryRef(id int64) *pluginv1.ObjectRef {
	return &pluginv1.ObjectRef{Kind: "category", Id: strconv.FormatInt(id, 10)}
}

// GetElement returns an element as the API shows it to the caller, in lang
// (a language of the wiki; empty for its default language) or, without a
// translation in it, in its original language.
func (b sdkContent) GetElement(ctx context.Context, q sdkhost.ContentQuery, id int64, lang string, withBody bool) (*pluginv1.Element, error) {
	a, ctx, ok := b.as(ctx, q)
	if !ok {
		return nil, errNothing
	}
	if lang != "" && !a.Content.ValidLang(lang) {
		return nil, status.Error(codes.InvalidArgument, "language: not a language of the wiki")
	}
	v, err := a.Content.GetElement(ctx, id, lang, withBody)
	if err != nil {
		return nil, contentError(err)
	}
	if a.Config.Get().Audit.LogViews {
		_ = audit.Log(ctx, a.DB, "element.view", "element", id, nil, map[string]string{"lang": v.ShownLang})
	}
	out := element(v)
	if v.TypeFieldsPlugin != "" && v.TypeFieldsPlugin == q.PluginID { // only the plugin of the type
		out.TypeFieldsJson = string(v.TypeFields)
	}
	// the properties the person may see (core.properties), as the page
	// shows them; only for one element (a list would ask once per element)
	props, err := a.Content.ReadFieldValues(ctx, v.ID, v.CategoryID, v.Type, v.ShownLang)
	if err != nil {
		return nil, contentError(err)
	}
	if len(props) > 0 {
		raw, err := json.Marshal(props)
		if err != nil {
			return nil, err
		}
		out.PropertiesJson = string(raw)
	}
	return out, nil
}

// element converts an element as the API shows it to the caller.
func element(v *content.ElementView) *pluginv1.Element {
	out := &pluginv1.Element{Ref: elementRef(v.ID), Type: v.Type, Category: categoryRef(v.CategoryID),
		Title: &pluginv1.LocalizedText{Text: map[string]string{v.ShownLang: v.Title}}, Html: v.HTML,
		Tags: v.Tags, Revision: int64(v.Rev), CreatedAt: timestamppb.New(v.CreatedAt), UpdatedAt: timestamppb.New(v.UpdatedAt),
		Path: v.URL, Language: v.ShownLang}
	if v.Body != nil {
		out.BodyJson = string(v.Body)
	}
	for _, t := range v.Translations {
		if t.Status != "missing" { // only the versions there are
			out.Translations = append(out.Translations, &pluginv1.Translation{Language: t.Lang, Status: t.Status})
		}
	}
	if v.UpdatedByID != nil { // only for readers who may open the person
		out.UpdatedBy = &pluginv1.PersonRef{Id: *v.UpdatedByID, DisplayName: v.UpdatedBy}
	}
	return out
}

// ListElements lists the elements of a visible category that the caller
// may view, in the order of the category (position).
func (b sdkContent) ListElements(ctx context.Context, q sdkhost.ContentQuery, category int64, recursive bool, types []string, since time.Time, offset, size int) ([]*pluginv1.Element, int, error) {
	a, ctx, ok := b.as(ctx, q)
	if !ok {
		return nil, -1, errNothing
	}
	if _, err := a.Content.GetCategory(ctx, category); err != nil {
		return nil, -1, contentError(err)
	}
	set, err := a.Content.ResolveSources(ctx, []content.Source{{Kind: "category", ID: category, Sub: recursive}})
	if err != nil {
		return nil, -1, contentError(err)
	}
	if len(types) > 0 {
		narrow := make([]content.Source, 0, len(types))
		for _, t := range types {
			narrow = append(narrow, content.Source{Kind: "type", Type: t})
		}
		x, err := a.Content.ResolveNarrowingAny(ctx, narrow)
		if err != nil {
			return nil, -1, contentError(err)
		}
		set.And = append(set.And, x)
	}
	if set.Empty() {
		return []*pluginv1.Element{}, -1, nil
	}
	o := content.ListOptions{Sources: set, Order: "position", Limit: size, Offset: offset}
	if !since.IsZero() {
		o.Order, o.UpdatedAfter = "updated", since // what changed after it, the newest change first
	}
	list, total, err := a.Content.ListIn(ctx, o)
	if err != nil {
		return nil, -1, contentError(err)
	}
	out := make([]*pluginv1.Element, 0, len(list))
	for _, e := range list {
		el := &pluginv1.Element{Ref: elementRef(e.ID), Type: e.Type, Category: categoryRef(e.CategoryID),
			Title: &pluginv1.LocalizedText{Text: map[string]string{e.Lang: e.Title}}, Tags: e.Tags,
			CreatedAt: timestamppb.New(e.CreatedAt), UpdatedAt: timestamppb.New(e.UpdatedAt), Language: e.Lang, Summary: e.Summary}
		out = append(out, el)
	}
	next := -1
	if n := offset + len(list); len(list) > 0 && n < total {
		next = n
	}
	return out, next, nil
}

// category converts a category of the wiki; top-level categories are
// spaces.
func category(c content.Category) *pluginv1.Category {
	out := &pluginv1.Category{Ref: categoryRef(c.ID), Title: &pluginv1.LocalizedText{Text: c.Titles}, Path: c.URL}
	if c.ParentID != nil {
		out.Parent = categoryRef(*c.ParentID)
	} else {
		out.Space, out.Key = true, c.Slug
	}
	return out
}

// GetCategory returns a category as the API shows it to the caller.
func (b sdkContent) GetCategory(ctx context.Context, q sdkhost.ContentQuery, id int64) (*pluginv1.Category, error) {
	a, ctx, ok := b.as(ctx, q)
	if !ok {
		return nil, errNothing
	}
	x, err := a.Content.GetCategory(ctx, id)
	if err != nil {
		return nil, contentError(err)
	}
	return category(*x), nil
}

// ListCategories lists the visible categories below parent (0: the top
// level), as the navigation of the wiki shows them.
func (b sdkContent) ListCategories(ctx context.Context, q sdkhost.ContentQuery, parent int64) ([]*pluginv1.Category, error) {
	a, ctx, ok := b.as(ctx, q)
	if !ok {
		return nil, errNothing
	}
	list, err := a.Content.Children(ctx, parent)
	if err != nil {
		return nil, contentError(err)
	}
	out := make([]*pluginv1.Category, 0, len(list))
	for _, x := range list {
		out = append(out, category(x))
	}
	return out, nil
}

// CreateElement creates an element as POST /api/v1/elements does: the
// right to create in the category, the element type's checks and limits,
// the audit entry (naming the plugin) and what follows, in one
// transaction. A repeated key returns the element created first.
func (b sdkContent) CreateElement(ctx context.Context, q sdkhost.ContentQuery, in sdkhost.NewElement) (*pluginv1.Element, error) {
	a, ctx, ok := b.as(ctx, q)
	if !ok {
		return nil, errNothing
	}
	input := content.ElementInput{CategoryID: in.Category, Type: in.Type, Lang: in.Lang, Title: in.Title, Body: in.Body, Tags: in.Tags}
	if in.Key != "" {
		input.Once = &content.CreateKey{Scope: "plugin:" + q.PluginID, Key: in.Key}
	}
	v, err := a.Content.CreateElement(ctx, input)
	if err != nil {
		return nil, contentError(err)
	}
	return element(v), nil
}

// UpdateElement saves a new revision as PUT /api/v1/elements/{id} does:
// the right to edit, the revision the change starts from (a conflict
// otherwise), the element type's checks, the audit entry naming the
// plugin. What the request leaves out keeps its value.
func (b sdkContent) UpdateElement(ctx context.Context, q sdkhost.ContentQuery, in sdkhost.ChangedElement) (*pluginv1.Element, error) {
	a, ctx, ok := b.as(ctx, q)
	if !ok {
		return nil, errNothing
	}
	// the current title and body of the language, for what stays
	e, _, title, body, err := a.Content.LatestRevision(ctx, in.ID, in.Lang)
	if err != nil {
		return nil, contentError(err)
	}
	base := int(in.Base)
	save := content.SaveInput{Lang: in.Lang, Title: title, Body: body, Comment: in.Comment, BaseRev: &base}
	if in.Title != nil {
		save.Title = *in.Title
	}
	if in.Body != nil {
		save.Body = in.Body
	}
	if in.SetTags {
		save.Tags = append([]string{}, in.Tags...) // empty, not nil: no tags
	}
	if save.Lang == "" {
		save.Lang = e.OriginalLang
	}
	v, err := a.Content.SaveElement(ctx, in.ID, save)
	if err != nil {
		return nil, contentError(err)
	}
	return element(v), nil
}

// TrashElement moves an element to the trash as DELETE
// /api/v1/elements/{id} does, with its rights and audit entry.
func (b sdkContent) TrashElement(ctx context.Context, q sdkhost.ContentQuery, id int64) error {
	a, ctx, ok := b.as(ctx, q)
	if !ok {
		return errNothing
	}
	if err := a.Content.DeleteElement(ctx, id); err != nil {
		return contentError(err)
	}
	return nil
}

// elementData converts a plugin's value on an element.
func elementData(id int64, key string, v *content.PluginValue) *pluginv1.ElementData {
	return &pluginv1.ElementData{Element: elementRef(id), Key: key, ValueJson: string(v.Value), Version: v.Version}
}

// GetElementData reads the plugin's value of key on an element the caller
// may view (content.GetPluginValue).
func (b sdkContent) GetElementData(ctx context.Context, q sdkhost.ContentQuery, id int64, key string) (*pluginv1.ElementData, error) {
	a, ctx, ok := b.as(ctx, q)
	if !ok {
		return nil, errNothing
	}
	v, err := a.Content.GetPluginValue(ctx, q.PluginID, id, key)
	if err != nil {
		return nil, contentError(err)
	}
	return elementData(id, key, v), nil
}

// PutElementData writes the plugin's value of key on an element the
// caller may edit, checked against the key's schema, with an audit entry
// naming the plugin (content.PutPluginValue). The demo visitor, whose
// account all visitors share, changes nothing.
func (b sdkContent) PutElementData(ctx context.Context, q sdkhost.ContentQuery, id int64, key, valueJSON string, base int64) (*pluginv1.ElementData, error) {
	a, ctx, ok := b.as(ctx, q)
	if !ok {
		return nil, errNothing
	}
	if p, _ := q.Caller.Identity.(*identity.Principal); p.DemoVisitor {
		return nil, status.Error(codes.PermissionDenied, "the demo account cannot change this")
	}
	v, err := a.Content.PutPluginValue(ctx, q.PluginID, id, key, []byte(valueJSON), base)
	if err != nil {
		return nil, contentError(err)
	}
	return elementData(id, key, v), nil
}

// DeleteElementData removes the plugin's value of key from an element the
// caller may edit (content.DeletePluginValue).
func (b sdkContent) DeleteElementData(ctx context.Context, q sdkhost.ContentQuery, id int64, key string) error {
	a, ctx, ok := b.as(ctx, q)
	if !ok {
		return errNothing
	}
	if p, _ := q.Caller.Identity.(*identity.Principal); p.DemoVisitor {
		return status.Error(codes.PermissionDenied, "the demo account cannot change this")
	}
	if err := a.Content.DeletePluginValue(ctx, q.PluginID, id, key); err != nil {
		return contentError(err)
	}
	return nil
}

// CheckPolicies asks the content policies about content of a declared
// content kind of the plugin (manifest: content_kinds), with the rights
// and the decision of the person who wrote it, as for a page or a comment.
// The answer says whether the plugin may store it; an accepted warning or
// an override goes into the audit log now, named after the kind and the
// plugin's object.
func (b sdkContent) CheckPolicies(ctx context.Context, q sdkhost.ContentQuery, in sdkhost.PolicyCheck) (*pluginv1.CheckPoliciesResponse, error) {
	a, ctx, ok := b.as(ctx, q)
	if !ok {
		return nil, errNothing
	}
	kind := q.PluginID + "." + in.Kind
	declared := false
	if a.Instance != nil && a.Instance.SDK != nil {
		for _, k := range a.Instance.SDK.ContentKinds() {
			declared = declared || k.ID() == kind
		}
	}
	if !declared {
		return nil, apperr.BadRequest("the plugin declares no content kind %q (manifest: content_kinds)", in.Kind)
	}
	body, _ := json.Marshal(map[string]string{"text": in.Text})
	check := content.PolicyCheck{Kind: content.PolicyKindPlugin, Type: kind, Lang: in.Lang, Title: in.Title, Body: body}
	dctx := content.WithPolicyDecision(ctx, content.PolicyDecision{AcceptWarnings: in.AcceptWarnings, OverrideReason: in.OverrideReason})
	note, err := a.Content.CheckPolicies(dctx, check)
	if err == nil {
		if err := note.LogPluginContent(ctx, a.DB, kind, in.Object); err != nil {
			return nil, err
		}
		return &pluginv1.CheckPoliciesResponse{Result: pluginv1.CheckPoliciesResponse_RESULT_ALLOW}, nil
	}
	var ae *apperr.Error
	if !content.IsPolicyStop(err) || !errors.As(err, &ae) {
		return nil, contentError(err)
	}
	var detail struct {
		Findings []content.PolicyFinding `json:"findings"`
	}
	_ = json.Unmarshal([]byte(ae.Detail), &detail)
	res := &pluginv1.CheckPoliciesResponse{Result: pluginv1.CheckPoliciesResponse_RESULT_WARN}
	if ae.Code == "policy_refused" {
		res.Result = pluginv1.CheckPoliciesResponse_RESULT_REFUSE
	}
	for _, f := range detail.Findings {
		res.Findings = append(res.Findings, &pluginv1.CheckPoliciesResponse_Finding{Plugin: f.Plugin, Policy: f.Policy,
			Label: &pluginv1.LocalizedText{Text: f.Labels}, Refuse: f.Refuse, Failed: f.Failed, Messages: f.Messages})
	}
	return res, nil
}
