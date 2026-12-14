package server_test

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/db/migrations"
	"github.com/mtsonline/enterprisewiki/internal/privacy"
)

// TestPersonalDataComplete: every column of every table of the core and of
// the core plugins that names a person belongs to a declared kind of
// personal data (or is exempt with a reason), and every declared column
// exists. A new table with a person in it fails here until it is declared
// (plan "Datenschutz-Übersicht").
func TestPersonalDataComplete(t *testing.T) {
	e := setup(t)
	var sql strings.Builder
	for _, fsys := range []fs.FS{migrations.FS, migrations.Shared, migrations.Identity} {
		_ = fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() && strings.HasSuffix(p, ".sql") {
				b, _ := fs.ReadFile(fsys, p)
				sql.Write(b)
				sql.WriteString("\n")
			}
			return nil
		})
	}
	files, _ := filepath.Glob("../../plugins/*/migrations/*.sql")
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		sql.Write(b)
		sql.WriteString("\n")
	}
	found := privacy.PersonColumns(sql.String())
	if len(found) < 50 {
		t.Fatalf("only %d columns found: the scan is broken", len(found))
	}
	reg := e.app.Privacy
	var missing []string
	for _, c := range found {
		if reg.Owner(c) == "" && privacy.Exempt[c] == "" {
			missing = append(missing, c)
		}
	}
	if len(missing) > 0 {
		t.Errorf("columns with a person that belong to no kind of personal data (declare them, privacy.Kind / Host.RegisterPersonalData):\n%s", strings.Join(missing, "\n"))
	}
	// every declared column exists (no stale declaration)
	all := sql.String()
	for _, k := range reg.Kinds() {
		for _, c := range k.Columns {
			c, _ = privacy.SplitColumn(c)
			table, col, _ := strings.Cut(c, ".")
			if !slices.Contains(found, c) && !(strings.Contains(all, "CREATE TABLE "+table+" (") && strings.Contains(all, "\n    "+col+" ")) {
				t.Errorf("%s declares %s, which no table has", k.Key, c)
			}
		}
	}
}

