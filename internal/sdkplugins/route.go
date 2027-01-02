package sdkplugins

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// The host answers a request to /api/v1/x/<plugin-id>/… only for an
// action the plugin declared in its manifest, and checks it against the
// action's schemas before the plugin sees it (concept 5.3): invalid input
// gets 400 from the host and never reaches the plugin.

// ErrNoAction: the plugin declares no action for the method and path.
var ErrNoAction = errors.New("the plugin has no such action")

// ErrNotRunning: the action exists, but its plugin does not run (it
// could not start, or crashed too often and was switched off).
var ErrNotRunning = errors.New("the plugin does not run")

// action is a declared action, ready to match and check requests.
type action struct {
	def               *pluginv1.Action
	segs              []string // literal segments, or "{name}" for a parameter
	path, query, body *jsonschema.Schema
	files             []fileSpec // properties of the body that take a file (files.go)
}

// compileActions prepares the actions of a manifest.
func compileActions(mf *pluginv1.Manifest) ([]*action, error) {
	var out []*action
	for _, a := range mf.GetActions() {
		c := &action{def: a, segs: strings.Split(a.GetPath(), "/")}
		var err error
		if c.path, err = compileSchema(a.GetPathParams().GetJson()); err != nil {
			return nil, fmt.Errorf("action %s: path_params: %w", a.GetId(), err)
		}
		if c.query, err = compileSchema(a.GetQuery().GetJson()); err != nil {
			return nil, fmt.Errorf("action %s: query: %w", a.GetId(), err)
		}
		if c.body, err = compileSchema(a.GetBody().GetJson()); err != nil {
			return nil, fmt.Errorf("action %s: body: %w", a.GetId(), err)
		}
		if c.files, err = compileFiles(a.GetBody().GetJson()); err != nil {
			return nil, fmt.Errorf("action %s: body: %w", a.GetId(), err)
		}
		out = append(out, c)
	}
	return out, nil
}

// compileSchema compiles a JSON schema; nil for none. References to other
// documents are refused (the schema must stand alone, nothing is loaded).
func compileSchema(text string) (*jsonschema.Schema, error) {
	if strings.TrimSpace(text) == "" {
		return nil, nil
	}
	doc, err := jsonschema.UnmarshalJSON(strings.NewReader(text))
	if err != nil {
		return nil, err
	}
	c := jsonschema.NewCompiler()
	c.UseLoader(refuseLoader{})
	if err := c.AddResource("plugin:schema.json", doc); err != nil {
		return nil, err
	}
	return c.Compile("plugin:schema.json")
}

// refuseLoader loads nothing: a schema cannot make the host fetch a URL
// or read a file.
type refuseLoader struct{}

func (refuseLoader) Load(u string) (any, error) {
	return nil, fmt.Errorf("schema references are not loaded: %s", u)
}

// match returns the path parameters if the action has this path.
func (a *action) match(segs []string) (map[string]string, bool) {
	if len(segs) != len(a.segs) {
		return nil, false
	}
	params := map[string]string{}
	for i, s := range a.segs {
		if name, ok := strings.CutPrefix(s, "{"); ok {
			if segs[i] == "" {
				return nil, false
			}
			params[strings.TrimSuffix(name, "}")] = segs[i]
			continue
		}
		if s != segs[i] {
			return nil, false
		}
	}
	return params, true
}

// Match is a request matched to a declared action.
type Match struct {
	Action     *pluginv1.Action
	PathParams map[string]string
	act        *action
	entry      *entry
}

// Find matches method and path (below /api/v1/x/<plugin-id>/, already
// unescaped by the server) to an action of a configured plugin. A plugin
// this process has not started yet is started now and waited for (the
// server starts all at once; a command of the CLI starts only the one it
// calls).
func (m *Manager) Find(ctx context.Context, pluginID, method, path string) (*Match, error) {
	mt := m.lookup(pluginID, method, path)
	if mt == nil {
		return nil, ErrNoAction
	}
	m.mu.Lock()
	m.startLocked(mt.entry)
	m.mu.Unlock()
	if err := m.WaitRunning(ctx, pluginID); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNotRunning, err)
	}
	return mt, nil
}

