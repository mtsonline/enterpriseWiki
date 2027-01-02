// Package manifest reads and checks the manifest of an SDK plugin
// (plugin.yaml, the message ewiki.plugin.v1.Manifest).
//
// The host refuses a plugin whose manifest does not pass Load: unknown
// fields, names outside the plugin's namespace, paths that leave the
// plugin's part of the API, invalid JSON schemas. The checks here are the
// ones that need nothing but the manifest; what depends on the wiki (do
// the required capabilities exist, which grants did the administrator
// confirm) is checked by the host.
package manifest

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/reflect/protoreflect"
	"gopkg.in/yaml.v3"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Limits of a manifest.
const (
	MaxBytes    = 256 << 10 // size of plugin.yaml
	maxActions  = 500
	maxEntries  = 500 // entries of any other list
	maxNameLen  = 120
	maxPathLen  = 200
	maxGrants   = 100
	maxSchemaKB = 64
)

var (
	pluginID   = regexp.MustCompile(`^[a-z][a-z0-9-]*(\.[a-z][a-z0-9-]*)+$`)
	semver     = regexp.MustCompile(`^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$`)
	nameChars  = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)
	paramName  = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	pathSeg    = regexp.MustCompile(`^([A-Za-z0-9._~-]+|\{[a-z][a-z0-9_]*\})$`)
	grantKinds = map[string]bool{
		"content.read": true, "content.write": true, "users.read": true, "groups.read": true, "roles.read": true, "emails.read": true,
		"directory.sync": true, "files.read": true, "files.write": true, "mail.send": true, "notify.send": true,
		"audit.write": true, "ai.use": true, "live.publish": true, "federation.send": true, "schedule": true,
		"workflow.run": true, "chat.request": true,
		// provider grants (concept 5.8)
		"auth.provide": true, "content.index": true, "content.inspect": true, "files.inspect": true,
		"storage.provide": true, "office.provide": true, "mail.sign": true, "audit.export": true,
		"analytics.read": true, "ai.provide": true, "federation.provide": true, "media.read": true, "mail.inbound": true,
		"mandates.use": true,
	}
	placeholder = regexp.MustCompile(`\$\{[^}]+\}`)
	methods     = map[string]bool{"GET": true, "POST": true, "PUT": true, "PATCH": true, "DELETE": true}
	// capability: a service of the host and its major version
	// ("people@1", "content.element_types@1").
	capability = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*@[1-9][0-9]{0,3}$`)
	// service: an extension service of the plugin ("ElementTypes").
	service = regexp.MustCompile(`^[A-Z][A-Za-z0-9]{0,63}$`)
)

// Load reads plugin.yaml and checks it.
func Load(raw []byte) (*pluginv1.Manifest, error) {
	if len(raw) > MaxBytes {
		return nil, fmt.Errorf("manifest: larger than %d KiB", MaxBytes>>10)
	}
	var doc any
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("manifest: %w", err)
	}
	if _, ok := doc.(map[string]any); !ok {
		return nil, errors.New("manifest: not a YAML mapping")
	}
	j, err := json.Marshal(doc)
	if err != nil {
		return nil, fmt.Errorf("manifest: %w", err)
	}
	m := &pluginv1.Manifest{}
	// unknown fields are an error: a typo must not silently drop a rule
	if err := (protojson.UnmarshalOptions{}).Unmarshal(j, m); err != nil {
		return nil, fmt.Errorf("manifest: %w", err)
	}
	if err := Check(m); err != nil {
		return nil, err
	}
	return m, nil
}

// Check checks a manifest; it returns every problem found, joined.
func Check(m *pluginv1.Manifest) error {
	c := &checker{id: m.GetId()}
	c.identity(m)
	if c.id != "" && len(c.errs) == 0 {
		c.names(m)
		c.actions(m)
		c.grants(m)
		c.capabilities(m)
		c.schemas(m.ProtoReflect(), "")
	}
	if len(c.errs) == 0 {
		return nil
	}
	if m.GetId() == "" {
		return fmt.Errorf("manifest: %w", errors.Join(c.errs...))
	}
	return fmt.Errorf("manifest of %s: %w", m.GetId(), errors.Join(c.errs...))
}

type checker struct {
	id   string
	errs []error
}

func (c *checker) fail(format string, a ...any) { c.errs = append(c.errs, fmt.Errorf(format, a...)) }

// own reports whether name lies in the plugin's namespace.
func (c *checker) own(name string) bool {
	return name == c.id || strings.HasPrefix(name, c.id+".")
}

// ValidID reports whether id is a valid plugin id (lower case words
// joined by dots, at least two, at most 64 characters).
func ValidID(id string) bool { return pluginID.MatchString(id) && len(id) <= 64 }

func (c *checker) identity(m *pluginv1.Manifest) {
	switch {
	case m.GetManifestVersion() != "1":
		c.fail("manifest_version must be \"1\"")
	case !pluginID.MatchString(c.id) || len(c.id) > 64:
		c.fail("id %q: lower case parts with dots, at least two parts", c.id)
		c.id = ""
	case c.id == "core" || strings.HasPrefix(c.id, "core."):
		c.fail("id %q: core. is reserved for the core", c.id)
		c.id = ""
	}
	if !semver.MatchString(m.GetVersion()) {
		c.fail("version %q is not a semantic version", m.GetVersion())
	}
	if m.GetName().GetText()["en"] == "" {
		c.fail("name needs an English text")
	}
	if m.GetSdk() == "" {
		c.fail("sdk: the SDK range is missing")
	}
}

// names: everything the plugin declares carries its id.
func (c *checker) names(m *pluginv1.Manifest) {
	keyed := func(what string, keys []string) {
		if len(keys) > maxEntries {
			c.fail("%s: more than %d entries", what, maxEntries)
		}
		seen := map[string]bool{}
		for _, k := range keys {
			switch {
			case len(k) > maxNameLen || !nameChars.MatchString(k):
				c.fail("%s %q: not a valid name", what, k)
			case !c.own(k):
				c.fail("%s %q: must start with %s.", what, k, c.id)
			case seen[k]:
				c.fail("%s %q: declared twice", what, k)
			}
			seen[k] = true
		}
	}
	var perms, limits, emits, kinds []string
	for _, p := range m.GetPermissions() {
		perms = append(perms, p.GetKey())
	}
	for _, l := range m.GetLimits() {
		limits = append(limits, l.GetKey())
	}
	for _, e := range m.GetEmits() {
		emits = append(emits, e.GetName())
	}
	keyed("permission", perms)
	keyed("limit", limits)
	keyed("event", emits)
	for _, k := range m.GetNotificationKinds() {
		kinds = append(kinds, k.GetKind())
		if len(k.GetLabel().GetText()) == 0 {
			c.fail("notification kind %q: a label is required (people switch it on and off by it)", k.GetKind())
		}
	}
	keyed("notification kind", kinds)
	for _, e := range m.GetEvents() {
		if t := e.GetType(); t == "" || len(t) > maxNameLen || !nameChars.MatchString(strings.TrimSuffix(t, ".*")) {
			c.fail("event subscription %q: not a valid type", t)
		}
	}
}

// capabilities: what the plugin needs of the host (requires, optional)
// and the extension services it offers (serves) are well-formed and named
// once. Whether the host offers them is the host's check.
func (c *checker) capabilities(m *pluginv1.Manifest) {
	list := func(what string, names []string, valid *regexp.Regexp, seen map[string]string) {
		if len(names) > maxEntries {
			c.fail("%s: more than %d entries", what, maxEntries)
			return
		}
		for _, n := range names {
			switch {
			case !valid.MatchString(n):
				c.fail("%s %q: not a valid name", what, n)
			case seen[n] != "":
				c.fail("%s %q: already in %s", what, n, seen[n])
			}
			seen[n] = what
		}
	}
	caps := map[string]string{}
	list("requires", m.GetRequires(), capability, caps)
	list("optional", m.GetOptional(), capability, caps)
	list("serves", m.GetServes(), service, map[string]string{})
}

// actions: ids in the namespace, paths inside the plugin's part of the API.
func (c *checker) actions(m *pluginv1.Manifest) {
	if len(m.GetActions()) > maxActions {
		c.fail("actions: more than %d", maxActions)
		return
	}
	ids, routes := map[string]bool{}, map[string]bool{}
	for _, a := range m.GetActions() {
		id := a.GetId()
		switch {
		case len(id) > maxNameLen || !nameChars.MatchString(id):
			c.fail("action %q: not a valid id", id)
		case !c.own(id):
			c.fail("action %q: must start with %s.", id, c.id)
		case ids[id]:
			c.fail("action %q: declared twice", id)
		}
		ids[id] = true
		if !methods[a.GetMethod()] {
			c.fail("action %s: method %q", id, a.GetMethod())
		}
		if err := checkPath(a.GetPath()); err != nil {
			c.fail("action %s: %v", id, err)
		}
		route := a.GetMethod() + " " + a.GetPath()
		if routes[route] {
			c.fail("action %s: route %s declared twice", id, route)
		}
		routes[route] = true
		key := a.GetPermission().GetKey()
		switch {
		case a.GetInbound() != nil:
			// another system calls it; its signature decides, never a person
			if key != "" || a.GetSignedIn() || a.GetPublic() {
				c.fail("action %s: an inbound endpoint has no permission, signed_in or public", id)
			}
		case key == "" && !a.GetSignedIn() && !a.GetPublic():
			c.fail("action %s: needs a permission, signed_in or public", id)
		case key == "core.admin":
			c.fail("action %s: core.admin is not for plugins", id)
		case key != "" && !strings.HasPrefix(key, "core.") && !c.own(key):
			c.fail("action %s: permission %q belongs neither to the core nor to %s", id, key, c.id)
		}
		if a.GetPermission().GetScope() == pluginv1.Permission_SCOPE_CATEGORY {
			if err := checkCategoryParam(a); err != nil {
				c.fail("action %s: %v", id, err)
			}
		}
		if s := a.GetSuccessStatus(); s != 0 && s != 200 && s != 201 && s != 202 && s != 204 {
			c.fail("action %s: success_status %d", id, s)
		}
		switch {
		case a.GetPermission().GetInstance():
			c.fail("action %s: permissions of instance administrators are the core's", id)
		case a.GetCli().GetBuiltin():
			c.fail("action %s: cli.builtin is the core's", id)
		case a.GetSafety().GetChanges() && (a.GetMethod() == "GET" || a.GetMethod() == "HEAD"):
			// reading methods carry no CSRF protection: a change needs
			// another method
			c.fail("action %s: a %s action cannot change anything (safety.changes)", id, a.GetMethod())
		}
	}
}

// checkCategoryParam: an action checked on a category names the parameter
// that holds the category ("<name>") or an element ("element:<name>"); it
// is a path parameter or a query parameter of the action.
func checkCategoryParam(a *pluginv1.Action) error {
	name := strings.TrimPrefix(a.GetPermission().GetCategoryParam(), "element:")
	if name == "" || !paramName.MatchString(name) {
		return fmt.Errorf("category_param %q: the name of a path or query parameter, or element:<name>", a.GetPermission().GetCategoryParam())
	}
	if strings.Contains(a.GetPath(), "{"+name+"}") {
		return nil
	}
	var q struct {
		Properties map[string]any `json:"properties"`
	}
	if json.Unmarshal([]byte(a.GetQuery().GetJson()), &q) == nil && q.Properties[name] != nil {
		return nil
	}
	return fmt.Errorf("category_param %q is neither a path nor a query parameter", name)
}

// checkPath: relative to /api/v1/x/<plugin-id>/, never leaving it.
func checkPath(p string) error {
	if p == "" || len(p) > maxPathLen || strings.HasPrefix(p, "/") || strings.HasSuffix(p, "/") {
		return fmt.Errorf("path %q: relative, not empty, without a slash at either end", p)
	}
	params := map[string]bool{}
	for _, seg := range strings.Split(p, "/") {
		if seg == "." || seg == ".." || !pathSeg.MatchString(seg) {
			return fmt.Errorf("path %q: segment %q", p, seg)
		}
		if strings.HasPrefix(seg, "{") {
			if params[seg] {
				return fmt.Errorf("path %q: parameter %s twice", p, seg)
			}
			params[seg] = true
		}
	}
	return nil
}

// grants: known kinds; net targets as host[:port].
func (c *checker) grants(m *pluginv1.Manifest) {
	if len(m.GetGrants()) > maxGrants {
		c.fail("grants: more than %d", maxGrants)
	}
	for _, g := range m.GetGrants() {
		k := g.GetKey()
		switch {
		case grantKinds[k]:
		case strings.HasPrefix(k, "net:"):
			if err := checkNetTarget(strings.TrimPrefix(k, "net:")); err != nil {
				c.fail("grant %q: %v", k, err)
			}
		case strings.HasPrefix(k, "connection:"), strings.HasPrefix(k, "ui.slot:"):
			if n := k[strings.Index(k, ":")+1:]; n == "" || len(n) > maxNameLen || !nameChars.MatchString(n) {
				c.fail("grant %q: not a valid name", k)
			}
		default:
			c.fail("grant %q: unknown", k)
		}
		if g.GetReason().GetText()["en"] == "" {
			c.fail("grant %q: the reason needs an English text", k)
		}
	}
}

// checkNetTarget checks "host" or "host:port" (no scheme, path or user).
func checkNetTarget(t string) error {
	host, port, err := net.SplitHostPort(t)
	if err != nil {
		host, port = t, "443"
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return fmt.Errorf("port %q", port)
	}
	if host == "" || len(host) > 253 || strings.ContainsAny(host, "/@:*? \t") && net.ParseIP(host) == nil {
		return fmt.Errorf("host %q", host)
	}
	return nil
}

// schemas: every embedded schema (a field "json" or "*_json") is valid
// JSON within a size limit.
func (c *checker) schemas(m protoreflect.Message, at string) {
	m.Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		name := at + string(fd.Name())
		switch {
		case fd.IsMap():
		case fd.IsList() && fd.Message() != nil:
			for i := 0; i < v.List().Len(); i++ {
				c.schemas(v.List().Get(i).Message(), fmt.Sprintf("%s[%d].", name, i))
			}
		case fd.Message() != nil:
			c.schemas(v.Message(), name+".")
		case fd.Kind() == protoreflect.StringKind && (fd.Name() == "json" || strings.HasSuffix(string(fd.Name()), "_json")):
			s := v.String()
			if strings.Contains(name, "examples[") {
				// placeholders of examples (${given.…}, ${unique}) stand for a value
				s = placeholder.ReplaceAllString(s, "0")
			}
			if len(s) > maxSchemaKB<<10 {
				c.fail("%s: larger than %d KiB", name, maxSchemaKB)
			} else if !json.Valid([]byte(s)) {
				c.fail("%s: not valid JSON", name)
			}
		}
		return true
	})
}