// TestPrivacyOverview: a person sees every kind of personal data with the
// number of their own entries, in their language; only their own; the
// administration gets the record of processing activities as JSON and
// CSV; others get neither.
func TestPrivacyOverview(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "pia", "password": "Pw-pia-Passw0rd!xy", "language": "de", "roles": []int64{}}, nil, 201)
	pia := e.client()
	pia.login("pia", "Pw-pia-Passw0rd!xy")
	type kind struct {
		Key     string   `json:"key"`
		Plugin  string   `json:"plugin"`
		Entries *int64   `json:"entries"`
		Enabled bool     `json:"enabled"`
		Columns []string `json:"columns"`
		Texts   struct {
			Name, What, Purpose, Basis, Retention, Recipients string
		} `json:"texts"`
	}
	var mine struct {
		Kinds []kind `json:"kinds"`
	}
	pia.must("GET", "/api/v1/me/privacy", nil, &mine, 200)
	byKey := map[string]kind{}
	for _, k := range mine.Kinds {
		byKey[k.Key] = k
		if k.Entries == nil || k.Texts.Name == "" || k.Texts.What == "" || k.Texts.Purpose == "" || k.Texts.Retention == "" || len(k.Columns) != 0 {
			t.Fatalf("a kind for the person: %+v", k)
		}
	}
	acc, sig := byKey["core.account"], byKey["core.signin"]
	if *acc.Entries < 1 || *sig.Entries < 1 || !strings.HasPrefix(acc.Texts.What, "Ihr Konto") {
		t.Fatalf("account and sign-in of the person, in German: %+v %+v", acc, sig)
	}
	if _, ok := byKey["core.comments.comments"]; !ok {
		t.Fatal("the kinds of the core plugins are listed")
	}
	// only the own entries: what the administrator wrote counts for the
	// administrator, never for pia
	var c cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Admin's"}}, &c, 201)
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": c.ID, "type": "core.html", "title": "Admin's page", "body": htmlBody("<p>a</p>")}, nil, 201)
	pia.must("GET", "/api/v1/me/privacy", nil, &mine, 200)
	var adminMine struct {
		Kinds []kind `json:"kinds"`
	}
	admin.must("GET", "/api/v1/me/privacy", nil, &adminMine, 200)
	for i, k := range mine.Kinds {
		if k.Key == "core.content" && *k.Entries != 0 {
			t.Fatalf("the content of others counted for pia: %d", *k.Entries)
		}
		if a := adminMine.Kinds[i]; a.Key == "core.content" && *a.Entries < 2 {
			t.Fatalf("the administrator's own content: %d", *a.Entries)
		}
	}
	var reg struct {
		Kinds []kind `json:"kinds"`
	}
	admin.must("GET", "/api/v1/admin/privacy?lang=en", nil, &reg, 200)
	if len(reg.Kinds) != len(mine.Kinds) || reg.Kinds[0].Key != "core.account" || len(reg.Kinds[0].Columns) == 0 || reg.Kinds[0].Entries != nil {
		t.Fatalf("the register: %+v", reg.Kinds[0])
	}
	req, _ := http.NewRequest("GET", e.srv.URL+"/api/v1/admin/privacy?format=csv&lang=de", nil)
	res, err := admin.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	body := string(b)
	if res.StatusCode != 200 || !strings.Contains(res.Header.Get("Content-Type"), "text/csv") || !strings.Contains(body, "core.account") || !strings.Contains(body, "Ihr Konto") {
		t.Fatalf("CSV: %d %s", res.StatusCode, body[:min(len(body), 300)])
	}
	if code := pia.do("GET", "/api/v1/admin/privacy", nil, nil); code != 403 {
		t.Fatalf("the register for someone else: %d", code)
	}
	if code := e.client().do("GET", "/api/v1/me/privacy", nil, nil); code != 401 {
		t.Fatalf("a guest: %d", code)
	}
}