// Action is the action of the plugin that method and path go to (nil:
// none), without starting the plugin.
func (m *Manager) Action(pluginID, method, path string) *pluginv1.Action {
	if mt := m.lookup(pluginID, method, path); mt != nil {
		return mt.Action
	}
	return nil
}

// lookup matches a request to an action of the manifest (nil: none);
// matching needs no running plugin.
func (m *Manager) lookup(pluginID, method, path string) *Match {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	var e *entry
	for _, x := range m.entries {
		if x.info.ID == pluginID && x.info.Error == "" {
			e = x
		}
	}
	m.mu.Unlock()
	if e == nil {
		return nil
	}
	segs := strings.Split(path, "/")
	for _, a := range e.actions {
		if a.def.GetMethod() != method {
			continue
		}
		if params, ok := a.match(segs); ok {
			return &Match{Action: a.def, PathParams: params, act: a, entry: e}
		}
	}
	return nil
}

// IsInbound reports whether a request goes to an inbound endpoint of an
// SDK plugin: then no session, key or CSRF header counts, only the
// signature the endpoint checks (internal/server/api_sdkinbound.go).
func (m *Manager) IsInbound(pluginID, method, path string) bool {
	mt := m.lookup(pluginID, method, path)
	return mt != nil && mt.Action.GetInbound() != nil
}

// Scope is what the permission of the action is checked on: nothing (a
// global permission), a category or an element, with its id from the
// request (path or query parameter, see the manifest's category_param).
// An id that is not a positive number is an error (400).
func (mt *Match) Scope(query url.Values) (kind string, id int64, err error) {
	p := mt.Action.GetPermission()
	if p.GetScope() != pluginv1.Permission_SCOPE_CATEGORY {
		return "", 0, nil
	}
	kind, name := "category", p.GetCategoryParam()
	if n, ok := strings.CutPrefix(name, "element:"); ok {
		kind, name = "element", n
	}
	v, ok := mt.PathParams[name]
	if !ok {
		// exactly one value: the plugin must see the id the host checked
		if len(query[name]) != 1 {
			return "", 0, fmt.Errorf("%s: exactly one value", name)
		}
		v = query[name][0]
	}
	id, err = strconv.ParseInt(v, 10, 64)
	if err != nil || id <= 0 {
		return "", 0, fmt.Errorf("%s: not the id of a %s", name, kind)
	}
	return kind, id, nil
}

// Check checks the path parameters, the query and the body against the
// action's schemas. Path and query values are strings; a query parameter
// given more than once is refused. A body is only accepted where the
// action declares one; to an action without a body, {} and null count as
// none.
func (mt *Match) Check(query url.Values, body []byte) error {
	params := map[string]any{}
	for k, v := range mt.PathParams {
		params[k] = v
	}
	if mt.act.path != nil {
		if err := mt.act.path.Validate(params); err != nil {
			return fmt.Errorf("path: %w", err)
		}
	}
	q := map[string]any{}
	for k, v := range query {
		if len(v) != 1 {
			return fmt.Errorf("query: %s more than once", k)
		}
		q[k] = v[0]
	}
	switch {
	case mt.act.query != nil:
		if err := mt.act.query.Validate(q); err != nil {
			return fmt.Errorf("query: %w", err)
		}
	case len(q) > 0:
		return errors.New("query: the action takes no query parameters")
	}
	t := bytes.TrimSpace(body)
	if len(t) == 0 {
		if mt.act.body != nil {
			return errors.New("body: missing")
		}
		return nil
	}
	// clients send {} (or null) for "no body" to an action that takes none
	if mt.act.body == nil && (string(t) == "{}" || string(t) == "null") {
		return nil
	}
	if mt.act.body == nil {
		return errors.New("body: the action takes none")
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("body: not JSON: %w", err)
	}
	if err := mt.act.body.Validate(doc); err != nil {
		return fmt.Errorf("body: %w", err)
	}
	return nil
}
