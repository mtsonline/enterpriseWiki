package server_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
)

const (
	msTenant = "11111111-2222-3333-4444-555555555555"
	msClient = "66666666-7777-8888-9999-000000000000"
	msSecret = "client-secret-of-the-tests"
	msSite   = "example.sharepoint.com,1111,2222"
)

// graphFake is Microsoft Entra (authorization code with PKCE, refresh,
// client credentials) and the parts of Microsoft Graph the plugin uses.
type graphFake struct {
	srv *httptest.Server
	mu  sync.Mutex

	challenge, redirect string // of the running sign-in
	code                string
	refresh             string // valid refresh token ("" after revocation)
	access              string
	refreshes           int
	leaked              int               // requests to download or upload addresses with a token
	files               map[string][]byte // "drive/parent/name" -> content
	chunks              int
}

func (f *graphFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	js := func(code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	gerr := func(code int, c string) {
		js(code, map[string]any{"error": map[string]string{"code": c, "message": c}})
	}
	p := r.URL.Path
	if p == "/"+msTenant+"/oauth2/v2.0/token" {
		_ = r.ParseForm()
		form := r.PostForm
		if form.Get("client_id") != msClient || form.Get("client_secret") != msSecret {
			js(401, map[string]string{"error": "invalid_client"})
			return
		}
		issue := func() {
			f.refreshes++
			f.access = "at-" + strconv.Itoa(f.refreshes)
			f.refresh = "rt-" + strconv.Itoa(f.refreshes)
			// short-lived: every request of the wiki refreshes (rotation is tested)
			js(200, map[string]any{"token_type": "Bearer", "access_token": f.access, "refresh_token": f.refresh, "expires_in": 30})
		}
		switch form.Get("grant_type") {
		case "client_credentials":
			js(200, map[string]any{"token_type": "Bearer", "access_token": "app-token", "expires_in": 3600})
		case "authorization_code":
			sum := sha256.Sum256([]byte(form.Get("code_verifier")))
			if form.Get("code") == "" || form.Get("code") != f.code || form.Get("redirect_uri") != f.redirect ||
				base64.RawURLEncoding.EncodeToString(sum[:]) != f.challenge {
				js(400, map[string]string{"error": "invalid_grant"})
				return
			}
			f.code = ""
			issue()
		case "refresh_token":
			if f.refresh == "" || form.Get("refresh_token") != f.refresh {
				js(400, map[string]string{"error": "invalid_grant"})
				return
			}
			issue()
		default:
			js(400, map[string]string{"error": "unsupported_grant_type"})
		}
		return
	}
	// download and upload addresses carry their own authorization
	if strings.HasPrefix(p, "/download/") || strings.HasPrefix(p, "/upload/") {
		if r.Header.Get("Authorization") != "" {
			f.leaked++
		}
		if strings.HasPrefix(p, "/download/") {
			_, _ = w.Write(f.files["b!own/F1/photo.png"])
			return
		}
		name := strings.TrimPrefix(p, "/upload/")
		var from, to, total int
		if _, err := fmt.Sscanf(r.Header.Get("Content-Range"), "bytes %d-%d/%d", &from, &to, &total); err != nil {
			w.WriteHeader(400)
			return
		}
		body, _ := io.ReadAll(r.Body)
		key := "b!lib/root/" + name
		if from != len(f.files[key]) || to-from+1 != len(body) {
			w.WriteHeader(416)
			return
		}
		f.files[key] = append(f.files[key], body...)
		f.chunks++
		if to+1 == total {
			js(201, map[string]string{"id": "NEW", "name": name})
			return
		}
		js(202, map[string]any{"nextExpectedRanges": []string{fmt.Sprintf("%d-", to+1)}})
		return
	}
	rest, ok := strings.CutPrefix(p, "/v1.0")
	if !ok {
		http.NotFound(w, r)
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+f.access || f.access == "" {
		gerr(401, "InvalidAuthenticationToken")
		return
	}
	switch {
	case rest == "/me":
		js(200, map[string]string{"id": "aaaaaaaa-0000-0000-0000-000000000001", "userPrincipalName": "rea@example.com", "displayName": "Rea"})
	case rest == "/me/drive":
		js(200, map[string]string{"id": "b!own"})
	case rest == "/me/followedSites":
		if r.URL.Query().Get("page") == "2" {
			// a next link to another host is never followed
			js(200, map[string]any{"value": []map[string]string{{"id": "example.sharepoint.com,3333,4444", "displayName": "Second"}},
				"@odata.nextLink": "https://elsewhere.example.com/v1.0/me/followedSites"})
			return
		}
		js(200, map[string]any{"value": []map[string]string{{"id": msSite, "displayName": "Team site"}, {"id": "../bad", "displayName": "Bad"}},
			"@odata.nextLink": f.srv.URL + "/v1.0/me/followedSites?page=2"})
	case rest == "/sites/"+msSite+"/drives":
		js(200, map[string]any{"value": []map[string]string{{"id": "b!lib", "name": "Documents"}}})
	case rest == "/drives/b!own/root/children":
		js(200, map[string]any{"value": []map[string]any{
			{"id": "A1", "name": "notes.txt", "size": 5, "file": map[string]string{"mimeType": "text/plain"}},
			{"id": "F1", "name": "Photos", "folder": map[string]int{"childCount": 1}},
			{"id": "N1", "name": "Notebook"},
			{"id": "../x", "name": "evil", "file": map[string]string{"mimeType": "text/plain"}},
		}})
	case rest == "/drives/b!own/items/F1/children":
		js(200, map[string]any{"value": []map[string]any{{"id": "P1", "name": "photo.png", "size": len(f.files["b!own/F1/photo.png"]), "file": map[string]string{"mimeType": "image/png"}}}})
	case rest == "/drives/b!own/items/P1":
		js(200, map[string]any{"id": "P1", "name": "photo.png", "file": map[string]string{"mimeType": "image/png"},
			"@microsoft.graph.downloadUrl": f.srv.URL + "/download/P1?tempauth=x"})
	case rest == "/drives/b!own/items/F1":
		js(200, map[string]any{"id": "F1", "name": "Photos", "folder": map[string]int{"childCount": 1}})
	case strings.HasPrefix(rest, "/drives/b!lib/root:/") && strings.HasSuffix(rest, ":/content") && r.Method == http.MethodPut:
		name := strings.TrimSuffix(strings.TrimPrefix(rest, "/drives/b!lib/root:/"), ":/content")
		if r.URL.Query().Get("@microsoft.graph.conflictBehavior") != "fail" {
			gerr(400, "conflictBehaviorMissing")
			return
		}
		if _, ok := f.files["b!lib/root/"+name]; ok {
			gerr(409, "nameAlreadyExists")
			return
		}
		f.files["b!lib/root/"+name], _ = io.ReadAll(r.Body)
		js(201, map[string]string{"id": "NEW", "name": name})
	case strings.HasPrefix(rest, "/drives/b!lib/root:/") && strings.HasSuffix(rest, ":/createUploadSession") && r.Method == http.MethodPost:
		name := strings.TrimSuffix(strings.TrimPrefix(rest, "/drives/b!lib/root:/"), ":/createUploadSession")
		body, _ := io.ReadAll(r.Body)
		if !bytes.Contains(body, []byte(`"@microsoft.graph.conflictBehavior":"fail"`)) {
			gerr(400, "conflictBehaviorMissing")
			return
		}
		if _, ok := f.files["b!lib/root/"+name]; ok {
			gerr(409, "nameAlreadyExists")
			return
		}
		js(200, map[string]string{"uploadUrl": f.srv.URL + "/upload/" + name})
	default:
		gerr(404, "itemNotFound")
	}
}

// TestStorageM365: connecting with the authorization code flow and PKCE
// (state bound to the person, used once), refresh with rotation, browsing
// (start, site, library, folder; next links only to Graph), taking a file
// (the download address gets no token), saving (never replacing; large
// files in an upload session), a revoked refresh token, ending.
func TestStorageM365(t *testing.T) {
	if os.Getenv("EWIKI_TEST_DATABASE_URL") == "" {
		t.Skip("needs EWIKI_TEST_DATABASE_URL")
	}
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	png := testPNG(7, 3)
	fake := &graphFake{files: map[string][]byte{"b!own/F1/photo.png": png}}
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
	const base = "/api/v1/x/storage.m365"

	// not set up
	u.must("POST", base+"/me/connect", nil, nil, 409)
	u.must("GET", base+"/files", nil, nil, 409)
	u.must("GET", base+"/status", nil, nil, 403)
	set := func(m map[string]any) {
		admin.must("PUT", "/api/v1/admin/settings", map[string]any{"plugin_settings": map[string]any{"storage.m365": m}}, nil, 200)
	}
	settings := map[string]any{"tenant_id": msTenant, "client_id": msClient, "client_secret": msSecret, "login_url": fake.srv.URL, "graph_url": fake.srv.URL + "/v1.0"}
	set(settings)
	admin.must("POST", base+"/test", nil, nil, 400) // http only on purpose
	settings["insecure_http"] = true
	set(settings)
	admin.must("POST", base+"/test", nil, nil, 200)
	var st struct {
		RedirectURL string `json:"redirect_url"`
	}
	admin.must("GET", base+"/status", nil, &st, 200)
	if !strings.HasSuffix(st.RedirectURL, "/api/v1/x/storage.m365/callback") {
		t.Fatalf("status: %+v", st)
	}

	// the sign-in: Microsoft gets a PKCE challenge, a state and the redirect address
	connect := func(c *client) url.Values {
		t.Helper()
		var start map[string]string
		c.must("POST", base+"/me/connect", nil, &start, 201)
		lu, err := url.Parse(start["login_url"])
		if err != nil || lu.Path != "/"+msTenant+"/oauth2/v2.0/authorize" {
			t.Fatalf("login url: %v", start)
		}
		q := lu.Query()
		if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" || q.Get("state") == "" || q.Get("client_id") != msClient ||
			!strings.Contains(q.Get("scope"), "offline_access") || q.Get("redirect_uri") != st.RedirectURL {
			t.Fatalf("authorize: %v", q)
		}
		fake.mu.Lock()
		fake.challenge, fake.redirect = q.Get("code_challenge"), q.Get("redirect_uri")
		code := make([]byte, 12)
		_, _ = rand.Read(code)
		fake.code = base64.RawURLEncoding.EncodeToString(code)
		fake.mu.Unlock()
		return url.Values{"code": {fake.code}, "state": {q.Get("state")}}
	}
	// back at the wiki: the answer is a redirect to the profile with the result
	callback := func(c *client, q url.Values) string {
		t.Helper()
		hc := &http.Client{Jar: c.http.Jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		res, err := hc.Get(e.srv.URL + base + "/callback?" + q.Encode())
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusSeeOther {
			t.Fatalf("callback: %d", res.StatusCode)
		}
		loc, _ := url.Parse(res.Header.Get("Location"))
		if loc.Path != "/app/profile" {
			t.Fatalf("callback to %s", loc)
		}
		return loc.Query().Get("storage.m365")
	}

	// a wrong state, then the same flow again: refused and used up
	q := connect(u)
	good := q.Get("state")
	q.Set("state", "not-the-state")
	if r := callback(u, q); r != "failed" {
		t.Fatalf("wrong state: %s", r)
	}
	q.Set("state", good)
	if r := callback(u, q); r != "expired" {
		t.Fatalf("flow used again: %s", r)
	}
	// ben cannot finish rea's sign-in
	q = connect(u)
	if r := callback(b, q); r != "expired" {
		t.Fatalf("ben finished rea's sign-in: %s", r)
	}
	// refused at Microsoft
	if r := callback(u, url.Values{"error": {"access_denied"}, "state": {q.Get("state")}}); r != "denied" {
		t.Fatalf("denied: %s", r)
	}
	// connected
	q = connect(u)
	if r := callback(u, q); r != "connected" {
		t.Fatalf("connect: %s", r)
	}
	var acc struct {
		Connected   bool   `json:"connected"`
		AccountName string `json:"account_name"`
	}
	u.must("GET", base+"/me", nil, &acc, 200)
	if !acc.Connected || acc.AccountName != "rea@example.com" {
		t.Fatalf("me: %+v", acc)
	}
	b.must("GET", base+"/files", nil, nil, 409)

	// browse: start (own OneDrive and followed sites, page 2 read, the
	// next link to another host not followed, bad ids dropped)
	type entry struct {
		Name     string `json:"name"`
		Kind     string `json:"kind"`
		Location string `json:"location"`
		Size     int64  `json:"size"`
	}
	var ls struct {
		Entries []entry `json:"entries"`
	}
	u.must("GET", base+"/files", nil, &ls, 200)
	if len(ls.Entries) != 3 || ls.Entries[0].Location != "drive:b!own" || ls.Entries[1].Location != "site:"+msSite || ls.Entries[2].Name != "Second" {
		t.Fatalf("start: %+v", ls.Entries)
	}
	u.must("GET", base+"/files?location="+url.QueryEscape("site:"+msSite), nil, &ls, 200)
	if len(ls.Entries) != 1 || ls.Entries[0].Location != "drive:b!lib" {
		t.Fatalf("site: %+v", ls.Entries)
	}
	u.must("GET", base+"/files?location="+url.QueryEscape("drive:b!own"), nil, &ls, 200)
	if len(ls.Entries) != 2 || ls.Entries[0].Kind != "folder" || ls.Entries[1].Name != "notes.txt" {
		t.Fatalf("own drive: %+v", ls.Entries)
	}
	for _, bad := range []string{"drive:../x", "drive:b!own:a/b", "site:", "x:y", "drive:a:b:c", "drive:b!own:%2e%2e"} {
		u.must("GET", base+"/files?location="+url.QueryEscape(bad), nil, nil, 400)
	}
	u.must("GET", base+"/files?location="+url.QueryEscape("drive:b!own:F1"), nil, &ls, 200)
	if len(ls.Entries) != 1 || ls.Entries[0].Location != "drive:b!own:P1" || ls.Entries[0].Size != int64(len(png)) {
		t.Fatalf("folder: %+v", ls.Entries)
	}

	// take a file: rights of the category; a folder is not a file
	var folder struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Media"}}, &folder, 201)
	u.must("POST", base+"/import", map[string]any{"location": "drive:b!own:P1", "category_id": folder.ID}, nil, 404) // a category one cannot see is unknown
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", folder.ID), map[string]any{"subject_type": "user", "subject_id": rea.ID, "permissions": 1 | 2 | 4, "actions": filing}, nil, 201)
	u.must("POST", base+"/import", map[string]any{"location": "drive:b!own:F1", "category_id": folder.ID}, nil, 400)
	u.must("POST", base+"/import", map[string]any{"location": "drive:b!own", "category_id": folder.ID}, nil, 400)
	var md mediumResp
	u.must("POST", base+"/import", map[string]any{"location": "drive:b!own:P1", "category_id": folder.ID, "alt": "A photo"}, &md, 201)
	if md.Width != 7 || md.Height != 3 {
		t.Fatalf("import: %+v", md)
	}

	// save: small in one request, never replacing; only into a library or folder
	var saved map[string]string
	u.must("POST", base+"/export", map[string]any{"media_id": md.ID, "location": "drive:b!lib"}, &saved, 201)
	fake.mu.Lock()
	got := fake.files["b!lib/root/photo.png"]
	fake.mu.Unlock()
	if saved["name"] != "photo.png" || !bytes.Equal(got, png) {
		t.Fatalf("export: %v (%d bytes)", saved, len(got))
	}
	u.must("POST", base+"/export", map[string]any{"media_id": md.ID, "location": "drive:b!lib"}, nil, 409)
	u.must("POST", base+"/export", map[string]any{"media_id": md.ID, "location": "site:" + msSite}, nil, 400)
	u.must("POST", base+"/export", map[string]any{"media_id": md.ID, "location": ""}, nil, 400)
	// large: an upload session in chunks
	big := make([]byte, 11<<20)
	_, _ = rand.Read(big)
	code, bm := u.uploadMedium(t, "/api/v1/media", map[string]any{"category_id": folder.ID}, "big.bin", big)
	if code != 201 {
		t.Fatalf("upload big: %d", code)
	}
	u.must("POST", base+"/export", map[string]any{"media_id": bm.ID, "location": "drive:b!lib"}, &saved, 201)
	fake.mu.Lock()
	gotBig, chunks, leaked := fake.files["b!lib/root/big.bin"], fake.chunks, fake.leaked
	fake.mu.Unlock()
	if !bytes.Equal(gotBig, big) || chunks != 2 {
		t.Fatalf("upload session: %d bytes in %d chunks", len(gotBig), chunks)
	}
	if leaked != 0 {
		t.Fatalf("the token went to %d download or upload addresses", leaked)
	}
	// view only: not saved
	admin.must("PATCH", fmt.Sprintf("/api/v1/media/%d", md.ID), map[string]any{"download": false}, nil, 200)
	u.must("POST", base+"/export", map[string]any{"media_id": md.ID, "location": "drive:b!lib"}, nil, 403)

	// the refresh token rotates and is stored again
	var r1, r2 []byte
	_ = e.app.DB.QueryRow(context.Background(), `SELECT refresh_token FROM plugin_storage_m365_accounts WHERE user_id=$1`, rea.ID).Scan(&r1)
	u.must("GET", base+"/files", nil, nil, 200)
	_ = e.app.DB.QueryRow(context.Background(), `SELECT refresh_token FROM plugin_storage_m365_accounts WHERE user_id=$1`, rea.ID).Scan(&r2)
	if len(r1) == 0 || bytes.Equal(r1, r2) {
		t.Fatal("the new refresh token was not stored")
	}
	// revoked at Microsoft: the person is asked to connect again
	fake.mu.Lock()
	fake.refresh = ""
	fake.mu.Unlock()
	u.must("GET", base+"/files", nil, nil, 409)

	// end
	u.must("DELETE", base+"/me", nil, nil, 204)
	u.must("DELETE", base+"/me", nil, nil, 404)
	u.must("GET", base+"/files", nil, nil, 409)
	var audits int
	if err := e.app.DB.QueryRow(context.Background(), `SELECT count(*) FROM audit_log WHERE action IN ('storage.m365.connect','storage.m365.disconnect','storage.m365.export')`).Scan(&audits); err != nil || audits != 4 {
		t.Fatalf("audit: %d %v", audits, err)
	}
}
