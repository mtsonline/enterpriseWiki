package server_test

import (
	"fmt"
	"testing"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestShareLimits (security review round 2, R7): one share goes out to at
// most core.share.max_recipients people, and one person shares with at
// most core.share.recipients_per_hour people in an hour, so sharing cannot
// send mass mail.
func TestShareLimits(t *testing.T) {
	e := setupWith(t, func(c *config.Config) {
		if c.Limits == nil {
			c.Limits = map[string]int64{}
		}
		c.Limits["core.share.max_recipients"] = 2
		c.Limits["core.share.recipients_per_hour"] = 3
	})
	admin := e.client()
	admin.login("admin", adminPW)
	var c cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Team"}}, &c, 201)
	var page elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": c.ID, "type": "core.html", "title": "Plan", "body": htmlBody("<p>Hello</p>")}, &page, 201)
	ids := make([]int64, 3)
	for i := range ids {
		var u struct {
			ID int64 `json:"id"`
		}
		admin.must("POST", "/api/v1/admin/users", map[string]any{"username": fmt.Sprintf("reader%d", i), "password": "Reader-Passw0rd-1", "display_name": fmt.Sprintf("Reader %d", i)}, &u, 201)
		admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", c.ID), map[string]any{"subject_type": "user", "subject_id": u.ID, "preset": "reader"}, nil, 201)
		ids[i] = u.ID
	}
	share := func(users ...int64) int {
		return admin.do("POST", "/api/v1/x/core.share/share", map[string]any{"target_type": "element", "target_id": page.ID, "users": users}, nil)
	}
	if code := share(ids...); code != 400 {
		t.Fatalf("three people in one share (at most two): %d", code)
	}
	if code := share(ids[0], ids[1]); code != 200 {
		t.Fatalf("two people: %d", code)
	}
	if code := share(ids[2]); code != 200 {
		t.Fatalf("the third person of the hour: %d", code)
	}
	if code := share(ids[0]); code != 429 {
		t.Fatalf("the fourth person of the hour (at most three): %d", code)
	}
	var n int
	if err := e.app.DB.QueryRow(t.Context(), `SELECT count(*) FROM notifications WHERE kind='share'`).Scan(&n); err != nil || n != 3 {
		t.Fatalf("notifications: %d %v", n, err)
	}
}
