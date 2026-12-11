package server_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"testing"
)

// filesFake is a Nextcloud for the tests: Login Flow v2, WebDAV of one
// person ("alice") with an app password, and the removal of the app
// password. Basic authentication is checked on every WebDAV request.
type filesFake struct {
	srv     *httptest.Server
	mu      sync.Mutex
	granted bool              // the person signed in (Login Flow)
	appPW   string            // valid app password ("" after removal)
	files   map[string][]byte // path -> content; folders end with "/"
	other   bool              // answer the poll with another server
}

const ncLogin = "alice"

func (f *filesFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case r.URL.Path == "/status.php":
		_, _ = w.Write([]byte(`{"installed":true,"maintenance":false,"versionstring":"32.0.1"}`))
	case r.URL.Path == "/index.php/login/v2" && r.Method == http.MethodPost:
		_ = json.NewEncoder(w).Encode(map[string]any{"login": f.srv.URL + "/login/v2/flow/abc",
			"poll": map[string]string{"token": "poll-token-for-the-tests", "endpoint": f.srv.URL + "/login/v2/poll"}})
	case r.URL.Path == "/login/v2/poll" && r.Method == http.MethodPost:
		_ = r.ParseForm()
		if r.PostForm.Get("token") != "poll-token-for-the-tests" || !f.granted {
			http.NotFound(w, r)
			return
		}
		f.appPW = "app-password-for-the-tests-0123456789"
		server := f.srv.URL
		if f.other {
			server = "https://cloud.example.com"
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"server": server, "loginName": ncLogin, "appPassword": f.appPW})
	case r.URL.Path == "/ocs/v2.php/core/apppassword" && r.Method == http.MethodDelete:
		if u, p, ok := r.BasicAuth(); ok && u == ncLogin && p == f.appPW && f.appPW != "" {
			f.appPW = ""
		}
		w.WriteHeader(http.StatusOK)
	case strings.HasPrefix(r.URL.Path, "/remote.php/dav/files/"+ncLogin+"/") || r.URL.Path == "/remote.php/dav/files/"+ncLogin:
		if u, p, ok := r.BasicAuth(); !ok || u != ncLogin || p != f.appPW || f.appPW == "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		f.dav(w, r, "/"+strings.Trim(strings.TrimPrefix(r.URL.Path, "/remote.php/dav/files/"+ncLogin), "/"))
	default:
		http.NotFound(w, r)
	}
}

