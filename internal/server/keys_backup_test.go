package server_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/app"
	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/secrets"
)

type backupStatus struct {
	Mode        string `json:"mode"`
	Key         bool   `json:"key"`
	Fingerprint string `json:"fingerprint"`
	Current     bool   `json:"current"`
	Last        *struct {
		Form        string     `json:"form"`
		Fingerprint string     `json:"fingerprint"`
		TestedAt    *time.Time `json:"tested_at"`
	} `json:"last"`
	PasswordMin int `json:"password_min"`
}

type madeBackup struct {
	File   string   `json:"file"`
	Shares []string `json:"shares"`
}

// TestKeyBackup (K4b): a backup of the key file of the vault is a request
// with its own policy; once approved, the person who asked makes it once:
// a file wrapped with a recovery password or printed shares. The wiki keeps
// only when, by whom and the fingerprint; a test run checks a backup
// without changing anything, a backup of other keys fails and is logged.
func TestKeyBackup(t *testing.T) {
	e := setupWith(t, func(c *config.Config) { c.Secrets.Mode = "pq" })
	origin := passkeyEnv(t, e)
	admin := e.client()
	admin.login("admin", adminPW)
	pw := "Passw0rd!Passw0rd"
	people := map[string]*client{}
	for n, perms := range map[string][]string{"keeper": {"core.keys.manage"}, "other": {"core.keys.manage"}, "viewer": {"core.keys.view"}} {
		var u, role struct {
			ID int64 `json:"id"`
		}
		admin.must("POST", "/api/v1/admin/users", map[string]any{"username": n, "password": pw, "display_name": n, "email": n + "@example.com"}, &u, 201)
		admin.must("POST", "/api/v1/admin/roles", map[string]any{"name": "Keys " + n, "permissions": perms}, &role, 201)
		admin.must("PUT", fmt.Sprintf("/api/v1/admin/users/%d", u.ID), map[string]any{"roles": []int64{role.ID}}, nil, 200)
		people[n] = e.client()
		people[n].login(n, pw)
	}
	keeper := newKeyVoter(t, people["keeper"], origin)

	var st backupStatus
	people["viewer"].must("GET", "/api/v1/admin/keys/backup", nil, &st, 200)
	if !st.Key || st.Fingerprint == "" || st.Last != nil || st.Current || st.PasswordMin != 16 {
		t.Fatalf("before a backup: %+v", st)
	}
	for _, bad := range []map[string]any{{"form": "paper"}, {"form": "shares", "shares": 3, "threshold": 1}, {"form": "shares", "shares": 11, "threshold": 2}} {
		if code := keeper.c.do("POST", "/api/v1/admin/keys/requests", map[string]any{"action": "core.keys.backup", "params": bad}, nil); code != 400 {
			t.Fatalf("backup %v: %d", bad, code)
		}
	}

	// the form password: approved (here by the confirmation alone), then
	// made once by the person who asked, with a long enough password
	r := keeper.request(t, "core.keys.backup", map[string]any{"form": "password"})
	path := fmt.Sprintf("/api/v1/admin/keys/requests/%d/backup", r.ID)
	if code := keeper.c.do("POST", path, map[string]any{"password": "long enough recovery"}, nil); code != 409 {
		t.Fatalf("backup before the approval: %d", code)
	}
	if _, after := keeper.vote(t, r.ID, "confirm"); after.State != "done" {
		t.Fatalf("not approved: %+v", after)
	}
	if code := keeper.c.do("POST", path, map[string]any{"password": "too short"}, nil); code != 400 {
		t.Fatalf("short password: %d", code)
	}
	if code := people["other"].do("POST", path, map[string]any{"password": "long enough recovery"}, nil); code != 403 {
		t.Fatalf("backup by another person: %d", code)
	}
	if code := people["viewer"].do("POST", path, map[string]any{"password": "long enough recovery"}, nil); code != 403 {
		t.Fatalf("backup by a viewer: %d", code)
	}
	var made madeBackup
	keeper.c.must("POST", path, map[string]any{"password": "long enough recovery"}, &made, 200)
	if !strings.Contains(made.File, `"kind": "ewiki-key-backup"`) || len(made.Shares) != 0 {
		t.Fatalf("backup file: %+v", made)
	}
	if code := keeper.c.do("POST", path, map[string]any{"password": "long enough recovery"}, nil); code != 409 {
		t.Fatalf("a second backup of one request: %d", code)
	}
	// the wiki keeps no backup, only facts
	var kept int
	if err := e.app.DB.QueryRow(context.Background(), `SELECT count(*) FROM key_backups WHERE form='password' AND fingerprint=$1`, st.Fingerprint).Scan(&kept); err != nil || kept != 1 {
		t.Fatalf("backups noted: %d %v", kept, err)
	}
	people["viewer"].must("GET", "/api/v1/admin/keys/backup", nil, &st, 200)
	if !st.Current || st.Last == nil || st.Last.TestedAt != nil {
		t.Fatalf("after the backup: %+v", st)
	}

	// test run: the right password passes and is noted, a wrong one fails
	test := "/api/v1/admin/keys/backup/test"
	var res struct {
		OK bool `json:"ok"`
	}
	keeper.c.must("POST", test, map[string]any{"file": made.File, "password": "long enough recovery"}, &res, 200)
	if code := keeper.c.do("POST", test, map[string]any{"file": made.File, "password": "wrong recovery password"}, nil); code != 400 {
		t.Fatalf("wrong password: %d", code)
	}
	if code := people["viewer"].do("POST", test, map[string]any{"file": made.File, "password": "long enough recovery"}, nil); code != 403 {
		t.Fatalf("test run by a viewer: %d", code)
	}
	people["viewer"].must("GET", "/api/v1/admin/keys/backup", nil, &st, 200)
	if st.Last == nil || st.Last.TestedAt == nil {
		t.Fatalf("test run not noted: %+v", st)
	}

	// the form shares: k of n give the keys back
	r = keeper.request(t, "core.keys.backup", map[string]any{"form": "shares", "shares": 3, "threshold": 2})
	keeper.vote(t, r.ID, "confirm")
	made = madeBackup{}
	keeper.c.must("POST", fmt.Sprintf("/api/v1/admin/keys/requests/%d/backup", r.ID), map[string]any{}, &made, 200)
	if len(made.Shares) != 3 || made.File != "" {
		t.Fatalf("shares: %+v", made)
	}
	keeper.c.must("POST", test, map[string]any{"shares": made.Shares[1:]}, &res, 200)
	if code := keeper.c.do("POST", test, map[string]any{"shares": made.Shares[:1]}, nil); code != 400 {
		t.Fatalf("one share: %d", code)
	}

	// a backup of other keys fails the test run, in the key log
	other, err := secrets.Load(secrets.ModeAES, filepath.Join(t.TempDir(), "other.key"), "", true)
	if err != nil {
		t.Fatal(err)
	}
	om, _ := other.Material()
	file, err := secrets.SealBackup(om, "other recovery password", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if code := keeper.c.do("POST", test, map[string]any{"file": string(file), "password": "other recovery password"}, nil); code != 409 {
		t.Fatalf("backup of other keys: %d", code)
	}
	// the command line: made as the person who asked, tested, and the key
	// file written again from the backup (never over the one in use)
	r = keeper.request(t, "core.keys.backup", map[string]any{"form": "password"})
	keeper.vote(t, r.ID, "confirm")
	dir := t.TempDir()
	bfile := filepath.Join(dir, "backup.json")
	if code, out, errs := runCLIIn(t, e.cfg, "long enough recovery\n", "keys", "backup", "make", fmt.Sprint(r.ID), bfile, "--as", "keeper"); code != 0 || !strings.Contains(out, st.Fingerprint) {
		t.Fatalf("keys backup make: %d %s %s", code, out, errs)
	}
	if code, out, errs := runCLIIn(t, e.cfg, "long enough recovery\n", "keys", "backup", "test", bfile); code != 0 || !strings.Contains(out, "nothing was changed") {
		t.Fatalf("keys backup test: %d %s %s", code, out, errs)
	}
	keyFile := app.SecretsKeyFile(e.app.Config.Get(), filepath.Dir(e.cfg))
	if code, _, _ := runCLIIn(t, e.cfg, "long enough recovery\n", "secrets", "restore-key", bfile); code == 0 {
		t.Fatal("restore-key replaced the key file in use")
	}
	if err := os.Rename(keyFile, keyFile+".lost"); err != nil {
		t.Fatal(err)
	}
	if code, out, errs := runCLIIn(t, e.cfg, "long enough recovery\n", "secrets", "restore-key", bfile); code != 0 || !strings.Contains(out, st.Fingerprint) {
		t.Fatalf("restore-key: %d %s %s", code, out, errs)
	}
	back, err := secrets.Load(secrets.ModePQ, keyFile, "", false)
	if err != nil || back.Fingerprint() != st.Fingerprint {
		t.Fatalf("restored key file: %v", err)
	}

	var failed int
	if err := e.app.DB.QueryRow(context.Background(), `SELECT count(*) FROM key_log WHERE event='backup_test_failed'`).Scan(&failed); err != nil || failed != 1 {
		t.Fatalf("failed test run in the log: %d %v", failed, err)
	}
}
