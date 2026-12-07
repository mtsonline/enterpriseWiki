//go:build linux

package sdkhost

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Backend is the wiki's side of the Host service. The host has checked a
// call before it reaches the backend: the session of the process, the
// call token, the namespaces and the limits below. What only the wiki
// knows stays the backend's duty, above all the rule of the rights: a
// call for a person gets the intersection of the person's rights and the
// rights confirmed for the plugin (like --as), a call without a person the
// rights of the plugin account plugin:<id>, never more.
type Backend interface {
	CheckPermissions(ctx context.Context, q PermissionQuery) ([]bool, error)
	// Settings returns the plugin's settings as JSON and its limits.
	Settings(ctx context.Context, pluginID, instance, site string) (string, map[string]int64, error)
	License(ctx context.Context, pluginID string) (*pluginv1.GetLicenseResponse, error)
	Status(ctx context.Context) (*pluginv1.StatusResponse, error)
	// Translate returns one text per key, in the same order.
	Translate(ctx context.Context, pluginID, language string, keys []*pluginv1.TranslateKey) ([]string, error)
}

// PermissionQuery asks for permissions on behalf of a plugin.
type PermissionQuery struct {
	PluginID string
	// Person is the person of the call token; nil means the plugin
	// account.
	Person *pluginv1.Principal
	Site   string
	Checks []*pluginv1.CheckPermissionRequest
}

// Limits of one call to the Host service; they protect the wiki from a
// plugin that asks too much at once.
const (
	maxChecks     = 500 // permissions in one CheckPermissions
	maxKeyLength  = 200 // bytes of a permission or translation key
	maxTranslate  = 200 // keys in one Translate
	maxParams     = 20  // parameters of one translation key
	maxParamBytes = 1000
)

