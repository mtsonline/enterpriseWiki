package sdkverify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/mtsonline/enterprisewiki/internal/actions"
	"github.com/mtsonline/enterprisewiki/internal/actions/examplerun"
	"github.com/mtsonline/enterprisewiki/internal/app"
	"github.com/mtsonline/enterprisewiki/internal/cli"
	"github.com/mtsonline/enterprisewiki/internal/sdkverify/contract"
)

// ManifestActions reads the actions of a plugin's manifest.
func ManifestActions(manifest []byte, pluginID string) ([]actions.Action, error) {
	var m struct {
		ID      string           `yaml:"id"`
		Actions []actions.Action `yaml:"actions"`
	}
	if err := yaml.Unmarshal(manifest, &m); err != nil {
		return nil, fmt.Errorf("the manifest: %w", err)
	}
	if m.ID != pluginID {
		return nil, fmt.Errorf("the manifest is of %q, not of %s", m.ID, pluginID)
	}
	for i := range m.Actions {
		m.Actions[i].Plugin = pluginID
	}
	return m.Actions, nil
}

// examplePassword is the password of the accounts of the check (in a
// database that is thrown away afterwards).
func examplePassword(name string) string { return "Example-Passw0rd!" + name }

// httpErrRe finds the status of the wiki in an error of the command line.
var httpErrRe = regexp.MustCompile(`HTTP (\d{3})`)

// maxAnswer bounds an answer the check reads.
const maxAnswer = 8 << 20

// client is a browser of the check: cookies of its own session.
type client struct {
	http *http.Client
}

func (r *runner) client() *client {
	jar, _ := cookiejar.New(nil)
	return &client{http: &http.Client{Jar: jar, Timeout: time.Minute, Transport: r.transport}}
}

// send runs one request; the answer as raw text and decoded JSON.
func (c *client) send(method, path string, body io.Reader, ctype string) (int, string, any, error) {
	req, err := http.NewRequest(method, "http://localhost"+path, body)
	if err != nil {
		return 0, "", nil, err
	}
	req.Header.Set("Content-Type", ctype)
	req.Header.Set("X-Requested-With", "ewiki")
	res, err := c.http.Do(req)
	if err != nil {
		return 0, "", nil, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, maxAnswer))
	if err != nil {
		return 0, "", nil, err
	}
	var v any
	_ = json.Unmarshal(b, &v)
	return res.StatusCode, string(b), v, nil
}

// call sends JSON and wants status want.
func (c *client) call(method, path string, in any, want int) (any, error) {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(b)
	}
	code, raw, v, err := c.send(method, path, body, "application/json")
	if err != nil {
		return nil, err
	}
	if code != want {
		return nil, fmt.Errorf("%s %s: %d %s", method, path, code, raw)
	}
	return v, nil
}

func (c *client) login(name, password string) error {
	_, err := c.call("POST", "/api/v1/auth/login", map[string]string{"username": name, "password": password}, 200)
	return err
}

// who is whom an example runs as: a browser (nil: a guest) and the
// account for --as on the command line ("": the command line on the
// server itself, without --as).
type who struct {
	cl   *client
	name string
	// server: the command line without --as, the way of critical
	// actions (safety.recent_sign_in) besides a fresh sign-in
	server bool
}

// runner runs the examples of one plugin.
type runner struct {
	a         *app.App
	transport *http.Transport
	dir       string
	admin     *client
	adminPW   string
	acts      []actions.Action
	byID      map[string]actions.Action
	seq       *atomic.Int64
	out       *who // the outsider, made once
	// ok: per action, the first request of an example that passed on
	// the API; the invalid inputs go the same way at the end
	ok map[string]okRequest
}