// TestPrivacyExport: a person asks for a copy of their data; the job
// builds it, the person is told and fetches it; nobody else can, and not
// after it expired. The copy holds the person's own rows whole, shared
// content only as references, and never secrets (plan
// "Datenschutz-Übersicht", step 2).
func TestPrivacyExport(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	admin := e.client()
	admin.login("admin", adminPW)
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "pia", "password": "Pw-pia-Passw0rd!xy", "language": "de", "roles": []int64{}}, nil, 201)
	pia := e.client()
	pia.login("pia", "Pw-pia-Passw0rd!xy")
	// content the administrator wrote: in the administrator's copy only as a reference
	var c cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Hidden category"}}, &c, 201)
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": c.ID, "type": "core.html", "title": "Title only for readers", "body": htmlBody("<p>Body only for readers</p>")}, nil, 201)

	type export struct {
		ID     int64  `json:"id"`
		Status string `json:"status"`
	}
	var mine export
	pia.must("POST", "/api/v1/me/privacy/exports", nil, &mine, 202)
	if mine.Status != "pending" {
		t.Fatalf("a new copy: %+v", mine)
	}
	if code := pia.do("POST", "/api/v1/me/privacy/exports", nil, nil); code != 409 {
		t.Fatalf("a second copy while one is built: %d", code)
	}
	var adm export
	admin.must("POST", "/api/v1/me/privacy/exports", nil, &adm, 202)
	// never with a key, never as a guest
	var key struct {
		Token string `json:"token"`
	}
	pia.must("POST", "/api/v1/me/api-keys", map[string]any{"name": "all", "permissions": 3}, &key, 201)
	kc := e.client()
	kc.token, kc.csrf = key.Token, false
	for _, p := range []string{"/api/v1/me/privacy/exports", fmt.Sprintf("/api/v1/me/privacy/exports/%d/file", mine.ID)} {
		if code := kc.do("GET", p, nil, nil); code != 403 {
			t.Fatalf("%s with a key: %d", p, code)
		}
	}
	if code := kc.do("POST", "/api/v1/me/privacy/exports", nil, nil); code != 403 {
		t.Fatalf("asking with a key: %d", code)
	}
	if code := e.client().do("GET", "/api/v1/me/privacy/exports", nil, nil); code != 401 {
		t.Fatalf("a guest: %d", code)
	}

	if err := e.app.RunPrivacyExports(ctx); err != nil {
		t.Fatal(err)
	}
	var list struct {
		Exports []struct {
			ID        int64      `json:"id"`
			Status    string     `json:"status"`
			ExpiresAt *time.Time `json:"expires_at"`
			Size      *int64     `json:"size"`
		} `json:"exports"`
		Days int `json:"days"`
	}
	pia.must("GET", "/api/v1/me/privacy/exports", nil, &list, 200)
	if len(list.Exports) != 1 || list.Exports[0].Status != "done" || list.Exports[0].ExpiresAt == nil || list.Days != 7 ||
		list.Exports[0].ExpiresAt.Sub(time.Now()) < 6*24*time.Hour || list.Exports[0].ExpiresAt.Sub(time.Now()) > 7*24*time.Hour+time.Minute {
		t.Fatalf("pia's copies (only hers, ready for 7 days): %+v", list)
	}
	var told int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM notifications n JOIN users u ON u.id = n.user_id WHERE u.username = 'pia' AND n.kind = 'privacy_export' AND n.title <> ''`).Scan(&told); err != nil || told != 1 {
		t.Fatalf("pia is told once: %d %v", told, err)
	}

	files := fetchCopy(t, pia, mine.ID)
	var account struct {
		Rows     map[string][]map[string]any `json:"rows"`
		Withheld map[string][]string         `json:"withheld"`
	}
	if err := json.Unmarshal(files["core.account.json"], &account); err != nil {
		t.Fatal(err)
	}
	users := account.Rows["users.id"]
	if len(users) != 1 || users[0]["username"] != "pia" || users[0]["language"] != "de" {
		t.Fatalf("pia's account, whole: %v", users)
	}
	if _, ok := users[0]["password_hash"]; ok || !slices.Contains(account.Withheld["users.id"], "password_hash") {
		t.Fatalf("the password hash stays out and is named: %v %v", users[0], account.Withheld)
	}
	for name, b := range files {
		if strings.Contains(string(b), "Title only for readers") || strings.Contains(string(b), "Body only for readers") {
			t.Fatalf("%s holds content of others", name)
		}
		if !strings.HasSuffix(name, ".json") || name == "index.json" {
			continue
		}
		var kind struct {
			Rows map[string][]map[string]any `json:"rows"`
		}
		if err := json.Unmarshal(b, &kind); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for column, rows := range kind.Rows {
			table, _, _ := strings.Cut(column, ".")
			for _, r := range rows {
				for k := range r {
					if privacy.Withheld(table, k) {
						t.Fatalf("%s: %s.%s is a secret and stays out", name, table, k)
					}
				}
			}
		}
	}
	if !strings.Contains(string(files["README.html"]), "Kopie Ihrer persönlichen Daten") || len(files["index.json"]) == 0 {
		t.Fatalf("the overview in pia's language: %s", files["README.html"])
	}

	// the administrator's copy: shared content only as a reference
	if err := e.app.RunPrivacyExports(ctx); err != nil {
		t.Fatal(err)
	}
	afiles := fetchCopy(t, admin, adm.ID)
	var content struct {
		Rows map[string][]map[string]any `json:"rows"`
	}
	if err := json.Unmarshal(afiles["core.content.json"], &content); err != nil {
		t.Fatal(err)
	}
	els := content.Rows["elements.created_by"]
	if len(els) == 0 {
		t.Fatalf("the administrator's pages as references: %s", afiles["core.content.json"])
	}
	titled := false
	for _, r := range els {
		if r["id"] == nil || r["created_at"] == nil || r["title"] != nil || r["body"] != nil {
			t.Fatalf("a reference: ids and times, no content: %v", r)
		}
		// the administrator may see the page: its title, checked, as element_title
		titled = titled || r["element_title"] == "Title only for readers"
	}
	if !titled {
		t.Fatalf("the title of a page the administrator sees: %v", els)
	}
	for name, b := range afiles {
		if strings.Contains(string(b), "Body only for readers") {
			t.Fatalf("%s holds shared content", name)
		}
	}

	// only the person, and only until it expires
	if code := admin.do("GET", fmt.Sprintf("/api/v1/me/privacy/exports/%d/file", mine.ID), nil, nil); code != 404 {
		t.Fatalf("someone else fetches pia's copy: %d", code)
	}
	if _, err := e.app.DB.Exec(ctx, `UPDATE privacy_exports SET expires_at = now() - interval '1 second' WHERE id = $1`, mine.ID); err != nil {
		t.Fatal(err)
	}
	if code := pia.do("GET", fmt.Sprintf("/api/v1/me/privacy/exports/%d/file", mine.ID), nil, nil); code != 404 {
		t.Fatalf("an expired copy: %d", code)
	}
	if err := e.app.RunPrivacyExports(ctx); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM privacy_exports WHERE id = $1`, mine.ID).Scan(&left); err != nil || left != 0 {
		t.Fatalf("the expired copy is removed: %d %v", left, err)
	}
	// at most a few a day (the expired one above was removed early by
	// the test; a real copy lives 7 days, longer than the day counted)
	for range 3 {
		pia.must("POST", "/api/v1/me/privacy/exports", nil, nil, 202)
		if err := e.app.RunPrivacyExports(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if code := pia.do("POST", "/api/v1/me/privacy/exports", nil, nil); code != 429 {
		t.Fatalf("one copy more than the limit of a day: %d", code)
	}
}

// fetchCopy downloads a copy of one's data and returns its files.
func fetchCopy(t *testing.T, c *client, id int64) map[string][]byte {
	t.Helper()
	req, _ := http.NewRequest("GET", fmt.Sprintf("%s/api/v1/me/privacy/exports/%d/file", c.e.srv.URL, id), nil)
	res, err := c.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	_ = res.Body.Close()
	if res.StatusCode != 200 || res.Header.Get("Content-Type") != "application/zip" || res.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("download: %d %v", res.StatusCode, res.Header)
	}
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]byte{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		out[f.Name], _ = io.ReadAll(rc)
		_ = rc.Close()
	}
	return out
}

