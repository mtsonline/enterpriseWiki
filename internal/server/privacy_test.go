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
	for _, r := range els {
		if r["id"] == nil || r["created_at"] == nil || r["title"] != nil || r["body"] != nil {
			t.Fatalf("a reference: ids and times, no content: %v", r)
		}
	}
	for name, b := range afiles {
		if strings.Contains(string(b), "Title only for readers") || strings.Contains(string(b), "Body only for readers") {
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
