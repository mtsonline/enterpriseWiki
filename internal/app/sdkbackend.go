package app

import (
	"context"
	"encoding/json"
	"maps"
	"strconv"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/i18n"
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
// call token belongs to (an API key's limits and --as hold): it tells the
// plugin what the person may, and does nothing itself. Without a call
// token it answers for the plugin's own account, which has no permissions
// of the wiki (only the grants the administrator confirmed, which the
// plugin knows from its manifest): every check is "no", never admin.
// A check with an object asks on that category or element of the
// request's site; what the person cannot see is "no".
func (b sdkBackend) CheckPermissions(ctx context.Context, q sdkhost.PermissionQuery) ([]bool, error) {
	out := make([]bool, len(q.Checks))
	if q.Caller == nil {
		return out, nil
	}
	p, ok := q.Caller.Identity.(*identity.Principal)
	if !ok || p == nil {
		return out, nil
	}
	for i, c := range q.Checks {
		key := c.GetKey()
		if o := c.GetObject(); o != nil {
			out[i] = b.onObject(ctx, p, q.Caller.Site, o, key)
			continue
		}
		if d, known := perm.Lookup(key); known && d.Scope == perm.Global {
			out[i] = perm.HasP(p, key)
		}
	}
	return out, nil
}

// onObject checks a category permission on a category or element of the
// site.
func (b sdkBackend) onObject(ctx context.Context, p *identity.Principal, site string, o *pluginv1.ObjectRef, key string) bool {
	a := b.in.Site(site)
	id, err := strconv.ParseInt(o.GetId(), 10, 64)
	if a == nil || err != nil || id <= 0 || !acl.CategoryKey(key) {
		return false
	}
	switch o.GetKind() {
	case "category":
		return a.ACL.Can(ctx, p, id, acl.View) && a.ACL.CanKey(ctx, p, id, key)
	case "element":
		pctx := identity.With(ctx, p)
		cat, err := a.Content.ElementCategory(pctx, id, acl.View)
		if err != nil {
			return false
		}
		if d, _ := perm.Lookup(key); d.Instance != "" {
			// a permission of instances: on this instance of that type only
			inst, err := a.Content.Instance(pctx, id)
			return err == nil && inst.Type == d.Instance && a.ACL.CanInstance(ctx, p, inst, key)
		}
		return a.ACL.CanElementKey(ctx, p, id, cat, key)
	}
	return false
}

// Settings returns the plugin's own settings (plugin_settings.<id>, with
// secrets: they leave the wiki only to this plugin) and its limits. The
// host asks only for the calling plugin's id. A plugin with settings per
// site (manifest: settings_per_site) gets those of the site it names
// (what the site does not set, it has from the main site); for the
// others the main site's apply on every site. Instances of providers come
// later.
func (b sdkBackend) Settings(_ context.Context, pluginID, instance, site string) (string, map[string]int64, error) {
	if instance != "" {
		return "", nil, errNotYet
	}
	c := b.in.Config.Get()
	limits := b.in.SDK.Limits(pluginID, c.Limits) // instance settings: the same on every site
	if site != "" && site != "main" && b.in.SDK.PerSite(pluginID) {
		a := b.in.Site(site)
		if a == nil {
			return "", nil, status.Errorf(codes.NotFound, "the site %s is not open", site)
		}
		c = a.Config.Get()
	}
	settings := c.Settings[pluginID]
	if settings == nil {
		settings = map[string]any{}
	}
	raw, err := json.Marshal(settings)
	if err != nil {
		return "", nil, err
	}
	return string(raw), limits, nil
}

func (sdkBackend) License(context.Context, string) (*pluginv1.GetLicenseResponse, error) {
	return nil, errNotYet
}

func (sdkBackend) Status(context.Context) (*pluginv1.StatusResponse, error) {
	return nil, errNotYet
}

// Translate gives texts in language for a plugin's message (an e-mail, a
// chat message): its own keys from the texts it brings (manifest:
// languages), every other key from the UI texts of the site of the call
// (the core's and the core plugins', as the site translated them; never
// another SDK plugin's). A key without a text comes back as itself, like
// in the interface. count selects the plural form.
func (b sdkBackend) Translate(ctx context.Context, pluginID, site, language string, keys []*pluginv1.TranslateKey) ([]string, error) {
	if site == "" {
		site = "main"
	}
	a := b.in.Site(site)
	if a == nil {
		return nil, status.Errorf(codes.NotFound, "the site %s is not open", site)
	}
	var own map[string]string
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		params := maps.Clone(k.GetParams())
		if k.Count != nil {
			if params == nil {
				params = map[string]string{}
			}
			params["count"] = strconv.FormatInt(k.GetCount(), 10)
		}
		if strings.HasPrefix(k.GetKey(), pluginID+".") {
			if own == nil {
				own = b.in.SDK.Texts(pluginID, language)
			}
			out = append(out, i18n.Format(own, language, k.GetKey(), params))
			continue
		}
		out = append(out, a.I18n.T(ctx, language, k.GetKey(), params))
	}
	return out, nil
}