// TestPrivacyErase: a person asks for their data to be deleted; someone
// who manages accounts confirms or rejects (with a reason), never their
// own request; every step tells the person, a new request tells the
// managers; the person withdraws an open request. The audit log never
// holds the reasons (plan "Datenschutz-Löschen", part A).
func TestPrivacyErase(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	admin := e.client()
	admin.login("admin", adminPW)
	for _, u := range []string{"pia", "max"} {
		admin.must("POST", "/api/v1/admin/users", map[string]any{"username": u, "password": "Pw-" + u + "-Passw0rd!xy", "language": "de", "roles": []int64{}}, nil, 201)
	}
	pia, max := e.client(), e.client()
	pia.login("pia", "Pw-pia-Passw0rd!xy")
	max.login("max", "Pw-max-Passw0rd!xy")
	type request struct {
		ID           int64  `json:"id"`
		Status       string `json:"status"`
		Reason       string `json:"reason"`
		Handle       string `json:"handle"`
		DecidedBy    string `json:"decided_by"`
		DecisionNote string `json:"decision_note"`
	}
	notes := func(user, kind string) int {
		var n int
		if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM notifications n JOIN users u ON u.id = n.user_id WHERE u.username = $1 AND n.kind = $2 AND n.title <> ''`, user, kind).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for _, bad := range []string{"", "   ", strings.Repeat("x", 2001)} {
		if code := pia.do("POST", "/api/v1/me/privacy/erase-requests", map[string]any{"reason": bad}, nil); code != 400 {
			t.Fatalf("reason %q: %d", bad[:min(len(bad), 5)], code)
		}
	}
	const secretReason = "Ich verlasse die Firma wegen einer Krankheit."
	var r1 request
	pia.must("POST", "/api/v1/me/privacy/erase-requests", map[string]any{"reason": secretReason}, &r1, 201)
	if r1.Status != "open" || r1.Reason != secretReason {
		t.Fatalf("the request: %+v", r1)
	}
	if code := pia.do("POST", "/api/v1/me/privacy/erase-requests", map[string]any{"reason": "again"}, nil); code != 409 {
		t.Fatalf("a second open request: %d", code)
	}
	if notes("pia", "privacy_erase") != 1 || notes("admin", "privacy_erase_request") != 1 || notes("max", "privacy_erase_request") != 0 {
		t.Fatalf("told: pia %d, admin %d, max %d", notes("pia", "privacy_erase"), notes("admin", "privacy_erase_request"), notes("max", "privacy_erase_request"))
	}
	// only those who manage accounts see and decide requests; never with a key
	for _, c := range []struct{ method, path string }{{"GET", "/api/v1/admin/privacy/erase-requests"}, {"POST", fmt.Sprintf("/api/v1/admin/privacy/erase-requests/%d/confirm", r1.ID)}} {
		if code := max.do(c.method, c.path, map[string]any{}, nil); code != 403 {
			t.Fatalf("%s %s by max: %d", c.method, c.path, code)
		}
	}
	var key struct {
		Token string `json:"token"`
	}
	max.must("POST", "/api/v1/me/api-keys", map[string]any{"name": "all", "permissions": 3}, &key, 201)
	kc := e.client()
	kc.token, kc.csrf = key.Token, false
	if code := kc.do("POST", "/api/v1/me/privacy/erase-requests", map[string]any{"reason": "by key"}, nil); code != 403 {
		t.Fatalf("a request with a key: %d", code)
	}
	if code := max.do("DELETE", fmt.Sprintf("/api/v1/me/privacy/erase-requests/%d", r1.ID), nil, nil); code != 404 {
		t.Fatalf("max withdraws pia's request: %d", code)
	}
	// a rejection needs a reason for the person
	if code := admin.do("POST", fmt.Sprintf("/api/v1/admin/privacy/erase-requests/%d/reject", r1.ID), map[string]any{"note": ""}, nil); code != 400 {
		t.Fatalf("a rejection without a reason: %d", code)
	}
	var dec request
	admin.must("POST", fmt.Sprintf("/api/v1/admin/privacy/erase-requests/%d/reject", r1.ID), map[string]any{"note": "Ein Vertrag läuft noch."}, &dec, 200)
	if dec.Status != "rejected" || dec.DecidedBy != "admin@local" || dec.Handle != "pia@local" {
		t.Fatalf("rejected: %+v", dec)
	}
	if code := admin.do("POST", fmt.Sprintf("/api/v1/admin/privacy/erase-requests/%d/confirm", r1.ID), nil, nil); code != 404 {
		t.Fatalf("deciding a decided request: %d", code)
	}
	var mine struct {
		Requests []request `json:"requests"`
	}
	pia.must("GET", "/api/v1/me/privacy/erase-requests", nil, &mine, 200)
	if len(mine.Requests) != 1 || mine.Requests[0].DecisionNote != "Ein Vertrag läuft noch." || notes("pia", "privacy_erase") != 2 {
		t.Fatalf("pia sees the reason and is told: %+v", mine)
	}
	// withdraw an open request
	var r2 request
	pia.must("POST", "/api/v1/me/privacy/erase-requests", map[string]any{"reason": "Bitte löschen."}, &r2, 201)
	pia.must("DELETE", fmt.Sprintf("/api/v1/me/privacy/erase-requests/%d", r2.ID), nil, nil, 204)
	if code := pia.do("DELETE", fmt.Sprintf("/api/v1/me/privacy/erase-requests/%d", r2.ID), nil, nil); code != 404 {
		t.Fatalf("withdrawing twice: %d", code)
	}
	// confirm; a confirmed request counts as open
	var r3 request
	pia.must("POST", "/api/v1/me/privacy/erase-requests", map[string]any{"reason": "Bitte löschen."}, &r3, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/admin/privacy/erase-requests/%d/confirm", r3.ID), nil, &dec, 200)
	if dec.Status != "confirmed" || notes("pia", "privacy_erase") != 5 {
		t.Fatalf("confirmed and told: %+v %d", dec, notes("pia", "privacy_erase"))
	}
	if code := pia.do("POST", "/api/v1/me/privacy/erase-requests", map[string]any{"reason": "again"}, nil); code != 409 {
		t.Fatalf("a request while one is confirmed: %d", code)
	}
	// nobody decides their own request
	var own request
	admin.must("POST", "/api/v1/me/privacy/erase-requests", map[string]any{"reason": "Mein Konto."}, &own, 201)
	if code := admin.do("POST", fmt.Sprintf("/api/v1/admin/privacy/erase-requests/%d/confirm", own.ID), nil, nil); code != 403 {
		t.Fatalf("deciding one's own request: %d", code)
	}
	var list struct {
		Requests []request `json:"requests"`
	}
	admin.must("GET", "/api/v1/admin/privacy/erase-requests?status=open", nil, &list, 200)
	if len(list.Requests) != 1 || list.Requests[0].ID != own.ID {
		t.Fatalf("open requests: %+v", list.Requests)
	}
	// the audit log records the steps, never the reasons
	var steps int
	var leaked bool
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*), bool_or(coalesce(before::text, '') || coalesce(after::text, '') LIKE '%Krankheit%' OR coalesce(after::text, '') LIKE '%Vertrag%')
		FROM audit_log WHERE action LIKE 'privacy.erase.%'`).Scan(&steps, &leaked); err != nil || steps < 7 || leaked {
		t.Fatalf("audit: %d steps, reasons in it: %v (%v)", steps, leaked, err)
	}
}