func newRunner(a *app.App, sock, dir, adminPW string, acts []actions.Action) *runner {
	r := &runner{a: a, dir: dir, adminPW: adminPW, acts: acts, byID: map[string]actions.Action{}, ok: map[string]okRequest{}, seq: new(atomic.Int64)}
	r.transport = &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", sock)
	}}
	// givens may name actions of the core too (a category to work in,
	// for example); the plugin's own come last and are its own
	if core, err := actions.All(); err == nil {
		for _, x := range core {
			r.byID[x.ID] = x
		}
	}
	for _, x := range acts {
		r.byID[x.ID] = x
	}
	r.admin = r.client()
	return r
}

// all checks every action of the plugin.
func (r *runner) all(ctx context.Context) *Result {
	res := &Result{Passed: true}
	add := func(c Check) {
		if c.State == Failed {
			res.Passed = false
		}
		res.Checks = append(res.Checks, c)
	}
	acts := slices.Clone(r.acts)
	sort.Slice(acts, func(i, j int) bool { return acts[i].ID < acts[j].ID })
	for _, a := range acts {
		if ctx.Err() != nil {
			res.Passed, res.Error = false, "the check was ended before it was done"
			break
		}
		if len(a.Inbound) > 0 {
			// called by another system with its signature, never by a
			// person: the host checks it (TestSDKInbound), not the examples
			add(Check{Action: a.ID, State: NotChecked, Code: contract.CodeInbound})
			continue
		}
		if len(a.Examples) == 0 {
			add(Check{Action: a.ID, State: Failed, Code: contract.CodeNoExample, Detail: "the action has no example; every action of a plugin needs one"})
			continue
		}
		for _, ex := range a.Examples {
			if len(ex.Requires) > 0 {
				add(Check{Action: a.ID, Example: ex.Name, State: NotChecked, Code: contract.CodeNeedsSystem, Detail: strings.Join(ex.Requires, ", ")})
				continue
			}
			for _, c := range r.example(a, ex) {
				add(c)
			}
		}
	}
	// after all examples, so that an input a plugin accepts changes
	// nothing an example relies on
	for _, a := range acts {
		if ctx.Err() != nil {
			break
		}
		if ok, found := r.ok[a.ID]; found {
			if c, any := r.invalid(ok); any {
				add(c)
			}
		}
	}
	return res
}

// example runs one example on the API and on the command line.
func (r *runner) example(a actions.Action, ex actions.Example) []Check {
	want := ex.Status
	if want == 0 {
		want = a.SuccessStatus
	}
	if want == 0 {
		want = 200
	}
	var out []Check
	for _, way := range []string{"api", "cli"} {
		c := Check{Action: a.ID, Example: ex.Name, Way: way, State: Passed}
		if err := r.way(way, a, ex, want); err != nil {
			c.State, c.Detail = Failed, err.Error()
			var nc notChecked
			if errors.As(err, &nc) {
				c.State, c.Code = NotChecked, contract.CodeNoUpload
			}
		}
		out = append(out, c)
	}
	return out
}

// notChecked: a way the check cannot take for this example yet.
type notChecked string

func (n notChecked) Error() string { return string(n) }

