//go:build linux

package sdkhost

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// GrantMandates lets a plugin act later for a person, for exactly what the
// person started in the plugin (confirmed at the installation).
const GrantMandates = "mandates.use"

var (
	uuidRe = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	siteRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,30}$`)
)

// mandatesService is the Mandates service of one run of the plugin
// (capability mandates@1, contract host_mandates.proto).
type mandatesService struct {
	pluginv1.UnimplementedMandatesServer
	p *Plugin
}

// NewMandate is a checked CreateMandate request.
type NewMandate struct {
	Purpose  string
	NotAfter time.Time
	Uses     int
	Label    map[string]string
}

// MandatesBackend keeps the mandates of plugins in the wiki: creating one
// for the person of a call, using it (a call of that person, checked
// again: the plugin's own mandate, the purpose, the end, the uses left,
// not revoked, the person active) and revoking it. Every step is audited.
type MandatesBackend interface {
	CreateMandate(ctx context.Context, q ContentQuery, in NewMandate) (*pluginv1.Mandate, error)
	UseMandate(ctx context.Context, pluginID, site, id, purpose string) (Call, int, error)
	RevokeMandate(ctx context.Context, pluginID, site, id string) error
}

// granted checks the grant and the backend.
func (s *mandatesService) granted() (MandatesBackend, error) {
	b := s.p.spec.Mandates
	if b == nil {
		return nil, errNoBackend
	}
	if !slices.Contains(s.p.spec.Granted, GrantMandates) {
		return nil, status.Errorf(codes.PermissionDenied, "the administrator did not confirm the grant %s for this plugin", GrantMandates)
	}
	return b, nil
}

// mandateText is a purpose or label: 1 to 200 characters on one line.
func mandateText(s string) bool {
	n := utf8.RuneCountInString(s)
	return n >= 1 && n <= 200 && utf8.ValidString(s) && !strings.ContainsFunc(s, unicode.IsControl)
}

// CreateMandate: only with the call token of a person.
func (s *mandatesService) CreateMandate(ctx context.Context, req *pluginv1.CreateMandateRequest) (*pluginv1.Mandate, error) {
	b, err := s.granted()
	if err != nil {
		return nil, err
	}
	c, err := s.p.CallerOf(ctx)
	if err != nil {
		return nil, status.Error(codes.Unauthenticated, err.Error())
	}
	if c == nil || c.Principal.GetKind() != pluginv1.Principal_KIND_PERSON {
		return nil, status.Error(codes.FailedPrecondition, "a mandate comes only from a call of the person")
	}
	uses := int(req.GetUses())
	if uses == 0 {
		uses = 1
	}
	label := req.GetLabel().GetText()
	switch {
	case !mandateText(req.GetPurpose()):
		return nil, status.Error(codes.InvalidArgument, "purpose: 1 to 200 characters on one line")
	case uses < 1 || uses > 100:
		return nil, status.Error(codes.InvalidArgument, "uses: 1 to 100")
	case req.GetNotAfter() == nil || !req.GetNotAfter().AsTime().After(time.Now()):
		return nil, status.Error(codes.InvalidArgument, "not_after: a moment in the future")
	case len(label) == 0 || len(label) > 20:
		return nil, status.Error(codes.InvalidArgument, "label: a text the person sees, per language")
	}
	for lang, t := range label {
		if !languageID.MatchString(lang) || !mandateText(t) {
			return nil, status.Error(codes.InvalidArgument, "label: 1 to 200 characters on one line per language")
		}
	}
	return b.CreateMandate(ctx, ContentQuery{PluginID: s.p.spec.ID, Caller: c},
		NewMandate{Purpose: req.GetPurpose(), NotAfter: req.GetNotAfter().AsTime(), Uses: uses, Label: label})
}

// UseMandate gives a call context of the person of a mandate.
func (s *mandatesService) UseMandate(ctx context.Context, req *pluginv1.UseMandateRequest) (*pluginv1.UseMandateResponse, error) {
	b, err := s.granted()
	if err != nil {
		return nil, err
	}
	site, err := s.site(ctx, req.GetSite())
	if err != nil {
		return nil, err
	}
	if !mandateText(req.GetPurpose()) || !uuidRe.MatchString(req.GetId()) {
		return nil, status.Error(codes.NotFound, "no such mandate")
	}
	call, left, err := b.UseMandate(ctx, s.p.spec.ID, site, req.GetId(), req.GetPurpose())
	if err != nil {
		return nil, err
	}
	expires := time.Now().Add(s.p.spec.Limits.CallTokenTTL)
	// not withdrawn after a call: it ends on its own (the plugin works with
	// it in its own job)
	tok, _, err := s.p.newCallTokenUntil(call, expires)
	if err != nil {
		return nil, err
	}
	return &pluginv1.UseMandateResponse{UsesLeft: int32(min(left, 100)), Context: &pluginv1.CallContext{RequestId: call.RequestID, // #nosec G115 -- at most 100
		Principal: call.Principal, CallToken: tok, Site: call.Site, SiteUrl: call.SiteURL, Language: call.Language, Deadline: timestamppb.New(expires)}}, nil
}

// RevokeMandate takes a mandate of the plugin back.
func (s *mandatesService) RevokeMandate(ctx context.Context, req *pluginv1.RevokeMandateRequest) (*pluginv1.RevokeMandateResponse, error) {
	b, err := s.granted()
	if err != nil {
		return nil, err
	}
	site, err := s.site(ctx, req.GetSite())
	if err != nil {
		return nil, err
	}
	if !uuidRe.MatchString(req.GetId()) {
		return nil, status.Error(codes.NotFound, "no such mandate")
	}
	if err := b.RevokeMandate(ctx, s.p.spec.ID, site, req.GetId()); err != nil {
		return nil, err
	}
	return &pluginv1.RevokeMandateResponse{}, nil
}

// site is the site a mandate is used on: the one named, else that of the
// call; a call of a person names only its own site.
func (s *mandatesService) site(ctx context.Context, named string) (string, error) {
	c, err := s.p.CallerOf(ctx)
	if err != nil {
		return "", status.Error(codes.Unauthenticated, err.Error())
	}
	switch {
	case c != nil && named != "" && named != c.Site:
		return "", status.Error(codes.PermissionDenied, "a call acts on its own site only")
	case named != "":
		if !siteRe.MatchString(named) {
			return "", status.Error(codes.InvalidArgument, "site: the name of a site")
		}
		return named, nil
	case c != nil && c.Site != "":
		return c.Site, nil
	}
	return "", status.Error(codes.InvalidArgument, "site: name the site (a job runs per site)")
}
