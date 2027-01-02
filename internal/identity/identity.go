// Package identity defines the authenticated principal that flows through
// every request (HTTP, API key, SSH token or CLI).
package identity

import (
	"context"
	"slices"
	"time"
)

// Principal is the caller of an operation. A nil *Principal is a guest.
type Principal struct {
	UserID   int64  `json:"id"`
	Username string `json:"username"`
	// Alias is the optional wiki user name (sign-in with it is possible).
	Alias       string `json:"alias,omitempty"`
	AliasSource string `json:"alias_source,omitempty"`
	Provider    string `json:"provider"`
	DisplayName string `json:"display_name"`
	Email       string `json:"email"`
	Language    string `json:"language"`
	// TimeZone is the time zone the person chose (IANA name); empty for
	// the time zone of the wiki
	TimeZone string `json:"time_zone"`
	// Prefs are personal settings of the user interface (e.g. editor).
	Prefs   map[string]string `json:"prefs"`
	Groups  []int64           `json:"groups"`
	Roles   []int64           `json:"roles"`
	IsAdmin bool              `json:"is_admin"`
	// InstanceAdmin manages sites, users, groups, roles and the license
	// (instance_admins or administrator of the site "main"); such users
	// are administrators on every site.
	InstanceAdmin bool `json:"instance_admin"`
	// DemoVisitor is the visitor account of the demo (users.demo_visitor):
	// known to all, so the server refuses changes to the account itself
	// (server/demovisitor.go).
	DemoVisitor bool `json:"demo_visitor,omitempty"`
	// Perms are the global permissions (from roles and the defaults for
	// signed-in users); see package perm. Administrators have all.
	Perms []string `json:"permissions"`
	// Via is how the caller authenticated: session, apikey, ssh, feed, cli
	// (the local superuser), cli-as (local CLI acting as a user via --as;
	// carries exactly that user's rights, never more) or demo (the demo
	// content created in-process with the rights of the administrator).
	Via string `json:"via"`
	// SignedIn is when the session was created (Via "session"): some
	// changes need a recent sign-in (e.g. adding a passkey).
	SignedIn time.Time `json:"-"`
	// API key restrictions (Via == "apikey").
	KeyPerms      int   `json:"-"`
	KeyCategory   int64 `json:"-"`
	KeyAllowAdmin bool  `json:"-"`
	// KeyID is the key; KeyRate its own limit of requests per second
	// (0: none). KeyRateOwn: the limit was granted by an administrator and
	// is a budget of its own; otherwise the key also counts for the account.
	KeyID      int64 `json:"-"`
	KeyRate    int   `json:"-"`
	KeyRateOwn bool  `json:"-"`
	// Ceiling is a second person whose rights cap this one's: the caller
	// acts as itself (its account, its name in the audit), but may only
	// what both may. A workflow step that runs as the person who started
	// the case is capped by the workflow's author, so a workflow never
	// lends its author the rights of whoever starts it (security review
	// T1). Made by Capped; the permission checks (perm, acl, media) hold
	// for both.
	Ceiling *Principal `json:"-"`
}

// Capped returns a copy of p that may only what top may as well (see
// Ceiling). The simple marks (administrator, instance administrator, the
// global permissions) are narrowed at once; the rights on categories,
// elements and files are checked for both where they are computed.
func Capped(p, top *Principal) *Principal {
	if p == nil || top == nil {
		return nil
	}
	c := *p
	switch {
	case p.IsAdmin && top.IsAdmin:
	case p.IsAdmin: // an administrator has every permission: top's are the rest
		c.Perms = slices.Clone(top.Perms)
	case top.IsAdmin:
	default:
		c.Perms = nil
		for _, k := range p.Perms {
			if slices.Contains(top.Perms, k) {
				c.Perms = append(c.Perms, k)
			}
		}
	}
	c.IsAdmin = p.IsAdmin && top.IsAdmin
	c.InstanceAdmin = p.InstanceAdmin && top.InstanceAdmin
	c.Ceiling = top
	return &c
}

// Handle returns the unique login handle name@provider.
func (p *Principal) Handle() string {
	if p == nil {
		return "guest"
	}
	if p.IsCLI() {
		return "cli"
	}
	return p.Username + "@" + p.Provider
}

// ID returns the user id or 0 for guests / the CLI.
func (p *Principal) ID() int64 {
	if p == nil {
		return 0
	}
	return p.UserID
}

// Admin reports whether the principal may perform administrative actions.
// API keys only carry admin rights when created with allow_admin.
func (p *Principal) Admin() bool {
	if p == nil || !p.IsAdmin || (p.Ceiling != nil && !p.Ceiling.Admin()) {
		return false
	}
	if p.Via == "apikey" && !p.KeyAllowAdmin {
		return false
	}
	return true
}

// IsCLI reports whether p is the local command line superuser. A user
// impersonated with --as (Via "cli-as") is not.
func (p *Principal) IsCLI() bool {
	return p != nil && p.Via == "cli" && p.UserID == 0
}

// ViaKey reports whether p signed in with a key (API, feed, office or
// plugin key), not as the person: such a caller never manages the account
// (security review N15, R1).
func (p *Principal) ViaKey() bool {
	if p == nil {
		return false
	}
	switch p.Via {
	case "apikey", "feed", "office", "plugin":
		return true
	}
	return false
}

// KeyMayWrite reports whether a key may change the person's own everyday
// data (notifications, inbox, watches, consent): only an API key that may
// edit (permission bit 2, acl.Edit). Feed, office and plugin keys may not.
// A caller without a key may.
func (p *Principal) KeyMayWrite() bool {
	if !p.ViaKey() {
		return true
	}
	return p.Via == "apikey" && p.KeyPerms&2 != 0
}

// InProcess reports whether p was created by the local CLI (superuser or
// --as USER); such requests never pass through HTTP authentication.
func (p *Principal) InProcess() bool {
	return p != nil && (p.IsCLI() || p.Via == "cli-as" || p.Via == "demo")
}

// CLI returns the principal used by local command line invocations
// (whoever can run the binary as the service user is a superadmin).
func CLI() *Principal {
	return &Principal{Username: "cli", Provider: "local", DisplayName: "Command line", IsAdmin: true, InstanceAdmin: true, Via: "cli"}
}

// Instance reports whether the principal may change data shared by all
// sites (API keys need allow_admin).
func (p *Principal) Instance() bool {
	return p != nil && p.InstanceAdmin && p.Admin()
}

type ctxKey struct{}

// With stores p in ctx.
func With(ctx context.Context, p *Principal) context.Context {
	return context.WithValue(ctx, ctxKey{}, p)
}

// From returns the principal stored in ctx (nil for guests).
func From(ctx context.Context) *Principal {
	p, _ := ctx.Value(ctxKey{}).(*Principal)
	return p
}

type siteKey struct{}

// WithSite stores the site a request or job belongs to.
func WithSite(ctx context.Context, site string) context.Context {
	return context.WithValue(ctx, siteKey{}, site)
}

// Site returns the site of ctx ("main" if none is set).
func Site(ctx context.Context) string {
	if s, ok := ctx.Value(siteKey{}).(string); ok && s != "" {
		return s
	}
	return "main"
}