// way runs example ex of action a on one way and compares the result.
func (r *runner) way(way string, a actions.Action, ex actions.Example, want int) error {
	vars := map[string]any{}
	if ex.As == "self" { // a fresh account of its own; its givens run as it too
		p, err := r.person()
		if err != nil {
			return err
		}
		vars[selfKey] = p
	}
	if err := r.given(ex.Given, vars, 0); err != nil {
		return err
	}
	req, err := examplerun.Build(a, ex, func(s string) (string, error) { return r.fill(s, vars) })
	if err != nil {
		return err
	}
	if way == "cli" && req.Upload != nil {
		return notChecked("the command line of SDK plugins (ewiki plugin sdk call) sends no uploads yet")
	}
	w, err := r.who(a, ex, req, way == "api", vars)
	if err != nil {
		return err
	}
	critical := a.Safety != nil && a.Safety.RecentSignIn && (ex.As == "" || ex.As == "admin" || ex.As == "self")
	if critical && way == "cli" {
		// --as is no sign-in: refused; the command line on the server may
		if st, _, ok := r.do("cli", a, w, req); ok || st != 403 {
			return fmt.Errorf("the command line with --as ran a critical action: %d", st)
		}
		if ex.As == "self" {
			return nil // a change of one's own account: only the browser
		}
		w.server = true
	}
	if critical && way == "api" && w.cl == r.admin {
		if err := r.admin.login("admin", r.adminPW); err != nil { // a fresh sign-in
			return err
		}
	}
	st, body, ok := r.do(way, a, w, req)
	if (want < 300) != ok || (way == "api" && st != want) || (way == "cli" && !ok && st != want) {
		return fmt.Errorf("status %d, want %d: %s", st, want, short(body))
	}
	if _, found := r.ok[a.ID]; !found && way == "api" && ok && req.Upload == nil {
		r.ok[a.ID] = okRequest{a: a, w: w, req: req}
	}
	if ex.ExpectJSON != "" && want < 300 {
		s, err := r.fill(ex.ExpectJSON, vars)
		if err != nil {
			return err
		}
		var exp, got any
		if err := json.Unmarshal([]byte(s), &exp); err != nil {
			return fmt.Errorf("expect_json: %w", err)
		}
		_ = json.Unmarshal([]byte(body), &got)
		if !examplerun.Subset(exp, got) {
			return fmt.Errorf("the answer does not contain %s: %s", ex.ExpectJSON, short(body))
		}
	}
	// the same request by someone without the permission is refused
	if ex.As == "member" && a.Permission != nil {
		out, err := r.outsider()
		if err != nil {
			return err
		}
		if st, body, ok := r.do(way, a, out, req); ok || (st != 401 && st != 403 && st != 404) {
			return fmt.Errorf("a person without the permission was not refused: %d %s", st, short(body))
		}
	}
	return nil
}

// do runs the request on one way as w: the status, the answer and
// whether it succeeded.
func (r *runner) do(way string, a actions.Action, w who, req examplerun.Request) (int, string, bool) {
	u := req.Path
	if q := encodeQuery(req.Query); q != "" {
		u += "?" + q
	}
	if way == "api" || (w.cl == nil && !w.server) { // a guest has no command line
		cl := w.cl
		if cl == nil {
			cl = r.client()
		}
		var body io.Reader
		ctype := "application/json"
		if req.Body != "" {
			body = strings.NewReader(req.Body)
			if !json.Valid([]byte(req.Body)) {
				ctype = actions.BodyTypes[0]
				if req.Upload != nil && req.Upload.RawType != "" {
					ctype = req.Upload.RawType
				}
			}
		}
		if req.Upload != nil && req.Upload.RawType == "" {
			b, ct := req.Upload.Encode()
			body, ctype = bytes.NewReader(b), ct
		}
		st, raw, _, err := cl.send(a.Method, u, body, ctype)
		if err != nil {
			return 0, err.Error(), false
		}
		return st, raw, st < 300
	}
	// the command line of SDK plugins: ewiki plugin sdk call PLUGIN METHOD PATH
	args := []string{"plugin", "sdk", "call", a.Plugin, a.Method, strings.TrimPrefix(u, "/api/v1/x/"+a.Plugin+"/")}
	if req.Body != "" {
		args = append(args, "--json", req.Body)
	}
	if w.name != "" && !w.server {
		args = append(args, "--as", w.name)
	}
	var stdout, stderr bytes.Buffer
	code := cli.MainIO(args, strings.NewReader(""), &stdout, &stderr)
	st := 200
	if code != 0 {
		st = 0
		if ms := httpErrRe.FindAllStringSubmatch(stderr.String(), -1); ms != nil {
			_, _ = fmt.Sscan(ms[len(ms)-1][1], &st)
		}
	}
	return st, stdout.String() + stderr.String(), code == 0
}

// encodeQuery makes the query of a request ("" for none).
func encodeQuery(m map[string]string) string {
	q := url.Values{}
	for k, v := range m {
		q.Set(k, v)
	}
	return q.Encode()
}