// TestPrivacyExportTitles: a reference in the copy names the page or
// category by its title, only where the person may still see it; a page
// moved where the person may not look gives no title, only that it is no
// longer visible (decision of 14.12.2026).
func TestPrivacyExportTitles(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	admin := e.client()
	admin.login("admin", adminPW)
	var u struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "pia", "password": "Pw-pia-Passw0rd!xy", "roles": []int64{}}, &u, 201)
	var open, closed cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Team room"}}, &open, 201)
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Board only"}}, &closed, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", open.ID), map[string]any{"subject_type": "user", "subject_id": u.ID, "permissions": 1 | 2 | 4}, nil, 201)
	pia := e.client()
	pia.login("pia", "Pw-pia-Passw0rd!xy")
	var plan, moved elem
	pia.must("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "core.html", "title": "Plan of pia", "body": htmlBody("<p>x</p>")}, &plan, 201)
	pia.must("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "core.html", "title": "Moved to the board", "body": htmlBody("<p>x</p>")}, &moved, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/elements/%d/move", moved.ID), map[string]any{"category_id": closed.ID}, nil, 200)

	var mine struct {
		ID int64 `json:"id"`
	}
	pia.must("POST", "/api/v1/me/privacy/exports", nil, &mine, 202)
	if err := e.app.RunPrivacyExports(ctx); err != nil {
		t.Fatal(err)
	}
	files := fetchCopy(t, pia, mine.ID)
	var content struct {
		Rows map[string][]map[string]any `json:"rows"`
	}
	if err := json.Unmarshal(files["core.content.json"], &content); err != nil {
		t.Fatal(err)
	}
	byID := map[float64]map[string]any{}
	for _, r := range content.Rows["elements.created_by"] {
		if id, ok := r["id"].(float64); ok {
			byID[id] = r
		}
	}
	if r := byID[float64(plan.ID)]; r == nil || r["element_title"] != "Plan of pia" || r["category_title"] != "Team room" || r["element_visible"] != nil {
		t.Fatalf("a page pia sees: %v", r)
	}
	if r := byID[float64(moved.ID)]; r == nil || r["element_title"] != nil || r["element_visible"] != false || r["category_visible"] != false {
		t.Fatalf("a page pia no longer sees: %v", r)
	}
	for name, b := range files {
		if strings.Contains(string(b), "Moved to the board") || strings.Contains(string(b), "Board only") {
			t.Fatalf("%s names what pia may not see", name)
		}
	}
}

