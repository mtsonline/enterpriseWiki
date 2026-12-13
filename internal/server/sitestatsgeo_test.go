package server_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/maxmind/mmdbwriter"
	"github.com/maxmind/mmdbwriter/mmdbtype"

	"github.com/mtsonline/enterprisewiki/internal/geodb"
)

// geoDatabase builds a database of IP ranges in the MaxMind DB format, as
// DB-IP Lite ships it, for the local addresses of the tests.
func geoDatabase(t *testing.T, kind string, record mmdbtype.Map) []byte {
	t.Helper()
	tree, err := mmdbwriter.New(mmdbwriter.Options{DatabaseType: kind, IncludeReservedNetworks: true, RecordSize: 24})
	if err != nil {
		t.Fatal(err)
	}
	for _, cidr := range []string{"127.0.0.0/8", "::1/128"} {
		_, n, err := net.ParseCIDR(cidr)
		if err != nil {
			t.Fatal(err)
		}
		if err := tree.Insert(n, record); err != nil {
			t.Fatal(err)
		}
	}
	var b bytes.Buffer
	if _, err := tree.WriteTo(&b); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// TestSiteStatsGeo: with the databases the administration uploaded, the
// statistics count the country and the network of readers (the address is
// not kept); a file that is no database counts nothing and the summary
// says so; each can be switched off.
func TestSiteStatsGeo(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	admin := e.client()
	admin.login("admin", adminPW)
	admin.must("POST", "/api/v1/admin/plugins/site.stats/enable", nil, nil, 204)
	var open cat
	admin.must("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": "Open"}}, &open, 201)
	admin.must("POST", fmt.Sprintf("/api/v1/categories/%d/acl", open.ID), map[string]any{"subject_type": "guest", "permissions": 1}, nil, 201)
	var page elem
	admin.must("POST", "/api/v1/elements", map[string]any{"category_id": open.ID, "type": "core.html", "title": "Read me", "body": htmlBody("<p>a</p>")}, &page, 201)
	guest := e.client()
	_, country := admin.upload(t, "country.mmdb", geoDatabase(t, "DBIP-Country-Lite", mmdbtype.Map{"country": mmdbtype.Map{"iso_code": mmdbtype.String("AT")}}))
	_, asn := admin.upload(t, "asn.mmdb", geoDatabase(t, "DBIP-ASN-Lite (compat=GeoLite2-ASN)", mmdbtype.Map{
		"autonomous_system_number": mmdbtype.Uint32(64500), "autonomous_system_organization": mmdbtype.String("Example\nNet")}))
	_, notDB := admin.upload(t, "note.txt", []byte("not a database"))
	// the databases are settings of the plugin, what is counted those of
	// the statistics of the whole site
	settings := func(v map[string]any) {
		t.Helper()
		admin.must("PUT", "/api/v1/admin/settings", map[string]any{"plugin_settings": map[string]any{"site.stats": v}}, nil, 200)
	}
	counting := statsInstance(t, admin, 0)
	hit := func() {
		t.Helper()
		req, _ := http.NewRequest("POST", e.srv.URL+"/api/v1/x/site.stats/hit", strings.NewReader(fmt.Sprintf(`{"kind":"element","id":%d}`, page.ID)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Requested-With", "ewiki")
		req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) Firefox/140.0")
		res, err := guest.http.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if err := e.app.Workers.RunOnce(ctx, "site.stats.flush"); err != nil {
			t.Fatal(err)
		}
	}
	type summary struct {
		Dims map[string][]struct {
			Value string `json:"value"`
			Count int64  `json:"count"`
		} `json:"dims"`
		Geo map[string]struct {
			Source string `json:"source"`
			Month  string `json:"month"`
			Loaded bool   `json:"loaded"`
		} `json:"geo"`
	}
	sum := func() summary {
		t.Helper()
		var s summary
		admin.must("GET", "/api/v1/x/site.stats/summary?days=1", nil, &s, 200)
		return s
	}

	// without databases: nothing, and the summary says so
	hit()
	if s := sum(); len(s.Dims["country"]) != 0 || s.Geo["country"].Loaded || s.Geo["asn"].Loaded || s.Geo["country"].Source != "none" {
		t.Fatalf("without databases: %+v", s)
	}
	settings(map[string]any{"geo_country": country.Hash, "geo_asn": asn.Hash})
	hit()
	s := sum()
	if !s.Geo["country"].Loaded || !s.Geo["asn"].Loaded || s.Geo["country"].Source != "uploaded" || len(s.Dims["country"]) != 1 || s.Dims["country"][0].Value != "AT" || s.Dims["country"][0].Count != 1 ||
		len(s.Dims["asn"]) != 1 || s.Dims["asn"][0].Value != "AS64500 Example Net" {
		t.Fatalf("with databases: %+v", s)
	}
	var addresses int64
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM plugin_stats_dims WHERE value LIKE '%127.0.0.1%' OR value LIKE '%::1%'`).Scan(&addresses); err != nil || addresses != 0 {
		t.Fatalf("an address was kept: %d %v", addresses, err)
	}
	// switched off; a file that is no database
	counting(map[string]any{"count_country": false})
	hit()
	if s := sum(); s.Dims["country"][0].Count != 1 || s.Dims["asn"][0].Count != 2 {
		t.Fatalf("country counted although switched off: %+v", s)
	}
	counting(map[string]any{})
	settings(map[string]any{"geo_country": notDB.Hash})
	hit()
	if s := sum(); s.Geo["country"].Loaded || s.Dims["country"][0].Count != 1 {
		t.Fatalf("a file that is no database: %+v", s)
	}
}

// TestSiteStatsGeoUpdate: the monthly update of the databases of IP ranges
// is off by default; switched on, the job fetches each kind from the
// source (only there), checks it and uses it; within a month it does not
// fetch again; a database that fails the check is not used and the one in
// use stays; an uploaded database still comes first; the audit log names
// what was fetched.
func TestSiteStatsGeoUpdate(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	admin := e.client()
	admin.login("admin", adminPW)
	admin.must("POST", "/api/v1/admin/plugins/site.stats/enable", nil, nil, 204)
	settings := func(v map[string]any) {
		t.Helper()
		admin.must("PUT", "/api/v1/admin/settings", map[string]any{"plugin_settings": map[string]any{"site.stats": v}}, nil, 200)
	}
	month := time.Now().UTC().Format("2006-01")
	dbs := map[string][]byte{
		"country": geoDatabase(t, "DBIP-Country-Lite", mmdbtype.Map{"country": mmdbtype.Map{"iso_code": mmdbtype.String("AT")}}),
		"asn": geoDatabase(t, "DBIP-ASN-Lite (compat=GeoLite2-ASN)", mmdbtype.Map{
			"autonomous_system_number": mmdbtype.Uint32(64500), "autonomous_system_organization": mmdbtype.String("Example")}),
		"city": geoDatabase(t, "DBIP-City-Lite", mmdbtype.Map{"city": mmdbtype.Map{"names": mmdbtype.Map{"en": mmdbtype.String("Vienna")}},
			"country": mmdbtype.Map{"iso_code": mmdbtype.String("AT")}}),
	}
	var mu sync.Mutex
	requests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests++
		files := maps.Clone(dbs)
		mu.Unlock()
		for kind, db := range files {
			if r.URL.Path == "/free/dbip-"+kind+"-lite-"+month+".mmdb.gz" {
				zw := gzip.NewWriter(w)
				_, _ = zw.Write(db)
				_ = zw.Close()
				return
			}
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	count := func() int {
		mu.Lock()
		defer mu.Unlock()
		return requests
	}
	oldBase, oldClient, oldMin := geodb.Base, geodb.Client, geodb.MinBytes
	geodb.Base, geodb.Client, geodb.MinBytes = srv.URL+"/free/", srv.Client, 100
	t.Cleanup(func() { geodb.Base, geodb.Client, geodb.MinBytes = oldBase, oldClient, oldMin })
	type geoInfo struct {
		Source string `json:"source"`
		Month  string `json:"month"`
		Loaded bool   `json:"loaded"`
	}
	geo := func() map[string]geoInfo {
		t.Helper()
		var s struct {
			Geo map[string]geoInfo `json:"geo"`
		}
		admin.must("GET", "/api/v1/x/site.stats/summary?days=1", nil, &s, 200)
		return s.Geo
	}
	run := func() {
		t.Helper()
		if err := e.app.Workers.RunOnce(ctx, "site.stats.geo_update"); err != nil {
			t.Logf("update: %v", err)
		}
	}

	// off by default: nothing is fetched
	run()
	if count() != 0 || geo()["country"].Source != "none" {
		t.Fatalf("fetched although off: %d %+v", count(), geo())
	}
	// switched on: all three, checked and used, with their month
	settings(map[string]any{"geo_update": true})
	run()
	g := geo()
	for _, k := range []string{"country", "asn", "city"} {
		if g[k].Source != "updated" || !g[k].Loaded || g[k].Month == "" {
			t.Fatalf("%s after the update: %+v", k, g)
		}
	}
	var audited int
	if err := e.app.DB.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action = 'site.stats.geo.updated'`).Scan(&audited); err != nil || audited != 3 {
		t.Fatalf("audit entries: %d %v", audited, err)
	}
	// within the month: not again
	before := count()
	run()
	if count() != before {
		t.Fatalf("fetched again within the month: %d → %d", before, count())
	}
	// a database that fails the check is not used; the one in use stays
	if _, err := e.app.DB.Exec(ctx, `UPDATE plugin_stats_geo SET fetched_at = now() - interval '40 days' WHERE kind = 'asn'`); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	dbs["asn"] = dbs["country"] // another kind under the name of the networks
	mu.Unlock()
	used := geoHash(t, e, "asn")
	run()
	if geoHash(t, e, "asn") != used {
		t.Fatal("a database that failed the check replaced the one in use")
	}
	// an uploaded database comes first
	mu.Lock()
	ownDB := dbs["country"]
	mu.Unlock()
	_, own := admin.upload(t, "own.mmdb", ownDB)
	settings(map[string]any{"geo_update": true, "geo_country": own.Hash})
	if g := geo(); g["country"].Source != "uploaded" || g["asn"].Source != "updated" {
		t.Fatalf("an uploaded database does not come first: %+v", g)
	}
}

// geoHash is the file of the fetched database of kind.
func geoHash(t *testing.T, e *env, kind string) string {
	t.Helper()
	var h string
	if err := e.app.DB.QueryRow(context.Background(), `SELECT hash FROM plugin_stats_geo WHERE kind = $1`, kind).Scan(&h); err != nil {
		t.Fatal(err)
	}
	return h
}
