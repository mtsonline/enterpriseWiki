package server_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
)

// bbbFake is a BigBlueButton for the tests: it checks the checksum of every
// call like the server does and answers create, getMeetings and the root.
type bbbFake struct {
	secret string
	mu     sync.Mutex
	made   []url.Values
}

func (f *bbbFake) ok(call, rawQuery string) bool {
	q, sum, found := strings.Cut(rawQuery, "&checksum=")
	if !found {
		q, sum, found = "", strings.TrimPrefix(rawQuery, "checksum="), strings.HasPrefix(rawQuery, "checksum=")
	}
	h := sha256.Sum256([]byte(call + q + f.secret))
	return found && hex.EncodeToString(h[:]) == sum
}

func (f *bbbFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	call := strings.TrimPrefix(r.URL.Path, "/bigbluebutton/api")
	call = strings.TrimPrefix(call, "/")
	w.Header().Set("Content-Type", "text/xml")
	if call == "" {
		_, _ = w.Write([]byte(`<response><returncode>SUCCESS</returncode><version>3.0</version></response>`))
		return
	}
	if !f.ok(call, r.URL.RawQuery) {
		_, _ = w.Write([]byte(`<response><returncode>FAILED</returncode><messageKey>checksumError</messageKey><message>Checksums do not match</message></response>`))
		return
	}
	switch call {
	case "create":
		f.mu.Lock()
		f.made = append(f.made, r.URL.Query())
		f.mu.Unlock()
		_, _ = w.Write([]byte(`<response><returncode>SUCCESS</returncode><meetingID>` + r.URL.Query().Get("meetingID") + `</meetingID><createTime>1765400000000</createTime></response>`))
	case "getMeetings":
		_, _ = w.Write([]byte(`<response><returncode>SUCCESS</returncode><meetings/></response>`))
	default:
		http.NotFound(w, r)
	}
}

