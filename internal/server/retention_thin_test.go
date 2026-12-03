package server_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/config"
)

// TestRetentionThinning: old versions are thinned (decision of the project
// owner, 03.12.2026): all versions up to 30 days, the last one of each day
// up to 90, of each week up to 365, of each month after that. The current
// version, the newest keep_min versions, a version a translation is based
// on and a restored one stay; media versions are thinned alike, never the
// current one.
func TestRetentionThinning(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	admin := e.client()
	admin.login("admin", adminPW)
	if err := e.app.Config.Update(func(c *config.Config) error {
		c.Retention.RevisionsKeepMin = 1
		c.Retention.RevisionsAllDays, c.Retention.RevisionsDailyDays, c.Retention.RevisionsWeeklyDays = 30, 90, 365
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var cat, el struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Old"}}, &cat, 201)
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": cat.ID, "type": "core.html", "title": "History", "body": map[string]string{"format": "html", "source": "<p>1</p>"}}, &el, 201)
	now := time.Now()
	day := func(d int, hour int) time.Time {
		y, m, dd := now.AddDate(0, 0, -d).Date()
		return time.Date(y, m, dd, hour, 0, 0, 0, now.Location())
	}
	// versions 1 … 12, oldest first, the newest (13) is the current one
	at := []time.Time{
		day(500, 9), day(495, 9), // a month long ago: only the last one of that month stays (unless months differ)
		day(200, 9), day(200, 10), // the same day, 200 days ago (weekly): one of them
		day(60, 9), day(60, 15), day(60, 18), // the same day, 60 days ago (daily): the last one
		day(10, 9), day(10, 10), // within 30 days: all
		day(400, 9), day(400, 10), // a translation is based on the older one (below)
		day(250, 9), // restored later (below)
		day(250, 10),
	}
	// rev 1 exists; move it far back and add the others with growing numbers
	slices.SortFunc(at, func(a, b time.Time) int { return a.Compare(b) })
	if _, err := e.app.DB.Exec(ctx, `UPDATE element_revisions SET created_at=$2 WHERE element_id=$1 AND rev=1`, el.ID, at[0]); err != nil {
		t.Fatal(err)
	}
	for i, ts := range at[1:] {
		if _, err := e.app.DB.Exec(ctx, `INSERT INTO element_revisions(element_id, lang, rev, title, body, created_at) VALUES ($1,'en',$2,'History','{"format":"html","source":"<p>x</p>"}',$3)`,
			el.ID, i+2, ts); err != nil {
			t.Fatal(err)
		}
	}
	last := len(at) + 1
	if _, err := e.app.DB.Exec(ctx, `INSERT INTO element_revisions(element_id, lang, rev, title, body, created_at) VALUES ($1,'en',$2,'History','{"format":"html","source":"<p>now</p>"}',now())`, el.ID, last); err != nil {
		t.Fatal(err)
	}
	revAt := func(ts time.Time) int {
		for i, x := range at {
			if x.Equal(ts) {
				return i + 1
			}
		}
		t.Fatalf("no version at %v", ts)
		return 0
	}
	// a translation based on the version of 400 days ago; a version restored from the one of 250 days ago (9 h)
	base, restored := revAt(day(400, 9)), revAt(day(250, 9))
	if _, err := e.app.DB.Exec(ctx, `INSERT INTO element_revisions(element_id, lang, rev, source_rev, title, body) VALUES ($1,'de',1,$2,'Verlauf','{"format":"html","source":"<p>x</p>"}')`, el.ID, base); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.DB.Exec(ctx, `UPDATE element_revisions SET restored_from=$2 WHERE element_id=$1 AND lang='en' AND rev=$3`, el.ID, restored, last); err != nil {
		t.Fatal(err)
	}

	var res struct {
		Revisions int64 `json:"revisions"`
	}
	admin.must("POST", "/api/v1/admin/retention/run", nil, &res, 200)
	kept := map[int]bool{}
	rows, err := e.app.DB.Query(ctx, `SELECT rev FROM element_revisions WHERE element_id=$1 AND lang='en'`, el.ID)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var r int
		if err := rows.Scan(&r); err != nil {
			t.Fatal(err)
		}
		kept[r] = true
	}
	rows.Close()
	want := map[string]bool{
		"current":              kept[last],
		"10 days ago, 9 h":     kept[revAt(day(10, 9))],
		"10 days ago, 10 h":    kept[revAt(day(10, 10))],
		"60 days ago, 18 h":    kept[revAt(day(60, 18))],
		"200 days ago, 10 h":   kept[revAt(day(200, 10))],
		"translation source":   kept[base],
		"restored from":        kept[restored],
		"250 days ago, 10 h":   kept[revAt(day(250, 10))],
		"400 days ago, 10 h":   kept[revAt(day(400, 10))],
		"495 days ago (month)": kept[revAt(day(495, 9))],
	}
	for what, ok := range want {
		if !ok {
			t.Errorf("thinned, but should stay: %s (kept %v)", what, kept)
		}
	}
	gone := map[string]bool{
		"60 days ago, 9 h":  kept[revAt(day(60, 9))],
		"60 days ago, 15 h": kept[revAt(day(60, 15))],
		"200 days ago, 9 h": kept[revAt(day(200, 9))],
	}
	for what, k := range gone {
		if k {
			t.Errorf("not thinned: %s", what)
		}
	}
	if res.Revisions < 3 {
		t.Fatalf("reported: %+v", res)
	}
	// the other language is untouched
	var de int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM element_revisions WHERE element_id=$1 AND lang='de'`, el.ID).Scan(&de); err != nil || de != 1 {
		t.Fatalf("translation: %d %v", de, err)
	}
	// media: versions thinned alike, never the current one
	var folder struct {
		ID int64 `json:"id"`
	}
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Pictures"}, "hidden": true}, &folder, 201)
	st, m := admin.uploadMedium(t, "/api/v1/media", map[string]any{"category_id": folder.ID, "alt": "x"}, "pic.png", testPNG(4, 4))
	if st != 201 {
		t.Fatalf("upload: %d", st)
	}
	var hash string
	if err := e.app.DB.QueryRow(ctx, `SELECT hash FROM media_versions WHERE media_id=$1 AND version=1`, m.ID).Scan(&hash); err != nil {
		t.Fatal(err)
	}
	// versions 1 … 4 all on one day 60 days ago; the current one (1) is the oldest
	if _, err := e.app.DB.Exec(ctx, `UPDATE media_versions SET created_at=$2 WHERE media_id=$1`, m.ID, day(60, 8)); err != nil {
		t.Fatal(err)
	}
	for v, h := range []int{9, 12, 15} {
		if _, err := e.app.DB.Exec(ctx, `INSERT INTO media_versions(media_id, version, hash, mime, size, created_at) VALUES ($1,$2,$3,'image/png',1,$4)`, m.ID, v+2, hash, day(60, h)); err != nil {
			t.Fatal(err)
		}
	}
	var mres struct {
		MediaVersions int64 `json:"media_versions"`
	}
	admin.must("POST", "/api/v1/admin/retention/run", nil, &mres, 200)
	var versions []int
	rows, err = e.app.DB.Query(ctx, `SELECT version FROM media_versions WHERE media_id=$1 ORDER BY version`, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var v int
		_ = rows.Scan(&v)
		versions = append(versions, v)
	}
	rows.Close()
	// 4 is the last of its day, 1 is the current one (media.current); 2 and 3 go
	if !slices.Equal(versions, []int{1, 4}) || mres.MediaVersions != 2 {
		t.Fatalf("media versions: %v (%d removed)", versions, mres.MediaVersions)
	}

	// with all three limits 0 nothing more is thinned (off)
	if err := e.app.Config.Update(func(c *config.Config) error {
		c.Retention.RevisionsAllDays, c.Retention.RevisionsDailyDays, c.Retention.RevisionsWeeklyDays = 0, 0, 0
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	admin.must("POST", "/api/v1/admin/retention/run", nil, &res, 200)
	if res.Revisions != 0 {
		t.Fatalf("thinned while off: %+v", res)
	}
	// the limits must grow
	if err := e.app.Config.Update(func(c *config.Config) error {
		c.Retention.RevisionsAllDays, c.Retention.RevisionsDailyDays, c.Retention.RevisionsWeeklyDays = 90, 30, 365
		return nil
	}); err == nil {
		t.Fatal("limits that shrink accepted")
	}
}
