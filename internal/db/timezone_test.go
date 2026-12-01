package db

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

func TestLocalZone(t *testing.T) {
	for tz, want := range map[string]string{
		"":                               "UTC",
		"Europe/Vienna":                  "Europe/Vienna",
		":Pacific/Kiritimati":            "Pacific/Kiritimati",
		"/usr/share/zoneinfo/Asia/Tokyo": "Asia/Tokyo",
		"No/Such_Zone":                   "",
		"/etc/not-a-zone-file":           "",
	} {
		t.Setenv("TZ", tz)
		if got := LocalZone(); got != want {
			t.Errorf("TZ=%q: %q, want %q", tz, got, want)
		}
	}
}

// The database counts days in the time zone of the server: current_date is
// the date of the server, also when the database runs in UTC (a deputy "from
// today" failed between midnight and 1 a.m. in Vienna).
func TestDatabaseUsesTheTimeZoneOfTheServer(t *testing.T) {
	url := os.Getenv("EWIKI_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("EWIKI_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	for _, zone := range []string{"Pacific/Kiritimati", "Pacific/Pago_Pago"} { // UTC+14 and UTC-11: one of them is always on another day than UTC
		t.Setenv("TZ", zone)
		pool, err := OpenSchema(ctx, url, 2, "")
		if err != nil {
			t.Fatal(err)
		}
		var got string
		var today time.Time
		err = pool.QueryRow(ctx, `SELECT current_setting('TimeZone'), current_date`).Scan(&got, &today)
		pool.Close()
		if err != nil {
			t.Fatal(err)
		}
		loc, _ := time.LoadLocation(zone)
		if got != zone || today.Format("2006-01-02") != time.Now().In(loc).Format("2006-01-02") {
			t.Fatalf("TZ=%s: the database has %s, today %s", zone, got, today.Format("2006-01-02"))
		}
	}
	// the time zone of the wiki wins over the server's
	t.Setenv("TZ", "Pacific/Kiritimati")
	wiki, err := OpenSiteInZone(ctx, url, 2, "main", func() string { return "Pacific/Pago_Pago" })
	if err != nil {
		t.Fatal(err)
	}
	var wz string
	err = wiki.QueryRow(ctx, `SELECT current_setting('TimeZone')`).Scan(&wz)
	wiki.Close()
	if err != nil || wz != "Pacific/Pago_Pago" {
		t.Fatalf("time zone of the wiki: %q %v", wz, err)
	}
	// a time zone in the URL wins
	t.Setenv("TZ", "Pacific/Kiritimati")
	sep := "?"
	if strings.Contains(url, "?") {
		sep = "&"
	}
	pool, err := OpenSchema(ctx, url+sep+"timezone=UTC", 2, "")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var got string
	if err := pool.QueryRow(ctx, `SELECT current_setting('TimeZone')`).Scan(&got); err != nil || got != "UTC" {
		t.Fatalf("time zone of the URL: %q %v", got, err)
	}
}