// given runs the examples ex refers to (as administrator or the example's
// own account, through the API) and keeps their answers.
func (r *runner) given(refs []string, vars map[string]any, depth int) error {
	if depth > 8 {
		return errors.New("given: too deep")
	}
	for _, ref := range refs {
		if _, done := vars[ref]; done {
			continue
		}
		id, name, _ := strings.Cut(ref, "#")
		a, ok := r.byID[id]
		if !ok {
			return fmt.Errorf("given %s: neither the plugin nor the core has such an action", ref)
		}
		i := slices.IndexFunc(a.Examples, func(e actions.Example) bool { return e.Name == name })
		if i < 0 {
			return fmt.Errorf("given %s: no such example", ref)
		}
		ex := a.Examples[i]
		if err := r.given(ex.Given, vars, depth+1); err != nil {
			return err
		}
		req, err := examplerun.Build(a, ex, func(s string) (string, error) { return r.fill(s, vars) })
		if err != nil {
			return fmt.Errorf("given %s: %w", ref, err)
		}
		w := who{cl: r.admin, name: "admin"}
		switch ex.As {
		case "self":
			p, ok := vars[selfKey].(*person)
			if !ok {
				return fmt.Errorf("given %s runs as self: the example needs as: self", ref)
			}
			w = p.who
		case "other":
			p, err := r.other(vars)
			if err != nil {
				return err
			}
			w = p.who
		}
		st, raw, ok := r.do("api", a, w, req)
		if !ok {
			return fmt.Errorf("given %s: %d %s", ref, st, short(raw))
		}
		var v any
		_ = json.Unmarshal([]byte(raw), &v)
		if v == nil && req.Body != "" { // no answer (204): the request names what was done
			_ = json.Unmarshal([]byte(req.Body), &v)
		}
		vars[ref], vars[ref+examplerun.RawSuffix] = v, raw
	}
	return nil
}

// fill replaces the placeholders an example of a plugin may use.
func (r *runner) fill(s string, vars map[string]any) (string, error) {
	var err error
	if s, err = r.fillPerson(s, vars); err != nil {
		return "", err
	}
	if s, err = examplerun.FillGiven(s, vars); err != nil {
		return "", err
	}
	s = examplerun.FillDaysAhead(s, time.Now())
	s = examplerun.FillUnique(s, r.seq)
	if i := strings.Index(s, "${"); i >= 0 {
		return "", fmt.Errorf("a placeholder the check of plugins does not know: %s", short(s[i:]))
	}
	return s, nil
}

var personRe = regexp.MustCompile(`\$\{(self|other)\.([a-z]+)\}`)

const (
	selfKey  = "\x00self"
	otherKey = "\x00other"
)

// person is a signed-in account without permissions of its own.
type person struct {
	who
	id             int64
	name, password string
}

func (r *runner) fillPerson(s string, vars map[string]any) (string, error) {
	var first error
	out := personRe.ReplaceAllStringFunc(s, func(m string) string {
		sm := personRe.FindStringSubmatch(m)
		var p *person
		var err error
		if sm[1] == "self" {
			var ok bool
			if p, ok = vars[selfKey].(*person); !ok {
				if p, err = r.person(); err == nil {
					vars[selfKey] = p
				}
			}
		} else {
			p, err = r.other(vars)
		}
		if err != nil {
			first = errors.Join(first, err)
			return m
		}
		switch sm[2] {
		case "id":
			return fmt.Sprint(p.id)
		case "name":
			return p.name
		case "password":
			return p.password
		}
		first = errors.Join(first, fmt.Errorf("%s: id, name or password", m))
		return m
	})
	return out, first
}

func (r *runner) other(vars map[string]any) (*person, error) {
	if p, ok := vars[otherKey].(*person); ok {
		return p, nil
	}
	p, err := r.person()
	if err == nil {
		vars[otherKey] = p
	}
	return p, err
}

