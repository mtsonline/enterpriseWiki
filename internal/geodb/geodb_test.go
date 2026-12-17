package geodb

import (
	"bytes"
	"compress/gzip"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/maxmind/mmdbwriter"
	"github.com/maxmind/mmdbwriter/mmdbtype"
)

// database builds a small database of the given type, built at built.
func database(t *testing.T, typ string, rec mmdbtype.Map, built time.Time) []byte {
	t.Helper()
	tree, err := mmdbwriter.New(mmdbwriter.Options{DatabaseType: typ, IncludeReservedNetworks: true, RecordSize: 24, BuildEpoch: built.Unix()})
	if err != nil {
		t.Fatal(err)
	}
	_, n, _ := net.ParseCIDR("192.0.2.0/24")
	if err := tree.Insert(n, rec); err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if _, err := tree.WriteTo(&b); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

var (
	countryRec = mmdbtype.Map{"country": mmdbtype.Map{"iso_code": mmdbtype.String("AT")}}
	asnRec     = mmdbtype.Map{"autonomous_system_number": mmdbtype.Uint32(64500), "autonomous_system_organization": mmdbtype.String("Example")}
	cityRec    = mmdbtype.Map{"city": mmdbtype.Map{"names": mmdbtype.Map{"en": mmdbtype.String("Vienna")}}, "country": mmdbtype.Map{"iso_code": mmdbtype.String("AT")}}
)

// TestCheck: a database is taken only when it is of the expected kind and
// its records read as such; its month comes from when it was built.
func TestCheck(t *testing.T) {
	built := time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)
	for k, c := range map[Kind]struct {
		typ string
		rec mmdbtype.Map
	}{Country: {"DBIP-Country-Lite", countryRec}, ASN: {"DBIP-ASN-Lite (compat=GeoLite2-ASN)", asnRec}, City: {"DBIP-City-Lite", cityRec}} {
		month, err := Check(k, database(t, c.typ, c.rec, built))
		if err != nil || month != "2026-12" {
			t.Errorf("%s: %q %v", k, month, err)
		}
	}
	for what, c := range map[string]struct {
		k    Kind
		data []byte
	}{
		"not a database":       {Country, []byte("not a database")},
		"another kind":         {Country, database(t, "DBIP-ASN-Lite", asnRec, built)},
		"records of no kind":   {City, database(t, "DBIP-City-Lite", countryRec, built)},
		"another product":      {Country, database(t, "GeoLite2-Country", countryRec, built)},
		"an unknown kind name": {Kind("planet"), database(t, "DBIP-Country-Lite", countryRec, built)},
	} {
		if _, err := Check(c.k, c.data); err == nil {
			t.Errorf("%s: accepted", what)
		}
	}
}

// TestFetch: the database of the month, or of the month before when that
// one is not out yet; packed with gzip, checked before it is returned; a
// cut download or another kind is refused.
func TestFetch(t *testing.T) {
	old := MinBytes
	MinBytes = 100
	t.Cleanup(func() { MinBytes = old })
	built := time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)
	files := map[string][]byte{}
	pack := func(name string, data []byte) {
		var b bytes.Buffer
		zw := gzip.NewWriter(&b)
		_, _ = zw.Write(data)
		_ = zw.Close()
		files["/free/"+name+".gz"] = b.Bytes()
	}
	pack("dbip-country-lite-2026-11.mmdb", database(t, "DBIP-Country-Lite", countryRec, built))
	pack("dbip-asn-lite-2026-12.mmdb", database(t, "DBIP-Country-Lite", countryRec, built)) // the wrong kind under the name
	pack("dbip-city-lite-2026-12.mmdb", []byte("cut"))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, ok := files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(b)
	}))
	t.Cleanup(srv.Close)
	oldBase, oldClient := Base, Client
	Base, Client = srv.URL+"/free/", srv.Client
	t.Cleanup(func() { Base, Client = oldBase, oldClient })
	now := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)

	data, month, err := Fetch(context.Background(), Country, now)
	if err != nil || month != "2026-11" || len(data) == 0 {
		t.Fatalf("the month before: %q %v", month, err)
	}
	if _, _, err := Fetch(context.Background(), ASN, now); err == nil || !strings.Contains(err.Error(), "kind") {
		t.Fatalf("another kind under the name: %v", err)
	}
	if _, _, err := Fetch(context.Background(), City, now); err == nil {
		t.Fatal("a cut download: accepted")
	}
	if File(City, now) != "dbip-city-lite-2026-12.mmdb" || Prefix(ASN) != "dbip-asn-lite" {
		t.Fatalf("names: %s %s", File(City, now), Prefix(ASN))
	}
}