var (
	instanceID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
	languageID = regexp.MustCompile(`^[A-Za-z]{2,8}(-[A-Za-z0-9]{1,8}){0,3}$`)
	keyChars   = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]*$`)
)

// errNoBackend answers every call while the wiki offers no backend.
var errNoBackend = status.Error(codes.Unimplemented, "the wiki does not offer this yet")

// caller finds whom a call acts for; an invalid call token is refused and
// never falls back to the plugin account.
func (s *hostService) caller(ctx context.Context) (*pluginv1.Principal, string, error) {
	person, site, _, err := s.p.CallerOf(ctx)
	if err != nil {
		return nil, "", status.Error(codes.Unauthenticated, err.Error())
	}
	return person, site, nil
}

// checkPermissionKey allows the core's permissions and the plugin's own:
// a plugin cannot ask about another plugin's permissions.
func checkPermissionKey(pluginID, key string) error {
	switch {
	case len(key) > maxKeyLength || !keyChars.MatchString(key):
		return fmt.Errorf("permission %q is not a valid key", key)
	case strings.HasPrefix(key, "core."), strings.HasPrefix(key, pluginID+"."):
		return nil
	}
	return fmt.Errorf("permission %q belongs neither to the core nor to %s", key, pluginID)
}

// backendError keeps the wiki's internal errors from the plugin: it gets
// a gRPC status the backend chose, or "internal".
func backendError(err error) error {
	if _, ok := status.FromError(err); ok {
		return err
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return status.FromContextError(err).Err()
	}
	return status.Error(codes.Internal, "the wiki could not answer")
}

// CheckPermission answers for the person of the call token, without one
// for the plugin account.
func (s *hostService) CheckPermission(ctx context.Context, req *pluginv1.CheckPermissionRequest) (*pluginv1.CheckPermissionResponse, error) {
	res, err := s.CheckPermissions(ctx, &pluginv1.CheckPermissionsRequest{Checks: []*pluginv1.CheckPermissionRequest{req}})
	if err != nil {
		return nil, err
	}
	return &pluginv1.CheckPermissionResponse{Allowed: res.GetAllowed()[0]}, nil
}

// CheckPermissions answers several checks at once, in the same order.
func (s *hostService) CheckPermissions(ctx context.Context, req *pluginv1.CheckPermissionsRequest) (*pluginv1.CheckPermissionsResponse, error) {
	b := s.p.spec.Backend
	if b == nil {
		return nil, errNoBackend
	}
	checks := req.GetChecks()
	if len(checks) == 0 || len(checks) > maxChecks {
		return nil, status.Errorf(codes.InvalidArgument, "between 1 and %d checks at once", maxChecks)
	}
	for _, c := range checks {
		if err := checkPermissionKey(s.p.spec.ID, c.GetKey()); err != nil {
			return nil, status.Error(codes.InvalidArgument, err.Error())
		}
	}
	person, site, err := s.caller(ctx)
	if err != nil {
		return nil, err
	}
	allowed, err := b.CheckPermissions(ctx, PermissionQuery{PluginID: s.p.spec.ID, Person: person, Site: site, Checks: checks})
	if err != nil {
		return nil, backendError(err)
	}
	if len(allowed) != len(checks) {
		// A wrong count would shift answers to other checks: refuse all.
		return nil, status.Error(codes.Internal, "the wiki could not answer")
	}
	return &pluginv1.CheckPermissionsResponse{Allowed: allowed}, nil
}

// GetSettings returns the plugin's own settings, never another plugin's.
func (s *hostService) GetSettings(ctx context.Context, req *pluginv1.GetSettingsRequest) (*pluginv1.GetSettingsResponse, error) {
	b := s.p.spec.Backend
	if b == nil {
		return nil, errNoBackend
	}
	for _, v := range []string{req.GetInstance(), req.GetSite()} {
		if v != "" && !instanceID.MatchString(v) {
			return nil, status.Errorf(codes.InvalidArgument, "%q is not a valid name", v)
		}
	}
	if _, _, err := s.caller(ctx); err != nil {
		return nil, err
	}
	js, limits, err := b.Settings(ctx, s.p.spec.ID, req.GetInstance(), req.GetSite())
	if err != nil {
		return nil, backendError(err)
	}
	return &pluginv1.GetSettingsResponse{SettingsJson: js, Limits: limits}, nil
}

// GetLicense reports the license status for display; it never locks.
func (s *hostService) GetLicense(ctx context.Context, _ *pluginv1.GetLicenseRequest) (*pluginv1.GetLicenseResponse, error) {
	b := s.p.spec.Backend
	if b == nil {
		return nil, errNoBackend
	}
	if _, _, err := s.caller(ctx); err != nil {
		return nil, err
	}
	res, err := b.License(ctx, s.p.spec.ID)
	if err != nil {
		return nil, backendError(err)
	}
	return res, nil
}

// Status says what the wiki has set up.
func (s *hostService) Status(ctx context.Context, _ *pluginv1.StatusRequest) (*pluginv1.StatusResponse, error) {
	b := s.p.spec.Backend
	if b == nil {
		return nil, errNoBackend
	}
	if _, _, err := s.caller(ctx); err != nil {
		return nil, err
	}
	res, err := b.Status(ctx)
	if err != nil {
		return nil, backendError(err)
	}
	return res, nil
}

// Translate translates the wiki's UI keys, within limits.
func (s *hostService) Translate(ctx context.Context, req *pluginv1.TranslateRequest) (*pluginv1.TranslateResponse, error) {
	b := s.p.spec.Backend
	if b == nil {
		return nil, errNoBackend
	}
	keys := req.GetKeys()
	switch {
	case !languageID.MatchString(req.GetLanguage()):
		return nil, status.Errorf(codes.InvalidArgument, "%q is not a language", req.GetLanguage())
	case len(keys) == 0 || len(keys) > maxTranslate:
		return nil, status.Errorf(codes.InvalidArgument, "between 1 and %d keys at once", maxTranslate)
	}
	for _, k := range keys {
		if len(k.GetKey()) > maxKeyLength || !keyChars.MatchString(k.GetKey()) {
			return nil, status.Errorf(codes.InvalidArgument, "%q is not a valid key", k.GetKey())
		}
		if len(k.GetParams()) > maxParams {
			return nil, status.Errorf(codes.InvalidArgument, "at most %d parameters per key", maxParams)
		}
		for n, v := range k.GetParams() {
			if len(n)+len(v) > maxParamBytes {
				return nil, status.Errorf(codes.InvalidArgument, "parameter %q is too long", n)
			}
		}
	}
	if _, _, err := s.caller(ctx); err != nil {
		return nil, err
	}
	texts, err := b.Translate(ctx, s.p.spec.ID, req.GetLanguage(), keys)
	if err != nil {
		return nil, backendError(err)
	}
	if len(texts) != len(keys) {
		return nil, status.Error(codes.Internal, "the wiki could not answer")
	}
	return &pluginv1.TranslateResponse{Texts: texts}, nil
}
