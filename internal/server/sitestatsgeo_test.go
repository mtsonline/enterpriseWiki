package server_test

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
	"strings"
	"testing"

	"github.com/maxmind/mmdbwriter"
	"github.com/maxmind/mmdbwriter/mmdbtype"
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
		Geo map[string]bool `json:"geo"`
	}
	sum := func() summary {
		t.Helper()
		var s summary
		admin.must("GET", "/api/v1/x/site.stats/summary?days=1", nil, &s, 200)
		return s
	}

	// without databases: nothing, and the summary says so
	hit()
	if s := sum(); len(s.Dims["country"]) != 0 || s.Geo["country"] || s.Geo["asn"] {
		t.Fatalf("without databases: %+v", s)
	}
	settings(map[string]any{"geo_country": country.Hash, "geo_asn": asn.Hash})
	hit()
	s := sum()
	if !s.Geo["country"] || !s.Geo["asn"] || len(s.Dims["country"]) != 1 || s.Dims["country"][0].Value != "AT" || s.Dims["country"][0].Count != 1 ||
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
	if s := sum(); s.Geo["country"] || s.Dims["country"][0].Count != 1 {
		t.Fatalf("a file that is no database: %+v", s)
	}
}