// user makes an account without permissions.
func (r *runner) user() (string, int64, error) {
	name := fmt.Sprintf("ex%d", r.seq.Add(1))
	if _, err := r.admin.call("POST", "/api/v1/admin/users", map[string]any{"username": name, "password": examplePassword(name), "display_name": name}, 201); err != nil {
		return "", 0, err
	}
	var id int64
	if err := r.a.DB.QueryRow(context.Background(), `SELECT id FROM users WHERE username=$1`, name).Scan(&id); err != nil {
		return "", 0, err
	}
	return name, id, nil
}

func (r *runner) person() (*person, error) {
	name, id, err := r.user()
	if err != nil {
		return nil, err
	}
	cl := r.client()
	if err := cl.login(name, examplePassword(name)); err != nil {
		return nil, err
	}
	return &person{who: who{cl: cl, name: name}, id: id, name: name, password: examplePassword(name)}, nil
}

// outsider is one signed-in account without any permission for the
// whole check.
func (r *runner) outsider() (who, error) {
	if r.out == nil {
		p, err := r.person()
		if err != nil {
			return who{}, err
		}
		r.out = &p.who
	}
	return *r.out, nil
}

// who is the person an example runs as. A member gets exactly the
// permission of the action.
func (r *runner) who(a actions.Action, ex actions.Example, req examplerun.Request, login bool, vars map[string]any) (who, error) {
	switch ex.As {
	case "", "admin":
		return who{cl: r.admin, name: "admin"}, nil
	case "guest":
		return who{}, nil
	case "self":
		return vars[selfKey].(*person).who, nil
	case "other":
		p, err := r.other(vars)
		if err != nil {
			return who{}, err
		}
		return p.who, nil
	case "outsider":
		return r.outsider()
	case "member":
	default:
		return who{}, fmt.Errorf("as %q: admin, member, outsider, guest, self or other", ex.As)
	}
	name, uid, err := r.user()
	if err != nil {
		return who{}, err
	}
	if p := a.Permission; p != nil {
		switch p.Scope {
		case "SCOPE_CATEGORY":
			v, isElement, err := examplerun.CategoryValue(a, req)
			if err != nil {
				return who{}, err
			}
			var cat int64
			if _, err := fmt.Sscan(v, &cat); err != nil {
				return who{}, fmt.Errorf("category parameter %q", v)
			}
			if isElement {
				// acl: the check's own wiki; the category of the example's element
				if err := r.a.DB.QueryRow(context.Background(), `SELECT category_id FROM elements WHERE id=$1`, cat).Scan(&cat); err != nil {
					return who{}, fmt.Errorf("element %d: %w", cat, err)
				}
			}
			rule := map[string]any{"subject_type": "user", "subject_id": uid, "permissions": 1, "actions": []string{p.Key}}
			if _, err := r.admin.call("POST", fmt.Sprintf("/api/v1/categories/%d/acl", cat), rule, 201); err != nil {
				return who{}, err
			}
		default:
			v, err := r.admin.call("POST", "/api/v1/admin/roles", map[string]any{"name": "role " + name, "permissions": []string{p.Key}}, 201)
			if err != nil {
				return who{}, err
			}
			m, _ := v.(map[string]any)
			role, ok := m["id"].(float64)
			if !ok {
				return who{}, fmt.Errorf("a role without id: %v", v)
			}
			if _, err := r.admin.call("PUT", fmt.Sprintf("/api/v1/admin/users/%d", uid), map[string]any{"roles": []int64{int64(role)}}, 200); err != nil {
				return who{}, err
			}
		}
	}
	cl := r.client()
	if login {
		if err := cl.login(name, examplePassword(name)); err != nil { // after the grants: the session carries them
			return who{}, err
		}
	}
	return who{cl: cl, name: name}, nil
}

// short keeps a detail readable.
func short(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 300 {
		return s[:300] + "…"
	}
	return s
}
