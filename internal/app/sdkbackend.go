package app

import (
	"context"
	"encoding/json"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/perm"
	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// sdkBackend answers the SDK plugins' calls to the Host service. The host
// (internal/sdkhost) has checked the session, the call token, the
// namespace of the keys and the limits before.
type sdkBackend struct{ in *Instance }

// errNotYet: the wiki does not offer this to SDK plugins yet; the plugin
// learns it plainly instead of getting a made-up answer.
var errNotYet = status.Error(codes.Unimplemented, "the wiki does not offer this to SDK plugins yet")

// CheckPermissions answers for exactly the identity of the request the
// call token belongs to (an API key's limits and --as hold). The plugin
// account has no permissions yet: every check is "no", never admin.
// Permissions on a category or element are not answered yet ("no").
func (sdkBackend) CheckPermissions(_ context.Context, q sdkhost.PermissionQuery) ([]bool, error) {
	out := make([]bool, len(q.Checks))
	if q.Caller == nil {
		return out, nil
	}
	p, ok := q.Caller.Identity.(*identity.Principal)
	if !ok || p == nil {
		return out, nil
	}
	for i, c := range q.Checks {
		if c.GetObject() != nil {
			continue
		}
		if d, known := perm.Lookup(c.GetKey()); known && d.Scope == perm.Global {
			out[i] = perm.HasP(p, c.GetKey())
		}
	}
	return out, nil
}

// Settings returns the plugin's own settings (plugin_settings.<id>, with
// secrets: they leave the wiki only to this plugin) and its limits. The
// host asks only for the calling plugin's id. Instances of providers and
// settings per site come later.
func (b sdkBackend) Settings(_ context.Context, pluginID, instance, site string) (string, map[string]int64, error) {
	if instance != "" || site != "" {
		return "", nil, errNotYet
	}
	c := b.in.Config.Get()
	settings := c.Settings[pluginID]
	if settings == nil {
		settings = map[string]any{}
	}
	raw, err := json.Marshal(settings)
	if err != nil {
		return "", nil, err
	}
	return string(raw), b.in.SDK.Limits(pluginID, c.Limits), nil
}

func (sdkBackend) License(context.Context, string) (*pluginv1.GetLicenseResponse, error) {
	return nil, errNotYet
}

func (sdkBackend) Status(context.Context) (*pluginv1.StatusResponse, error) {
	return nil, errNotYet
}

func (sdkBackend) Translate(context.Context, string, string, []*pluginv1.TranslateKey) ([]string, error) {
	return nil, errNotYet
}