// TestBigBlueButton: only invited people join (the caller as moderator),
// invitations end, people the caller may not find cannot be invited, and
// every call to BigBlueButton carries a valid checksum.
func TestBigBlueButton(t *testing.T) {
	if os.Getenv("EWIKI_TEST_DATABASE_URL") == "" {
		t.Skip("needs EWIKI_TEST_DATABASE_URL")
	}
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	fake := &bbbFake{secret: "a-shared-secret-of-the-test-server"}
	srv := httptest.NewServer(fake)
	defer srv.Close()
	api := srv.URL + "/bigbluebutton/api"

	var ben, carl struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "ben", "password": "Passw0rd!Passw0rd"}, &ben, 201)
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "carl", "password": "Passw0rd!Passw0rd"}, &carl, 201)
	b, c := e.client(), e.client()
	b.login("ben", "Passw0rd!Passw0rd")
	c.login("carl", "Passw0rd!Passw0rd")

	// not set up; http only on purpose
	admin.must("POST", "/api/v1/x/call.bigbluebutton/calls", map[string]any{"users": []int64{ben.ID}}, nil, 409)
	admin.must("PUT", "/api/v1/admin/settings", map[string]any{"plugin_settings": map[string]any{"call.bigbluebutton": map[string]any{"url": api, "shared_secret": fake.secret}}}, nil, 200)
	admin.must("POST", "/api/v1/x/call.bigbluebutton/test", nil, nil, 400)
	admin.must("PUT", "/api/v1/admin/settings", map[string]any{"plugin_settings": map[string]any{"call.bigbluebutton": map[string]any{"url": api, "shared_secret": fake.secret, "insecure_http": true}}}, nil, 200)
	var ver map[string]string
	admin.must("POST", "/api/v1/x/call.bigbluebutton/test", nil, &ver, 200)
	if ver["version"] != "3.0" {
		t.Fatalf("version %v", ver)
	}
	b.must("POST", "/api/v1/x/call.bigbluebutton/test", nil, nil, 403)

	// nobody, or someone unknown, cannot be called
	admin.must("POST", "/api/v1/x/call.bigbluebutton/calls", map[string]any{"users": []int64{}}, nil, 400)
	admin.must("POST", "/api/v1/x/call.bigbluebutton/calls", map[string]any{"users": []int64{999999}}, nil, 404)

	// ben may not find carl (people of other groups): carl cannot be called
	b.must("POST", "/api/v1/x/call.bigbluebutton/calls", map[string]any{"users": []int64{carl.ID}}, nil, 404)

	// a call with ben: the caller joins as moderator
	var call struct {
		ID      int64  `json:"id"`
		JoinURL string `json:"join_url"`
	}
	admin.must("POST", "/api/v1/x/call.bigbluebutton/calls", map[string]any{"users": []int64{ben.ID}, "name": "Plan meeting"}, &call, 201)
	ju, _ := url.Parse(call.JoinURL)
	if !strings.HasPrefix(call.JoinURL, api+"/join?") || ju.Query().Get("role") != "MODERATOR" || !fake.ok("join", ju.RawQuery) {
		t.Fatalf("join of the caller: %s", call.JoinURL)
	}
	if len(fake.made) != 1 || fake.made[0].Get("name") != "Plan meeting" || fake.made[0].Get("guestPolicy") != "ALWAYS_DENY" || len(fake.made[0].Get("meetingID")) != 32 {
		t.Fatalf("create: %v", fake.made)
	}
	// ben is invited (a notification with the link) and joins as viewer
	var link string
	if err := e.app.DB.QueryRow(context.Background(), `SELECT link FROM notifications WHERE user_id=$1 AND kind='call.bigbluebutton.invite'`, ben.ID).Scan(&link); err != nil {
		t.Fatal(err)
	}
	if link != fmt.Sprintf("/api/v1/x/call.bigbluebutton/calls/%d/join?redirect=1", call.ID) {
		t.Fatalf("link %q", link)
	}
	var j map[string]string
	b.must("GET", fmt.Sprintf("/api/v1/x/call.bigbluebutton/calls/%d/join", call.ID), nil, &j, 200)
	bu, _ := url.Parse(j["join_url"])
	if bu.Query().Get("role") != "VIEWER" || bu.Query().Get("fullName") != "ben" || !fake.ok("join", bu.RawQuery) {
		t.Fatalf("join of ben: %v", j)
	}
	// the link of the invitation redirects to the server
	res, _ := b.raw(link, nil)
	if res.Request.URL.Host != srv.Listener.Addr().String() {
		t.Fatalf("redirect went to %s", res.Request.URL)
	}
	var list []map[string]any
	b.must("GET", "/api/v1/x/call.bigbluebutton/calls", nil, &list, 200)
	if len(list) != 1 || list[0]["moderator"] != false {
		t.Fatalf("calls of ben: %v", list)
	}
	// carl was not invited: like an unknown call
	c.must("GET", fmt.Sprintf("/api/v1/x/call.bigbluebutton/calls/%d/join", call.ID), nil, nil, 404)
	c.must("GET", "/api/v1/x/call.bigbluebutton/calls/999999/join", nil, nil, 404)
	// an invitation ends
	if _, err := e.app.DB.Exec(context.Background(), `UPDATE plugin_bbb_calls SET expires_at=now() - interval '1 second' WHERE id=$1`, call.ID); err != nil {
		t.Fatal(err)
	}
	b.must("GET", fmt.Sprintf("/api/v1/x/call.bigbluebutton/calls/%d/join", call.ID), nil, nil, 404)
	// without the permission to call
	var st map[string]bool
	b.must("GET", "/api/v1/x/call.bigbluebutton/status", nil, &st, 200)
	if !st["configured"] || !st["may_call"] {
		t.Fatalf("status %v", st)
	}
	var n int
	if err := e.app.DB.QueryRow(context.Background(), `SELECT count(*) FROM audit_log WHERE action='call.bigbluebutton.start'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("audit: %d %v", n, err)
	}
}