func (f *filesFake) dav(w http.ResponseWriter, r *http.Request, p string) {
	base := "/remote.php/dav/files/" + ncLogin
	switch r.Method {
	case "PROPFIND":
		dir := strings.TrimSuffix(p, "/") + "/"
		if _, ok := f.files[dir]; !ok && p != "/" {
			http.NotFound(w, r)
			return
		}
		var b strings.Builder
		b.WriteString(`<?xml version="1.0"?><d:multistatus xmlns:d="DAV:">`)
		b.WriteString(`<d:response><d:href>` + base + strings.TrimSuffix(dir, "/") + `/</d:href><d:propstat><d:prop><d:resourcetype><d:collection/></d:resourcetype></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>`)
		for name, data := range f.files {
			rest, ok := strings.CutPrefix(name, dir)
			if !ok || rest == "" || strings.Contains(strings.TrimSuffix(rest, "/"), "/") {
				continue
			}
			href := base + strings.ReplaceAll(name, " ", "%20")
			if strings.HasSuffix(name, "/") {
				b.WriteString(`<d:response><d:href>` + href + `</d:href><d:propstat><d:prop><d:resourcetype><d:collection/></d:resourcetype></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>`)
			} else {
				b.WriteString(fmt.Sprintf(`<d:response><d:href>%s</d:href><d:propstat><d:prop><d:resourcetype/><d:getcontentlength>%d</d:getcontentlength><d:getcontenttype>image/png</d:getcontenttype></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>`, href, len(data)))
			}
		}
		b.WriteString(`</d:multistatus>`)
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = w.Write([]byte(b.String()))
	case http.MethodGet:
		data, ok := f.files[p]
		if !ok || strings.HasSuffix(p, "/") {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(data)
	case http.MethodPut:
		if _, ok := f.files[p]; ok && r.Header.Get("If-None-Match") == "*" {
			w.WriteHeader(http.StatusPreconditionFailed)
			return
		}
		dir := p[:strings.LastIndex(p, "/")+1]
		if _, ok := f.files[dir]; !ok && dir != "/" {
			w.WriteHeader(http.StatusConflict)
			return
		}
		data, _ := io.ReadAll(r.Body)
		f.files[p] = data
		w.WriteHeader(http.StatusCreated)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

// TestStorageNextcloud: connecting with Login Flow v2 (app password sealed,
// addresses only of the configured server), browsing, taking a file into
// the media library with the checks of an upload, saving a medium (only if
// it may be downloaded, never overwriting), and ending the connection
// (the app password is removed in Nextcloud too).
func TestStorageNextcloud(t *testing.T) {
	if os.Getenv("EWIKI_TEST_DATABASE_URL") == "" {
		t.Skip("needs EWIKI_TEST_DATABASE_URL")
	}
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	png := testPNG(6, 4)
	fake := &filesFake{files: map[string][]byte{"/Photos/": nil, "/Photos/my photo.png": png, "/notes.txt": []byte("hello")}}
	fake.srv = httptest.NewServer(fake)
	defer fake.srv.Close()

	var rea, ben struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "rea", "password": "Passw0rd!Passw0rd"}, &rea, 201)
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "ben", "password": "Passw0rd!Passw0rd"}, &ben, 201)
	u := e.client()
	u.login("rea", "Passw0rd!Passw0rd")
	b := e.client()
	b.login("ben", "Passw0rd!Passw0rd")
	const base = "/api/v1/x/storage.nextcloud"

	// not set up
	u.must("POST", base+"/me/connect", nil, nil, 409)
	u.must("GET", base+"/files", nil, nil, 409)
	u.must("POST", base+"/test", nil, nil, 403)

	// http only when allowed on purpose
	set := func(m map[string]any) {
		admin.must("PUT", "/api/v1/admin/settings", map[string]any{"plugin_settings": map[string]any{"storage.nextcloud": m}}, nil, 200)
	}
	set(map[string]any{"url": fake.srv.URL})
	admin.must("POST", base+"/test", nil, nil, 400)
	set(map[string]any{"url": fake.srv.URL, "insecure_http": true})
	var ver map[string]string
	admin.must("POST", base+"/test", nil, &ver, 200)
	if ver["version"] != "32.0.1" {
		t.Fatalf("test: %v", ver)
	}

	// connect: sign-in address of this server; finish waits for the sign-in
	var acc struct {
		Configured bool   `json:"configured"`
		Connected  bool   `json:"connected"`
		LoginName  string `json:"login_name"`
	}
	u.must("GET", base+"/me", nil, &acc, 200)
	if !acc.Configured || acc.Connected {
		t.Fatalf("me before: %+v", acc)
	}
	u.must("GET", base+"/files", nil, nil, 409)
	u.must("POST", base+"/me/connect/finish", nil, nil, 404) // nothing started
	var start map[string]string
	u.must("POST", base+"/me/connect", nil, &start, 201)
	if start["login_url"] != fake.srv.URL+"/login/v2/flow/abc" {
		t.Fatalf("connect: %v", start)
	}
	var fin map[string]bool
	u.must("POST", base+"/me/connect/finish", nil, &fin, 202)
	b.must("POST", base+"/me/connect/finish", nil, nil, 404) // ben's own flow, not rea's

	// a sign-in that names another server is refused
	fake.mu.Lock()
	fake.granted, fake.other = true, true
	fake.mu.Unlock()
	u.must("POST", base+"/me/connect/finish", nil, nil, 409)
	fake.mu.Lock()
	fake.other = false
	fake.mu.Unlock()
	u.must("POST", base+"/me/connect/finish", nil, &fin, 200)
	if !fin["connected"] {
		t.Fatalf("finish: %v", fin)
	}
	u.must("GET", base+"/me", nil, &acc, 200)
	if !acc.Connected || acc.LoginName != ncLogin {
		t.Fatalf("me after: %+v", acc)
	}
	// the token of the flow is gone once the connection stands
	var flows int
	if err := e.app.DB.QueryRow(context.Background(), `SELECT count(*) FROM plugin_storage_nextcloud_flows`).Scan(&flows); err != nil || flows != 0 {
		t.Fatalf("flow left: %d %v", flows, err)
	}

	// browse: folders first; paths stay inside the person's files
	var ls struct {
		Path    string `json:"path"`
		Entries []struct {
			Name   string `json:"name"`
			Path   string `json:"path"`
			Folder bool   `json:"folder"`
			Size   int64  `json:"size"`
		} `json:"entries"`
	}
	u.must("GET", base+"/files", nil, &ls, 200)
	if ls.Path != "/" || len(ls.Entries) != 2 || !ls.Entries[0].Folder || ls.Entries[0].Path != "/Photos" || ls.Entries[1].Name != "notes.txt" {
		t.Fatalf("list /: %+v", ls)
	}
	u.must("GET", base+"/files?path=/Photos", nil, &ls, 200)
	if len(ls.Entries) != 1 || ls.Entries[0].Path != "/Photos/my photo.png" || ls.Entries[0].Size != int64(len(png)) {
		t.Fatalf("list /Photos: %+v", ls)
	}
	for _, bad := range []string{"/../bob", "Photos", "/Photos/%00", "/a\\b"} {
		u.must("GET", base+"/files?path="+strings.ReplaceAll(bad, "\\", "%5C"), nil, nil, 400)
	}
	u.must("GET", base+"/files?path=/missing", nil, nil, 404)
	b.must("GET", base+"/files", nil, nil, 409) // ben has not connected

	// take a file: rights of the category apply
	var folder struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Media"}, "hidden": true}, &folder, 201)
	u.must("POST", base+"/import", map[string]any{"path": "/Photos/my photo.png", "category_id": folder.ID}, nil, 404) // a hidden category of others is unknown
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", folder.ID), map[string]any{"subject_type": "user", "subject_id": rea.ID, "permissions": 1 | 2 | 4, "actions": filing}, nil, 201)
	u.must("POST", base+"/import", map[string]any{"path": "/../x.png", "category_id": folder.ID}, nil, 400)
	u.must("POST", base+"/import", map[string]any{"path": "/Photos/none.png", "category_id": folder.ID}, nil, 404)
	var md mediumResp
	u.must("POST", base+"/import", map[string]any{"path": "/Photos/my photo.png", "category_id": folder.ID, "title": "Photo", "alt": "A photo"}, &md, 201)
	if md.ID == 0 || md.Width != 6 || md.Height != 4 {
		t.Fatalf("import: %+v", md)
	}

	// save: never overwrite; only what may be downloaded
	var saved map[string]string
	u.must("POST", base+"/export", map[string]any{"media_id": md.ID, "folder": "/Photos"}, nil, 409) // its source is there
	u.must("POST", base+"/export", map[string]any{"media_id": md.ID, "folder": "/"}, &saved, 201)
	name := saved["path"]
	if name != "/my photo.png" {
		t.Fatalf("export: %v", saved)
	}
	fake.mu.Lock()
	got := fake.files[name]
	fake.mu.Unlock()
	if !bytes.Equal(got, png) {
		t.Fatalf("exported content differs (%d bytes)", len(got))
	}
	u.must("POST", base+"/export", map[string]any{"media_id": md.ID, "folder": "/"}, nil, 409)
	u.must("POST", base+"/export", map[string]any{"media_id": md.ID, "folder": "/../.."}, nil, 400)
	admin.must("PATCH", fmt.Sprintf("/api/v1/media/%d", md.ID), map[string]any{"download": false}, nil, 200)
	u.must("POST", base+"/export", map[string]any{"media_id": md.ID, "folder": "/"}, nil, 403)
	// a medium one cannot see is unknown
	c, hidden := admin.uploadMedium(t, "/api/v1/media", map[string]any{"category_id": folder.ID, "acl": []map[string]any{{"subject_type": "user", "subject_id": ben.ID, "perms": []string{"view", "download"}}}}, "x.png", testPNG(4, 4))
	if c != 201 {
		t.Fatalf("upload of the hidden medium: %d", c)
	}
	u.must("POST", base+"/export", map[string]any{"media_id": hidden.ID, "folder": "/"}, nil, 404)

	// end: the app password is removed in Nextcloud too
	u.must("DELETE", base+"/me", nil, nil, 204)
	fake.mu.Lock()
	left := fake.appPW
	fake.mu.Unlock()
	if left != "" {
		t.Fatal("app password still valid in Nextcloud")
	}
	u.must("DELETE", base+"/me", nil, nil, 404)
	u.must("GET", base+"/files", nil, nil, 409)
	var audits int
	if err := e.app.DB.QueryRow(context.Background(), `SELECT count(*) FROM audit_log WHERE action IN ('storage.nextcloud.connect','storage.nextcloud.disconnect','storage.nextcloud.export')`).Scan(&audits); err != nil || audits != 3 {
		t.Fatalf("audit: %d %v", audits, err)
	}
}

