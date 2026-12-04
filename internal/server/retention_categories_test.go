package server_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestRetentionPerCategory: a category keeps versions longer than the site
// (its rule is inherited; per value the one that keeps more), a legal hold
// stops the retention run there and below (versions, trash), and the
// preview counts exactly what the run then removes. Only who may manage
// the settings sees and changes rule and hold (plan of 04.12.2026).
func TestRetentionPerCategory(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	admin := e.client()
	admin.login("admin", adminPW)
	if err := e.app.Config.Update(func(c *config.Config) error {
		c.Retention.RevisionsKeepMin = 1
		c.Retention.RevisionsAllDays, c.Retention.RevisionsDailyDays, c.Retention.RevisionsWeeklyDays = 30, 90, 365
		c.Retention.RevisionsKeepDays = 0
		c.Retention.TrashDays = 30
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	type idOnly struct {
		ID int64 `json:"id"`
	}
	cat := func(title string, parent int64) int64 {
		var c idOnly
		body := map[string]any{"titles": map[string]string{"en": title}}
		if parent != 0 {
			body["parent_id"] = parent
		}
		admin.must("POST", "/api/v1/categories", body, &c, 201)
		return c.ID
	}
	plain, keep, held := cat("Plain", 0), cat("Keep", 0), cat("Held", 0)
	keepSub, heldSub := cat("Keep below", keep), cat("Held below", held)
	// a page with 10 versions on one day 60 days ago (the daily tier of the
	// site keeps 1 of them) and a current one
	page := func(category int64) int64 {
		var el idOnly
		admin.must("POST", "/api/v1/elements", map[string]any{"category_id": category, "type": "core.html", "title": "History", "body": map[string]string{"format": "html", "source": "<p>1</p>"}}, &el, 201)
		y, m, d := time.Now().AddDate(0, 0, -60).Date()
		for rev := 1; rev <= 10; rev++ {
			ts := time.Date(y, m, d, 8+rev, 0, 0, 0, time.Local)
			if rev == 1 {
				if _, err := e.app.DB.Exec(ctx, `UPDATE element_revisions SET created_at=$2 WHERE element_id=$1 AND rev=1`, el.ID, ts); err != nil {
					t.Fatal(err)
				}
				continue
			}
			if _, err := e.app.DB.Exec(ctx, `INSERT INTO element_revisions(element_id, lang, rev, title, body, created_at) VALUES ($1,'en',$2,'History','{"format":"html","source":"<p>x</p>"}',$3)`, el.ID, rev, ts); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := e.app.DB.Exec(ctx, `INSERT INTO element_revisions(element_id, lang, rev, title, body) VALUES ($1,'en',11,'History','{"format":"html","source":"<p>now</p>"}')`, el.ID); err != nil {
			t.Fatal(err)
		}
		return el.ID
	}
	inPlain, inKeepSub, inHeldSub := page(plain), page(keepSub), page(heldSub)
	versions := func(el int64) int {
		var n int
		if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM element_revisions WHERE element_id=$1`, el).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// the rule of a category: inherited, the larger value counts
	type view struct {
		Own *struct {
			AllDays *int `json:"all_days"`
		} `json:"own"`
		RuleFrom  int64 `json:"rule_from"`
		Effective struct {
			AllDays    int `json:"all_days"`
			DailyDays  int `json:"daily_days"`
			WeeklyDays int `json:"weekly_days"`
			KeepDays   int `json:"keep_days"`
		} `json:"effective"`
		LegalHold     bool   `json:"legal_hold"`
		LegalHoldNote string `json:"legal_hold_note"`
		HeldBy        int64  `json:"held_by"`
	}
	var v view
	admin.must("PUT", fmt.Sprintf("/api/v1/categories/%d/retention", keep), map[string]any{"retention": map[string]int{"all_days": 100, "daily_days": 10}}, &v, 200)
	if v.RuleFrom != keep || v.Effective.AllDays != 100 || v.Effective.DailyDays != 100 || v.Effective.WeeklyDays != 365 {
		t.Fatalf("own rule: %+v", v)
	}
	admin.must("GET", fmt.Sprintf("/api/v1/categories/%d/retention", keepSub), nil, &v, 200)
	if v.Own != nil || v.RuleFrom != keep || v.Effective.AllDays != 100 {
		t.Fatalf("inherited rule: %+v", v)
	}
	// a hold needs a note; set here, it holds below
	admin.must("PUT", fmt.Sprintf("/api/v1/categories/%d/retention", held), map[string]any{"legal_hold": true}, nil, 400)
	admin.must("PUT", fmt.Sprintf("/api/v1/categories/%d/retention", held), map[string]any{"legal_hold": true, "legal_hold_note": "Case 17"}, &v, 200)
	if !v.LegalHold || v.LegalHoldNote != "Case 17" || v.HeldBy != held {
		t.Fatalf("hold: %+v", v)
	}
	admin.must("GET", fmt.Sprintf("/api/v1/categories/%d/retention", heldSub), nil, &v, 200)
	if v.LegalHold || v.HeldBy != held {
		t.Fatalf("hold below: %+v", v)
	}
	var logged int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action='category.legal_hold.set' AND entity_id=$1`, held).Scan(&logged); err != nil || logged != 1 {
		t.Fatalf("the hold is not in the audit log: %d %v", logged, err)
	}

	// things in the trash for a long time: one in a held category, one not
	trashed := func(category int64) int64 {
		var el idOnly
		admin.must("POST", "/api/v1/elements", map[string]any{"category_id": category, "type": "core.html", "title": "Gone", "body": map[string]string{"format": "html", "source": "<p>x</p>"}}, &el, 201)
		admin.must("DELETE", fmt.Sprintf("/api/v1/elements/%d", el.ID), nil, nil, 204)
		if _, err := e.app.DB.Exec(ctx, `UPDATE elements SET deleted_at = now() - interval '40 days' WHERE id=$1`, el.ID); err != nil {
			t.Fatal(err)
		}
		return el.ID
	}
	gone, keptInTrash := trashed(plain), trashed(heldSub)

	// the preview: only the plain category loses something (9 versions,
	// the page in the trash); the held one is named
	var pre struct {
		Revisions  int64 `json:"revisions"`
		Trash      int64 `json:"trash"`
		Categories []struct {
			ID        int64 `json:"id"`
			Revisions int64 `json:"revisions"`
			Trash     int64 `json:"trash"`
		} `json:"categories"`
		Held []struct {
			ID int64 `json:"id"`
		} `json:"held"`
	}
	admin.must("GET", "/api/v1/admin/retention/preview", nil, &pre, 200)
	var inPlainPreview int64
	for _, c := range pre.Categories {
		if c.ID == keepSub || c.ID == heldSub || c.ID == held || c.ID == keep {
			t.Fatalf("the preview removes something in a kept or held category: %+v", pre)
		}
		if c.ID == plain {
			inPlainPreview = c.Revisions
		}
	}
	if inPlainPreview != 9 || pre.Trash < 1 || len(pre.Held) != 1 || pre.Held[0].ID != held {
		t.Fatalf("preview: %+v", pre)
	}

	// the run does what the preview said
	before := versions(inPlain)
	var res struct {
		Revisions int64 `json:"revisions"`
		Trash     int64 `json:"trash"`
	}
	admin.must("POST", "/api/v1/admin/retention/run", nil, &res, 200)
	if res.Revisions != pre.Revisions || res.Trash != pre.Trash {
		t.Fatalf("run %+v, preview %+v", res, pre)
	}
	if versions(inPlain) != before-9 || versions(inKeepSub) != 11 || versions(inHeldSub) != 11 {
		t.Fatalf("versions left: plain %d, kept %d, held %d", versions(inPlain), versions(inKeepSub), versions(inHeldSub))
	}
	var n int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM elements WHERE id = ANY($1)`, []int64{gone, keptInTrash}).Scan(&n); err != nil || n != 1 {
		t.Fatalf("trash: %d left, %v", n, err)
	}
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM elements WHERE id=$1`, keptInTrash).Scan(&n); err != nil || n != 1 {
		t.Fatal("the page in the trash of the held category was purged")
	}

	// lifted (with a note): the next run thins there too
	admin.must("PUT", fmt.Sprintf("/api/v1/categories/%d/retention", held), map[string]any{"legal_hold": false, "legal_hold_note": "Case closed"}, &v, 200)
	if v.LegalHold || v.HeldBy != 0 || v.LegalHoldNote != "" {
		t.Fatalf("lifted: %+v", v)
	}
	admin.must("POST", "/api/v1/admin/retention/run", nil, &res, 200)
	if versions(inHeldSub) != 2 {
		t.Fatalf("after the hold: %d versions", versions(inHeldSub))
	}
	// back to the site's rule: inherit
	admin.must("PUT", fmt.Sprintf("/api/v1/categories/%d/retention", keep), map[string]any{"inherit": true}, &v, 200)
	if v.Own != nil || v.RuleFrom != 0 || v.Effective.AllDays != 30 {
		t.Fatalf("inherit: %+v", v)
	}

	// only who may manage the settings: a person who manages the category
	// but not the settings sees neither rule nor hold, nor the preview
	var u idOnly
	admin.must("POST", "/api/v1/admin/users", map[string]any{"username": "keeper", "password": "Passw0rd!Passw0rd"}, &u, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", keep), map[string]any{"subject_type": "user", "subject_id": u.ID, "permissions": 31}, nil, 201)
	k := e.client()
	k.login("keeper", "Passw0rd!Passw0rd")
	k.must("GET", fmt.Sprintf("/api/v1/categories/%d/retention", keep), nil, nil, 403)
	k.must("PUT", fmt.Sprintf("/api/v1/categories/%d/retention", keep), map[string]any{"legal_hold": true, "legal_hold_note": "x"}, nil, 403)
	k.must("GET", "/api/v1/admin/retention/preview", nil, nil, 403)
	// the category itself does not show them either
	var c map[string]any
	k.must("GET", fmt.Sprintf("/api/v1/categories/%d", keep), nil, &c, 200)
	for _, key := range []string{"retention", "legal_hold", "legal_hold_note"} {
		if _, ok := c[key]; ok {
			t.Fatalf("the category shows %s", key)
		}
	}
}