// TestPrivacyAllSites: with accounts of the instance a person acts on
// several sites; the overview counts on all of them (the account once,
// with the count per site) and the copy holds each site's data, the other
// sites in folders of their own. A site with accounts of its own is
// another person's and stays out, even where its account has the same
// number.
func TestPrivacyAllSites(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	admin := e.client()
	admin.login("admin", adminPW)
	var u struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "pia", "password": "Pw-pia-Passw0rd!xy", "roles": []int64{}}, &u, 201)
	admin.must("POST", "/api/v1/instance/sites", map[string]any{"name": "docs", "title": "Docs", "hostnames": []string{"docs.example.test"}}, nil, 201)
	admin.must("POST", "/api/v1/instance/sites", map[string]any{"name": "own", "title": "Own", "hostnames": []string{"own.example.test"}, "accounts": "separate",
		"admin": map[string]string{"username": "boss", "password": "Pw-boss-Passw0rd!xy"}}, nil, 201)
	// a page of pia on each site with the same accounts
	page := func(c *client, title string) int64 {
		var cat cat
		admin.host = c.host
		admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Room " + title}}, &cat, 201)
		admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", cat.ID), map[string]any{"subject_type": "user", "subject_id": u.ID, "permissions": 1 | 2 | 4}, nil, 201)
		var el elem
		c.must("POST", "/api/v1/elements", map[string]any{"category_id": cat.ID, "type": "core.html", "title": title, "body": htmlBody("<p>x</p>")}, &el, 201)
		return el.ID
	}
	pia := e.client()
	pia.login("pia", "Pw-pia-Passw0rd!xy")
	mainPage := page(pia, "Plan on main")
	piaDocs := e.client()
	piaDocs.host = "docs.example.test"
	piaDocs.login("pia", "Pw-pia-Passw0rd!xy")
	admin.host = "docs.example.test"
	admin.login("admin", adminPW)
	docsPage := page(piaDocs, "Plan on docs")
	// the site with its own accounts: its first administrator writes a page
	boss := e.client()
	boss.host = "own.example.test"
	boss.login("boss", "Pw-boss-Passw0rd!xy")
	var oc cat
	boss.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Own room"}}, &oc, 201)
	boss.must("POST", "/api/v1/elements", map[string]any{"category_id": oc.ID, "type": "core.html", "title": "Page of another person", "body": htmlBody("<p>x</p>")}, nil, 201)
	admin.host = ""
	admin.login("admin", adminPW)

	// the overview: both pages, the count per site, the account once
	var mine struct {
		Kinds []struct {
			Key     string           `json:"key"`
			Entries *int64           `json:"entries"`
			BySite  map[string]int64 `json:"by_site"`
		} `json:"kinds"`
	}
	pia.must("GET", "/api/v1/me/privacy", nil, &mine, 200)
	byKey := map[string]int{}
	for i, k := range mine.Kinds {
		byKey[k.Key] = i
	}
	content := mine.Kinds[byKey["core.content"]]
	if content.Entries == nil || content.BySite["main"] < 1 || content.BySite["docs"] < 1 || content.BySite["own"] != 0 ||
		*content.Entries != content.BySite["main"]+content.BySite["docs"] {
		t.Fatalf("pages on both sites: %+v", content)
	}
	if acc := mine.Kinds[byKey["core.account"]]; acc.Entries == nil || acc.BySite["docs"] != 0 {
		t.Fatalf("the account counted once, on the site asked: %+v", acc)
	}

	// the copy: this site at the top, docs in its own folder, nothing of own
	var ex struct {
		ID int64 `json:"id"`
	}
	pia.must("POST", "/api/v1/me/privacy/exports", nil, &ex, 202)
	if err := e.app.RunPrivacyExports(ctx); err != nil {
		t.Fatal(err)
	}
	files := fetchCopy(t, pia, ex.ID)
	ids := func(name string) map[float64]map[string]any {
		var c struct {
			Rows map[string][]map[string]any `json:"rows"`
		}
		if err := json.Unmarshal(files[name], &c); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		out := map[float64]map[string]any{}
		for _, r := range c.Rows["elements.created_by"] {
			out[r["id"].(float64)] = r
		}
		return out
	}
	if r := ids("core.content.json")[float64(mainPage)]; r == nil || r["element_title"] != "Plan on main" {
		t.Fatalf("the page on main: %v", r)
	}
	if r := ids("sites/docs/core.content.json")[float64(docsPage)]; r == nil || r["element_title"] != "Plan on docs" {
		t.Fatalf("the page on docs, titled with the rights there: %v", r)
	}
	if _, ok := files["sites/docs/core.account.json"]; ok {
		t.Fatal("the account's data come once, with the site asked")
	}
	var index struct {
		Kinds []struct {
			Site string `json:"site"`
			File string `json:"file"`
		} `json:"kinds"`
	}
	if err := json.Unmarshal(files["index.json"], &index); err != nil {
		t.Fatal(err)
	}
	sites := map[string]bool{}
	for _, k := range index.Kinds {
		sites[k.Site] = true
	}
	if !sites["main"] || !sites["docs"] || sites["own"] {
		t.Fatalf("the sites in index.json: %v", sites)
	}
	// the administrator of main has the same account number as the first
	// administrator of own: own stays out of the administrator's copy too
	var adm struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/me/privacy/exports", nil, &adm, 202)
	if err := e.app.RunPrivacyExports(ctx); err != nil {
		t.Fatal(err)
	}
	for name, b := range fetchCopy(t, admin, adm.ID) {
		if strings.HasPrefix(name, "sites/own/") || strings.Contains(string(b), "Page of another person") || strings.Contains(string(b), "Own room") {
			t.Fatalf("%s holds data of the site with accounts of its own", name)
		}
	}

	// another node deletes docs (disabled, schema dropped) while this one
	// still lists it: the overview and the copy go on without it
	if _, err := e.app.DB.Exec(ctx, `UPDATE sites SET disabled = true WHERE name = 'docs'; DROP SCHEMA site_docs CASCADE`); err != nil {
		t.Fatal(err)
	}
	pia.must("GET", "/api/v1/me/privacy", nil, &mine, 200)
	pia.must("POST", "/api/v1/me/privacy/exports", nil, &ex, 202)
	if err := e.app.RunPrivacyExports(ctx); err != nil {
		t.Fatal(err)
	}
	for name := range fetchCopy(t, pia, ex.ID) {
		if strings.HasPrefix(name, "sites/docs/") {
			t.Fatalf("%s: a deleted site in the copy", name)
		}
	}
}