// TestStorageNextcloudReal runs the connection against a real Nextcloud
// (tests/nextcloud/start.sh): the wiki starts Login Flow v2, the test signs
// in as alice and allows the access like a browser does, the wiki takes the
// app password, lists, takes and saves files with it, and removes it when
// the connection ends. Without EWIKI_TEST_NEXTCLOUD_URL it is skipped.
func TestStorageNextcloudReal(t *testing.T) {
	base := os.Getenv("EWIKI_TEST_NEXTCLOUD_URL")
	if os.Getenv("EWIKI_TEST_DATABASE_URL") == "" || base == "" {
		t.Skip("needs EWIKI_TEST_DATABASE_URL and EWIKI_TEST_NEXTCLOUD_URL (tests/nextcloud/start.sh)")
	}
	ncUser, ncPW := os.Getenv("EWIKI_TEST_NEXTCLOUD_USER"), os.Getenv("EWIKI_TEST_NEXTCLOUD_PASSWORD")
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	admin.must("PUT", "/api/v1/admin/settings", map[string]any{"plugin_settings": map[string]any{"storage.nextcloud": map[string]any{"url": base, "insecure_http": true}}}, nil, 200)
	admin.must("POST", "/api/v1/x/storage.nextcloud/test", nil, nil, 200)

	// a file of alice, put there with her own password
	folder := fmt.Sprintf("/wiki-test-%d", nextRandom())
	dav := func(method, p string, body []byte, user, pw string) int {
		t.Helper()
		req, _ := http.NewRequest(method, base+"/remote.php/dav/files/"+ncUser+p, bytes.NewReader(body))
		req.SetBasicAuth(user, pw)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	png := testPNG(5, 3)
	if c := dav("MKCOL", folder, nil, ncUser, ncPW); c != 201 {
		t.Fatalf("mkcol: %d", c)
	}
	if c := dav("PUT", folder+"/real photo.png", png, ncUser, ncPW); c != 201 {
		t.Fatalf("put: %d", c)
	}

	u := e.client()
	u.login("admin", adminPW)
	const api = "/api/v1/x/storage.nextcloud"
	var start map[string]string
	u.must("POST", api+"/me/connect", nil, &start, 201)
	u.must("POST", api+"/me/connect/finish", nil, nil, 202)
	grantLoginFlow(t, base, start["login_url"], ncUser, ncPW)
	var fin map[string]bool
	u.must("POST", api+"/me/connect/finish", nil, &fin, 200)

	var ls struct {
		Entries []struct {
			Path string `json:"path"`
			Size int64  `json:"size"`
		} `json:"entries"`
	}
	u.must("GET", api+"/files?path="+folder, nil, &ls, 200)
	if len(ls.Entries) != 1 || ls.Entries[0].Path != folder+"/real photo.png" || ls.Entries[0].Size != int64(len(png)) {
		t.Fatalf("list: %+v", ls)
	}
	var cat struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Media"}}, &cat, 201)
	var md mediumResp
	u.must("POST", api+"/import", map[string]any{"path": folder + "/real photo.png", "category_id": cat.ID, "alt": "A photo"}, &md, 201)
	if md.Width != 5 || md.Height != 3 {
		t.Fatalf("import: %+v", md)
	}
	u.must("POST", api+"/export", map[string]any{"media_id": md.ID, "folder": folder}, nil, 409) // never overwritten
	if c := dav("MKCOL", folder+"/out", nil, ncUser, ncPW); c != 201 {
		t.Fatalf("mkcol out: %d", c)
	}
	var saved map[string]string
	u.must("POST", api+"/export", map[string]any{"media_id": md.ID, "folder": folder + "/out"}, &saved, 201)
	if saved["path"] != folder+"/out/real photo.png" {
		t.Fatalf("export: %v", saved)
	}

	// the end removes the app password in Nextcloud
	wikiTokens := func() int {
		t.Helper()
		out, err := exec.Command("docker", "exec", "-u", "www-data", os.Getenv("EWIKI_TEST_NEXTCLOUD_CONTAINER"), "php", "occ", "user:auth-tokens:list", ncUser, "--output=json").Output()
		if err != nil {
			t.Fatalf("occ: %v", err)
		}
		var list []struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(out, &list); err != nil {
			t.Fatalf("occ: %v %s", err, out)
		}
		n := 0
		for _, tk := range list {
			if tk.Name == "Enterprise Wiki" {
				n++
			}
		}
		return n
	}
	if n := wikiTokens(); n != 1 {
		t.Fatalf("app passwords of the wiki before the end: %d", n)
	}
	u.must("DELETE", api+"/me", nil, nil, 204)
	if n := wikiTokens(); n != 0 {
		t.Fatalf("app passwords of the wiki after the end: %d", n)
	}
	_ = dav("DELETE", folder, nil, ncUser, ncPW)
}

// grantLoginFlow does in Nextcloud what a person does in the browser: open
// the sign-in address, sign in, allow the access.
func grantLoginFlow(t *testing.T, base, loginURL, user, pw string) {
	t.Helper()
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar}
	do := func(method, u string, form url.Values) string {
		t.Helper()
		var body io.Reader
		if form != nil {
			body = strings.NewReader(form.Encode())
		}
		req, _ := http.NewRequest(method, u, body)
		req.Header.Set("Origin", base)
		if form != nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		res, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		if res.StatusCode >= 400 {
			t.Fatalf("%s %s: %d", method, u, res.StatusCode)
		}
		return string(b)
	}
	state := func(page, key string, out any) {
		t.Helper()
		m := regexp.MustCompile(`id="initial-state-` + regexp.QuoteMeta(key) + `" value="([^"]+)"`).FindStringSubmatch(page)
		if m == nil {
			t.Fatalf("no %s on the page", key)
		}
		raw, err := base64.StdEncoding.DecodeString(m[1])
		if err != nil || json.Unmarshal(raw, out) != nil {
			t.Fatalf("state %s: %v", key, err)
		}
	}
	token := func(page string) string {
		t.Helper()
		m := regexp.MustCompile(`data-requesttoken="([^"]+)"`).FindStringSubmatch(page)
		if m == nil {
			t.Fatal("no request token")
		}
		return html.UnescapeString(m[1])
	}
	var auth struct {
		LoginRedirectURL string `json:"loginRedirectUrl"`
	}
	state(do("GET", loginURL, nil), "core-loginFlowAuth", &auth)
	redirect := strings.TrimPrefix(auth.LoginRedirectURL, base)
	page := do("GET", base+"/login?redirect_url="+url.QueryEscape(redirect), nil)
	page = do("POST", base+"/login", url.Values{"user": {user}, "password": {pw}, "requesttoken": {token(page)}, "redirect_url": {redirect}})
	var grant struct {
		ActionURL  string `json:"actionUrl"`
		StateToken string `json:"stateToken"`
	}
	state(page, "core-loginFlowGrant", &grant)
	do("POST", grant.ActionURL, url.Values{"stateToken": {grant.StateToken}, "requesttoken": {token(page)}})
}
