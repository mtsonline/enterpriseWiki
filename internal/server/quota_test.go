package server_test

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/limits"
)

// TestUploadQuota (decision of the project owner, 09.12.2026): an account
// uploads up to its quota (the default, the largest of its roles, or its
// own; 0: no limit); a file stored already costs nothing; uploads at the
// same time cannot pass the quota together; only administrators set
// quotas.
func TestUploadQuota(t *testing.T) {
	e := setup(t)
	admin := e.client()
	admin.login("admin", adminPW)
	if err := e.app.Config.Update(func(c *config.Config) error {
		if c.Limits == nil {
			c.Limits = map[string]int64{}
		}
		c.Limits[limits.UploadQuotaMB] = 1
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	file := func(n int, seed byte) []byte { return bytes.Repeat([]byte{seed, 'q', 'u', 'o'}, n/4) }
	const kb400 = 400 << 10

	// a manager of users: may not set quotas
	manager := csUser(t, e, admin, "quotamanager", "core.users.manage", "core.roles.manage")
	var u struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "quotauser", "password": "Quota-User-Pw-1", "display_name": "Quota"}, &u, 201)
	c := e.client()
	c.login("quotauser", "Quota-User-Pw-1")

	type quota struct {
		Used   int64  `json:"used_bytes"`
		Limit  int64  `json:"limit_bytes"`
		Source string `json:"source"`
	}
	mine := func() quota {
		t.Helper()
		var q quota
		c.must("GET", "/api/v1/me/quota", nil, &q, 200)
		return q
	}
	if q := mine(); q.Used != 0 || q.Limit != 1<<20 || q.Source != "default" {
		t.Fatalf("new account: %+v", q)
	}
	// the default: 1 MB
	for i, want := range []int{201, 201, 413} {
		if code, _ := c.upload(t, fmt.Sprintf("q%d.bin", i), file(kb400, byte('a'+i))); code != want {
			t.Fatalf("upload %d: %d, want %d", i, code, want)
		}
	}
	// a file stored already costs nothing (also one of somebody else)
	if code, _ := c.upload(t, "again.bin", file(kb400, 'a')); code != 201 {
		t.Fatalf("the same file again: %d", code)
	}
	if code, _ := admin.upload(t, "admins.bin", file(kb400, 'z')); code != 201 {
		t.Fatalf("the administrator's own upload: %d", code)
	}
	if code, _ := c.upload(t, "admins.bin", file(kb400, 'z')); code != 201 {
		t.Fatalf("a file somebody uploaded before: %d", code)
	}
	if q := mine(); q.Used != 2*kb400 {
		t.Fatalf("used: %+v", q)
	}

	// a role with more: the largest value of the roles counts
	var small, big struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/admin/roles", map[string]any{"name": "quota small", "permissions": []string{}, "upload_quota_mb": 1}, &small, 201)
	admin.must("POST", "/api/v1/admin/roles", map[string]any{"name": "quota big", "permissions": []string{}, "upload_quota_mb": 2}, &big, 201)
	admin.must("PUT", fmt.Sprintf("/api/v1/admin/users/%d", u.ID), map[string]any{"roles": []int64{small.ID, big.ID}}, nil, 200)
	if q := mine(); q.Limit != 2<<20 || q.Source != "role" {
		t.Fatalf("with roles: %+v", q)
	}
	if code, _ := c.upload(t, "q3.bin", file(kb400, 'd')); code != 201 {
		t.Fatalf("within the role's quota: %d", code)
	}
	// the account's own: 0 is no limit, -1 back to the roles
	admin.must("PUT", fmt.Sprintf("/api/v1/admin/users/%d", u.ID), map[string]any{"upload_quota_mb": 0}, nil, 200)
	if q := mine(); q.Limit != 0 || q.Source != "account" {
		t.Fatalf("no limit of its own: %+v", q)
	}
	var detail struct {
		UploadQuotaMB *int64 `json:"upload_quota_mb"`
		Upload        quota  `json:"upload"`
	}
	admin.must("GET", fmt.Sprintf("/api/v1/admin/users/%d", u.ID), nil, &detail, 200)
	if detail.UploadQuotaMB == nil || *detail.UploadQuotaMB != 0 || detail.Upload.Used != 3*kb400 {
		t.Fatalf("for the administrator: %+v", detail)
	}
	admin.must("PUT", fmt.Sprintf("/api/v1/admin/users/%d", u.ID), map[string]any{"upload_quota_mb": -1}, nil, 200)
	if q := mine(); q.Limit != 2<<20 || q.Source != "role" {
		t.Fatalf("back to the roles: %+v", q)
	}
	admin.must("PUT", fmt.Sprintf("/api/v1/admin/users/%d", u.ID), map[string]any{"upload_quota_mb": -2}, nil, 400)

	// only administrators set quotas
	manager.must("PUT", fmt.Sprintf("/api/v1/admin/users/%d", u.ID), map[string]any{"upload_quota_mb": 100000}, nil, 403)
	manager.must("POST", "/api/v1/admin/roles", map[string]any{"name": "quota mine", "permissions": []string{}, "upload_quota_mb": 100000}, nil, 403)
	manager.must("PUT", fmt.Sprintf("/api/v1/admin/roles/%d", big.ID), map[string]any{"name": "quota big", "permissions": []string{}, "upload_quota_mb": 100000}, nil, 403)
	manager.must("PUT", fmt.Sprintf("/api/v1/admin/roles/%d", big.ID), map[string]any{"name": "quota bigger", "permissions": []string{}, "upload_quota_mb": 2}, nil, 200)
	manager.must("PUT", fmt.Sprintf("/api/v1/admin/roles/%d", big.ID), map[string]any{"name": "quota big", "permissions": []string{}}, nil, 200) // left out: unchanged
	if q := mine(); q.Limit != 2<<20 {
		t.Fatalf("the role's quota after a change without it: %+v", q)
	}
	manager.must("PUT", fmt.Sprintf("/api/v1/admin/roles/%d", big.ID), map[string]any{"name": "quota big", "permissions": []string{}, "upload_quota_mb": -1}, nil, 403)

	// uploads at the same time: 2 MB with 1.2 MB used leave room for two
	// files of 400 KB, never more
	var wg sync.WaitGroup
	var mu sync.Mutex
	ok := 0
	for i := range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if code, _ := c.upload(t, fmt.Sprintf("p%d.bin", i), file(kb400, byte('k'+i))); code == 201 {
				mu.Lock()
				ok++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if q := mine(); ok != 2 || q.Used > q.Limit {
		t.Fatalf("at the same time: %d uploads passed, %+v", ok, q)
	}

	// deterministic: while another upload of the account holds the lock
	// (here a transaction of the test that also stores a file of the
	// account), an upload waits, and then sees that file
	ctx := context.Background()
	other, err := e.app.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Rollback(ctx) }()
	if _, err := other.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('upload-quota:' || $1::bigint, 0))`, u.ID); err != nil {
		t.Fatal(err)
	}
	var holder int
	if err := other.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&holder); err != nil {
		t.Fatal(err)
	}
	admin.must("PUT", fmt.Sprintf("/api/v1/admin/users/%d", u.ID), map[string]any{"upload_quota_mb": 10}, nil, 200)
	done := make(chan int, 1)
	go func() {
		code, _ := c.upload(t, "waits.bin", file(kb400, 'w'))
		done <- code
	}()
	deadline := time.Now().Add(20 * time.Second)
	for {
		var waiting bool
		if err := e.app.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_locks w JOIN pg_locks h ON h.locktype = 'advisory' AND h.granted AND h.pid = $1
				AND w.database = h.database AND w.classid = h.classid AND w.objid = h.objid AND w.objsubid = h.objsubid
			WHERE w.locktype = 'advisory' AND NOT w.granted)`, holder).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		select {
		case code := <-done:
			t.Fatalf("the upload did not wait for the other one: %d", code)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("the upload never waited")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := other.Exec(ctx, `INSERT INTO files(hash, size, mime, name, created_by) VALUES ($1, $2, 'application/octet-stream', 'other.bin', $3)`,
		strings.Repeat("e", 64), int64(10<<20), u.ID); err != nil {
		t.Fatal(err)
	}
	if err := other.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if code := <-done; code != 413 {
		t.Fatalf("after the other upload: %d, want 413", code)
	}
}
